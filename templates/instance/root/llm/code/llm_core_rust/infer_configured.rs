/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use brique_wrapper::{json, Address, HandlerResult, Params};
use serde_json::{Map, Value};
use crate::model_configuration::{invalid, problem, select, Snapshot};

// <brique:capacity name="infer.configured">
// <brique:section id="#root">
pub fn infer_configured(params: &Params, snapshot: &Snapshot) -> HandlerResult {
    let Value::Object(mut request) = params.value("request")? else { return Err(invalid("request must be an object").into()) };
    let mut requirements = match request.remove("requirements") {
        None => Map::new(),
        Some(Value::Object(requirements)) => requirements,
        Some(_) => return Err(invalid("request requirements must be an object").into()),
    };
    if request.get("model").into_iter().chain(requirements.get("model")).any(|value| !value.is_null()) {
        return Err(invalid("An explicit model requires the direct provider selection").into());
    }
    let route = select(params, snapshot)?;
    let provider = &route["provider"];
    if request.get("provider").into_iter().chain(requirements.get("provider")).any(|value| !value.is_null() && value != provider)
    {
        return Err(problem(
            "Requested provider conflicts with the configured provider",
            "invalid_model_selection",
            &[("provider", provider.as_str().unwrap_or_default())],
        )
        .into());
    }
    for field in ["provider", "model"] {
        requirements.insert(field.into(), route[field].clone());
        request.insert(field.into(), route[field].clone());
    }
    requirements.remove("reasoning");
    if let Some(effort) = route.get("effort") {
        requirements.insert("reasoning".into(), effort.clone());
    }
    request.insert("requirements".into(), Value::Object(requirements));
    let _keepalive = params.keepalive();
    let result =
        params.call(&Address::user(params.runtime().ctx_id(), "infer"), json!({"provider": provider, "request": request}))?;
    Ok(json!({"response": result.value("response")?}))
}
// </brique:capacity>
