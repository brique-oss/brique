use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::pilot_activate::{Ctx, owned_context, VOCABULARY_QUERY, status_of};
use crate::substrate::errors::Res;
use crate::substrate::journal::trace;
use crate::substrate::port::Port;
use crate::substrate::{remote, py};

pub const CAP: &str = "vocabulary.collect";

// <brique:capacity name="vocabulary.collect">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let mut ctx = owned_context(port, params)?;
    collect(&mut ctx)?;
    let instances = ctx.cognitive_instances.map(|(connected, not_connected)| json!({"connected": connected, "not_connected": not_connected}));
    Ok(obj(json!({"vocabulary": ctx.cognitive_vocabulary, "unavailable": ctx.cognitive_unavailable, "message": ctx.cognitive_message, "instances": instances})))
}
// </brique:capacity>

pub(crate) fn collect(ctx: &mut Ctx) -> Res<()> {
    let instances = if ctx.capacity_ref.is_none() { remote::addresses(Some(&ctx.pilot)) } else { Vec::new() };
    if !instances.is_empty() {
        // remote_instances: one merged vocabulary over every instance, with who answered
        let params = json!({"axis": "objective", "path": "cognition"});
        let mut all = vec![remote::LOCAL.to_string()];
        all.extend(instances);
        let answers = remote::ask_all(ctx.port, VOCABULARY_QUERY, &params, "reflexive", &all, remote::timeout_of(Some(&ctx.pilot)), None);
        // <brique:section id="#merge_vocabulary">
        let response = remote::discovery_response(VOCABULARY_QUERY, &params, &answers);
        let (connected, not_connected) = remote::connection(&answers);
        ctx.cognitive_instances = Some((connected, not_connected.clone()));
        if status_of(&response) == Some("ok") {
            ctx.cognitive_vocabulary = Some(response["payload"]["vocabulary"].clone());
            return Ok(());
        }
        ctx.cognitive_unavailable = Some("unavailable".into());
        ctx.cognitive_message = Some(py::str_of(&response["error"]["message"]));
        trace(ctx.port, &ctx.cid, "event", json!({"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable,
            "message": ctx.cognitive_message, "not_connected": not_connected}))?;
        return Ok(());
    }
    match ctx.port.call_capacity(VOCABULARY_QUERY, &json!({"axis": "objective", "path": "cognition"}), "reflexive", None) {
        Ok(out) => {
            ctx.cognitive_vocabulary = Some(out.get("vocabulary").filter(|v| v.is_object()).cloned().unwrap_or(json!({})));
            return Ok(());
        }
        // the branch does not exist: to a wrapper the engine says every absence the same way, without its reason (a refusal is unauthorized)
        Err(f) if f.is("NotFound") => {
            ctx.cognitive_vocabulary = Some(json!({}));
            return Ok(());
        }
        Err(f) if f.is_agentic() => {
            ctx.cognitive_unavailable = Some(f.reason.clone());
            ctx.cognitive_message = Some(f.message.clone());
        }
        Err(f) => return Err(f),
    }
    trace(ctx.port, &ctx.cid, "event", json!({"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable, "message": ctx.cognitive_message}))?;
    Ok(())
}
