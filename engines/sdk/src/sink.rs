use crate::{Description, Failure, MAX_SECONDS, Model, Request};
use serde_json::{Value, json};
use std::io::Write;
use std::sync::{Arc, Mutex, MutexGuard, OnceLock};
use std::time::{Duration, Instant};

// Version 1 limits a complete frame, including its delimiter.
pub(super) const LINE_LIMIT: usize = 1 << 20;
// Leave scheduling headroom below the two-second wire deadline.
const HEARTBEAT: Duration = Duration::from_millis(1500);

struct Active {
    id: Option<String>,
    progress: f64,
    tick: Instant,
}

struct State {
    writer: Box<dyn Write + Send>,
    active: Option<Active>,
    stopped: bool,
    ready: bool,
}

impl State {
    fn write(&mut self, value: Value) -> Result<(), Failure> {
        if self.stopped {
            return Err(Failure::EngineFailed);
        }
        let mut line = serde_json::to_vec(&value).map_err(|_| Failure::EngineFailed)?;
        if line.len() >= LINE_LIMIT {
            return Err(Failure::EngineFailed);
        }
        line.push(b'\n');
        self.writer
            .write_all(&line)
            .and_then(|_| self.writer.flush())
            .map_err(|_| {
                // A partial write cannot be repaired with another JSON line.
                self.stopped = true;
                Failure::EngineFailed
            })
    }

    fn send(&mut self, mut value: Value) -> Result<(), Failure> {
        if let Some(id) = self.active.as_ref().and_then(|a| a.id.as_ref()) {
            value["id"] = json!(id);
        }
        self.write(value)
    }

    fn stop(&mut self, failure: Failure) {
        if !self.ready || self.active.is_some() {
            let _ = self.error(failure);
        }
        self.stopped = true;
    }

    fn error(&mut self, failure: Failure) -> Result<(), Failure> {
        let (code, message) = failure.detail();
        self.send(json!({"type":"error","code":code,"message":message}))?;
        self.active = None;
        Ok(())
    }
}

// The timer, the guard and the decoder share one serialization point. Clearing
// active under the write lock prevents a delayed heartbeat after a final line.
#[derive(Clone)]
pub(super) struct Output {
    state: Arc<Mutex<State>>,
    fatal: Arc<OnceLock<Failure>>,
}

impl Output {
    pub(super) fn new(writer: impl Write + Send + 'static) -> Self {
        Self {
            fatal: Arc::default(),
            state: Arc::new(Mutex::new(State {
                ready: false,
                writer: Box::new(writer),
                active: None,
                stopped: false,
            })),
        }
    }

    fn lock(&self) -> MutexGuard<'_, State> {
        let mut state = self.state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(&failure) = self.fatal.get() {
            state.stop(failure);
            // Never release the writer between the fatal frame and termination.
            crate::memory::exit(failure);
        }
        state
    }

    pub(super) fn ready(&self, desc: &Description, model: Option<&Model>) -> Result<(), Failure> {
        let mut capabilities = Vec::new();
        let mut settings = Vec::new();
        if model.is_none_or(|m| !m.languages.is_empty()) {
            capabilities.extend(["punctuation", "timestamps"]);
            if desc.detection {
                capabilities.push("language_detection");
            }
            if model.map_or(desc.vocabulary, |m| m.vocabulary) {
                capabilities.push("vocabulary");
            }
            settings.extend(desc.settings.iter().map(|s| s.name));
        }
        if desc.identify {
            capabilities.push("identify");
        }
        let mut ready = json!({
            "type":"ready", "protocol":1,
            "engine":{"name":desc.name, "version":desc.version},
            "capabilities":capabilities, "max_seconds":MAX_SECONDS, "settings":settings
        });
        if let Some(model) = model {
            if desc.identify == model.detector_languages.is_empty()
                || (model.languages.is_empty() && !desc.identify)
            {
                return Err(Failure::ModelInvalid);
            }
            for codes in [&model.languages, &model.detector_languages] {
                if codes.iter().enumerate().any(|(i, l)| {
                    l.is_empty()
                        || !l.bytes().all(|c| c.is_ascii_lowercase())
                        || codes[..i].contains(l)
                }) {
                    return Err(Failure::ModelInvalid);
                }
            }
            ready["languages"] = if model.languages.is_empty() {
                json!(model.detector_languages)
            } else {
                json!(model.languages)
            };
        }
        let mut state = self.lock();
        state.write(ready)?;
        state.ready = true;
        Ok(())
    }

    pub(super) fn begin(&self, id: Option<String>) {
        self.lock().active = Some(Active {
            id,
            progress: 0.0,
            tick: Instant::now(),
        });
    }

    pub(super) fn refuse(&self, failure: Failure) -> Result<(), Failure> {
        self.lock().error(failure)
    }

    pub(super) fn stop(&self, failure: Failure) {
        self.lock().stop(failure);
    }

    pub(super) fn flag(&self, failure: Failure) -> Failure {
        // A broken progress pipe cannot supersede a published memory failure.
        *self.fatal.get_or_init(|| failure)
    }

    pub(super) fn shutdown(&self) {
        self.lock().stopped = true;
    }

    pub(super) fn tick(&self, now: Instant) -> Result<(), Failure> {
        let mut state = self.lock();
        if let Some(active) = &mut state.active
            && active.id.is_some()
            && now.duration_since(active.tick) >= HEARTBEAT
        {
            active.tick = now;
            let seconds = active.progress;
            state.send(json!({"type":"progress","processed_seconds":seconds}))?;
        }
        Ok(())
    }
}

/// Sink validates inference events and records the first violation even if ignored.
pub struct Sink<'a> {
    output: &'a Output,
    allowed: &'a [String],
    detection: bool,
    identify: bool,
    detected: Option<String>,
    duration: f64,
    last_end: Option<f64>,
    failed: bool,
}

impl<'a> Sink<'a> {
    pub(super) fn new(
        output: &'a Output,
        request: &'a Request,
        detection: bool,
        duration: f64,
    ) -> Self {
        Self {
            output,
            allowed: &request.languages,
            detection,
            identify: request.identify,
            detected: None,
            duration,
            last_end: None,
            failed: false,
        }
    }

    fn check(&mut self, valid: bool) -> Result<(), Failure> {
        self.failed |= !valid;
        if self.failed {
            Err(Failure::EngineFailed)
        } else {
            Ok(())
        }
    }

    /// language reports a detection once, before the first segment.
    pub fn language(&mut self, code: &str, confidence: f32) -> Result<(), Failure> {
        self.check(
            (self.identify || (self.detection && self.allowed.len() > 1))
                && self.detected.is_none()
                && self.last_end.is_none()
                && self.allowed.iter().any(|s| s == code)
                && (0.0..=1.0).contains(&confidence),
        )?;
        self.detected = Some(code.into());
        let sent = self
            .output
            .lock()
            .send(json!({"type":"language","language":code,"confidence":confidence}));
        self.check(sent.is_ok())
    }

    /// transcript_language labels text in done when no acoustic score exists.
    pub fn transcript_language(&mut self, code: &str) -> Result<(), Failure> {
        self.check(
            !self.identify
                && !self.detection
                && self.detected.is_none()
                && self.allowed.iter().any(|s| s == code),
        )?;
        self.detected = Some(code.into());
        Ok(())
    }

    /// segment emits a nonempty piece within the original sample range.
    pub fn segment(&mut self, start: f64, end: f64, text: &str) -> Result<(), Failure> {
        self.check(
            !self.identify
                && start >= self.last_end.unwrap_or(0.0)
                && end >= start
                && end <= self.duration
                && !text.trim().is_empty()
                && text.len() < LINE_LIMIT,
        )?;
        let sent = self
            .output
            .lock()
            .send(json!({"type":"segment","start":start,"end":end,"text":text}));
        self.check(sent.is_ok())?;
        self.last_end = Some(end);
        Ok(())
    }

    /// progress updates the completed duration reported by the independent timer.
    pub fn progress(&mut self, seconds: f64) -> Result<(), Failure> {
        let mut state = self.output.lock();
        let active = state.active.as_mut().ok_or(Failure::EngineFailed)?;
        self.check(seconds >= active.progress && seconds <= self.duration)?;
        active.progress = seconds;
        Ok(())
    }

    pub(super) fn done(self) -> Result<(), Failure> {
        if self.failed {
            return Err(Failure::EngineFailed);
        }
        let mut state = self.output.lock();
        let (speech, fallback) = if self.identify {
            (self.detected.is_some(), "")
        } else {
            (self.last_end.is_some(), self.allowed[0].as_str())
        };
        state.send(json!({"type":"done","speech":speech,
            "language":self.detected.as_deref().unwrap_or(fallback)}))?;
        state.active = None;
        Ok(())
    }
}
