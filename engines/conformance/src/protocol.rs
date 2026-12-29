use crate::{Check, RATE, ensure, process::Pipes};
use serde_json::{Value, json};
use std::time::{Duration, Instant};

// Version 1 allows two seconds between updates. The observer may be descheduled.
const PROGRESS_DEADLINE: Duration = Duration::from_millis(2100);

pub(super) fn ready(v: &Value, loaded: bool) -> Check {
    ensure(v["type"] == "ready" && v["protocol"] == 1, "bad handshake")?;
    for field in ["name", "version"] {
        ensure(
            v["engine"][field].as_str().is_some_and(|s| !s.is_empty()),
            "missing engine identity",
        )?;
    }
    ensure(
        v["max_seconds"].as_u64().is_some_and(|n| n > 0),
        "invalid window",
    )?;
    for key in ["settings", "capabilities", "languages"] {
        if key == "languages" && !loaded {
            ensure(v.get(key).is_none(), "describe included languages")?;
            continue;
        }
        let items = v[key].as_array().ok_or("missing handshake list")?;
        for (i, item) in items.iter().enumerate() {
            let name = item.as_str().ok_or("non-string handshake entry")?;
            ensure(
                !name.is_empty() && !items[..i].contains(item),
                "invalid or duplicate handshake entry",
            )?;
            if key == "capabilities" {
                ensure(
                    matches!(
                        name,
                        "language_detection"
                            | "punctuation"
                            | "timestamps"
                            | "vocabulary"
                            | "identify"
                    ),
                    "unknown capability",
                )?;
            }
        }
        if key == "languages" {
            ensure(!items.is_empty(), "empty model languages")?;
        }
    }
    Ok(())
}

pub(super) fn error(v: &Value, id: Option<&str>, code: &str) -> Check {
    ensure(
        v["type"] == "error"
            && v["code"] == code
            && v["id"].as_str() == id
            && v["message"].as_str().is_some_and(|m| !m.is_empty()),
        "wrong error frame",
    )
}

pub(super) fn header(id: &str, samples: usize, languages: &[&str]) -> Value {
    json!({"type":"transcribe","id":id,"samples":samples,"languages":languages,"vocabulary":[],"settings":{}})
}

#[derive(Copy, Clone, PartialEq)]
pub(super) enum Mode {
    Transcribe,
    Detect,
    Identify,
}

pub(super) struct Response {
    pub(super) text: String,
    pub(super) language: Option<String>,
    seconds: f64,
    progress: f64,
    end: Option<f64>,
}

impl Response {
    fn new(samples: usize) -> Self {
        Self {
            seconds: samples as f64 / RATE as f64,
            progress: 0.0,
            end: None,
            language: None,
            text: String::new(),
        }
    }

    fn observe(&mut self, v: &Value, allowed: &[&str], mode: Mode, speech: bool) -> Check<bool> {
        let detect = mode != Mode::Transcribe;
        let identify = mode == Mode::Identify;
        match v["type"].as_str() {
            Some("progress") => {
                let t = v["processed_seconds"].as_f64().ok_or("missing progress")?;
                ensure(
                    t >= self.progress && t <= self.seconds,
                    "progress outside window or reversed",
                )?;
                self.progress = t;
            }
            Some("language") => {
                let code = v["language"].as_str().ok_or("missing language")?;
                ensure(
                    detect
                        && speech
                        && self.language.is_none()
                        && self.end.is_none()
                        && (allowed.is_empty() || allowed.contains(&code)),
                    "unexpected, duplicate or late language",
                )?;
                ensure(
                    v["confidence"]
                        .as_f64()
                        .is_some_and(|n| (0.0..=1.0).contains(&n)),
                    "invalid confidence",
                )?;
                self.language = Some(code.into());
            }
            Some("segment") => {
                ensure(
                    !identify && speech && (!detect || self.language.is_some()),
                    "unexpected segment or missing detection",
                )?;
                let start = v["start"].as_f64().ok_or("missing start")?;
                let end = v["end"].as_f64().ok_or("missing end")?;
                ensure(
                    start >= self.end.unwrap_or(0.0) && end >= start && end <= self.seconds,
                    "unordered or out-of-range segment",
                )?;
                ensure(
                    v["text"].as_str().is_some_and(|t| !t.trim().is_empty()),
                    "empty segment",
                )?;
                self.text
                    .push_str(v["text"].as_str().ok_or("missing text")?);
                self.end = Some(end);
            }
            Some("done") => {
                ensure(
                    v["speech"] == speech
                        && self.end.is_some() == (speech && !identify)
                        && self.language.is_some() == (speech && detect),
                    "wrong speech verdict or segment count",
                )?;
                let actual = v["language"].as_str().ok_or("missing final language")?;
                if identify && !speech {
                    ensure(actual.is_empty(), "language on silence")?;
                } else {
                    ensure(
                        !actual.is_empty()
                            && (allowed.is_empty() || allowed.contains(&actual))
                            && self.language.as_deref().is_none_or(|s| s == actual),
                        "wrong final language",
                    )?;
                }
                self.language = Some(actual.into());
                return Ok(true);
            }
            Some("error") if v["code"] == "memory_limit" => return Err("memory limit"),
            Some("error") if v["code"] == "engine_failed" => return Err("engine failed"),
            _ => return Err("unexpected response"),
        }
        Ok(false)
    }
}

pub(super) fn exchange(
    pipes: &mut Pipes,
    id: &str,
    pcm: &[u8],
    allowed: &[&str],
    mode: Mode,
    speech: bool,
) -> Check<Response> {
    let n = pcm.len() / 2;
    let mut response = Response::new(n);
    let mut heartbeat = Instant::now();
    let request = if mode == Mode::Identify {
        json!({"type":"identify","samples":n,"languages":allowed,"id":id})
    } else {
        header(id, n, allowed)
    };
    pipes.exchange(&request, pcm, |pipes| {
        loop {
            let v = pipes.receive()?;
            ensure(v["id"] == id, "wrong id or output after final frame")?;
            ensure(
                heartbeat.elapsed() <= PROGRESS_DEADLINE,
                "progress deadline missed",
            )?;
            if v["type"] == "progress" {
                heartbeat = Instant::now();
            }
            if response.observe(&v, allowed, mode, speech)? {
                return Ok(());
            }
        }
    })?;
    Ok(response)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn identify_requires_confidence_and_forbids_segments() {
        let mut r = Response::new(RATE);
        let done = json!({"type":"done","language":"en","speech":true});
        assert!(r.observe(&done, &[], Mode::Identify, true).is_err());
        let mut language = json!({"type":"language","language":"en"});
        for bad in [Value::Null, json!(-0.1), json!(1.1)] {
            language["confidence"] = bad;
            assert!(r.observe(&language, &[], Mode::Identify, true).is_err());
        }
        language["confidence"] = json!(0.7);
        assert!(!r.observe(&language, &["en"], Mode::Identify, true).unwrap());
        let segment = json!({"type":"segment","text":"test","start":0,"end":1});
        assert!(r.observe(&segment, &[], Mode::Identify, true).is_err());
        assert!(r.observe(&done, &[], Mode::Identify, true).unwrap());
    }

    #[test]
    fn rejects_bad_detection_and_silence_hallucinations() {
        let mut r = Response::new(RATE);
        let languages = &["ru", "en"];
        let segment = json!({"type":"segment","text":"test","start":0,"end":1});
        assert!(
            r.observe(&segment, languages, Mode::Transcribe, false)
                .is_err()
        );
        assert!(r.observe(&segment, languages, Mode::Detect, true).is_err());
        let detected = json!({"type":"language","language":"ru","confidence":0.95});
        assert!(!r.observe(&detected, languages, Mode::Detect, true).unwrap());
        assert!(!r.observe(&segment, languages, Mode::Detect, true).unwrap());
        assert!(r.observe(&detected, languages, Mode::Detect, true).is_err());
        assert!(
            r.observe(
                &json!({"type":"done","language":"en","speech":true}),
                languages,
                Mode::Detect,
                true
            )
            .is_err()
        );
    }
}
