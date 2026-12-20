/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

//! The generic Rust wrapper runtime of Brique: the membrane between the engine and ordinary Rust code
//! (Wrapper.md). A wrapper declares its bindings in `build_bindings` and hands them to [`Runtime::run`]:
//!
//! ```no_run
//! use brique_wrapper::{json, BindingsFragment, Params, Runtime};
//!
//! fn build_bindings(_runtime: &Runtime) -> BindingsFragment {
//!     BindingsFragment::new().capacity("", "rust.echo", |params: &Params| {
//!         Ok(json!({ "echo": params.string("message") }))
//!     })
//! }
//!
//! fn main() {
//!     if let Err(err) = Runtime::new().run(build_bindings) {
//!         eprintln!("rust wrapper fatal error: {err}");
//!         std::process::exit(1);
//!     }
//! }
//! ```

mod busy;
mod call_error;
mod constants;
mod correlator;
mod diagnostic;
mod duration;
mod errors;
mod files;
mod frame;
mod http;
mod ids;
mod locks;
mod matter_client;
mod matters;
mod models;
mod outbound;
mod params;
mod registry;
mod router;
mod running;
mod runtime;
mod scheduler;
mod settings;
mod transit;
mod transport;
mod ws;

#[cfg(test)]
mod tests;

pub use serde_json::{self, json, Map, Value};

pub use call_error::{
    is_busy, is_concurrency_exhausted, is_line_count_mismatch, is_not_found, is_outcome_unknown, is_revision_mismatch, CallError,
    ErrorKind,
};
pub use constants::*;
pub use diagnostic::dump_state;
pub use errors::{is_connection_refused, Error, HandlerResult, PublicError, Timeout};
pub use files::write_atomic;
pub use ids::new_id;
pub use locks::{CriticalSection, KeyedLocks};
pub use matter_client::{guarded_write_pause, retry_on_conflict, LinesView, MatterClient, MatterView, INLINE_APPEND_MAX};
pub use models::{Address, Correlation, Envelope, Intention, Response, ResponseError};
pub use outbound::{Outbound, OutboundParams, RunningFn};
pub use params::{CallOptions, Params};
pub use registry::{BindingsFragment, CapacityBinding, MatterBinding, MatterReadFn, MatterWriteFn};
pub use running::Keepalive;
pub use runtime::{Runtime, RuntimeConfig};
pub use scheduler::{Job, Scheduler, SchedulerStats, YieldGuard};
pub use settings::{declare_setting, describe_settings, settings_not_default, Setting, SettingState};
pub use transit::{Arg, Args, MatterRef, TransitError, TransitValue, TRANSIT_INLINE_LIMIT};
