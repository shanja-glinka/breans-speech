use super::*;
use crate::{Options, Setting, cli};
use serde_json::json;
use std::io::{Cursor, Write};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

#[derive(Default, Clone)]
struct Capture(Arc<Mutex<Vec<u8>>>);

impl Write for Capture {
    fn write(&mut self, data: &[u8]) -> std::io::Result<usize> {
        self.0.lock().unwrap().extend(data);
        Ok(data.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

enum Fake {
    Speech,
    Early,
    Invalid,
    Silent,
    Refuse(Failure),
}

impl Engine for Fake {
    fn describe() -> Description {
        Description {
            name: "test",
            version: "1".into(),
            assets: &["model"],
            metal: false,
            settings: &[Setting {
                name: "beam",
                min: 1,
                max: 8,
                default: 4,
            }],
            vocabulary: true,
            detection: true,
            identify: true,
        }
    }

    fn load(_: &Options) -> Result<(Self, Model), Failure> {
        unreachable!()
    }

    fn identify(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
    ) -> Result<Option<(String, f32)>, Failure> {
        audio.read(&mut Vec::new(), audio.remaining())?;
        assert!(request.settings.is_empty());
        match self {
            Self::Invalid => Ok(Some(("fr".into(), f32::NAN))),
            Self::Silent => Ok(None),
            _ => Ok(Some((request.languages[0].clone(), 0.75))),
        }
    }

    fn transcribe(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
        sink: &mut Sink<'_>,
    ) -> Result<(), Failure> {
        if matches!(self, Self::Early) {
            return Ok(());
        }
        if let Self::Refuse(failure) = *self {
            *self = Self::Speech;
            return Err(failure);
        }
        let mut pcm = Vec::new();
        audio.read(&mut pcm, usize::MAX)?;
        assert_eq!(pcm, [-1.0, 0.5]);
        if matches!(self, Self::Silent) {
            return Ok(());
        }
        if request.languages.len() > 1 {
            sink.language("ru", 0.9)?;
        }
        sink.segment(0.0, audio.seconds(), "words")?;
        if matches!(self, Self::Invalid) {
            let _ = sink.language("en", 0.1);
            let _ = sink.segment(0.0, audio.seconds(), "late");
        }
        Ok(())
    }
}

fn model() -> Model {
    Model {
        languages: vec!["en".into(), "ru".into()],
        detector_languages: vec!["fr".into(), "en".into()],
        vocabulary: true,
    }
}

fn exchange(data: Vec<u8>, mut engine: Fake) -> (Vec<Value>, bool) {
    let capture = Capture::default();
    let output = Output::new(capture.clone());
    let mut input = Cursor::new(data);
    if let Err(e) = serve(
        &mut input,
        &output,
        &Fake::describe(),
        &model(),
        &mut engine,
    ) {
        output.stop(e);
    }
    output
        .tick(Instant::now() + Duration::from_secs(3))
        .unwrap();
    let lines = capture.0.lock().unwrap();
    assert!(lines.ends_with(b"\n"));
    let parsed = lines
        .split_inclusive(|c| *c == b'\n')
        .map(|l| {
            assert!(l.len() <= LINE_LIMIT);
            serde_json::from_slice(l).unwrap()
        })
        .collect();
    (parsed, input.position() == input.get_ref().len() as u64)
}

fn header(id: &str) -> Value {
    json!({"type":"transcribe","samples":2,"id":id,"languages":[],"settings":{},"vocabulary":[]})
}

fn packet(value: Value) -> Vec<u8> {
    let mut bytes = serde_json::to_vec(&value).unwrap();
    bytes.extend(b"\n\x00\x80\x00\x40");
    bytes
}

#[test]
fn identify_filters_independently_and_never_emits_text() {
    let request = json!({"type":"identify","samples":2,"id":"i","languages":["ru","fr"]});
    let mut data = Vec::new();
    for (field, invalid) in [
        ("languages", json!(["ru"])),
        ("settings", json!({"beam":4})),
        ("vocabulary", json!(["phrase"])),
    ] {
        let mut h = request.clone();
        h[field] = invalid;
        data.extend(packet(h));
    }
    data.extend(packet(request.clone()));
    data.extend(packet(header("asr")));
    let (events, consumed) = exchange(data, Fake::Speech);
    assert!(consumed);
    assert_eq!(events[0]["code"], "language_unsupported");
    assert_eq!(events[1]["code"], "request_invalid");
    assert_eq!(events[2]["code"], "request_invalid");
    assert_eq!(
        events[3],
        json!({"type":"language","id":"i","language":"fr","confidence":0.75})
    );
    assert_eq!(
        events[4],
        json!({"type":"done","id":"i","language":"fr","speech":true})
    );
    assert_eq!(events[5]["id"], "asr");
    let (silence, _) = exchange(packet(request.clone()), Fake::Silent);
    assert_eq!(
        silence,
        [json!({"type":"done","id":"i","language":"","speech":false})]
    );
    let (invalid, _) = exchange(packet(request), Fake::Invalid);
    assert_eq!(invalid[0]["code"], "engine_failed");
}

#[test]
fn only_detector_workers_can_omit_model_and_refuse_transcription() {
    let mut desc = Fake::describe();
    desc.assets = &["vad", "model", "lid"];
    let parse =
        |s: &str, desc: &Description| cli::parse(s.split_whitespace().map(Into::into), desc);
    let detector = "run --protocol 1 --asset vad=v --asset lid=l";
    assert!(parse(detector, &desc).is_ok());
    assert!(parse("run --protocol 1 --asset model=m --asset lid=l", &desc).is_err());
    let mut m = model();
    m.languages.clear();
    let validate =
        |v, d: &Description| serde_json::from_value::<Header>(v).unwrap().validate(d, &m);
    assert!(validate(header("asr"), &desc).is_err());
    let request = json!({"type":"identify","samples":2,"id":"i","languages":[]});
    assert_eq!(
        validate(request.clone(), &desc).unwrap().languages,
        ["fr", "en"]
    );
    desc.identify = false;
    assert!(parse(detector, &desc).is_err());
    assert!(validate(request, &desc).is_err());
}

#[test]
fn refusal_drains_precisely_and_recovers() {
    let mut bytes = Vec::new();
    for (field, invalid) in [
        ("type", json!("cancel")),
        ("settings", json!({"other":1})),
        ("settings", json!({"beam":9})),
        ("settings", json!({"beam":0})),
        ("settings", json!({"beam":1.5})),
        ("languages", json!([42])),
        ("vocabulary", json!(vec!["word"; 201])),
        ("vocabulary", json!(["é".repeat(81)])),
        ("unknown", json!(1)),
    ] {
        let mut h = header("bad");
        h[field] = invalid;
        bytes.extend(format!("{h}\n").bytes());
        bytes.extend(b"\n{}\n");
    }
    let mut unsupported = header("unsupported");
    unsupported["languages"] = json!(["fr"]);
    bytes.extend(packet(unsupported));
    let mut fixed = header("fixed");
    fixed["languages"] = json!(["fr", "ru", "ru"]);
    fixed["vocabulary"] = json!(vec!["é".repeat(80); 200]);
    fixed["settings"] = json!({"beam":8});
    bytes.extend(packet(fixed));
    bytes.extend(packet(header("detect")));
    let (lines, consumed) = exchange(bytes, Fake::Speech);
    assert!(consumed);
    assert_eq!(lines.len(), 15);
    assert!(
        lines[..9]
            .iter()
            .all(|l| l["code"] == "request_invalid" && l["id"] == "bad")
    );
    assert_eq!(lines[9]["code"], "language_unsupported");
    assert_eq!(lines[10]["type"], "segment");
    assert_eq!(lines[11]["language"], "ru");
    assert_eq!(lines[12]["type"], "language");
    assert_eq!(lines[13]["type"], "segment");
    assert_eq!(
        lines[14],
        json!({"type":"done","id":"detect","speech":true,"language":"ru"})
    );
}

#[test]
fn ignored_errors_cannot_produce_a_second_final_or_false_success() {
    for mode in [Fake::Invalid, Fake::Early] {
        let (lines, consumed) = exchange(packet(header("bad")), mode);
        assert!(consumed);
        assert_eq!(lines.last().unwrap()["code"], "engine_failed");
        assert_eq!(lines.iter().filter(|l| l["type"] == "error").count(), 1);
        assert!(
            !lines
                .iter()
                .any(|l| l["type"] == "done" || l["text"] == "late")
        );
    }
    let (silent, _) = exchange(packet(header("a")), Fake::Silent);
    assert_eq!(
        silent,
        [json!({"id":"a","type":"done","speech":false,"language":"en"})]
    );
}

#[test]
fn unskippable_audio_or_header_stops_once() {
    let mut short = packet(header("a"));
    short.pop();
    for bytes in [
        short,
        b"{bad}\n".to_vec(),
        b"{}\n".to_vec(),
        b"{}".to_vec(),
        packet(json!(["transcribe", "a", 2, [], [], {}])),
        vec![b' '; LINE_LIMIT + 1],
        packet(json!({"id":"bad","samples":u64::MAX})),
    ] {
        let (lines, _) = exchange(bytes, Fake::Silent);
        assert_eq!(lines.len(), 1);
        assert_eq!(lines[0]["code"], "request_invalid");
    }
}

#[test]
fn rejects_unadvertised_vocabulary_and_checks_exact_window() {
    let mut h = header("a");
    let mut model = model();
    model.vocabulary = false;
    h["samples"] = json!(SAMPLE_RATE * MAX_SECONDS);
    let valid = |v| {
        serde_json::from_value::<Header>(v)
            .unwrap()
            .validate(&Fake::describe(), &model)
    };
    assert_eq!(valid(h.clone()).unwrap().settings["beam"], 4);
    h["vocabulary"] = json!(["word"]);
    assert!(valid(h.clone()).is_err());
    h["vocabulary"] = json!([]);
    for count in [0, SAMPLE_RATE * MAX_SECONDS + 1] {
        h["samples"] = json!(count);
        assert!(valid(h.clone()).is_err());
    }
}

#[test]
fn progress_and_guard_share_terminal_state() {
    let capture = Capture::default();
    let out = Output::new(capture.clone());
    out.begin(Some("a".into()));
    let request = serde_json::from_value::<Header>(header("a"))
        .unwrap()
        .validate(&Fake::describe(), &model())
        .unwrap();
    let mut sink = Sink::new(&out, &request, true, 10.0);
    sink.progress(2.0).unwrap();
    out.tick(Instant::now() + Duration::from_secs(2)).unwrap();
    out.stop(Failure::MemoryLimit);
    assert!(sink.done().is_err());
    out.tick(Instant::now() + Duration::from_secs(6)).unwrap();
    let data = capture.0.lock().unwrap();
    let lines: Vec<Value> = serde_json::Deserializer::from_slice(&data)
        .into_iter()
        .map(Result::unwrap)
        .collect();
    assert_eq!(lines.len(), 2);
    assert_eq!(lines[0]["processed_seconds"], 2.0);
    assert_eq!(lines[1]["code"], "memory_limit");
    assert_eq!(lines[1]["id"], "a");
}

#[test]
fn invalid_timing_order_and_oversize_lines_are_rejected() {
    let request = serde_json::from_value::<Header>(header("a"))
        .unwrap()
        .validate(&Fake::describe(), &model())
        .unwrap();
    for i in 0..8 {
        let out = Output::new(std::io::sink());
        out.begin(Some("a".into()));
        let mut sink = Sink::new(&out, &request, true, 1.0);
        if i > 2 {
            sink.language("en", 1.0).unwrap();
        }
        let result = match i {
            0 => sink.language("fr", 0.9),
            1 => sink.language("ru", f32::NAN),
            2 => sink.segment(0.0, 0.5, " "),
            3 => sink.segment(0.0, 1.1, "outside"),
            4 => sink.segment(0.1, 0.0, "backwards"),
            5 => sink.segment(0.0, 1.0, &"\\\"".repeat(LINE_LIMIT / 3)),
            6 => {
                sink.progress(0.8).unwrap();
                sink.progress(0.7)
            }
            _ => sink.language("en", 1.0),
        };
        assert!(result.is_err());
        assert!(sink.done().is_err());
    }
}

#[test]
fn cli_rejects_unknown_duplicate_and_unsafe_options() {
    let parse = |s: &str| cli::parse(s.split_whitespace().map(Into::into), &Fake::describe());
    let good = "run --protocol 1 --asset model=a=b";
    assert!(parse(good).is_ok());
    for tail in [
        "--asset model=b",
        "--asset other=x",
        "--protocol 1",
        "--threads 0",
        "--threads 17",
        "--memory-cap-mb 0",
        "--memory-cap-mb 18446744073709551615",
        "--device metal",
        "--device vulkan",
        "--oops 1",
    ] {
        assert!(parse(&format!("{good} {tail}")).is_err());
    }
    for bad in [
        "run",
        "run --asset model=x",
        "describe x",
        "run --protocol 2 --asset model=x",
    ] {
        assert!(parse(bad).is_err());
    }
}

#[test]
fn engine_refusal_preserves_the_next_frame() {
    for failure in [Failure::RequestInvalid, Failure::LanguageUnsupported] {
        let mut data = packet(header("a"));
        data.extend(packet(header("b")));
        let (lines, consumed) = exchange(data, Fake::Refuse(failure));
        assert!(consumed);
        assert_eq!(lines[0]["code"], failure.detail().0);
        assert_eq!(lines[3]["id"], "b");
        assert_eq!(lines[3]["type"], "done");
    }
}

#[test]
fn idle_guard_does_not_append_an_error_after_a_final_frame() {
    let capture = Capture::default();
    let out = Output::new(capture.clone());
    out.ready(&Fake::describe(), Some(&model())).unwrap();
    out.begin(Some("a".into()));
    out.refuse(Failure::RequestInvalid).unwrap();
    out.stop(Failure::MemoryLimit);
    assert_eq!(
        capture
            .0
            .lock()
            .unwrap()
            .iter()
            .filter(|&&b| b == 10)
            .count(),
        2
    );
}

#[test]
fn broken_progress_pipe_does_not_replace_a_published_cap_failure() {
    let output = Output::new(std::io::sink());
    output.flag(Failure::MemoryLimit);
    assert_eq!(output.flag(Failure::EngineFailed), Failure::MemoryLimit);
}
