//! The TinyASR worker owns language selection and streaming recognition.
//! The SDK owns the wire and limits. Catalogue codes never include script variants.
//! Tests below cover code selection and segmentation. Conformance uses real assets.

use breans_worker::{
    Audio, Description, Engine, Failure, Model, Options, Request, SAMPLE_RATE, Setting, Sink,
};
use tinyasr::{Models, Transcription, Word, lid};

// TinyLID consumes up to 30 seconds. Feed ASR in smaller blocks so it can
// discard decoded audio even when a caller sends the entire window at once.
const LID_SAMPLES: usize = 30 * SAMPLE_RATE;
// Attention memory grows quadratically. Three passes fit the detector pack's budget.
const LID_PASS: usize = LID_SAMPLES / 3;
const BLOCK: usize = SAMPLE_RATE;
// Match the recognizer's end-of-turn pause plus its confirmation interval.
const PAUSE: f32 = 0.48;
const BEAM: Setting = Setting {
    name: "beam",
    min: 1,
    max: 8,
    default: 4,
};

struct Tiny {
    models: Option<Models>,
    detector: lid::Model,
}

fn plain(code: &str) -> &str {
    code.split(['-', '_']).next().unwrap_or(code)
}

fn languages(codes: &[&str]) -> Vec<String> {
    let mut result = Vec::new();
    for code in codes {
        let base = plain(code).to_ascii_lowercase();
        if !result.contains(&base) {
            result.push(base);
        }
    }
    result
}

fn model_code<'a>(codes: &[&'a str], code: &str) -> Result<&'a str, Failure> {
    // Match an unsuffixed tag first, then prefer the model's first script.
    codes
        .iter()
        .copied()
        .find(|c| c.eq_ignore_ascii_case(code))
        .or_else(|| {
            codes
                .iter()
                .copied()
                .find(|c| plain(c).eq_ignore_ascii_case(code))
        })
        .ok_or(Failure::EngineFailed)
}

struct Selection {
    code: String,
    prefix: Vec<f32>,
    offset: f64,
}

impl Tiny {
    fn models(&self) -> Result<&Models, Failure> {
        self.models.as_ref().ok_or(Failure::RequestInvalid)
    }

    fn choose(
        &self,
        request: &Request,
        audio: &mut Audio<'_>,
        sink: &mut Sink<'_>,
    ) -> Result<Selection, Failure> {
        let codes = self.models()?.langs();
        let allowed = &request.languages;
        let mut selection = Selection {
            code: model_code(&codes, &allowed[0])?.into(),
            prefix: Vec::new(),
            offset: 0.0,
        };
        if allowed.len() == 1 {
            return Ok(selection);
        }
        let candidates: Vec<_> = codes
            .iter()
            .copied()
            .filter(|c| allowed.iter().any(|a| a.eq_ignore_ascii_case(plain(c))))
            .collect();
        loop {
            let prefix = &mut selection.prefix;
            audio.read(prefix, LID_SAMPLES - prefix.len())?;
            if let Some((code, probability)) = self.detector.detect(prefix, &candidates) {
                selection.code = model_code(&codes, &code)?.into();
                sink.language(&plain(&selection.code).to_ascii_lowercase(), probability)?;
                return Ok(selection);
            }
            // LID may miss a short utterance. Always give ASR a chance to
            // recognize it in the preferred language before reporting silence.
            if audio.remaining() == 0 {
                return Ok(selection);
            }
            let boundary = LID_SAMPLES - BLOCK;
            let mut probe = self.decoder(&selection.code, request)?;
            // The retained second completes any VAD frame crossing the boundary.
            probe.push(prefix);
            if probe.next().is_some() || Transcription::position(&probe) < probe.duration() {
                return Ok(selection);
            }
            // ASR consumed the whole interval as silence. Keep one second
            // across the boundary for LID, even after minutes of quiet.
            prefix.drain(..boundary);
            selection.offset += boundary as f64 / SAMPLE_RATE as f64;
            sink.progress(selection.offset)?;
        }
    }

    fn decoder(&self, code: &str, request: &Request) -> Result<Transcription<'_>, Failure> {
        let mut decoder =
            Transcription::new(self.models()?, code, request.settings["beam"] as usize)
                .map_err(|_| Failure::EngineFailed)?;
        let phrases: Vec<_> = request.vocabulary.iter().map(String::as_str).collect();
        decoder.set_context_phrases(&phrases, tinyasr::DEFAULT_CONTEXT_SCORE);
        Ok(decoder)
    }
}

impl Engine for Tiny {
    fn describe() -> Description {
        Description {
            name: "tinyasr",
            version: tinyasr::version().to_string(),
            assets: &["model", "vad", "lid"],
            settings: &[BEAM],
            detection: true,
            identify: true,
            vocabulary: true,
            metal: false,
        }
    }

    fn load(options: &Options) -> Result<(Self, Model), Failure> {
        let files = &options.assets;
        let models = if let Some(path) = files.get("model") {
            let mut asr =
                Models::load_file(path, &files["vad"]).map_err(|_| Failure::ModelInvalid)?;
            asr.set_threads(options.threads);
            Some(asr)
        } else {
            None
        };
        let mut detector =
            lid::Model::from_file(&files["lid"]).map_err(|_| Failure::ModelInvalid)?;
        let vad = std::fs::read(&files["vad"]).map_err(|_| Failure::ModelInvalid)?;
        detector.set_vad(&vad).map_err(|_| Failure::ModelInvalid)?;
        detector.set_threads(options.threads);
        // TinyLID also scores two classes that are not languages.
        let codes: Vec<_> = detector
            .languages()
            .iter()
            .map(String::as_str)
            .filter(|s| !matches!(*s, "other" | "nospeech"))
            .collect();
        let model = Model {
            languages: models
                .as_ref()
                .map_or_else(Vec::new, |asr| languages(&asr.langs())),
            detector_languages: languages(&codes),
            vocabulary: models.is_some(),
        };
        Ok((Self { models, detector }, model))
    }

    fn identify(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
    ) -> Result<Option<(String, f32)>, Failure> {
        let candidates: Vec<_> = request.languages.iter().map(String::as_str).collect();
        let mut pcm = Vec::new();
        audio.read(&mut pcm, audio.remaining())?;
        // detect() duplicates all voiced samples before applying its limit.
        // Free the original window before allocating the encoder workspace.
        let ranges = self
            .detector
            .speech_ranges(&pcm)
            .ok_or(Failure::EngineFailed)?;
        let speech = first_speech(&pcm, &ranges);
        drop(pcm);
        if speech.is_empty() {
            return Ok(None);
        }
        let mut probabilities = vec![0.0; self.detector.languages().len()];
        // Balance the windows so a short tail never decides a language alone.
        let window = speech.len().div_ceil(speech.len().div_ceil(LID_PASS));
        for part in speech.chunks(window) {
            let weight = part.len() as f32 / speech.len() as f32;
            let prediction = self.detector.predict(part, lid::Mode::Fast);
            for (p, value) in probabilities.iter_mut().zip(prediction) {
                *p += weight * value;
            }
        }
        let scores = self.detector.restrict(&probabilities, &candidates);
        let prediction = self
            .detector
            .languages()
            .iter()
            .zip(scores)
            .map(|(tag, score)| (plain(tag).to_ascii_lowercase(), score))
            .filter(|(code, _)| request.languages.contains(code))
            .max_by(|a, b| a.1.total_cmp(&b.1))
            .ok_or(Failure::EngineFailed)?;
        Ok(Some(prediction))
    }

    fn transcribe(
        &mut self,
        request: &Request,
        audio: &mut Audio<'_>,
        sink: &mut Sink<'_>,
    ) -> Result<(), Failure> {
        let Selection {
            code,
            prefix,
            offset,
        } = self.choose(request, audio, sink)?;
        let mut asr = self.decoder(&code, request)?;
        let duration = audio.seconds();
        for block in prefix.chunks(BLOCK) {
            asr.push(block);
            emit(&mut asr, offset, duration, sink)?;
        }
        drop(prefix);
        let mut block = Vec::new();
        while audio.remaining() != 0 {
            block.clear();
            audio.read(&mut block, BLOCK)?;
            asr.push(&block);
            emit(&mut asr, offset, duration, sink)?;
        }
        asr.finish();
        emit(&mut asr, offset, duration, sink)
    }
}

fn first_speech(pcm: &[f32], ranges: &[(usize, usize)]) -> Vec<f32> {
    let mut speech = Vec::with_capacity(LID_SAMPLES.min(pcm.len()));
    for &(start, end) in ranges {
        let count = (end - start).min(LID_SAMPLES - speech.len());
        speech.extend_from_slice(&pcm[start..start + count]);
        if speech.len() == LID_SAMPLES {
            break;
        }
    }
    speech
}

fn emit(
    asr: &mut Transcription<'_>,
    offset: f64,
    duration: f64,
    sink: &mut Sink<'_>,
) -> Result<(), Failure> {
    for piece in asr.by_ref() {
        group(piece, |start, end, text| {
            // TinyASR pads the final frame to a multiple of 40 ms.
            sink.segment(
                (offset + f64::from(start)).min(duration),
                (offset + f64::from(end)).min(duration),
                text,
            )
        })?;
    }
    sink.progress((offset + f64::from(Transcription::position(asr))).min(duration))
}

fn group(
    words: Vec<Word>,
    mut send: impl FnMut(f32, f32, &str) -> Result<(), Failure>,
) -> Result<(), Failure> {
    let mut text = String::new();
    let (mut start, mut end) = (0.0, 0.0);
    for word in words {
        if word.text.trim().is_empty() {
            continue;
        }
        if !word.start.is_finite()
            || !word.end.is_finite()
            || word.start < 0.0
            || word.end < word.start
        {
            return Err(Failure::EngineFailed);
        }
        if !text.is_empty() && word.start - end >= PAUSE {
            send(start, end, &text)?;
            text.clear();
        }
        if text.is_empty() {
            start = word.start;
        } else if !word.join {
            text.push(' ');
        }
        text.push_str(&word.text);
        end = word.end;
        if text
            .trim_end_matches(['"', '\'', '”', '»', ')', ']'])
            .ends_with(['.', '?', '!', '。', '？', '！', '؟', '।', '…'])
        {
            send(start, end, &text)?;
            text.clear();
        }
    }
    if !text.is_empty() {
        send(start, end, &text)?;
    }
    Ok(())
}

fn main() -> std::process::ExitCode {
    breans_worker::run::<Tiny>()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn plain_codes_round_trip_and_keep_model_preferences() {
        let tags = [
            "no-Bokmål",
            "no-Nynorsk",
            "sr_latn",
            "sr",
            "uz-Latn",
            "uz-Cyrl",
            "ku-Kurmanji",
            "ku-Sorani",
        ];
        assert_eq!(languages(&tags), ["no", "sr", "uz", "ku"]);
        for (code, tag) in [
            ("no", tags[0]),
            ("sr", tags[3]),
            ("uz", tags[4]),
            ("ku", tags[6]),
            ("ku-Sorani", tags[7]),
        ] {
            assert_eq!(model_code(&tags, code), Ok(tag));
            assert_eq!(plain(tag), plain(code));
        }
        assert!(model_code(&tags, "en").is_err());
    }

    #[test]
    fn joins_words_and_flushes_at_sentence_pause_and_eof() {
        let words = [
            ("One", 0.0, false),
            ("!", 0.2, true),
            ("Two", 0.4, false),
            ("more", 0.6, false),
            ("Three", 1.5, false),
        ];
        let mut parts = Vec::new();
        group(
            words
                .map(|(t, start, join)| Word {
                    text: t.into(),
                    start,
                    end: start + 0.1,
                    join,
                })
                .into(),
            |a, b, t| {
                parts.push((a, b, t.to_owned()));
                Ok(())
            },
        )
        .unwrap();
        assert_eq!(
            parts,
            vec![
                (0.0, 0.3, "One!".into()),
                (0.4, 0.6f32 + 0.1, "Two more".into()),
                (1.5, 1.6, "Three".into())
            ]
        );
    }

    #[test]
    fn speech_budget_skips_quiet_and_stops_inside_a_range() {
        let mut pcm = vec![0.0; LID_SAMPLES * 2];
        pcm[10..20].fill(1.0);
        pcm[LID_SAMPLES..].fill(0.5);
        let speech = first_speech(&pcm, &[(10, 20), (LID_SAMPLES, pcm.len())]);
        assert_eq!(speech.len(), LID_SAMPLES);
        assert_eq!(speech[..10], [1.0; 10]);
        assert!(speech[10..].iter().all(|&x| x == 0.5));
        assert!(first_speech(&pcm, &[]).is_empty());
    }
}
