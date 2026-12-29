use crate::{
    Audio, Description, Engine, Failure, MAX_SECONDS, Model, Request, SAMPLE_RATE, Sink, audio,
    sink::{LINE_LIMIT, Output},
};
use serde::Deserialize;
use serde_json::Value;
use std::io::{BufRead, Read};

// The public Options schema bounds these lists before they reach a native library.
const MAX_LANGUAGES: usize = 100;
const MAX_PHRASES: usize = 200;
const MAX_CHARS: usize = 80;
// Allow space for the error object even if the request id fills almost a line.
const ERROR_OVERHEAD: usize = 256;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Header {
    #[serde(rename = "type")]
    kind: String,
    id: String,
    samples: u64,
    #[serde(default)]
    languages: Vec<String>,
    #[serde(default)]
    vocabulary: Vec<String>,
    #[serde(default)]
    settings: std::collections::BTreeMap<String, u32>,
}

impl Header {
    fn validate(mut self, desc: &Description, model: &Model) -> Result<Request, Failure> {
        let identify = match self.kind.as_str() {
            "identify"
                if desc.identify && self.vocabulary.is_empty() && self.settings.is_empty() =>
            {
                true
            }
            "transcribe" if !model.languages.is_empty() => false,
            _ => return Err(Failure::RequestInvalid),
        };
        if self.id.is_empty()
            || self.samples == 0
            || self.samples > (MAX_SECONDS * SAMPLE_RATE) as u64
            || self.languages.len() > MAX_LANGUAGES
            || self.languages.iter().any(String::is_empty)
            || self.vocabulary.len() > MAX_PHRASES
            || (!model.vocabulary && !self.vocabulary.is_empty())
            || self
                .vocabulary
                .iter()
                .any(|s| s.contains('\0') || s.chars().count() > MAX_CHARS)
        {
            return Err(Failure::RequestInvalid);
        }

        let settings = if identify { &[][..] } else { desc.settings };
        for s in settings {
            let value = self.settings.entry(s.name.into()).or_insert(s.default);
            if !(s.min..=s.max).contains(value) {
                return Err(Failure::RequestInvalid);
            }
        }
        if self.settings.len() != settings.len() {
            return Err(Failure::RequestInvalid);
        }

        let supported = if identify {
            &model.detector_languages
        } else {
            &model.languages
        };
        let mut languages = Vec::new();
        if self.languages.is_empty() {
            languages.clone_from(supported);
        } else {
            for code in self.languages {
                if supported.contains(&code) && !languages.contains(&code) {
                    languages.push(code);
                }
            }
        }
        if languages.is_empty() {
            return Err(Failure::LanguageUnsupported);
        }
        Ok(Request {
            identify,
            languages,
            vocabulary: self.vocabulary,
            settings: self.settings,
        })
    }
}

fn frame(
    line: &[u8],
    output: &Output,
    desc: &Description,
    model: &Model,
) -> Result<(u64, Result<Request, Failure>), Failure> {
    // Serde also accepts positional arrays for structs. Version 1 requires
    // named fields, including when recovering a refused frame.
    if !line.trim_ascii_start().starts_with(b"{") {
        output.begin(None);
        return Err(Failure::RequestInvalid);
    }
    let (id, samples, request) = match serde_json::from_slice::<Header>(line) {
        Ok(header) => (
            Some(header.id.clone()),
            Some(header.samples),
            header.validate(desc, model),
        ),
        Err(_) => {
            // Recover framing independently of malformed options. Duplicate sample
            // counts are ambiguous, so never guess which payload to skip.
            #[derive(Deserialize)]
            struct Envelope {
                samples: u64,
            }
            let samples = serde_json::from_slice::<Envelope>(line)
                .ok()
                .map(|e| e.samples);
            let id = serde_json::from_slice::<Value>(line)
                .ok()
                .and_then(|v| v.get("id")?.as_str().map(String::from));
            (id, samples, Err(Failure::RequestInvalid))
        }
    };
    let fits = id.as_ref().is_none_or(|s| {
        serde_json::to_vec(s).is_ok_and(|v| v.len() <= LINE_LIMIT - ERROR_OVERHEAD)
    });
    output.begin(id.filter(|_| fits));
    let bytes = samples
        .and_then(|n| n.checked_mul(2))
        .ok_or(Failure::RequestInvalid)?;
    Ok((
        bytes,
        if fits {
            request
        } else {
            Err(Failure::RequestInvalid)
        },
    ))
}

pub(super) fn serve<E: Engine>(
    input: &mut impl BufRead,
    output: &Output,
    desc: &Description,
    model: &Model,
    engine: &mut E,
) -> Result<(), Failure> {
    let mut line = Vec::new();
    loop {
        line.clear();
        let size = input
            .by_ref()
            .take(LINE_LIMIT as u64 + 1)
            .read_until(b'\n', &mut line)
            .map_err(|_| Failure::RequestInvalid)?;
        if size == 0 {
            return Ok(());
        }
        if size > LINE_LIMIT || !line.ends_with(b"\n") {
            output.begin(None);
            return Err(Failure::RequestInvalid);
        }
        let (bytes, request) = frame(&line, output, desc, model)?;
        let request = match request {
            Ok(request) => request,
            Err(error) => {
                audio::drain(&mut (input as &mut dyn Read).take(bytes))?;
                output.refuse(error)?;
                continue;
            }
        };
        let mut audio = Audio::new(input, (bytes / 2) as usize);
        let mut sink = Sink::new(output, &request, desc.detection, audio.seconds());
        let result = if request.identify {
            engine
                .identify(&request, &mut audio)
                .and_then(|prediction| {
                    if let Some((code, confidence)) = prediction {
                        sink.language(&code, confidence)?;
                    }
                    Ok(())
                })
        } else {
            engine.transcribe(&request, &mut audio, &mut sink)
        };
        audio.finish(result.is_ok())?;
        match result {
            Ok(()) => sink.done()?,
            Err(e @ (Failure::RequestInvalid | Failure::LanguageUnsupported)) => {
                output.refuse(e)?
            }
            Err(e) => return Err(e),
        }
    }
}

#[cfg(test)]
mod tests;
