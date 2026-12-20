use brique_wrapper::{json, Map, Value};

use crate::substrate::{requirement, errors::Res, port::Port};

pub const CAP: &str = "requirement.document.compose";

// <brique:import name="/root/agentic/requirement/requirement.candidate.validate" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="requirement.document.compose">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let candidate = requirement::check_candidate(params.get("candidate").unwrap_or(&Value::Null))?;
    // <brique:section id="#fingerprint">
    let fingerprint = requirement::candidate_hash(&candidate);
    // <brique:section id="#canonical_associations">
    // <brique:section id="#descriptor">
    let descriptor = requirement::descriptor(&candidate, &fingerprint);
    // <brique:section id="#substance">
    let content = requirement::substance(&candidate);
    Ok(Map::from_iter([("candidate_hash".into(), json!(fingerprint)), ("descriptor".into(), descriptor), ("substance".into(), content)]))
}
// </brique:capacity>
