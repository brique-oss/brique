/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

mod bindings;
mod infer_anthropic;
mod infer_mistral;
mod infer_openai;
mod infer_scaleway;
mod native_tools;
mod py;
mod retry;
mod tokens_count;

#[cfg(test)]
mod tests;

fn main() {
    let runtime = brique_wrapper::Runtime::new();
    if let Err(err) = runtime.run(bindings::build_bindings) {
        let message = err.to_string();
        // the engine is gone: nothing to serve
        if message.contains("Connection refused") || message.contains("connection refused") {
            std::process::exit(0);
        }
        eprintln!("rust wrapper fatal error: {message}");
        std::process::exit(1);
    }
}
