use crate::{Check, ensure};
use serde_json::Value;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::process::{Child, ChildStdin, ChildStdout, Command, ExitStatus, Stdio};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::thread;
use std::time::{Duration, Instant};

// Version 1 limits JSON including the newline and stderr over the whole process.
const LINE: u64 = 1 << 20;
const DIAGNOSTICS: u64 = 64 << 10;
// Allow real-time inference plus startup on slow CPUs, but bound a wedged pipe.
const DEADLINE: Duration = Duration::from_secs(360);
const CLOSE_TIMEOUT: Duration = Duration::from_secs(5);

pub(super) struct Pipes {
    input: Option<ChildStdin>,
    stop: mpsc::Sender<bool>,
    output: BufReader<ChildStdout>,
    #[cfg(target_os = "macos")]
    pid: u32,
}

impl Pipes {
    pub(super) fn close_input(&mut self) {
        self.input.take();
    }

    pub(super) fn receive(&mut self) -> Check<Value> {
        read_line(&mut self.output)
    }

    pub(super) fn send(&mut self, header: &Value, bytes: &[u8]) -> Check {
        let input = self.input.as_mut().ok_or("input already closed")?;
        send(input, header, bytes)
    }

    pub(super) fn exchange(
        &mut self,
        header: &Value,
        bytes: &[u8],
        receive: impl FnOnce(&mut Self) -> Check,
    ) -> Check {
        // Long recordings can fill both pipes at once. Observe events as
        // they arrive, even while the worker is still taking input.
        let mut input = self.input.take().ok_or("input already closed")?;
        let result = thread::scope(|scope| {
            let writer = scope.spawn(|| send(&mut input, header, bytes));
            let response = receive(self);
            if response.is_err() {
                let _ = self.stop.send(true);
            }
            let written = writer.join().map_err(|_| "input writer failed")?;
            response.and(written)
        });
        self.input = Some(input);
        result
    }

    #[cfg(target_os = "macos")]
    pub(super) fn peak(&self) -> Check<String> {
        // The kernel retains the lifetime peak, including spikes between samples.
        let mut info = std::mem::MaybeUninit::<libc::rusage_info_v4>::zeroed();
        // SAFETY: RUSAGE_INFO_V4 writes the exact buffer type allocated above.
        let rc = unsafe {
            libc::proc_pid_rusage(
                self.pid as i32,
                libc::RUSAGE_INFO_V4,
                info.as_mut_ptr().cast(),
            )
        };
        ensure(rc == 0, "cannot read worker footprint")?;
        let bytes = unsafe { info.assume_init() }.ri_lifetime_max_phys_footprint;
        ensure(bytes > 0, "missing peak footprint")?;
        Ok(format!("{:.2} MiB peak private", bytes as f64 / 1048576.0))
    }

    #[cfg(not(target_os = "macos"))]
    pub(super) fn peak(&self) -> Check<String> {
        Ok("peak footprint unavailable".into())
    }
}

fn send(input: &mut ChildStdin, header: &Value, bytes: &[u8]) -> Check {
    writeln!(input, "{header}")
        .and_then(|_| input.write_all(bytes))
        .and_then(|_| input.flush())
        .map_err(|_| "worker closed input early")
}

fn read_line(input: &mut impl BufRead) -> Check<Value> {
    let mut line = Vec::new();
    let n = input
        .take(LINE + 1)
        .read_until(b'\n', &mut line)
        .map_err(|_| "cannot read frame")?;
    ensure(
        n as u64 <= LINE && line.ends_with(b"\n"),
        "oversized, absent or incomplete frame",
    )?;
    serde_json::from_slice(&line).map_err(|_| "malformed JSON")
}

fn watch(mut child: Child, stop: mpsc::Receiver<bool>) -> Check<ExitStatus> {
    let reason = stop.recv_timeout(DEADLINE);
    if matches!(reason, Ok(false)) {
        let start = Instant::now();
        while start.elapsed() < CLOSE_TIMEOUT {
            if let Ok(Some(status)) = child.try_wait() {
                return Ok(status);
            }
            thread::sleep(Duration::from_millis(10));
        }
    }
    let _ = child.kill();
    let status = child.wait().map_err(|_| "cannot reap worker")?;
    match reason {
        Ok(true) => Ok(status),
        Err(RecvTimeoutError::Disconnected) => Err("check interrupted"),
        _ => Err("worker timeout"),
    }
}

pub(super) fn run<T>(
    mut command: Command,
    expected: Option<i32>,
    test: impl FnOnce(&mut Pipes) -> Check<T>,
) -> Check<T> {
    let mut child = command
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| "cannot start worker")?;
    let (stop, rx) = mpsc::channel();
    let mut pipes = Pipes {
        stop: stop.clone(),
        input: child.stdin.take(),
        output: BufReader::new(child.stdout.take().unwrap()),
        #[cfg(target_os = "macos")]
        pid: child.id(),
    };
    let stderr = child.stderr.take().unwrap();
    // Independent readers and a deadline prevent either pipe from hiding a hang.
    let diagnostics =
        thread::spawn(move || io::copy(&mut stderr.take(DIAGNOSTICS + 1), &mut io::sink()));
    let supervisor = thread::spawn(move || watch(child, rx));
    let result = test(&mut pipes);
    let cancel = expected.is_none();
    if cancel || result.is_err() {
        let _ = stop.send(true);
    }
    if !cancel && result.is_ok() {
        pipes.close_input();
        let _ = stop.send(false);
    }
    let status = supervisor.join().map_err(|_| "supervisor failed")?;
    let size = diagnostics
        .join()
        .map_err(|_| "diagnostics reader failed")?
        .map_err(|_| "cannot drain stderr")?;
    ensure(size <= DIAGNOSTICS, "stderr exceeded 64 KiB")?;
    let status = status?;
    let value = result?;
    if let Some(code) = expected {
        ensure(status.code() == Some(code), "unexpected exit status")?;
        ensure(
            pipes.output.fill_buf().is_ok_and(|b| b.is_empty()),
            "extra output after final frame",
        )?;
    } else {
        use std::os::unix::process::ExitStatusExt;
        ensure(
            status.signal() == Some(9),
            "worker did not terminate on cancellation",
        )?;
    }
    Ok(value)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn framing_requires_complete_bounded_json() {
        for data in [
            b"{}".to_vec(),
            b"x\n".to_vec(),
            vec![b' '; LINE as usize + 1],
        ] {
            assert!(read_line(&mut data.as_slice()).is_err());
        }
        let mut input = b"{}\n{}\n".as_slice();
        assert!(read_line(&mut input).is_ok());
        assert_eq!(input, b"{}\n");
    }
}
