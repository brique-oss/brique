use brique_wrapper::{json, Map, Value};

use crate::substrate::{memory, errors::Res, port::Port};

pub const CAP: &str = "memory.document.compose";

// <brique:import name="/root/agentic/memory/memory.candidate.validate" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="memory.document.compose">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let candidate = memory::check_candidate(params.get("candidate").unwrap_or(&Value::Null))?;
    // <brique:section id="#fingerprint">
    let fingerprint = memory::candidate_hash(&candidate);
    // <brique:section id="#canonical_associations">
    // <brique:section id="#canonical_relations">
    // <brique:section id="#descriptor">
    let descriptor = memory::descriptor(&candidate, &fingerprint, memory::PENDING);
    // <brique:section id="#substance">
    let content = memory::substance(&candidate);
    Ok(Map::from_iter([("candidate_hash".into(), json!(fingerprint)), ("descriptor".into(), descriptor), ("substance".into(), content)]))
}
// </brique:capacity>
