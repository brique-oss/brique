/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The provider API keys are secrets of Brique Sec, never files of the instance: a value in the security folder of the machine
// (`brique-sec secret add anthropic`), a right in the signed policy (`brique-sec secret allow anthropic llm_core_rust`), a need in
// context.json (run.secrets). The engine puts the value in the environment when it launches the wrapper, so every provider
// capacity reads its credential from the environment, never from a value written in this file or in context.json.

use std::io::Write;

use brique_wrapper::{json, BindingsFragment, HandlerResult, Params, Runtime};

use crate::infer_anthropic::infer_anthropic;
use crate::infer_mistral::infer_mistral;
use crate::infer_openai::infer_openai;
use crate::infer_scaleway::infer_scaleway;
use crate::tokens_count::tokens_count;

/// The real reason of a failure is kept in the working directory of the wrapper (the process output may be discarded); the
/// caller gets the error as the runtime answers it.
fn recorded(name: &'static str, capacity: fn(&Params) -> HandlerResult) -> impl Fn(&Params) -> HandlerResult + Send + Sync {
    move |params: &Params| {
        let result = capacity(params);
        if let Err(err) = &result {
            let kind = if err.downcast_ref::<brique_wrapper::CallError>().is_some() {
                "CallError"
            } else if err.downcast_ref::<brique_wrapper::TransitError>().is_some() {
                "TransitError"
            } else {
                "Error"
            };
            let text: String = err.to_string().chars().take(2000).collect();
            let line = json!({"at": now(), "capacity": name, "type": kind, "error": text, "traceback": ""});
            let path = std::path::Path::new(&std::env::var("BRIQUE_WORKDIR").unwrap_or_else(|_| ".".into()))
                .join("unexpected_errors.jsonl");
            if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(path) {
                let _ = writeln!(file, "{line}");
            }
        }
        result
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

pub fn build_bindings(_runtime: &Runtime) -> BindingsFragment {
    BindingsFragment::new()
        .capacity("", "infer.openai", recorded("infer_openai", infer_openai))
        .capacity("", "infer.anthropic", recorded("infer_anthropic", infer_anthropic))
        .capacity("", "infer.mistral", recorded("infer_mistral", infer_mistral))
        .capacity("", "infer.scaleway", recorded("infer_scaleway", infer_scaleway))
        .capacity("", "tokens.count", recorded("tokens_count", tokens_count))
}
