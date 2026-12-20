<!--
Copyright 2026 Nicolas Cassan

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# Rust Wrapper

## Scope

This directory provides the generic Rust wrapper runtime for Brique.

It has the same protocol and execution guarantees as the Python, Go and C++ wrappers:

- one `main.rs` entry point
- one `bindings.rs` for user-defined capacity and matter bindings
- one crate, `brique-wrapper`, that implements the full runtime membrane, shared by every Rust wrapper of the instance

## Layout

The runtime is the crate `brique-wrapper` (library `brique_wrapper`) in `lib/`, kept once per instance at `<instance>/wrapper/rust/lib/`. A wrapper's `code/` directory holds only its entry point, its bindings and its manifest, and references the crate by path from its `Cargo.toml`:

```toml
[dependencies]
brique-wrapper = { path = "../../../wrapper/rust/lib" }   # relative to the wrapper directory
```

The path in the template assumes `<instance>/root/code/<wrapper_name>/`; add one `../` per extra context level. Declare the library in the wrapper's `build.watch` so editing it rebuilds the wrapper. Library tests: `cd wrapper/rust/lib && cargo test`.

```
code/                       (per wrapper)
  Cargo.toml
  Cargo.lock
  main.rs
  bindings.rs
  bindings.rs.example
lib/                        (shared, one per instance)
  Cargo.toml
  src/
    lib.rs                  the public API
    runtime.rs              start, wrapper_ready, serve, stop
    router.rs               routing, responses, running
    scheduler.rs            execution slots, queue, ordered chains, critical sections
    outbound.rs             outbound intentions, correlation, busy retry
    params.rs               what a handler receives
    transit.rs              @object, @file, transient @matter, MatterRef
    matter_client.rs        the Matter client
    matters.rs              wrapper-owned Matters and subscriptions
    call_error.rs errors.rs settings.rs busy.rs running.rs diagnostic.rs
    frame.rs transport.rs ws.rs http.rs correlator.rs registry.rs models.rs ids.rs constants.rs
    tests/                  the shared vectors and an engine of the tests
```

The dependencies are `serde`, `serde_json`, `ureq` (HTTP and HTTPS for the Matter leases, with the certificates of the system) and, on Unix, `signal-hook`. The WebSocket link to the engine is a small client of the crate itself.

## Binding Model

Bindings are static and code-defined. A handler takes `&Params` and returns `HandlerResult`, a JSON value or an error:

```rust
use brique_wrapper::{json, BindingsFragment, MatterBinding, Params, PublicError, Runtime};

pub fn build_bindings(_runtime: &Runtime) -> BindingsFragment {
    BindingsFragment::new()
        // <brique:capacity name="my.capacity">
        .capacity("", "my.capacity", |params: &Params| {
            let input = params.string("input");
            if input.is_empty() {
                return Err(PublicError::new("invalid", "input is required", "missing_input").into());
            }
            Ok(json!({ "result": input }))
        })
        // </brique:capacity>
        .serial_capacity("", "my.journal.append", |params: &Params| Ok(json!({ "line": params.string("line") })))
        .matter(
            MatterBinding::new("", "my_matter")
                .read(|| Ok(json!({ "state": "warm" })))
                .write(|_value| Ok(()))
                .notify_on_write(),
        )
        .on_shutdown(|| {})
}
```

The key per binding is:

- relative context path
- Brique element name

The value is a live Rust closure or function compiled into the wrapper process. A handler that returns nothing (`Value::Null`) answers `{"ok": true}`, an object answers itself, any other value answers `{"result": ...}`. A `PublicError` reaches the caller as it is; any other error, and a panic, answer a bounded `internal` failure carrying an `error_id`, the text staying in the wrapper log. Keep `bindings.rs` as assembly only: each capacity lives in its own file, named after the capacity (Wrapper.md §15.3), declared with `mod`.

## Build

The wrapper is built by its declared command, with Cargo's output in the build directory of the wrapper (a `target/` beside the sources would make the engine see them change):

```json
"build": {
  "shell": true,
  "timeout_ms": 300000,
  "artifact": "<wrapper_name>",
  "artifact_kind": "file",
  "cmd": ["cargo build --release --quiet --locked --target-dir \"$BRIQUE_WRAPPER_BUILD_DIR/target\" && cp \"$BRIQUE_WRAPPER_BUILD_DIR/target/release/wrapper_main\" \"$BRIQUE_WRAPPER_BUILD_DIR/<wrapper_name>\""]
},
"run": { "shell": false, "cmd": ["./<wrapper_name>"], "env": { "BRIQUE_WRAPPER_NAME": "<wrapper_name>" } }
```

`wrapper_main` is the name of the binary in the template's `Cargo.toml`. `--locked` keeps the `Cargo.lock` shipped with the template as it is, so the first build writes nothing among the sources; it needs the dependencies in the local Cargo cache or the network. The first build compiles them and takes longer than the next ones.

## Runtime guarantees

- current Brique `response.status` and structured-error contract
- every capacity and Matter call is answered, even one with `await_response: false`, the `busy` refusal of a full queue included (Wrapper.md §14, Answers)
- `BRIQUE_MAX_CONCURRENCY` (default `16`) and `BRIQUE_QUEUE_LIMIT` (default `256`); all the numeric settings are declared once (`settings.rs`, `describe_settings`, `declare_setting`) and are the same as in the other runtimes (Wrapper.md §14.1.3)
- FIFO ordering per matter; capacities run their calls in parallel unless they are bound with `serial_capacity` (or `CapacityBinding::serial()`), which runs one call at a time in arrival order
- responses and `wrapper_stop` outside the work queue
- strict binding validation before connection
- 4 MiB control-message ceiling, fragmented WebSocket reads and five bounded connection attempts
- matter commit before notification, relative notification origins and isolated delivery failures; idempotent subscriptions with owner-checked unsubscription
- `brique.wrapper/1` frames: the opaque delegation handle stays in the runtime; every child of a delegated call is framed with it, has an empty identity and a correlation forced from the call. Capacity code calls through `params.outbound()`, `params.call()` or `params.store()`; `runtime.outbound()` is for independent local work only
- `running` responses renew the outbound silence budget (`CallOptions::timeout`, `BRIQUE_CALL_SILENCE_MS` by default, 10 s); a capacity sends its own with `params.notify_running()` or, for a heartbeat until the end of the scope, `let _alive = params.keepalive();` (`BRIQUE_HEARTBEAT_MS`; never automatic)
- a capacity runs for at most its maximum duration (`brique.max_duration_s` of its descriptor, passed by the engine, or `BRIQUE_MAX_DURATION_MS`, 2 min; Wrapper.md §9.1): past it the caller is answered `timeout` (`max_duration_exceeded`), `notify_running` and the keepalive send nothing more, and the result returned later is dropped (`event=late_result_dropped`); the handler is not interrupted
- a call refused `busy` is asked again with bounded backoff and jitter (`emit_and_wait`, `call`, `send_raw_intention`; `OutboundParams::busy_attempts` or `CallOptions::busy_attempts` to insist longer)
- an error response is a `CallError` (`code`, `message`, `details`, `reason()`, `kind()`, `outcome_unknown()`), with `is_busy`, `is_revision_mismatch`, `is_line_count_mismatch`, `is_not_found` and `is_outcome_unknown`; silence beyond the budget is a `Timeout`
- integers above 2^53 stay exact everywhere (a Matter revision is a nanosecond timestamp): `serde_json` keeps 64-bit integers
- `SIGUSR1` writes `$TMPDIR/brique_wrapper_tasks_<pid>.txt` (slots and settings not at their default; threads have no portable stack to read)
- a stop or a lost connection runs the cancel hooks (`on_cancel`) and turns `params.is_cancelled()` true before the runtime waits for the handlers still running; the shutdown hooks (`on_shutdown`) run after that wait
- `params.yield_slot()` gives the execution slot back while the call waits for something that is not an engine answer; dropping the guard takes it back. `params.caller()` is the origin address of the intention as the engine delivered it

Run validation with `cargo test` and `cargo clippy --all-targets` from `lib/`. The engine runs this runtime against itself in `engine/execution/engine_n6_execution_rust_test.go` (skipped without `cargo`).

## Shared mechanisms

Wrapper.md §14.1 describes the mechanisms the runtimes share; in Rust:

- `let _section = params.critical(&["key", ...]);` holds the lock of every key for its scope (sorted, a wait gives the execution slot back)
- `params.store(context)` returns the `MatterClient` of a context ("" for the capacity's own): `read`, `read_text`, `read_many`, `read_lines`, `stat`, `exists`, `objective`, `create`, `write(id, content, Some(revision))`, `append_lines`, `delete`, `update(id, compute)`, `in_context`; after `BRIQUE_CAS_ATTEMPTS` lost races `update` fails with the typed conflict `concurrency_failure` (`is_concurrency_exhausted`), as in every runtime
- `runtime.scheduler()` gives the `Scheduler`, whose `stats()` is a snapshot of the execution slots

## Placement and transit

`params.value(name)` resolves inline values, wrapper-local `@object`, shared-filesystem `@file` and transient cross-instance `@matter`, once, and memoizes the result; `params.bytes(name)` reads a binary value, which no JSON value holds. `params.string(name)` resolves a reference too. The references nobody consumed are released when the `Params` is dropped. Semantic Matters remain explicit and are never read: `params.matter(name)` returns a `MatterRef` for an incoming semantic Matter (`intention.matters`, delivered under its `repr`, or its `id` when `repr` is missing) or for a parameter or result field holding exactly the wire form `{"context","id"[,"mode"]}`, and fails with a `TransitError` of reason `not_found` or `type_mismatch`; `params.matters(name)` returns the ordered list of the Matters bound under one name. `MatterRef` serializes to the wire form, so a handler returns a Matter by putting it in its result. A `MatterRef` nested in a structured value is data (Wrapper.md §10.1).

`params.call(&Address::user(context, cap), args)` emits each value argument according to the destination and routes the call through the engine; `call_with` takes a `CallOptions` (inactivity budget, busy attempts). The arguments are typed: `Args::new().arg("text", value).arg("blob", bytes).arg("source", matter_ref).arg("prompts", vec_of_matter_refs)`, or a JSON object of values. A `MatterRef`, or a `Vec<MatterRef>`, goes to `intention.matters` with the argument's name as `repr`; a list mixing Matters and other values cannot be written. When the call fails, what it posted is released; after a `Timeout` it is not, since the callee may still take it. The result is a `Params` whose unconsumed references are released when it is dropped. `params.emit(value, &target)` exposes the same selection when emission and calling are separated; a reference it returned travels as it is. The runtime creates transient Matters in the destination, uploads through the HTTP or HTTPS lease, verifies `brique.transient`, revision and size at consumption, then guarded-deletes them. Rust calls stay engine-routed; the Python-only optimization is direct in-process execution, not parameter transit.
