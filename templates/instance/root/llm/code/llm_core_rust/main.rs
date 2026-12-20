/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

mod anthropic_messages;
mod bindings;
mod capacity_errors;
mod infer_configured;
mod infer_request;
mod infer_resolve;
mod chat_completions;
mod model_configuration;
mod native_tools;
mod openai_responses;
mod provider_sdk;
mod py;
mod retry;
mod tokens_count;

fn main() {
    let runtime = brique_wrapper::Runtime::new();
    let snapshot = std::sync::Arc::new(model_configuration::Snapshot::new());
    let handlers = snapshot.clone();
    if let Err(err) = runtime.run_with_startup(
        move |runtime| bindings::build_bindings(runtime, handlers),
        move |runtime| model_configuration::start(runtime, &snapshot),
    ) {
        let message = err.to_string();
        // the engine is gone: nothing to serve
        if brique_wrapper::is_connection_refused(&err) {
            std::process::exit(0);
        }
        eprintln!("rust wrapper fatal error: {message}");
        std::process::exit(1);
    }
}
