/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The static binding table (Wrapper.md §8): (context relative to the wrapper root, Brique name) → live Rust code.

use std::collections::HashMap;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::sync::{Arc, Mutex};

use serde_json::Value;

use crate::{Error, HandlerResult, Params};

pub(crate) type Handler = Arc<dyn Fn(&Params) -> HandlerResult + Send + Sync>;
/// Reads a wrapper-owned Matter. A string is served as its raw bytes, any other value as its JSON text.
pub type MatterReadFn = Arc<dyn Fn() -> Result<Value, Error> + Send + Sync>;
/// Writes a wrapper-owned Matter.
pub type MatterWriteFn = Arc<dyn Fn(Value) -> Result<(), Error> + Send + Sync>;
type Hook = Box<dyn Fn() + Send + Sync>;

/// Maps a (context, name) pair to a live handler.
///
/// A capacity runs its calls in parallel, as many at once as the wrapper's concurrency allows. `serial` makes it run one call at
/// a time, in arrival order; use it for a capacity that cannot run two calls at once and never waits on another call of itself.
#[derive(Clone)]
pub struct CapacityBinding {
    pub context: String,
    pub name: String,
    pub(crate) handler: Handler,
    pub serial: bool,
}

impl CapacityBinding {
    pub fn new(
        context: impl Into<String>,
        name: impl Into<String>,
        handler: impl Fn(&Params) -> HandlerResult + Send + Sync + 'static,
    ) -> Self {
        CapacityBinding { context: context.into(), name: name.into(), handler: Arc::new(handler), serial: false }
    }

    /// Runs one call at a time, in arrival order.
    pub fn serial(mut self) -> Self {
        self.serial = true;
        self
    }
}

/// Maps a (context, name) pair to read and write accessors of a wrapper-owned Matter (`substance_mode=wrapper`, Wrapper.md §10).
/// With `notify_on_write`, a write notifies the subscribers of the Matter once it is committed.
pub struct MatterBinding {
    pub context: String,
    pub name: String,
    pub read: Option<MatterReadFn>,
    pub write: Option<MatterWriteFn>,
    pub notify_on_write: bool,
    pub(crate) lock: Mutex<()>,
}

impl MatterBinding {
    pub fn new(context: impl Into<String>, name: impl Into<String>) -> Self {
        MatterBinding {
            context: context.into(),
            name: name.into(),
            read: None,
            write: None,
            notify_on_write: false,
            lock: Mutex::new(()),
        }
    }

    pub fn read(mut self, read: impl Fn() -> Result<Value, Error> + Send + Sync + 'static) -> Self {
        self.read = Some(Arc::new(read));
        self
    }

    pub fn write(mut self, write: impl Fn(Value) -> Result<(), Error> + Send + Sync + 'static) -> Self {
        self.write = Some(Arc::new(write));
        self
    }

    pub fn notify_on_write(mut self) -> Self {
        self.notify_on_write = true;
        self
    }
}

/// The static binding table returned by `build_bindings`.
#[derive(Default)]
pub struct BindingsFragment {
    pub capacities: Vec<CapacityBinding>,
    pub matters: Vec<MatterBinding>,
    /// Run after the handlers still running have returned.
    pub shutdown: Vec<Box<dyn Fn() + Send + Sync>>,
    /// Run when the wrapper stops receiving, before it waits for the handlers still running, so that hosted code can cancel long
    /// external work.
    pub cancel: Vec<Box<dyn Fn() + Send + Sync>>,
}

impl BindingsFragment {
    pub fn new() -> Self {
        Self::default()
    }

    /// Adds a capacity whose calls run in parallel.
    pub fn capacity(
        mut self,
        context: impl Into<String>,
        name: impl Into<String>,
        handler: impl Fn(&Params) -> HandlerResult + Send + Sync + 'static,
    ) -> Self {
        self.capacities.push(CapacityBinding::new(context, name, handler));
        self
    }

    /// Adds a capacity that runs one call at a time, in arrival order.
    pub fn serial_capacity(
        mut self,
        context: impl Into<String>,
        name: impl Into<String>,
        handler: impl Fn(&Params) -> HandlerResult + Send + Sync + 'static,
    ) -> Self {
        self.capacities.push(CapacityBinding::new(context, name, handler).serial());
        self
    }

    pub fn binding(mut self, binding: CapacityBinding) -> Self {
        self.capacities.push(binding);
        self
    }

    pub fn matter(mut self, binding: MatterBinding) -> Self {
        self.matters.push(binding);
        self
    }

    pub fn on_shutdown(mut self, hook: impl Fn() + Send + Sync + 'static) -> Self {
        self.shutdown.push(Box::new(hook));
        self
    }

    pub fn on_cancel(mut self, hook: impl Fn() + Send + Sync + 'static) -> Self {
        self.cancel.push(Box::new(hook));
        self
    }
}

#[derive(Default)]
pub(crate) struct Registry {
    capacities: HashMap<(String, String), CapacityBinding>,
    matters: HashMap<(String, String), Arc<MatterBinding>>,
    shutdown: Vec<Hook>,
    cancel: Vec<Hook>,
}

impl Registry {
    pub fn load(&mut self, fragment: BindingsFragment) -> Result<(), String> {
        for (index, mut binding) in fragment.capacities.into_iter().enumerate() {
            binding.name = binding.name.trim().to_string();
            if binding.name.is_empty() {
                return Err(format!("invalid capacity binding at index {index}"));
            }
            let key = (normalize_context(&binding.context), binding.name.clone());
            if self.capacities.contains_key(&key) {
                return Err(format!("duplicate capacity binding ({:?}, {:?})", key.0, key.1));
            }
            self.capacities.insert(key, binding);
        }
        for (index, mut binding) in fragment.matters.into_iter().enumerate() {
            binding.name = binding.name.trim().to_string();
            if binding.name.is_empty() || (binding.read.is_none() && binding.write.is_none()) {
                return Err(format!("invalid matter binding at index {index}"));
            }
            let key = (normalize_context(&binding.context), binding.name.clone());
            if self.matters.contains_key(&key) {
                return Err(format!("duplicate matter binding ({:?}, {:?})", key.0, key.1));
            }
            self.matters.insert(key, Arc::new(binding));
        }
        self.shutdown.extend(fragment.shutdown);
        self.cancel.extend(fragment.cancel);
        Ok(())
    }

    pub fn capacity(&self, context: &str, name: &str) -> Option<&CapacityBinding> {
        self.capacities.get(&(normalize_context(context), name.to_string()))
    }

    pub fn matter(&self, context: &str, name: &str) -> Option<Arc<MatterBinding>> {
        self.matters.get(&(normalize_context(context), name.to_string())).cloned()
    }

    /// Runs the cancel hooks, each protected from the panic of another.
    pub fn run_cancel(&self) {
        for hook in &self.cancel {
            let _ = catch_unwind(AssertUnwindSafe(hook));
        }
    }

    pub fn run_shutdown(&self) {
        for hook in &self.shutdown {
            let _ = catch_unwind(AssertUnwindSafe(hook));
        }
    }
}

/// A context relative to the wrapper root, without the slashes at both ends.
pub(crate) fn normalize_context(context: &str) -> String {
    context.trim_matches('/').to_string()
}
