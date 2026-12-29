use crate::Description;
use std::{collections::BTreeMap, ffi::OsString, path::PathBuf};

// The engine setting range comes from the architecture's catalogue schema.
const MAX_THREADS: usize = 16;
const MIB: u64 = 1024 * 1024;

/// Device selects the backend. Unsupported explicit choices fail during parsing.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Device {
    /// Auto lets the engine choose an available backend.
    Auto,
    /// Cpu requires CPU execution.
    Cpu,
    /// Metal requires the Metal backend.
    Metal,
}

/// Options contains the validated process-wide configuration.
pub struct Options {
    /// assets contains one path for each required role.
    pub assets: BTreeMap<String, PathBuf>,
    /// threads limits the engine's CPU parallelism.
    pub threads: usize,
    /// device selects the inference backend.
    pub device: Device,
    pub(crate) cap: Option<u64>,
}

pub(super) fn parse(
    mut args: impl Iterator<Item = OsString>,
    desc: &Description,
) -> Result<Option<Options>, ()> {
    match args.next().as_deref().and_then(|s| s.to_str()) {
        Some("describe") if args.next().is_none() => return Ok(None),
        Some("run") => (),
        _ => return Err(()),
    }
    let (mut protocol, mut threads, mut device, mut cap) = (false, None, None, None);
    let mut assets = BTreeMap::new();
    while let Some(flag) = args.next() {
        let value = args.next().ok_or(())?;
        let value = value.to_str().ok_or(())?;
        match flag.to_str().ok_or(())? {
            "--protocol" if !protocol && value == "1" => protocol = true,
            "--threads" if threads.is_none() => {
                let n = value.parse().map_err(|_| ())?;
                if !(1..=MAX_THREADS).contains(&n) {
                    return Err(());
                }
                threads = Some(n);
            }
            "--device" if device.is_none() => {
                device = Some(match value {
                    "auto" => Device::Auto,
                    "cpu" => Device::Cpu,
                    "metal" if desc.metal => Device::Metal,
                    _ => return Err(()),
                });
            }
            "--memory-cap-mb" if cap.is_none() => {
                let mb = value.parse::<u64>().map_err(|_| ())?;
                if mb == 0 {
                    return Err(());
                }
                cap = Some(mb.checked_mul(MIB).ok_or(())?);
            }
            "--asset" => {
                let (name, path) = value.split_once('=').ok_or(())?;
                if !desc.assets.contains(&name)
                    || path.is_empty()
                    || assets.insert(name.into(), PathBuf::from(path)).is_some()
                {
                    return Err(());
                }
            }
            _ => return Err(()),
        }
    }
    if !protocol
        || desc
            .assets
            .iter()
            .any(|&role| !assets.contains_key(role) && !(desc.identify && role == "model"))
    {
        return Err(());
    }
    Ok(Some(Options {
        assets,
        cap,
        device: device.unwrap_or(Device::Auto),
        threads: threads.unwrap_or_else(|| {
            std::thread::available_parallelism().map_or(1, |n| n.get().min(MAX_THREADS))
        }),
    }))
}
