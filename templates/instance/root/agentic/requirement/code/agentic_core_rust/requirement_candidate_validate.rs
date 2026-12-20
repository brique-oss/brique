use brique_wrapper::{Map, Value};

use crate::substrate::{requirement, errors::Res, port::Port};

pub const CAP: &str = "requirement.candidate.validate";

// <brique:capacity name="requirement.candidate.validate">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let candidate = requirement::check_candidate(params.get("candidate").unwrap_or(&Value::Null))?;
    Ok(Map::from_iter([("candidate".into(), candidate)]))
}
// </brique:capacity>
