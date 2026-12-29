//! The transcribe.cpp worker owns GGUF sessions and the speech gate.
//! The SDK owns framing and policy. Silero decides only whether ASR runs.
//! Local tests exercise result bounds. Conformance drives both native roles.

use breans_worker::{
    Audio, Description, Device, Engine, Failure, MAX_SECONDS, Model, Options, Request, SAMPLE_RATE,
    Sink,
};
use transcribe_cpp::{
    Backend, Feature, Model as Gguf, ModelOptions, Role, RunOptions, Session, SessionOptions,
    TimestampKind, Transcript, VadOptions, VadSession, VadSessionOptions,
};
mod language;

fn check_cpu() -> Result<(), Failure> {
    #[cfg(target_arch = "x86_64")]
    if !(is_x86_feature_detected!("avx2")
        && is_x86_feature_detected!("fma")
        && is_x86_feature_detected!("f16c")
        && is_x86_feature_detected!("sse4.2"))
    {
        return Err(Failure::UnsupportedCpu);
    }
    Ok(())
}

struct Native {
    asr: Session,
    vad: VadSession,
}

fn load_error(error: transcribe_cpp::Error) -> Failure {
    match error {
        transcribe_cpp::Error::Backend(_) | transcribe_cpp::Error::OutOfMemory(_) => {
            Failure::EngineFailed
        }
        _ => Failure::ModelInvalid,
    }
}

impl Engine for Native {
    fn describe() -> Description {
        Description {
            name: "transcribe-cpp",
            version: transcribe_cpp::compiled_version(),
            assets: &["model", "vad"],
            settings: &[],
            detection: false,
            identify: false,
            vocabulary: false,
            metal: cfg!(target_os = "macos"),
        }
    }

    fn load(options: &Options) -> Result<(Self, Model), Failure> {
        check_cpu()?;
        transcribe_cpp::disable_logging();
        let backend = match options.device {
            Device::Cpu => Backend::Cpu,
            Device::Metal => Backend::Metal,
            Device::Auto if cfg!(target_os = "macos") => Backend::Auto,
            Device::Auto => Backend::Cpu,
        };
        let n_threads = options.threads as i32;
        let model = Gguf::load_with(
            &options.assets["model"],
            &ModelOptions {
                backend,
                ..Default::default()
            },
        )
        .map_err(load_error)?;
        let vad = Gguf::load_with(
            &options.assets["vad"],
            &ModelOptions {
                backend,
                ..Default::default()
            },
        )
        .map_err(load_error)?;
        if !model.roles().contains(Role::Asr)
            || !vad.roles().contains(Role::Vad)
            || vad.vad_info().map_err(load_error)?.sample_rate != SAMPLE_RATE as i32
        {
            return Err(Failure::ModelInvalid);
        }
        let caps = model.capabilities().map_err(load_error)?;
        if caps.native_sample_rate != SAMPLE_RATE as i32
            || caps.max_timestamp_kind == TimestampKind::None
            || (caps.max_audio_ms > 0 && caps.max_audio_ms < MAX_SECONDS as i64 * 1000)
        {
            return Err(Failure::ModelInvalid);
        }
        let info = Model {
            languages: caps.languages,
            detector_languages: Vec::new(),
            vocabulary: model.supports(Feature::Vocabulary),
        };
        let vad = vad
            .vad_session_with(&VadSessionOptions { n_threads })
            .map_err(load_error)?;
        let asr = model
            .session_with(&SessionOptions {
                n_threads,
                ..Default::default()
            })
            .map_err(load_error)?;
        Ok((Self { asr, vad }, info))
    }

    fn transcribe(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
        sink: &mut Sink<'_>,
    ) -> Result<(), Failure> {
        let mut pcm = Vec::new();
        audio.read(&mut pcm, audio.remaining())?;
        let speech = self
            .vad
            .run(&pcm, &VadOptions::default())
            .map_err(|_| Failure::EngineFailed)?;
        if speech.segments.is_empty() {
            return Ok(());
        }

        // A hint conditions the decoder even if another language is allowed.
        let options = RunOptions {
            language: (request.languages.len() == 1).then(|| request.languages[0].clone()),
            vocabulary: request.vocabulary.clone(),
            timestamps: TimestampKind::Segment,
            ..Default::default()
        };
        let result = self
            .asr
            .run(&pcm, &options)
            .map_err(|_| Failure::EngineFailed)?;
        if self.asr.was_aborted() || self.asr.was_truncated() {
            return Err(Failure::EngineFailed);
        }
        if request.languages.len() > 1 {
            sink.transcript_language(language::language(&request.languages, &result))?;
        }
        emit(&result, audio.seconds(), |start, end, text| {
            sink.segment(start, end, text)
        })
    }
}

fn emit(
    result: &Transcript,
    duration: f64,
    mut send: impl FnMut(f64, f64, &str) -> Result<(), Failure>,
) -> Result<(), Failure> {
    let mut emitted = false;
    for piece in &result.segments {
        if piece.text.trim().is_empty() {
            continue;
        }
        if piece.t0_ms < 0 || piece.t1_ms < piece.t0_ms || piece.t0_ms as f64 / 1000.0 > duration {
            return Err(Failure::EngineFailed);
        }
        // A final timestamp can fall on the end of a padded model frame.
        send(
            piece.t0_ms as f64 / 1000.0,
            (piece.t1_ms as f64 / 1000.0).min(duration),
            &piece.text,
        )?;
        emitted = true;
    }
    if !emitted && !result.text.trim().is_empty() {
        send(0.0, duration, &result.text)?;
    }
    Ok(())
}

fn main() -> std::process::ExitCode {
    breans_worker::run::<Native>()
}

#[cfg(test)]
mod tests {
    use super::*;
    use transcribe_cpp::Segment;

    #[test]
    fn padded_last_frame_and_invalid_ranges() {
        let mut result = Transcript::default();
        result.segments.push(Segment {
            text: "test".into(),
            t0_ms: 100,
            t1_ms: 1040,
            ..Default::default()
        });
        emit(&result, 1.01, |a, b, _| {
            assert_eq!((a, b), (0.1, 1.01));
            Ok(())
        })
        .unwrap();
        result.segments[0].t0_ms = 2000;
        assert_eq!(
            emit(&result, 1.01, |_, _, _| panic!()),
            Err(Failure::EngineFailed)
        );
    }

    #[test]
    fn never_loses_text_when_timing_rows_are_empty() {
        let mut result = Transcript::default();
        emit(&result, 1.0, |_, _, _| panic!()).unwrap();
        result.text = "test".into();
        let mut seen = 0;
        emit(&result, 1.0, |a, b, t| {
            assert_eq!((a, b, t), (0.0, 1.0, "test"));
            seen += 1;
            Ok(())
        })
        .unwrap();
        assert_eq!(seen, 1);
    }
}
