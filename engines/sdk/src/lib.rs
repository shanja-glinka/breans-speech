//! breans-worker owns version 1 framing, limits, and process lifetime.
//! Engines own inference. Only the SDK can finish a request, after consuming its PCM.
//! Unit tests live beside the protocol and platform code. Conformance drives real processes.

#![deny(missing_docs)]

mod audio;
mod cli;
mod memory;
mod protocol;
mod sink;

use std::collections::BTreeMap;
use std::io;
use std::process::ExitCode;

pub use audio::Audio;
pub use cli::{Device, Options};
pub use sink::Sink;

/// SAMPLE_RATE is the mono PCM rate in protocol version 1.
pub const SAMPLE_RATE: usize = 16_000;

/// MAX_SECONDS bounds each window to the architecture's five-minute dictation limit.
pub const MAX_SECONDS: usize = 5 * 60;

/// Setting declares one integer setting and the default to apply when omitted.
pub struct Setting {
    /// name is the key advertised in ready.
    pub name: &'static str,
    /// min is the smallest accepted value.
    pub min: u32,
    /// max is the largest accepted value.
    pub max: u32,
    /// default is the value for a request without this key.
    pub default: u32,
}

/// Description lists the engine's model-independent contract.
pub struct Description {
    /// name identifies the engine in the catalogue.
    pub name: &'static str,
    /// version identifies the inference library.
    pub version: String,
    /// assets lists accepted roles. Only identify workers may omit model.
    pub assets: &'static [&'static str],
    /// settings declares the only engine-specific options.
    pub settings: &'static [Setting],
    /// detection indicates whether the engine can identify an allowed language.
    pub detection: bool,
    /// identify advertises standalone language identification.
    pub identify: bool,
    /// vocabulary advertises unconditional vocabulary support in describe.
    pub vocabulary: bool,
    /// metal indicates whether an explicit Metal request is supported.
    pub metal: bool,
}

/// Model supplies the language and vocabulary support of the loaded files.
pub struct Model {
    /// languages lists ASR codes in model order, empty for detector-only workers.
    pub languages: Vec<String>,
    /// detector_languages lists the independent identify candidates.
    pub detector_languages: Vec<String>,
    /// vocabulary controls whether the worker accepts nonempty phrase lists.
    pub vocabulary: bool,
}

/// Request contains only validated options, with defaults applied.
pub struct Request {
    /// identify selects detection without transcription.
    pub identify: bool,
    /// languages contains the nonempty intersection in caller preference order.
    pub languages: Vec<String>,
    /// vocabulary holds the phrases for this request only.
    pub vocabulary: Vec<String>,
    /// settings holds each declared key exactly once.
    pub settings: BTreeMap<String, u32>,
}

/// Failure prevents native diagnostics and request data from reaching the wire.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Failure {
    /// ModelInvalid means a required asset could not be loaded.
    ModelInvalid,
    /// RequestInvalid means a frame or option violated version 1.
    RequestInvalid,
    /// LanguageUnsupported means the allowed set and the model are disjoint.
    LanguageUnsupported,
    /// EngineFailed means inference could not complete.
    EngineFailed,
    /// UnsupportedCpu means the native inference library cannot run on this host.
    UnsupportedCpu,
    /// MemoryLimit means private memory exceeded the configured cap.
    MemoryLimit,
}

impl Failure {
    fn detail(self) -> (&'static str, &'static str) {
        match self {
            Self::ModelInvalid => (
                "model_invalid",
                "Cannot load model assets. Check the files and versions.",
            ),
            Self::RequestInvalid => (
                "request_invalid",
                "Invalid request. Check the header, options and PCM length.",
            ),
            Self::LanguageUnsupported => (
                "language_unsupported",
                "No matching language. Choose one from ready.",
            ),
            Self::EngineFailed => (
                "engine_failed",
                "The engine failed. Restart the worker and retry.",
            ),
            Self::UnsupportedCpu => (
                "engine_failed",
                "This engine requires AVX2, FMA, F16C and SSE4.2. Use a compatible CPU or choose TinyASR.",
            ),
            Self::MemoryLimit => (
                "memory_limit",
                "Private memory exceeded the cap. Choose a smaller model.",
            ),
        }
    }
}

/// Engine implements recognition without owning the pipes or terminal messages.
pub trait Engine: Sized {
    /// describe returns metadata without opening assets.
    fn describe() -> Description;
    /// load opens the configured files and reports the loaded model's capabilities.
    fn load(options: &Options) -> Result<(Self, Model), Failure>;
    /// identify returns an allowed language and confidence, or None for silence.
    fn identify(
        &mut self,
        _request: &Request,
        _audio: &mut Audio<'_>,
    ) -> Result<Option<(String, f32)>, Failure> {
        Err(Failure::RequestInvalid)
    }
    /// transcribe consumes one window and sends only finished pieces to the sink.
    fn transcribe(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
        sink: &mut Sink<'_>,
    ) -> Result<(), Failure>;
}

/// run owns the worker process and returns its protocol exit status.
pub fn run<E: Engine>() -> ExitCode {
    // A panic may carry input data, including a rejected vocabulary entry.
    std::panic::set_hook(Box::new(|_| {}));
    let description = E::describe();
    let Ok(command) = cli::parse(std::env::args_os().skip(1), &description) else {
        eprintln!("Invalid arguments. Check the protocol, assets, device, threads and memory cap.");
        return ExitCode::from(2);
    };
    let output = sink::Output::new(io::stdout());
    let Some(options) = command else {
        return output
            .ready(&description, None)
            .map_or(ExitCode::FAILURE, |_| ExitCode::SUCCESS);
    };
    let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
        memory::start(options.cap, output.clone())?;
        let (mut engine, model) =
            std::panic::catch_unwind(|| E::load(&options)).map_err(|_| Failure::ModelInvalid)??;
        // A fast loader can finish before the sampler's first interval.
        memory::sample(options.cap)?;
        output.ready(&description, Some(&model))?;
        protocol::serve(
            &mut io::stdin().lock(),
            &output,
            &description,
            &model,
            &mut engine,
        )
    }));
    match result.unwrap_or(Err(Failure::EngineFailed)) {
        Ok(()) => {
            output.shutdown();
            ExitCode::SUCCESS
        }
        Err(failure) => {
            output.stop(failure);
            ExitCode::from(if failure == Failure::MemoryLimit {
                99
            } else {
                1
            })
        }
    }
}
