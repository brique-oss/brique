use brique_wrapper::{json, Map, Value};
use crate::pilot_activate::{Ctx, owned_context};
use crate::substrate::errors::Res;
use crate::substrate::journal::{append_trace, trace};
use crate::substrate::port::Port;
use crate::substrate::py;

pub const CAP: &str = "memory.evocation.record";

// <brique:capacity name="memory.evocation.record">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let ctx = owned_context(port, params)?;
    record(&ctx, params.get("perceived").filter(|p| !p.is_null()))?;
    Ok(Map::new())
}
// </brique:capacity>

pub(crate) fn record(ctx: &Ctx, perceived: Option<&Value>) -> Res<()> {
    let Some(perceived) = perceived else { return Ok(()) };
    if perceived.get("failed").is_some() {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "memory_perception_failed", "reason": perceived["failed"], "message": perceived["message"]}))?;
    } else if py::truthy(perceived.get("memories")) {
        append_trace(ctx.port, &ctx.cid, "memory_evocation", perceived.clone(), None, None, None, Some("agentic_core"))?;
    } else {
        trace(ctx.port, &ctx.cid, "event", json!({"event": "memory_perceived", "through_seq": perceived["through_seq"]}))?;
    }
    Ok(())
}
