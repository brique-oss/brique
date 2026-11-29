/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use brique_wrapper::{json, Address, BindingsFragment, OutboundParams, Params, PublicError, Runtime, Value, TYPE_USER};

fn env(name: &str) -> String {
    std::env::var(name).unwrap_or_default()
}

// <brique:capacity name="sandbox.rust.echo">
fn echo(params: &Params) -> brique_wrapper::HandlerResult {
    Ok(json!({ "echo": params.string("message"), "handled_by": "sandbox_rust.echo" }))
}
// </brique:capacity>

// <brique:capacity name="sandbox.rust.runtime.info">
fn runtime_info(_params: &Params) -> brique_wrapper::HandlerResult {
    let cwd = std::env::current_dir().map(|dir| dir.display().to_string()).unwrap_or_default();
    Ok(json!({
        "wrapper_name": env("BRIQUE_WRAPPER_NAME"),
        "ctx_id": env("BRIQUE_CTX_ID"),
        "ctx_dir": env("BRIQUE_CTX_DIR"),
        "wrapper_src_dir": env("BRIQUE_WRAPPER_SRC_DIR"),
        "wrapper_build_dir": env("BRIQUE_WRAPPER_BUILD_DIR"),
        "workdir_env": env("BRIQUE_WORKDIR"),
        "cwd": cwd,
    }))
}
// </brique:capacity>

// <brique:capacity name="sandbox.rust.call.cpp">
// <brique:import name="sandbox.cpp.echo" signature="capacity" description="the echo of the C++ wrapper" resolution="engine_external">
fn call_cpp(params: &Params) -> brique_wrapper::HandlerResult {
    params.notify_running()?;
    let mut message = params.string("message");
    if message.is_empty() {
        message = "hello-from-rust".into();
    }
    let payload = params.outbound().emit_and_wait(OutboundParams {
        to_context: params.runtime().ctx_id().to_string(),
        to_cap: "sandbox.cpp.echo".into(),
        to_type: TYPE_USER.into(),
        from_context: String::new(),
        from_cap: "sandbox.rust.call.cpp".into(),
        params: json!({ "message": message }).as_object().cloned().unwrap_or_default(),
        ..OutboundParams::default()
    })?;
    Ok(json!({ "ok": true, "remote_payload": Value::Object(payload) }))
}
// </brique:capacity>

// <brique:capacity name="sandbox.rust.send.cpp">
// <brique:import name="sandbox.cpp.echo" signature="capacity" description="the echo of the C++ wrapper" resolution="engine_external">
fn send_cpp(params: &Params) -> brique_wrapper::HandlerResult {
    // a message of the size asked for: above 64 KiB the runtime sends it as a transit reference the C++ wrapper resolves
    let size = params.int("size").unwrap_or(16).max(1) as usize;
    let message: String = "rust-transit-".chars().cycle().take(size).collect();
    let target = Address::user(params.runtime().ctx_id(), "sandbox.cpp.echo");
    // prepared first, to report the form the runtime picked; a reference already emitted travels as it is
    let wire = params.emit(json!(message), &target)?;
    let form = if wire.get("@file").is_some() {
        "file"
    } else if wire.get("@matter").is_some() {
        "matter"
    } else {
        "inline"
    };
    let result = params.call(&target, json!({ "message": wire }))?;
    let echo = result.value("echo")?;
    let echo = echo.as_str().unwrap_or_default();
    Ok(json!({ "sent": size, "received": echo.len(), "same": echo == message, "form": form }))
}
// </brique:capacity>

// <brique:capacity name="sandbox.rust.notes">
// Exercises the Matter client against the engine: a JSON Matter read, updated and written guarded, then a journal appended to
// guarded and read back; both are deleted at the end.
fn notes(params: &Params) -> brique_wrapper::HandlerResult {
    let store = params.store("");
    let suffix = params.string("suffix");
    let (note, journal) = (format!("rust_note_{suffix}"), format!("rust_journal_{suffix}"));
    let descriptor = |framing: &str| {
        json!({"brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "json", "substance_framing": framing},
               "objective": {"name": "rust note"}, "functional": {}, "subjective": {}})
    };
    let object = |value: Value| value.as_object().cloned().unwrap_or_default();

    store.create(&note, descriptor("bytes"), Some(&object(json!({"count": 0}))))?;
    let first = store.read(&note)?;
    for _ in 0..2 {
        store.update(&note, |content| {
            let count = content.get("count").and_then(Value::as_i64).unwrap_or(0) + 1;
            Ok((Some(object(json!({"count": count}))), count))
        })?;
    }
    let stale = store.write(&note, &object(json!({"count": -1})), Some(first.revision));
    let stale_refused = matches!(&stale, Err(err) if brique_wrapper::is_revision_mismatch(err.as_ref()));
    let count = store.read(&note)?.content.get("count").cloned().unwrap_or(Value::Null);

    store.create(&journal, descriptor("lines"), None)?;
    let line = |n: i64| object(json!({"n": n, "text": "<é & €>"}));
    let total = store.append_lines(&journal, &[line(1), line(2)], 0)?;
    let behind = store.append_lines(&journal, &[line(3)], 0);
    let behind_refused = matches!(&behind, Err(err) if brique_wrapper::is_line_count_mismatch(err.as_ref()));
    let lines = store.read_lines(&journal, 0, 10)?;
    let (_, stat_lines) = store.stat(&journal)?;

    let existed = store.exists(&note)?;
    store.delete(&note)?;
    store.delete(&journal)?;
    Ok(json!({
        "count": count,
        "stale_refused": stale_refused,
        "appended": total,
        "behind_refused": behind_refused,
        "lines": lines.lines,
        "stat_lines": stat_lines,
        "existed": existed,
        "exists_after_delete": store.exists(&note)?,
    }))
}
// </brique:capacity>

// <brique:capacity name="sandbox.rust.refuse">
fn refuse(_params: &Params) -> brique_wrapper::HandlerResult {
    Err(PublicError::new("invalid", "refused on purpose", "sandbox_refusal").into())
}
// </brique:capacity>

pub fn build_bindings(_runtime: &Runtime) -> BindingsFragment {
    BindingsFragment::new()
        .capacity("", "sandbox.rust.echo", echo)
        .capacity("", "sandbox.rust.runtime.info", runtime_info)
        .capacity("", "sandbox.rust.call.cpp", call_cpp)
        .capacity("", "sandbox.rust.send.cpp", send_cpp)
        .capacity("", "sandbox.rust.notes", notes)
        .capacity("", "sandbox.rust.refuse", refuse)
}
