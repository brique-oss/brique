/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The wrapper process coordinator: load the bindings, connect, announce `wrapper_ready`, serve until `wrapper_stop`.

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, OnceLock};

use serde_json::{json, Map};

use crate::correlator::Correlator;
use crate::matters::MatterManager;
use crate::registry::Registry;
use crate::transit::TransitService;
use crate::transport::{resolve_wrapper_url, Transport};
use crate::{
    settings, Address, BindingsFragment, Correlation, Envelope, Error, Intention, Outbound, Scheduler, CAP_WRAPPER_READY,
    TYPE_EXECUTION,
};

/// Where a runtime finds the engine. [`Runtime::new`] reads it from the environment the engine gives a wrapper.
#[derive(Clone, Debug, Default)]
pub struct RuntimeConfig {
    /// `BRIQUE_CTX_DIR`: the absolute directory of the boundary context.
    pub ctx_dir: PathBuf,
    /// `BRIQUE_CTX_ID`: the absolute context path of the boundary context.
    pub ctx_id: String,
    /// `BRIQUE_WRAPPER_NAME`.
    pub wrapper_name: String,
    /// The WebSocket URL, when it is not resolved from `context.json`.
    pub url: Option<String>,
}

pub(crate) struct Shared {
    pub config: RuntimeConfig,
    pub transport: Transport,
    pub correlator: Correlator,
    pub registry: OnceLock<Registry>,
    pub scheduler: OnceLock<Scheduler>,
    pub transit: OnceLock<TransitService>,
    pub matters: MatterManager,
    pub stopping: AtomicBool,
    pub cancelled: AtomicBool,
}

/// The wrapper runtime. It is a cheap handle: clones share the same process state, so a binding may keep one.
#[derive(Clone)]
pub struct Runtime {
    pub(crate) shared: Arc<Shared>,
}

impl Default for Runtime {
    fn default() -> Self {
        Self::new()
    }
}

impl Runtime {
    /// A runtime configured from `BRIQUE_CTX_DIR`, `BRIQUE_CTX_ID` and `BRIQUE_WRAPPER_NAME`.
    pub fn new() -> Runtime {
        let var = |name: &str| std::env::var(name).unwrap_or_default().trim().to_string();
        Runtime::with_config(RuntimeConfig {
            ctx_dir: PathBuf::from(var("BRIQUE_CTX_DIR")),
            ctx_id: var("BRIQUE_CTX_ID"),
            wrapper_name: var("BRIQUE_WRAPPER_NAME"),
            url: None,
        })
    }

    pub fn with_config(config: RuntimeConfig) -> Runtime {
        Runtime {
            shared: Arc::new(Shared {
                config,
                transport: Transport::default(),
                correlator: Correlator::default(),
                registry: OnceLock::new(),
                scheduler: OnceLock::new(),
                transit: OnceLock::new(),
                matters: MatterManager::default(),
                stopping: AtomicBool::new(false),
                cancelled: AtomicBool::new(false),
            }),
        }
    }

    /// Gives the runtime its scheduler before `run`, in place of the one the settings describe (the tests' small limits).
    #[cfg(test)]
    pub(crate) fn preset_scheduler(&self, scheduler: Scheduler) {
        let _ = self.shared.scheduler.set(scheduler);
    }

    /// Loads bindings without running (the transit tests).
    #[cfg(test)]
    pub(crate) fn preset_registry(&self, fragment: BindingsFragment) {
        let mut registry = Registry::default();
        registry.load(fragment).expect("test bindings");
        let _ = self.shared.registry.set(registry);
    }

    pub fn wrapper_name(&self) -> &str {
        &self.shared.config.wrapper_name
    }

    /// The absolute context path of the boundary context.
    pub fn ctx_id(&self) -> &str {
        &self.shared.config.ctx_id
    }

    /// The absolute directory of the boundary context.
    pub fn ctx_dir(&self) -> &Path {
        &self.shared.config.ctx_dir
    }

    /// The bounded execution of the wrapper (`stats()` for a diagnostic or a metric); `None` before `run`.
    pub fn scheduler(&self) -> Option<Scheduler> {
        self.shared.scheduler.get().cloned()
    }

    /// The outbound API for independent local work that is not derived from a capacity call. Capacity code uses
    /// [`crate::Params::outbound`], which keeps the delegation and the correlation of the call it serves.
    pub fn outbound(&self) -> Outbound {
        Outbound::unscoped(self.clone())
    }

    /// True once the wrapper stopped receiving (a stop or a lost connection): a handler that waits on long external work
    /// watches it so that it can end before the engine's stop timeout forces the process down.
    pub fn is_cancelled(&self) -> bool {
        self.shared.cancelled.load(Ordering::SeqCst)
    }

    /// The transit service, created at start (before the bindings are served).
    pub(crate) fn transit(&self) -> Result<&TransitService, Error> {
        if let Some(transit) = self.shared.transit.get() {
            return Ok(transit);
        }
        let config = &self.shared.config;
        if !config.ctx_dir.is_absolute() {
            return Err("transit needs an absolute BRIQUE_CTX_DIR".into());
        }
        let service = TransitService::new(&config.ctx_dir, &config.ctx_id, &config.wrapper_name)
            .map_err(|err| format!("initialize transit: {err}"))?;
        let _ = self.shared.transit.set(service);
        Ok(self.shared.transit.get().expect("set just above"))
    }

    pub(crate) fn registry(&self) -> &Registry {
        self.shared.registry.get().expect("bindings are loaded before any message is served")
    }

    pub(crate) fn log(&self, message: &str) {
        eprintln!("{} [wrapper:{}] {message}", crate::ids::utc_now(), self.shared.config.wrapper_name);
    }

    pub(crate) fn request_stop(&self) {
        self.shared.stopping.store(true, Ordering::SeqCst);
        self.shared.transport.close();
    }

    fn validate(&self) -> Result<(), Error> {
        let config = &self.shared.config;
        if config.ctx_dir.as_os_str().is_empty() {
            return Err("BRIQUE_CTX_DIR is not set".into());
        }
        if !config.ctx_dir.is_absolute() {
            return Err("BRIQUE_CTX_DIR must be an absolute path".into());
        }
        if !config.ctx_id.starts_with('/') {
            return Err("BRIQUE_CTX_ID must be a non-empty absolute context path".into());
        }
        if config.wrapper_name.is_empty() {
            return Err("BRIQUE_WRAPPER_NAME is not set".into());
        }
        Ok(())
    }

    /// Loads the bindings, connects to the boundary context, announces `wrapper_ready` and serves until `wrapper_stop` or until
    /// the connection closes. Then: the cancel hooks run, [`Runtime::is_cancelled`] turns true, the runtime waits for the
    /// handlers still running, and the shutdown hooks run.
    pub fn run(&self, build_bindings: impl FnOnce(&Runtime) -> BindingsFragment) -> Result<(), Error> {
        self.run_inner(build_bindings, None::<fn(&Runtime)>)
    }

    /// Runs one startup task with the wrapper's own authority after connecting and announcing readiness.
    /// The receive loop stays available for replies to calls made by the task.
    pub fn run_with_startup(
        &self,
        build_bindings: impl FnOnce(&Runtime) -> BindingsFragment,
        startup: impl FnOnce(&Runtime) + Send,
    ) -> Result<(), Error> {
        self.run_inner(build_bindings, Some(startup))
    }

    fn run_inner(
        &self,
        build_bindings: impl FnOnce(&Runtime) -> BindingsFragment,
        startup: Option<impl FnOnce(&Runtime) + Send>,
    ) -> Result<(), Error> {
        self.validate()?;
        let config = &self.shared.config;
        let url = match &config.url {
            Some(url) => url.clone(),
            None => {
                resolve_wrapper_url(&config.ctx_dir, &config.wrapper_name).map_err(|err| format!("resolve wrapper url: {err}"))?
            }
        };
        let max_concurrency = settings::strict_setting("BRIQUE_MAX_CONCURRENCY")?;
        let queue_limit = settings::strict_setting("BRIQUE_QUEUE_LIMIT")?;
        let scheduler = match self.shared.scheduler.get() {
            Some(preset) => preset.clone(),
            None => {
                let scheduler = Scheduler::new(max_concurrency as usize, queue_limit as usize)?;
                let _ = self.shared.scheduler.set(scheduler.clone());
                scheduler
            }
        };

        let fragment = build_bindings(self);
        let mut registry = Registry::default();
        registry.load(fragment).map_err(|err| format!("load bindings: {err}"))?;
        if self.shared.registry.set(registry).is_err() {
            return Err("the runtime is already running".into());
        }
        self.transit()?;

        self.shared.transport.connect(&url)?;
        let changed = settings::settings_not_default();
        if !changed.is_empty() {
            self.log(&format!("event=settings_not_default values={changed:?}"));
        }
        let _dump = crate::diagnostic::install(self.clone());

        self.shared.transport.send(&self.wrapper_ready(), "").map_err(|err| format!("wrapper_ready send: {err}"))?;
        let received = std::thread::scope(|scope| {
            if let Some(startup) = startup {
                scope.spawn(move || startup(self));
            }
            let received = self.shared.transport.receive_loop(|raw| crate::router::route(self, &raw));
            self.shared.transport.close();
            self.registry().run_cancel();
            self.shared.cancelled.store(true, Ordering::SeqCst);
            // Cancel pending calls before joining the startup task and the handlers.
            self.shared.correlator.cancel_all("wrapper stopped");
            received
        });
        scheduler.close();
        self.registry().run_shutdown();
        self.shared.correlator.cancel_all("wrapper stopped");
        match received {
            Err(err) if !self.shared.stopping.load(Ordering::SeqCst) => Err(err.into()),
            _ => Ok(()),
        }
    }

    fn wrapper_ready(&self) -> Envelope {
        let name = &self.shared.config.wrapper_name;
        let mut identity = Map::new();
        identity.insert("id".into(), json!(name));
        identity.insert("kind".into(), json!("wrapper"));
        let mut params = Map::new();
        params.insert("wrapper".into(), json!(name));
        Envelope::intention(Intention {
            intention_id: crate::ids::new_id(),
            await_response: false,
            to: Address::new(self.shared.config.ctx_id.clone(), CAP_WRAPPER_READY, TYPE_EXECUTION),
            from: Address::new("", "", TYPE_EXECUTION),
            identity,
            params,
            matters: Vec::new(),
            correlation: Correlation::default(),
        })
    }
}
