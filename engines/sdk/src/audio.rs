use crate::{Failure, SAMPLE_RATE};
use std::io::{self, Read, Take};

/// Audio limits an engine to the announced samples, including on short reads.
pub struct Audio<'a> {
    input: Take<&'a mut dyn Read>,
    samples: usize,
    broken: bool,
}

impl<'a> Audio<'a> {
    pub(super) fn new(input: &'a mut dyn Read, samples: usize) -> Self {
        Self {
            input: input.take(samples as u64 * 2),
            samples,
            broken: false,
        }
    }

    /// seconds returns the exact duration before any model padding.
    pub fn seconds(&self) -> f64 {
        self.samples as f64 / SAMPLE_RATE as f64
    }

    /// remaining returns how many complete samples the engine can still read.
    pub fn remaining(&self) -> usize {
        (self.input.limit() / 2) as usize
    }

    /// read appends up to count samples and fails on premature EOF.
    pub fn read(&mut self, out: &mut Vec<f32>, count: usize) -> Result<(), Failure> {
        let mut bytes = [0; 8192];
        let mut left = self.remaining().min(count);
        out.reserve(left);
        while left > 0 {
            let n = left.min(bytes.len() / 2);
            if self.input.read_exact(&mut bytes[..2 * n]).is_err() {
                self.broken = true;
                return Err(Failure::RequestInvalid);
            }
            out.extend(
                bytes[..2 * n]
                    .as_chunks::<2>()
                    .0
                    .iter()
                    .map(|p| i16::from_le_bytes(*p) as f32 / 32768.0),
            );
            left -= n;
        }
        Ok(())
    }

    pub(super) fn finish(mut self, succeeded: bool) -> Result<(), Failure> {
        if self.broken {
            return Err(Failure::RequestInvalid);
        }
        if self.input.limit() == 0 {
            return Ok(());
        }
        drain(&mut self.input)?;
        // Returning success early must never turn a partial result into done.
        if succeeded {
            Err(Failure::EngineFailed)
        } else {
            Ok(())
        }
    }
}

pub(super) fn drain(input: &mut Take<&mut dyn Read>) -> Result<(), Failure> {
    let n = input.limit();
    if io::copy(input, &mut io::sink()).ok() != Some(n) {
        return Err(Failure::RequestInvalid);
    }
    Ok(())
}
