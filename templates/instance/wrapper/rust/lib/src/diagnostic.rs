/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A diagnostic on demand for a wrapper that stops answering (Wrapper.md §14.1.6):
//!
//! ```text
//! kill -USR1 <pid of the wrapper>     the file is $TMPDIR/brique_wrapper_tasks_<pid>.txt
//! ```
//!
//! It writes the state of the execution slots and the settings that are not at their default. Threads have no portable stack
//! to read, so it gives the state only. It only reads, and does nothing until the signal comes.

use std::io::Write;
use std::path::{Path, PathBuf};

use crate::{settings, Runtime, Scheduler};

/// Writes the state of the scheduler to `path` (`None` for the default file) and returns the path.
pub fn dump_state(scheduler: Option<&Scheduler>, path: Option<&Path>) -> std::io::Result<PathBuf> {
    let path = path
        .map(Path::to_path_buf)
        .unwrap_or_else(|| std::env::temp_dir().join(format!("brique_wrapper_tasks_{}.txt", std::process::id())));
    let mut out = std::fs::File::create(&path)?;
    writeln!(out, "pid {} at {}", std::process::id(), crate::ids::utc_now())?;
    match scheduler {
        None => writeln!(out, "scheduler: none")?,
        Some(scheduler) => {
            let stats = scheduler.stats();
            writeln!(
                out,
                "scheduler: slots free {} of {}, active {}, pending {}, queued {} of {}, refused {}, locks {}, ordered chains {}",
                stats.free_slots,
                stats.max_concurrency,
                stats.active,
                stats.pending,
                stats.queued,
                stats.queue_limit,
                stats.refused,
                stats.locks,
                stats.ordered_chains
            )?;
        }
    }
    writeln!(out, "settings not at their default: {:?}", settings::settings_not_default())?;
    writeln!(out, "threads: no portable stack to read")?;
    Ok(path)
}

/// Listens for SIGUSR1 until the returned guard is dropped.
pub(crate) struct DumpListener {
    #[cfg(unix)]
    handle: Option<signal_hook::iterator::Handle>,
}

impl Drop for DumpListener {
    fn drop(&mut self) {
        #[cfg(unix)]
        if let Some(handle) = self.handle.take() {
            handle.close();
        }
    }
}

#[cfg(unix)]
pub(crate) fn install(runtime: Runtime) -> DumpListener {
    let Ok(mut signals) = signal_hook::iterator::Signals::new([signal_hook::consts::SIGUSR1]) else {
        return DumpListener { handle: None };
    };
    let handle = signals.handle();
    let _ = std::thread::Builder::new().name("brique-diagnostic".into()).spawn(move || {
        for _ in signals.forever() {
            match dump_state(runtime.scheduler().as_ref(), None) {
                Ok(path) => runtime.log(&format!("event=state_dumped path={}", path.display())),
                Err(err) => runtime.log(&format!("event=state_dump_failed error={err}")),
            }
        }
    });
    DumpListener { handle: Some(handle) }
}

#[cfg(not(unix))]
pub(crate) fn install(_runtime: Runtime) -> DumpListener {
    DumpListener {}
}
