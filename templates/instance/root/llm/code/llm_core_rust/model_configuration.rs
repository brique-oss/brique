/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::sync::OnceLock;

use brique_wrapper::{json, CallError, MatterClient, Params, Runtime};
use serde_json::{Map, Value};

const LEVELS: [&str; 3] = ["fast", "standard", "deep"];
const MATTER_ID: &str = "model_configuration";

pub type Snapshot = OnceLock<Result<Configuration, CallError>>;

pub struct Configuration {
    provider: String,
    level: String,
    providers: Map<String, Value>,
    revision: i64,
}

pub(crate) fn problem(message: &str, reason: &str, details: &[(&str, &str)]) -> CallError {
    let mut fields = Map::new();
    fields.insert("reason".into(), json!(reason));
    fields.extend(details.iter().map(|(key, value)| ((*key).into(), json!(value))));
    CallError::new("configuration", message, fields)
}

pub(crate) fn invalid(message: &str) -> CallError {
    problem(message, "invalid_model_selection", &[])
}

fn text(value: &Value) -> Option<&str> {
    value.as_str().filter(|value| !value.is_empty() && *value == value.trim())
}

fn validate(mut content: Map<String, Value>, revision: i64) -> Result<Configuration, CallError> {
    if content.is_empty() {
        return Err(problem("Configure a provider and a default model in Models", "model_configuration_missing", &[]));
    }
    if content.keys().any(|key| !matches!(key.as_str(), "default_provider" | "default_level" | "providers")) {
        return Err(problem("Invalid model configuration", MATTER_ID, &[]));
    }
    let default_error = || problem("Invalid default provider, level or providers map", MATTER_ID, &[]);
    let provider = content.remove("default_provider").and_then(|value| text(&value).map(str::to_owned)).ok_or_else(default_error)?;
    let level = match content.remove("default_level") {
        None => "fast".into(),
        Some(Value::String(level)) => level,
        Some(_) => return Err(default_error()),
    };
    let Some(Value::Object(providers)) = content.remove("providers") else { return Err(default_error()) };
    if !LEVELS.contains(&level.as_str()) || !content.is_empty() {
        return Err(default_error());
    }
    let no_levels = Map::new();
    for (name, entry) in &providers {
        // As in Python: a provider is an object of `levels` and `connection`; a null connection is none, and a provider
        // with a connection may have no levels (X4-07).
        let Some(fields) = entry.as_object().filter(|fields| {
            crate::provider_sdk::valid_provider(name) && fields.keys().all(|key| matches!(key.as_str(), "levels" | "connection"))
        }) else {
            return Err(problem("Invalid configured provider", MATTER_ID, &[("provider", name)]));
        };
        let connection = fields.get("connection").filter(|connection| !connection.is_null());
        if let Some(connection) = connection {
            crate::provider_sdk::Connection::parse(connection)?;
        }
        let mappings = match fields.get("levels") {
            None => Some(&no_levels),
            Some(levels) => levels.as_object(),
        };
        let Some(mappings) = mappings.filter(|mappings| connection.is_some() || !mappings.is_empty()) else {
            return Err(problem("Provider must configure at least one level", MATTER_ID, &[("provider", name)]));
        };
        for (key, route) in mappings {
            let valid = LEVELS.contains(&key.as_str())
                && route.get("model").and_then(text).is_some()
                && route.get("effort").is_none_or(|effort| text(effort).is_some())
                && route.as_object().is_some_and(|route| route.keys().all(|field| matches!(field.as_str(), "model" | "effort")));
            if !valid {
                return Err(problem("Invalid model level mapping", MATTER_ID, &[("provider", name), ("level", key)]));
            }
        }
    }
    let config = Configuration { provider, level, providers, revision };
    if config.route(&config.provider, &config.level).is_none() {
        return Err(problem(
            "Default provider has no mapping for the default level",
            MATTER_ID,
            &[("provider", &config.provider), ("level", &config.level)],
        ));
    }
    Ok(config)
}

fn load(runtime: &Runtime) -> Result<Configuration, CallError> {
    // The engine routes the reply by the origin Capacity's actual binding.
    let origin = ["infer.resolve", "infer.request", "infer.configured", "tokens.count"].into_iter().find(|capacity| {
        std::fs::read(runtime.ctx_dir().join("capacity").join(format!("{capacity}.json")))
            .ok().and_then(|bytes| serde_json::from_slice::<Value>(&bytes).ok())
            .is_some_and(|descriptor| descriptor["brique"]["wrapper"].as_str() == Some(runtime.wrapper_name()))
    }).ok_or_else(|| problem("No inference Capacity is bound to this wrapper", MATTER_ID, &[]))?;
    let view = MatterClient::own(runtime, runtime.ctx_id(), "", origin).read(MATTER_ID).map_err(|error| {
        let cause =
            error
                .downcast_ref::<CallError>()
                .map(|error| if error.reason().is_empty() { error.code.as_str() } else { error.reason() });
        problem("Cannot read model_configuration", MATTER_ID, &[("cause", cause.unwrap_or("matter_read_failed"))])
    })?;
    if view.revision <= 0 {
        return Err(problem("Cannot read a committed model configuration", MATTER_ID, &[]));
    }
    validate(view.content, view.revision)
}

pub fn start(runtime: &Runtime, snapshot: &Snapshot) {
    snapshot.get_or_init(|| load(runtime));
}

impl Configuration {
    pub fn connection(&self, provider: &str) -> Option<&Value> {
        self.providers.get(provider)?.get("connection").filter(|connection| !connection.is_null())
    }

    fn route(&self, provider: &str, level: &str) -> Option<&Map<String, Value>> {
        self.providers.get(provider)?.get("levels")?.get(level)?.as_object()
    }

    fn select(&self, provider: Option<&Value>, level: Option<&Value>) -> Result<Map<String, Value>, CallError> {
        let provider = provider.filter(|provider| !provider.is_null());
        let level = level.filter(|level| !level.is_null());
        let provider = match provider {
            None => self.provider.as_str(),
            Some(provider) if level.is_some() => {
                text(provider).ok_or_else(|| invalid("A configured provider selection requires an explicit level"))?
            }
            Some(_) => return Err(invalid("A configured provider selection requires an explicit level")),
        };
        let level = level
            .map_or(Some(self.level.as_str()), text)
            .filter(|level| LEVELS.contains(level))
            .ok_or_else(|| problem("Unsupported inference level", "invalid_model_selection", &[("provider", provider)]))?;
        let mapped = self.route(provider, level).ok_or_else(|| {
            problem(
                "Provider has no mapping for the requested level",
                "model_level_unavailable",
                &[("provider", provider), ("level", level)],
            )
        })?;
        // the order of Python's answer: provider, model, effort, level, configuration_revision, protocol
        let mut route = Map::from_iter([("provider".into(), json!(provider))]);
        route.extend(mapped.iter().map(|(key, value)| (key.clone(), value.clone())));
        route.insert("level".into(), json!(level));
        route.insert("configuration_revision".into(), json!(self.revision));
        if let Some(protocol) = self.connection(provider).and_then(|connection| connection.get("protocol")) {
            route.insert("protocol".into(), protocol.clone());
        }
        Ok(route)
    }
}

pub fn connection<'a>(params: &Params, snapshot: &'a Snapshot, provider: &str) -> Result<&'a Value, CallError> {
    let _slot = params.yield_slot();
    let config = snapshot.get_or_init(|| load(params.runtime())).as_ref().map_err(Clone::clone)?;
    config.connection(provider).ok_or_else(|| {
        problem("Configure the provider connection in model_configuration", "missing_connection", &[("provider", provider)])
    })
}

pub(crate) fn select(params: &Params, snapshot: &Snapshot) -> Result<Map<String, Value>, CallError> {
    let _slot = params.yield_slot();
    let config = snapshot.get_or_init(|| load(params.runtime())).as_ref().map_err(Clone::clone)?;
    config.select(params.get("provider"), params.get("level"))
}



#[cfg(test)]
mod tests {
    // The same cases as code/llm_core_python/tests/test_model_configuration.py.
    use super::validate;
    use brique_wrapper::{json, Value};

    fn base() -> Value {
        json!({"default_provider": "anthropic", "providers": {"anthropic": {"levels": {"fast": {"model": "claude-haiku-4-5"}}}}})
    }

    #[test]
    fn a_shared_configuration_is_accepted() {
        let config = validate(base().as_object().unwrap().clone(), 1).unwrap();
        assert_eq!((config.provider.as_str(), config.level.as_str()), ("anthropic", "fast"));
        assert_eq!(config.route("anthropic", "fast").unwrap()["model"], "claude-haiku-4-5");
    }

    #[test]
    fn a_per_wrapper_variant_is_refused() {
        let mut content = base().as_object().unwrap().clone();
        content.insert("overrides".into(), json!({"rust": {"default_level": "deep"}}));
        assert!(validate(content, 1).is_err());
    }
}
