/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::io::Write;
use brique_wrapper::{json, HandlerResult, Params};

const UNEXPECTED_ERRORS_MAX_BYTES: u64 = 1 << 20;

/// An unexpected (untyped) failure reaches the caller as the generic one of the wrapper library, internal /
/// wrapper_capacity_failed, with an error_id; its real text is kept under the same error_id in the working directory of
/// the wrapper (the process output of the llm context is not kept). A typed error is the caller's answer and is not
/// written (decision C of review K-05). Same rule as the Python core.
pub(crate) fn recorded(
    name: &'static str,
    capacity: impl Fn(&Params) -> HandlerResult + Send + Sync,
) -> impl Fn(&Params) -> HandlerResult + Send + Sync {
    move |params: &Params| {
        let err = match capacity(params) {
            Ok(value) => return Ok(value),
            Err(err) => err,
        };
        if err.downcast_ref::<brique_wrapper::CallError>().is_some()
            || err.downcast_ref::<brique_wrapper::TransitError>().is_some()
            || err.downcast_ref::<brique_wrapper::PublicError>().is_some()
        {
            return Err(err);
        }
        let error_id = brique_wrapper::new_id();
        let text: String = err.to_string().chars().take(2000).collect();
        let line = json!({"at": now(), "error_id": error_id, "capacity": name, "type": "Error", "error": text, "traceback": ""});
        let path = std::path::Path::new(&std::env::var("BRIQUE_WORKDIR").unwrap_or_else(|_| ".".into())).join("unexpected_errors.jsonl");
        // Bounded like the wrapper log (Wrapper.md §14): 1 MiB, one previous file kept.
        if std::fs::metadata(&path).map(|meta| meta.len() >= UNEXPECTED_ERRORS_MAX_BYTES).unwrap_or(false) {
            let _ = std::fs::rename(&path, path.with_extension("jsonl.1"));
        }
        if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(&path) {
            let _ = writeln!(file, "{line}");
        }
        let details = brique_wrapper::Map::from_iter([
            ("reason".to_string(), json!("wrapper_capacity_failed")),
            ("error_id".to_string(), json!(error_id)),
        ]);
        Err(Box::new(brique_wrapper::CallError::new("internal", "wrapper capacity failed", details)))
    }
}

fn now() -> String {
    let seconds = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_secs() as i64).unwrap_or(0);
    let (days, rest) = (seconds.div_euclid(86_400), seconds.rem_euclid(86_400));
    let z = days + 719_468;
    let (era, doe) = (z.div_euclid(146_097), z.rem_euclid(146_097));
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let day = doy - (153 * mp + 2) / 5 + 1;
    let month = if mp < 10 { mp + 3 } else { mp - 9 };
    let year = yoe + era * 400 + i64::from(month <= 2);
    format!("{year:04}-{month:02}-{day:02}T{:02}:{:02}:{:02}Z", rest / 3600, rest % 3600 / 60, rest % 60)
}
