use crate::{Failure, sink::Output};
use std::time::{Duration, Instant};

// Version 1 requires at least one sample every 50 ms.
const INTERVAL: Duration = Duration::from_millis(20);

// Wake often enough to leave the heartbeat headroom for scheduling.
const TICK: Duration = Duration::from_millis(100);
// A stalled reader must not be able to hold an over-limit process alive.
const FATAL_GRACE: Duration = Duration::from_millis(50);

pub(super) fn exit(failure: Failure) -> ! {
    let code = if failure == Failure::MemoryLimit {
        99
    } else {
        1
    };
    // SAFETY: the protocol frame is already flushed or the pipe is blocked.
    // Native destructors may wait for a lock held by the interrupted thread.
    unsafe { libc::_exit(code) }
}

pub(super) fn start(cap: Option<u64>, output: Output) -> Result<(), Failure> {
    sample(cap)?;
    let timer = output.clone();
    let heartbeat = std::thread::Builder::new()
        .name("progress".into())
        .spawn(move || {
            loop {
                std::thread::park_timeout(TICK);
                if let Err(failure) = timer.tick(Instant::now()) {
                    exit(timer.flag(failure));
                }
            }
        })
        .map_err(|_| Failure::EngineFailed)?;
    std::thread::Builder::new()
        .name("memory".into())
        .spawn(move || {
            loop {
                let start = Instant::now();
                if let Err(failure) = sample(cap) {
                    // The sampler never waits for the output mutex or writes to a
                    // pipe. The next writer, normally the timer, owns the error.
                    let failure = output.flag(failure);
                    heartbeat.thread().unpark();
                    std::thread::sleep(FATAL_GRACE);
                    exit(failure);
                }
                std::thread::sleep(INTERVAL.saturating_sub(start.elapsed()));
            }
        })
        .map_err(|_| Failure::EngineFailed)?;
    Ok(())
}

pub(super) fn sample(cap: Option<u64>) -> Result<(), Failure> {
    check(cap, private_bytes())
}

fn check(cap: Option<u64>, used: Option<u64>) -> Result<(), Failure> {
    let used = used.ok_or(Failure::EngineFailed)?;
    if cap.is_some_and(|max| used > max) {
        Err(Failure::MemoryLimit)
    } else {
        Ok(())
    }
}

#[cfg(target_os = "macos")]
fn private_bytes() -> Option<u64> {
    use mach2::{
        task_info::{TASK_VM_INFO, task_vm_info},
        traps::mach_task_self,
    };
    let mut info = task_vm_info::default();
    let mut count = (size_of_val(&info) / size_of::<libc::integer_t>()) as u32;
    // SAFETY: the aligned buffer holds exactly count Mach integer units.
    let result = unsafe {
        libc::task_info(
            mach_task_self(),
            TASK_VM_INFO,
            (&raw mut info).cast(),
            &mut count,
        )
    };
    let bytes = count as usize * size_of::<libc::integer_t>();
    (result == libc::KERN_SUCCESS && bytes >= std::mem::offset_of!(task_vm_info, min_address))
        .then_some(info.phys_footprint)
}

#[cfg(target_os = "linux")]
fn private_bytes() -> Option<u64> {
    std::fs::read_to_string("/proc/self/status")
        .ok()
        .and_then(|text| linux_bytes(&text))
        .or_else(|| linux_bytes(&std::fs::read_to_string("/proc/self/smaps_rollup").ok()?))
}

#[cfg(any(test, target_os = "linux"))]
fn linux_bytes(text: &str) -> Option<u64> {
    let kib = |key| {
        text.lines().find_map(|line| {
            let mut words = line.strip_prefix(key)?.split_whitespace();
            let amount = words.next()?.parse::<u64>().ok()?;
            (words.next()? == "kB").then_some(amount)
        })
    };
    let private = if let Some(rss) = kib("VmRSS:") {
        rss.checked_sub(kib("RssFile:")?)?
    } else {
        kib("Anonymous:")?
    };
    private.checked_mul(1024)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn mapped_pages_do_not_count() {
        assert_eq!(
            linux_bytes("VmRSS: 120 kB\nRssFile: 91 kB"),
            Some(29 * 1024)
        );
        assert_eq!(
            linux_bytes("Rss: 120 kB\nAnonymous: 29 kB"),
            Some(29 * 1024)
        );
        assert_eq!(linux_bytes("VmRSS: 1 kB\nRssFile: 91 kB"), None);
        assert_eq!(linux_bytes("VmRSS: 9 kB"), None);
    }

    #[test]
    fn guard_is_strict_and_fails_closed() {
        assert!(private_bytes().is_some_and(|n| n > 0));
        assert_eq!(check(Some(10), Some(10)), Ok(()));
        assert_eq!(check(Some(10), Some(11)), Err(Failure::MemoryLimit));
        assert_eq!(check(Some(10), None), Err(Failure::EngineFailed));
    }
}

#[cfg(test)]
mod process_tests {
    use super::*;
    use std::{io::Write, process::Command, thread};

    const CHILD: &str = "BREANS_GUARD_TEST_CHILD";
    const MIB: usize = 1024 * 1024;

    struct Blocked;

    impl Write for Blocked {
        fn write(&mut self, _: &[u8]) -> std::io::Result<usize> {
            // A stalled supervisor never frees space for the pending segment.
            thread::sleep(Duration::from_secs(3));
            Err(std::io::ErrorKind::BrokenPipe.into())
        }

        fn flush(&mut self) -> std::io::Result<()> {
            Ok(())
        }
    }

    #[test]
    fn stalled_output_cannot_disable_the_cap() {
        if std::env::var_os(CHILD).is_some() {
            let out = Output::new(Blocked);
            out.begin(Some("guard".into()));
            let cap = private_bytes().unwrap() + (8 * MIB) as u64;
            start(Some(cap), out.clone()).unwrap();
            let held = vec![1u8; 32 * MIB];
            let _ = out.refuse(Failure::RequestInvalid);
            std::hint::black_box(held);
            panic!("guard did not stop the child");
        }
        let status = Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "memory::process_tests::stalled_output_cannot_disable_the_cap",
            ])
            .env(CHILD, "1")
            .output()
            .unwrap()
            .status;
        assert_eq!(status.code(), Some(99));
    }
}
