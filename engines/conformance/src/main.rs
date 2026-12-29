//! Conformance tests version 1 against a worker executable, without engine bindings.
//! It owns subprocess deadlines and test audio. Every real run is capped, and no
//! transcript is printed. Parser tests live in process and protocol, beside the checks.

mod process;
mod protocol;

use process::{Pipes, run};
use protocol::{Mode, error, exchange, header, ready};
use serde_json::Value;
use std::process::{Command, ExitCode};
use std::time::Instant;
use std::{
    fs,
    io::{Read, Write},
    os::unix::fs::OpenOptionsExt,
};

type Check<T = ()> = Result<T, &'static str>;
const RATE: usize = 16_000;
const FIVE_MINUTES: usize = 300 * RATE;
const CAP_MB: u32 = 1024;
const TINY_CAP_MB: u32 = 1;
const USAGE: &str = "Usage: conformance WORKER --asset NAME=PATH ... [--language CODE] [--threads N] [--device auto|cpu|metal] WAV ...";

fn ensure(valid: bool, reason: &'static str) -> Check {
    if valid { Ok(()) } else { Err(reason) }
}

enum Assets<'a> {
    Original,
    Omit,
    Damaged(&'a str, &'a std::path::Path),
}

struct Config {
    worker: String,
    assets: Vec<String>,
    device: String,
    threads: String,
    language: Option<String>,
    recordings: Vec<Vec<u8>>,
}

impl Config {
    fn parse() -> Check<Self> {
        let mut args = std::env::args().skip(1);
        let mut cfg = Self {
            worker: args.next().ok_or(USAGE)?,
            assets: Vec::new(),
            recordings: Vec::new(),
            device: "auto".into(),
            threads: "4".into(),
            language: None,
        };
        while let Some(arg) = args.next() {
            match arg.as_str() {
                "--asset" => cfg.assets.push(args.next().ok_or(USAGE)?),
                "--language" => cfg.language = Some(args.next().ok_or(USAGE)?),
                "--device" => cfg.device = args.next().ok_or(USAGE)?,
                "--threads" => cfg.threads = args.next().ok_or(USAGE)?,
                _ if arg.starts_with('-') => return Err(USAGE),
                _ => cfg.recordings.push(read_wav(&arg)?),
            }
        }
        ensure(
            !cfg.recordings.is_empty() && cfg.assets.iter().any(|a| a.starts_with("model=")),
            USAGE,
        )?;
        Ok(cfg)
    }

    fn command(&self, cap: u32, assets: Assets<'_>) -> Command {
        let mut command = Command::new(&self.worker);
        command.args([
            "run",
            "--protocol",
            "1",
            "--device",
            &self.device,
            "--threads",
            &self.threads,
            "--memory-cap-mb",
            &cap.to_string(),
        ]);
        for asset in &self.assets {
            if matches!(assets, Assets::Omit | Assets::Damaged("lid=", _))
                && asset.starts_with("model=")
            {
                continue;
            }
            command.arg("--asset");
            if let Assets::Damaged(role, path) = assets
                && asset.starts_with(role)
            {
                let mut value = std::ffi::OsString::from(role);
                value.push(path);
                command.arg(value);
            } else {
                command.arg(asset);
            }
        }
        command
    }

    fn loaded<T>(
        &self,
        expected: Option<i32>,
        test: impl FnOnce(&mut Pipes, &Value, &str) -> Check<T>,
    ) -> Check<T> {
        run(self.command(CAP_MB, Assets::Original), expected, |pipes| {
            let v = pipes.receive()?;
            ready(&v, true)?;
            let languages = v["languages"].as_array().ok_or("missing languages")?;
            let fixed = self
                .language
                .as_deref()
                .unwrap_or(languages[0].as_str().ok_or("invalid language")?);
            ensure(
                languages.iter().any(|s| s == fixed),
                "fixture language not supported",
            )?;
            test(pipes, &v, fixed)
        })
    }

    fn detect(&self, pcm: &[u8]) -> Check<String> {
        self.loaded(Some(0), |pipes, v, fixed| {
            let supported = v["capabilities"]
                .as_array()
                .unwrap()
                .iter()
                .any(|s| s == "language_detection");
            let mut allowed: Vec<_> = v["languages"]
                .as_array()
                .unwrap()
                .iter()
                .map(|code| code.as_str().unwrap())
                .collect();
            // The first choice must disagree with at least one bilingual fixture.
            allowed.sort_by_key(|code| *code != "ru");
            if supported && allowed.len() > 1 {
                exchange(pipes, "multi", pcm, &allowed, Mode::Detect, true)?;
                return Ok("language event checked".into());
            }
            let single = exchange(pipes, "single", pcm, &[fixed], Mode::Transcribe, true)?;
            let multi = exchange(pipes, "multi", pcm, &allowed, Mode::Transcribe, true)?;
            ensure(single.text == multi.text, "hint changed the transcript")?;
            ensure(
                multi.language.as_deref() == Some(fixed),
                "wrong script choice",
            )?;
            Ok("fixed and multi-language text matched".into())
        })
    }

    fn supports_identify(ready: &Value) -> Check<bool> {
        let advertised = ready["capabilities"]
            .as_array()
            .unwrap()
            .iter()
            .any(|s| s == "identify");
        if ready["engine"]["name"] == "tinyasr" {
            ensure(advertised, "missing identify capability")?;
        }
        Ok(advertised)
    }

    fn identify(&self) -> Check<String> {
        let fixed = self.loaded(Some(0), |pipes, ready, fixed| {
            if !Self::supports_identify(ready)? {
                let mut h = header("unsupported", 2, &[]);
                h["type"] = "identify".into();
                pipes.send(&h, b"{}\n\n")?;
                error(&pipes.receive()?, Some("unsupported"), "request_invalid")?;
                return Ok(None);
            }
            exchange(
                pipes,
                "fixed",
                &self.recordings[0],
                &[fixed],
                Mode::Identify,
                true,
            )?;
            exchange(
                pipes,
                "again",
                &vec![0; RATE * 2],
                &[fixed],
                Mode::Transcribe,
                false,
            )?;
            Ok(Some(fixed.to_owned()))
        })?;
        let Some(fixed) = fixed else {
            return Ok("unsupported request refused".into());
        };
        self.detector(&fixed)
    }

    fn detector(&self, fixed: &str) -> Check<String> {
        // Exercise the standalone detector at its catalogue budget.
        const DETECTOR_MB: u32 = 60;
        run(self.command(DETECTOR_MB, Assets::Omit), Some(0), |pipes| {
            let v = pipes.receive()?;
            ready(&v, true)?;
            let languages = v["languages"].as_array().unwrap();
            ensure(
                v["capabilities"] == serde_json::json!(["identify"])
                    && v["settings"] == serde_json::json!([])
                    && languages.iter().any(|s| s == fixed)
                    && languages.iter().any(|s| s == "fr"),
                "bad detector-only handshake",
            )?;
            pipes.send(&header("asr", 2, &[]), b"{}\n\n")?;
            error(&pipes.receive()?, Some("asr"), "request_invalid")?;
            exchange(
                pipes,
                "silence",
                &vec![0; RATE * 4],
                &[],
                Mode::Identify,
                false,
            )?;
            exchange(pipes, "noise", &noise(), &[], Mode::Identify, false)?;
            let mut long = vec![0; 31 * RATE * 2];
            long.extend(
                self.recordings[0]
                    .iter()
                    .copied()
                    .cycle()
                    .take(FIVE_MINUTES * 2 - long.len()),
            );
            let response = exchange(pipes, "auto", &long, &[], Mode::Identify, true)?;
            ensure(
                response.language.as_deref() == Some(fixed),
                "wrong detected language",
            )?;
            exchange(
                pipes,
                "restricted",
                &self.recordings[0],
                &["fr"],
                Mode::Identify,
                true,
            )?;
            Ok(format!("with and without ASR, {}", pipes.peak()?))
        })
    }

    fn benchmark(&self, pcm: &[u8]) -> Check<String> {
        let started = Instant::now();
        self.loaded(Some(0), |pipes, _, fixed| {
            let timer = Instant::now();
            exchange(pipes, "speech", pcm, &[fixed], Mode::Transcribe, true)?;
            let time = timer.elapsed().as_secs_f64();
            let cold = started.elapsed().as_secs_f64();
            Ok(format!(
                "{time:.3} s request, {cold:.3} s incl. load, {}",
                pipes.peak()?
            ))
        })
    }

    fn refusal(&self) -> Check<String> {
        self.loaded(Some(0), |pipes, v, fixed| {
            let max = v["max_seconds"].as_u64().ok_or("missing window")? as usize;
            ensure(max <= 4 * 3600, "window exceeds recording profile")?;
            let count = max * RATE + 1;
            pipes.send(&header("long", count, &[fixed]), &vec![0; count * 2])?;
            error(&pipes.receive()?, Some("long"), "request_invalid")?;
            pipes.send(&header("unsupported", 2, &["zz"]), b"{}\n\n")?;
            error(
                &pipes.receive()?,
                Some("unsupported"),
                "language_unsupported",
            )?;
            exchange(
                pipes,
                "after",
                &vec![0; 2 * RATE],
                &[fixed],
                Mode::Transcribe,
                false,
            )?;
            Ok("recovered after two refusals".into())
        })
    }

    fn damaged(&self, role: &str) -> Check<String> {
        let path = self
            .assets
            .iter()
            .find_map(|s| s.strip_prefix(role))
            .ok_or(USAGE)?;
        // Preserve the model magic so a parser checking only the signature fails the test.
        let mut magic = [0; 4];
        fs::File::open(path)
            .and_then(|mut f| f.read_exact(&mut magic))
            .map_err(|_| "cannot read model signature")?;
        let temp = std::env::temp_dir().join(format!("breans-damaged-{}", std::process::id()));
        let mut file = fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&temp)
            .map_err(|_| "cannot create damaged fixture")?;
        let result = file
            .write_all(&magic)
            .map_err(|_| "cannot write damaged fixture")
            .and_then(|_| {
                run(
                    self.command(CAP_MB, Assets::Damaged(role, &temp)),
                    Some(1),
                    |pipes| {
                        error(&pipes.receive()?, None, "model_invalid")?;
                        Ok("truncated after signature".into())
                    },
                )
            });
        fs::remove_file(temp).map_err(|_| "cannot remove damaged fixture")?;
        result
    }

    fn suite(&self) -> bool {
        let mut passed = true;
        println!("{:<28} {:<6} Details", "Check", "Result");
        let mut row = |name: &str, result: Check<String>| match result {
            Ok(msg) => println!("{name:<28} PASS   {msg}"),
            Err(reason) => {
                passed = false;
                println!("{name:<28} FAIL   {reason}");
            }
        };
        let mut desc = Command::new(&self.worker);
        desc.arg("describe");
        row(
            "Description",
            run(desc, Some(0), |pipes| {
                let v = pipes.receive()?;
                ready(&v, false)?;
                Self::supports_identify(&v)?;
                Ok(String::new())
            }),
        );
        row(
            "Loading and closed input",
            self.loaded(Some(0), |_, v, _| {
                Ok(format!("{} second window", v["max_seconds"]))
            }),
        );
        row(
            "Silence then noise",
            self.loaded(Some(0), |pipes, _, fixed| {
                exchange(
                    pipes,
                    "silence",
                    &vec![0; RATE * 6],
                    &[fixed],
                    Mode::Transcribe,
                    false,
                )?;
                exchange(pipes, "noise", &noise(), &[fixed], Mode::Transcribe, false)?;
                Ok("two requests, no segments".into())
            }),
        );
        for pcm in &self.recordings {
            let seconds = pcm.len() as f64 / (2 * RATE) as f64;
            row(&format!("Fixed speech {seconds:.3} s"), self.benchmark(pcm));
            row("Language choice", self.detect(pcm));
        }
        row("Identify", self.identify());
        row("Length and framing", self.refusal());
        row("Damaged model", self.damaged("model="));
        if self.assets.iter().any(|a| a.starts_with("lid=")) {
            row("Damaged detector", self.damaged("lid="));
        }
        row(
            "Memory cap",
            run(
                self.command(TINY_CAP_MB, Assets::Original),
                Some(99),
                |pipes| {
                    error(&pipes.receive()?, None, "memory_limit")?;
                    Ok("exit 99".into())
                },
            ),
        );
        row(
            "Early EOF",
            self.loaded(Some(1), |pipes, _, fixed| {
                pipes.send(&header("short", RATE, &[fixed]), &[0])?;
                // Closing only the writer is necessary to observe the error before exit.
                pipes.close_input();
                error(&pipes.receive()?, Some("short"), "request_invalid")?;
                Ok(String::new())
            }),
        );
        row(
            "Cancellation",
            self.loaded(None, |pipes, _, fixed| {
                pipes.send(
                    &header("cancel", self.recordings[0].len() / 2, &[fixed]),
                    &self.recordings[0][..self.recordings[0].len() / 2],
                )?;
                Ok("killed and reaped".into())
            }),
        );
        let full: Vec<_> = self.recordings[0]
            .iter()
            .copied()
            .cycle()
            .take(FIVE_MINUTES * 2)
            .collect();
        row("Five minutes", self.benchmark(&full));
        passed
    }
}

fn read_wav(path: &str) -> Check<Vec<u8>> {
    let mut wav = hound::WavReader::open(path).map_err(|_| "cannot read WAV")?;
    let spec = wav.spec();
    ensure(
        spec.sample_format == hound::SampleFormat::Int
            && spec.channels == 1
            && spec.sample_rate == RATE as u32
            && spec.bits_per_sample == 16
            && wav.duration() > 0,
        "expected nonempty mono 16 kHz PCM16 WAV",
    )?;
    let mut bytes = Vec::new();
    for sample in wav.samples::<i16>() {
        bytes.extend(sample.map_err(|_| "damaged WAV")?.to_le_bytes());
    }
    Ok(bytes)
}

fn noise() -> Vec<u8> {
    // Fixed seed makes a false positive reproducible across machines.
    let mut seed = 42u32;
    (0..3 * RATE)
        .flat_map(|_| {
            seed = seed.wrapping_mul(1664525).wrapping_add(1013904223);
            ((seed as i32 >> 19) as i16).to_le_bytes()
        })
        .collect()
}

fn main() -> ExitCode {
    match Config::parse() {
        Ok(config) if config.suite() => ExitCode::SUCCESS,
        Ok(_) => ExitCode::FAILURE,
        Err(reason) => {
            eprintln!("{reason}");
            ExitCode::FAILURE
        }
    }
}
