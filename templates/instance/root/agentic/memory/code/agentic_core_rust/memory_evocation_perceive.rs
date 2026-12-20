use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::pilot_activate::{Ctx, owned_context};
use crate::substrate::{continuity_store, evocation};
use crate::substrate::errors::Res;
use crate::substrate::port::Port;

pub const CAP: &str = "memory.evocation.perceive";

// <brique:import name="/root/agentic/memory/memory.perceive" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="memory.evocation.perceive">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let ctx = owned_context(port, params)?;
    Ok(obj(json!({"perceived": perceive(&ctx)?})))
}
// </brique:capacity>

pub(crate) fn perceive(ctx: &Ctx) -> Res<Option<Value>> {
    let Some(config) = evocation::settings(&ctx.pilot) else { return Ok(None) };
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    // <brique:section id="#capture">
    // <brique:section id="#marker">
    let (through, lines, thread) = {
        let j = continuity_store::lock(&journal);
        let lines: Vec<Value> = j.thread().iter().filter(|m| m.get("seq").and_then(Value::as_i64).unwrap_or(0) > j.memory_seq).cloned().collect();
        (j.line_count, lines, j.thread().to_vec())
    };
    // Sub-section entry points are in substrate/evocation.rs.
    match evocation::perceive(ctx.port, &config, &lines, &thread, through) {
        Err(f) if f.is_agentic() => Ok(Some(json!({"failed": f.reason, "message": f.message}))),
        other => other,
    }
}
