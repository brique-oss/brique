/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

mod anthropic_messages;
mod bindings;
mod chat_completions;
mod model_configuration;
mod native_tools;
mod openai_responses;
mod provider_sdk;
mod py;
mod retry;
mod tokens_count;

#[cfg(test)]
mod tests;

fn main() {
    let runtime = brique_wrapper::Runtime::new();
    let snapshot = std::sync::Arc::new(model_configuration::Snapshot::new());
    let handlers = snapshot.clone();
    if let Err(err) = runtime.run_with_startup(
        move |_| bindings::build_bindings(handlers),
        move |runtime| model_configuration::start(runtime, &snapshot),
    ) {
        let message = err.to_string();
        // the engine is gone: nothing to serve
        if message.contains("Connection refused") || message.contains("connection refused") {
            std::process::exit(0);
        }
        eprintln!("rust wrapper fatal error: {message}");
        std::process::exit(1);
    }
}
