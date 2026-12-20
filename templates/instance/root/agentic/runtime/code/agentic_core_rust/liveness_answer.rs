/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! liveness.<wrapper>: is this run alive in this wrapper? Asked by the other wrapper of /root/agentic before it takes a continuity over as
//! an orphan (code/agentic_core_python/liveness_answer.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::ids::check_continuity_id;
use crate::substrate::liveness;
use crate::substrate::port::Port;

// <brique:capacity name="liveness.agentic_core_rust">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let Some(run_id) = params.get("run_id").and_then(Value::as_str).filter(|r| !r.is_empty()) else {
        return Err(invalid("run_id is required", Map::new()));
    };
    Ok(obj(json!({"continuity_id": cid, "run_id": run_id, "live": liveness::is_live(&cid, Some(run_id))})))
}
// </brique:capacity>
