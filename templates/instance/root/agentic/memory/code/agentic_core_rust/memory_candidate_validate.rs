use brique_wrapper::{Map, Value};

use crate::substrate::{memory, errors::Res, port::Port};

pub const CAP: &str = "memory.candidate.validate";

// <brique:capacity name="memory.candidate.validate">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let candidate = memory::check_candidate(params.get("candidate").unwrap_or(&Value::Null))?;
    Ok(Map::from_iter([("candidate".into(), candidate)]))
}
// </brique:capacity>
