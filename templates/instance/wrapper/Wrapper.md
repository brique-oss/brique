<!--
Copyright 2026 Nicolas Cassan

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# Wrapper Specification

## 1. Purpose

A wrapper is the unique runtime membrane between Brique and a concrete execution runtime.

It exists to:

* receive Brique messages from the engine
* resolve addressed capacities and matters to live runtime bindings
* execute code inside the local runtime
* access and mutate runtime state
* wrap results into Brique responses
* emit new intentions back into Brique when required

A wrapper is not a second engine.
A wrapper is not a context family.
A wrapper is not a router of meaning.
A wrapper is not the business code itself.

It is the bridge between:

* Brique execution semantics
* ordinary code execution

---

## 2. Position in Brique

The wrapper belongs to the execution substrate.

The engine:

* resolves intentions
* selects execution style
* routes through communication

When targeting a wrapper:

* the engine does not execute code directly
* it sends a request to the wrapper

The wrapper:

* resolves runtime bindings
* executes code
* returns a response

---

## 3. Core Model

For one wrapper name, there is exactly one runtime process per boundary context instance.

This process owns:

* one communication link with the engine
* one execution bootstrap
* one runtime registry of callable capacity bindings
* one runtime registry of readable/writable matter bindings
* one concurrency control system
* one local lifecycle (start / stop)

---

## 4. Boundary Context

A wrapper is anchored to a boundary context.

This context declares:

* the wrapper runtime in `execution`
* the communication boundary in `communication`

This is the only entry point for the engine.

All wrapper traffic goes through this context.

The engine resolves an explicitly named wrapper through the local execution configuration or the instance-wide wrapper-boundary registry. A Capacity declared in a descendant Context can reference a wrapper registered by an ancestor boundary Context. The boundary owns the process and its communication interface; the declaring Context retains the Capacity descriptor, its meaning and contract. The descriptor's `brique.wrapper` selects the named process, and `brique.rel_ctx` matches the declaring Context relative to that boundary. The runtime binding must use that relative Context and the Capacity name. See §11.1 for the shared-wrapper layout.

---

## 5. Subcontexts

Subcontexts are projections of the same runtime.

They express:

* contextualized capacities
* contextualized matters
* contextualized meaning
* contextualized traceability

They do NOT define:

* independent runtimes
* independent processes
* communication endpoints
* lifecycle control

All execution is routed through the parent wrapper runtime.

---

## 6. Code Model

The hosted code is ordinary code.

It may contain:

* functions
* classes
* methods
* callable objects
* global state
* services
* background workers
* threads or async tasks

The code should remain agnostic of Brique.

It should not need to know:

* transport protocols
* message envelopes
* routing logic
* execution families

Wrapper runtimes may be implemented in different host languages.

Current generic implementations in this repository are:

* Python: `wrapper/python`
* Go: `wrapper/go`
* C++: `wrapper/cpp`
* Rust: `wrapper/rust`

Section 15 of this document is Python-specific and gives the concrete, mandatory implementation pattern for that language. For Go, C++ or Rust, the language-specific docs (`wrapper/go/go_wrapper.md`, `wrapper/cpp/cpp_wrapper.md`, `wrapper/rust/rust_wrapper.md`) apply on top of everything in this document up to §14.

---

## 7. Brique Projection

Brique projects only:

* capacities
* matters

Descriptors define:

* Brique identity
* context
* wrapper ownership
* semantics

Descriptors do NOT define runtime symbols.

For capacities, the functional contract is also the source of truth for:

* declared params
* expected `@matter` inputs
* declared output matter effects

Wrapper code must therefore align with the capability contract, not with hidden ad hoc runtime conventions.

---

## 8. Binding Principle

Bindings live in code, not in JSON.

Canonical mapping:

(context_relative_path, brique_name) → live runtime binding

Bindings resolve to:

* functions
* methods
* objects
* getters/setters

Resolution strategy:

* dictionary lookup

The target must be a live symbol.

---

## 9. Capacity Binding

A capacity binding connects a Brique capacity to a callable.

The wrapper must:

* resolve the binding
* extract params according to the capability contract
* extract `@matter` refs according to the capability contract
* invoke the callable
* capture result
* return a Brique response

The wrapper does not perform semantic planning.

The wrapper should pass hosted code the public contract it declared.
It should not silently invent extra business inputs.

If hosted code needs additional information or data outside that contract, it should obtain it explicitly through native in-scope access or outbound intentions.

### 9.1 Long-Running Capacities

A capacity whose work takes long enough that the caller might otherwise time out waiting is not a special kind of capacity — it is an ordinary capacity that, while still running, says so zero, one, or many times before it returns its final result normally.

| | One `running` | A heartbeat until the end of the block |
|---|---|---|
| Python | `await runtime.notify_running()` | `async with runtime.keepalive():` |
| Go | `params.NotifyRunning()` | `stop := params.Keepalive(); defer stop()` |
| C++ | `runtime.notify_running()` | `wrapper::Keepalive alive(runtime);` |
| Rust | `params.notify_running()` | `let _alive = params.keepalive();` |

`notify_running` sends an intermediate response with `status: "running"` for the capacity call currently executing, correlated by the same `intention_id` as the eventual final response. It answers the intention being served: addressed to the caller, from the capacity, with no payload; its identity is the wrapper's, except in a delegated call where the engine stamps it. It is a no-op when called outside of a capacity execution, so it is always safe to call. It does not replace the final response — the hosted function still returns its result at the end exactly as any other capacity does, and that return value becomes the final `ok`/`error` response as usual. The message is the same in every runtime (`vectors/running_response.json`).

The keepalive sends a `running` at once, then one every `BRIQUE_HEARTBEAT_MS` (3 s by default), until its block ends. **The heartbeat is never automatic**: it is sent from a task of its own, so a runtime that sent it for every capacity would go on saying "running" for a handler that is stuck, and the budget would no longer protect the caller. The author of a capacity asks for it where the work may last.

On the receiving side, the engine's DSL-internal invoke mechanism, the wrapper runtimes and the Pulse client runtime treat `status: "running"` as "still waiting, not done": they keep listening for the eventual final response instead of settling on the intermediate one, and each `running` received renews their **silence budget**. A caller gives up on a call that stays silent (no answer and no `running`) for 10 s by default (`BRIQUE_CALL_SILENCE_MS` in a wrapper, `default_invoke_timeout_ms` for a DSL step): three heartbeats missed. An awaited call that times out is never asked again: it may have run.

#### Maximum duration of a capacity

Silence protects the caller from a capacity that stopped answering; it does not stop one that keeps saying `running`. The **capacity itself** bounds its own run, so the bound holds for every caller, a remote peer included:

* A capacity runs for at most **2 min** by default (`BRIQUE_MAX_DURATION_MS`). A capacity that is known to work longer (inference, build, solver, agentic pilot) declares its own bound in its descriptor: `brique.max_duration_s`, an integer from 1 to 172800 (48 h). A value outside it is not a bound: the capacity keeps the default.
* When the engine starts a wrapper, it passes the bounds that the capacities it serves declare in `BRIQUE_CAPACITY_MAX_DURATION_MS`: a JSON object whose key is the capacity name, prefixed by its `rel_ctx` and a `/` when it has one (`"constraint.solve"`, `"finance/invoice.check"`), and whose value is in milliseconds. A capacity absent from it runs with `BRIQUE_MAX_DURATION_MS`.
* When the bound is reached, the runtime answers the caller at once with the error `timeout` (reason `max_duration_exceeded`). From then on, a `running` of that call is not sent any more, and the result the hosted code returns later is dropped and written to the log (`event=late_result_dropped`). The runtime cannot stop hosted code that does not return: the execution slot stays taken until it does. Python cancels the task of the capacity; Go, C++ and Rust let the code run to its end.
* Matter operations and the engine's own work are not capacities of the wrapper and are not bounded by it.

The engine applies the same rule to a DSL capacity: it sends its caller a `running` every 3 s while it works, and it answers `timeout` (`max_duration_exceeded`) once its `brique.max_duration_s` (2 min by default) is reached.

---

## 10. Matter Binding

A matter binding connects a Brique matter to runtime state.

Supported modes:

* read
* write
* read/write

A matter may map to:

* variable
* attribute
* property
* getter/setter
* service state

A matter binding means the wrapper can access that matter natively inside its own wrapper root.
It does not mean every capacity input matter is injected as a native object automatically.

Matter bindings are static: they are declared in the binding table and loaded once at bootstrap. No semantic Matter is created and bound at runtime. A temporary object travels as `@object` or `@file` inside an instance; across an instance boundary the runtime may create an unbound transient Matter that is consumed and deleted (§17.3). If the value must outlive the transfer, it is state and follows chart A (§17.2).

The wrapper must:

* resolve binding
* perform read/write
* ensure atomicity
* serialize result
* emit notifications to wrapper-managed subscribers when a subscribed wrapper-owned matter is mutated

For `substance_mode=wrapper`:

* `matter.subscribe` / `matter.unsubscribe` are delegated to the wrapper
* subscriber targets are stored by the wrapper runtime
* a local runtime write may emit `matter_written` from the contextualized matter address

To keep hosted code minimally intrusive, a wrapper runtime should carry this policy in the matter binding itself rather than in the hosted code symbol.

Typical pattern:

* bind `read` and `write` normally
* declare on the binding that this matter must notify on write
* let the runtime wrap the write path
* emit notifications to current subscribers
* expose observable metadata such as the number of notified subscribers

## 10.1 Reading Declared Matter Inputs

When a capacity declares `@matter` inputs, those inputs are contractual Brique refs.

The wrapper may satisfy them in two ways:

* direct native access, only if the referenced matter uses a wrapper-root-relative ref such as `./...` and has a local matter binding
* explicit engine-mediated access, typically through `matter.read`, when the matter is outside the direct native scope

So the rule is:

* same wrapper root and bound matter: direct access is allowed
* otherwise: use engine capabilities

### Matter references: one wire form, in and out

A semantic Matter reference has one wire form in every wrapper language: `{"context", "id"}` plus an optional `"mode"` (omitted when empty).

* **In.** Each entry of `intention.matters` reaches the capacity under its `repr`, or under its `id` when `repr` is missing. An entry without a non-empty `context` and `id` is ignored. Surrounding whitespace is not significant.
* **Out.** A reference given to `call` as a top-level parameter is moved to `intention.matters` with the parameter name as `repr`; it is never read. A capacity that returns a Matter writes this same object in its `payload`: there is no separate return slot, and the payload is the set of return parameters.
* **Typed access.** `get(name)` returns the reference of an incoming Matter. `matter(name)` returns a `MatterRef` for an incoming Matter **or** for a parameter or result field that holds exactly the wire form; it never reads the Matter. A field with any other member is business data. `matter` fails `not_found` when the name is absent and `type_mismatch` when the field is not a reference.
* **Several Matters under one name.** Entries of `intention.matters` that share the same `repr` are an ordered list under that name: the order of the array is the order of the list. A capacity declares such a slot with `cardinality: many` in its `inputs.@matter` (`one` by default, the same key and values as in a schema); a parameter that is a list is declared with `type: array`. These declarations are documentation for callers and for the DSL, which exposes a `many` slot as a list even when one Matter is bound: neither the engine nor a wrapper refuses a binding that contradicts them, as they do not enforce `required` or `schema` either. `matter(name)` fails `type_mismatch` on a name that holds several Matters; `matters(name)` (Go `Matters`, C++ and Rust `matters`) returns the ordered list of `MatterRef` (a name bound to one Matter gives a list of one); `get(name)` on such a name returns the list when several Matters are bound, the single reference otherwise. A parameter given to `call` that is a list of `MatterRef` is moved to `intention.matters` as repeated entries with the parameter name as `repr`, in order; a list that mixes `MatterRef` and other values is refused (`invalid_reference`; in C++ and Rust, whose APIs type the Matter references apart, such a list cannot be written). The name stays the capacity's own handle for the role the Matters play; elements of a list have no name of their own.
* A reference nested inside a structured value (an object) is data, not a reference: it keeps no Matter semantics and the engine does not see it as a resource. Structured values are never walked. Pass a Matter as a top-level parameter, or as one of several under a name, when it must be treated as a Matter.

## 10.2 Outbound Intention Discipline

When hosted code needs to call outside its direct native scope, it must do so through outbound intentions.

This includes:

* reading a matter through `matter.read`
* writing a matter through `matter.write`
* querying meaning through `meaning.query`
* invoking another capacity outside the wrapper root

In other words, wrappers use native code for native scope, and `invoke` for engine scope.

---

## 11. Identity and Context

The wrapper receives its identity from the engine at startup.

Every intention has:

* a context
* an identity

Outbound wrapper intentions MUST:

* use context paths relative to the wrapper root

They are control-plane messages and have a global serialized ceiling of 4 MiB. A wrapper must never embed voluminous or binary business content in intention params or response payloads, including as base64. Durable bulk content must be written as Matter substance through the HTTP lease data-plane and represented by a matter reference. Section 17 refines the transient case: within one Brique instance on a shared filesystem, ephemeral call data too large to inline travels through a small `@file` reference; it is not embedded in the control message. The Python, Go, C++ and Rust reference runtimes reject oversized serialized messages before WebSocket transmission and implement the same transit selection.

The wrapper does not know the absolute context.

The engine reconstructs the full context path.

### 11.1 Shared Wrapper Root: One Runtime, Several Owning Contexts

A wrapper root may be shared by capacities declared across several contexts, not only by the boundary context itself (§5, Subcontexts). This is the normal pattern for consolidating several sibling contexts onto one process instead of duplicating a runtime per context: the wrapper root lives in a parent context (the boundary context), while some of the capacities it executes are declared under a subcontext, e.g. `parent/child`, that owns no wrapper of its own.

Declare the wrapper, its communication interface and its `wrapper_boundary` entry in the boundary Context. Each contributing child keeps its own Capacity descriptors in its `capacity/` directory, with `brique.wrapper` set to the registered wrapper name and `brique.rel_ctx` set to its path relative to the boundary. The child needs no separate runtime entry for that wrapper. Its implementation code lives under the child Context and the boundary's binding table imports it directly (see §15.3). Agentic uses this layout with the named Rust and Python wrappers registered at `/root/agentic`, while Capacities are declared in responsibility Contexts such as `/root/agentic/runtime`. Multiple wrapper identities may share implementation code; each retains its own process and bindings. The Capacity descriptor selects a single wrapper, and any distribution across additional identities needs explicit routing.

For this to work, every outbound intention issued by hosted code — `emit_intention` / `emit_and_wait` in the Python runtime — must pass two fields explicitly, matching the calling capacity exactly:

* `from_context` — the calling capacity's own context, as a path **relative to the wrapper root**, matching §11 above. For a capacity declared under subcontext `child` of a wrapper rooted in `parent`, this is `"child"` — never the empty string, even though the wrapper root's own boundary context, `parent`, is context `""` relative to itself.
* `from_cap` — the calling capacity's own exact name, never a generic placeholder.

Both fields default to `""` in the runtime API for convenience, and that default is only correct when the wrapper root is the sole owner of the capacity calling out — i.e. boundary context and capacity context coincide. Once a wrapper root serves capacities from more than one context, an empty `from_context` silently resolves to the wrapper root's own boundary context instead of the calling capacity's actual context, and any response to that outbound intention can never be routed back to the capacity that issued it — not a rejected call, but one that hangs until timeout.

`from_cap` fails the same way for a different reason: the engine resolves a response by looking up `from_cap` as a real capacity name that must actually exist (never a free-text label), regardless of whether the wrapper root is shared. A generic placeholder in `from_cap` breaks response routing even in a wrapper root owned by a single context.

Always pass both fields as the calling capacity's own exact context and name — this is not optional bookkeeping, it is what makes response routing work.

---

## 12. Wrapper-Initiated Intentions

The wrapper can emit intentions.

Hosted code uses wrapper APIs to:

* emit intentions
* optionally wait for responses

The wrapper is responsible for:

* constructing the intention
* attaching identity
* attaching relative context
* sending through communication

Wrapper-initiated intentions must preserve the public capacity contract shape:

* params as declared
* `@matter` refs as declared
* no hidden transport-specific business fields

## 12.1 Wrapper-Initiated User Traces

A wrapper may also request user trace creation.

Architecturally, this should still go through an intention.

So a wrapper-originated user trace should be modeled as:

* an outbound intention
* addressed to a trace-writing capability
* with params carrying the user trace content

The minimum useful params are:

* `trace_kind = "user"`
* optionally `intention_id`
* optionally `reason_code`
* optionally `user_text`

Conceptually:

```json
{
  "kind": "intention",
  "ts": "2026-04-12T10:15:30Z",
  "intention": {
    "to": {
      "context": "alpha_child",
      "type": "trace",
      "cap": "trace.user"
    },
    "from": {
      "context": "alpha_child",
      "type": "execution",
      "cap": "sandbox.echo"
    },
    "params": {
      "trace_kind": "user",
      "intention_id": "i_123",
      "reason_code": "debug_note",
      "user_text": "record normalized before remote write"
    }
  }
}
```

`trace.inspect` remains a reflexive read capability for persisted traces, not a write surface.

The trace-writing capability is responsible for converting this intention into the persisted trace event.

So the wrapper API does not need a dedicated trace primitive.
Hosted code should use the standard intention API toward the trace capability.

---

## 13. Awaiting Responses

Two modes:

* async: emit and continue
* sync: emit and wait

The wrapper must:

* correlate responses
* resume execution

Waiting must not block the communication loop.

### 13.1 Opaque delegated calls

When an externally admitted call reaches a wrapper, the engine sends a
`brique.wrapper/1` transport frame containing the ordinary Brique message and
an opaque delegation handle as sibling fields. The handle is transport
authority: it must never enter `params`, `identity`, `correlation`, logs, or
business code. Raw messages remain valid only for handle-free local traffic.

The maintained runtimes propagate this handle automatically for the complete
execution scope. Every child intention is framed with the same handle, has an
empty identity, and receives root/parent correlation forced from the current
call. Every `running`, terminal, overload, capacity, and matter response is
returned in the same frame. The engine binds the handle to the exact wrapper
name and WebSocket connection, so it cannot be moved after reconnect.

Python and C++ use their task/thread execution context. Go and Rust deliberately avoid
goroutine-local state: capacity code uses `params.Call`, `params.Emit`, or
`params.Outbound()` for children of the current call. `Runtime.Outbound()` is
only for independent local work that is not derived from a capacity call.

---

## 14. Cross-Language Invariants

The following apply regardless of host language.

**Ordering** — guaranteed per matter: the work on one matter runs in arrival order. A capacity runs its calls in parallel, as many at once as the wrapper's concurrency allows, and a call may wait for another call of the same capacity. A capacity declared **serial** runs one call at a time, in arrival order; use it for a capacity that cannot run two calls at once and that never waits on another call of itself, which would wait for its own turn.

**Concurrency** — the wrapper must remain responsive, execute in parallel, and handle multiple requests.

**Backpressure** — the wrapper defines a maximum concurrency level (`BRIQUE_MAX_CONCURRENCY`) and a queue for pending work (`BRIQUE_QUEUE_LIMIT`). A full queue refuses an awaited call with `refused` / `details.reason: "busy"`, before running it; the runtimes ask again for the caller (§14.1.1).

**Error model** — errors are mapped to Brique responses by wrapper code. No universal mapping is enforced for what a capacity raises. What a caller receives is the same in every runtime: the error object of the response, classified by what the caller reacts to (§14.1.2).

**Timeout** — a silence budget: `BRIQUE_CALL_SILENCE_MS` (10 s) without an answer or a `running` (§9.1). Whatever the timeout, an expired call is never asked again by the runtime: it may have run.

**Cancellation** — no standard cancellation model is defined.

**Eventing** — there is no separate event system. Active code may emit intentions at any time.

**Serialization** — must match the schema defined in matter meaning.

**Idempotency** — handled case by case.

**Observability** — relies on engine traces and wrapper logs.

**Security** — authorization remains engine-owned; the wrapper runtime only
preserves the opaque delegation frame and never interprets or widens it.

**State persistence** — wrapper state is ephemeral by default.

**Loop prevention** — no built-in loop prevention.

**Lifecycle** — the wrapper must support `wrapper_ready` and `wrapper_stop`.

**Stop order** — the same in every runtime (Rust is the reference), on `wrapper_stop` as on a lost connection:

1. stop receiving; run the cancellation hooks and mark the work cancelled (the Go work context, Rust
   `is_cancelled()`, Python task cancellation);
2. **cancel every pending awaited call** with an error `cancelled` (`wrapper shutdown: <reason>`); an awaited call
   made afterwards fails at once with the same error. A handler waiting for a response that can no longer come
   would otherwise hold the process for its whole silence budget;
3. cancel and await any Python startup tasks, then wait for the handlers in flight (the scheduler is closed);
4. run the shutdown hooks; the process exits.

A write to the closed connection fails as an error and never kills the process: the C++ runtime ignores `SIGPIPE`,
as the Go, Rust and Python runtimes do. The engine kills a wrapper that has not exited `stop_timeout_ms` after
`wrapper_stop`.

**Filesystem model** — canonical layout is `code/<wrapper_name>/`, `build/<wrapper_name>/`, `tmp/wrapper_<wrapper_name>/`.

**Wrapper log** — the output of a wrapper process is discarded unless its entry asks for a log: `"run": { "log": { "enabled": true, "max_bytes": 1048576 } }` (per wrapper; `enabled` defaults to `false`, `max_bytes` to 1 MiB). The engine then writes the stdout and stderr of the process to `tmp/wrapper_<wrapper_name>/wrapper.log`, with a marker line at each launch and exit. The live file never exceeds `max_bytes`: it is renamed `wrapper.log.1` (one previous file kept) and restarted. The per-launch secret (`/k/<secret>`) is replaced by `/k/<redacted>`, and the value of every secret given to that launch (engine/SECURITY.md §8.6, at least 8 characters) by `<redacted>`: a wrapper that prints its configuration or a key in a URL never has it written, so neither the file nor the lines that reach a caller in `ready_error` carry it (review C-07). The runtimes do not count on it: an error of connection (refused, handshake refused, a URL without port or not `ws://`) keeps its cause and never the URL, so no line a wrapper writes carries `/k/` or the secret (vector V12: `test_log_redaction.py`, `transport_redaction_test.go`, `redaction_test.cpp`, `tests/redaction.rs`). When the wrapper exits before it is ready, `ready_error` (and `last_error`) carry the exit status and the last lines of that launch, so the editor shows the cause instead of `process exited before ready`. With the option off, these messages are unchanged.

**Parameter forms** — a parameter reaches a capacity as a value, `@matter`, `@file` or `@object`. The runtime resolves it when hosted code asks for it, so hosted code never depends on the form (see §17.3).

**Wrapper-owned files** — durable state private to one wrapper is an `ext_ref` matter whose file that wrapper manages (see §17.2).

**Active components** — the wrapper may host active components that run continuously, expose capacities, expose matters, and emit intentions.

**Traceability tags** — code symbols must be traceable using `<brique:...>` tags (see §16). Tags link code to Brique elements and enable navigation. Tags are not runtime bindings.

**Execution contract** — the wrapper must support request handling, response emission, readiness, and stop behavior.

**Answers** — every capacity and Matter call the engine delivers is answered: its result, its error, or the `busy` refusal of a full queue. This holds even when the intention carries `await_response: false`: the engine correlates the answer of a call it delivered. Every runtime behaves so, and none decides on its own that a caller does not need its answer.

**Failures** — every runtime answers a failure the same way. An unknown capacity is `not_found` with `details.reason: "unknown_cap"` and the message `unknown wrapper capacity <name>`; an unknown Matter is `not_found`, `unknown_matter`, `unknown wrapper matter <name>`; an intention the wrapper does not route (another type, an execution intention other than `wrapper.stop`) is `invalid`, `unsupported_type`, `unsupported wrapper intention`, and an unknown Matter operation `invalid`, `unsupported_matter_cap`, `unsupported wrapper matter operation`. A guarded update that lost every race (`BRIQUE_CAS_ATTEMPTS`) is the typed `conflict` `concurrency_failure`, `revision conflicts on <id> exhausted <n> attempts`, with `details.what` and `details.attempts`. A typed call error (Python `CapacityCallError`, Go `*CallError`, C++ and Rust `CallError`), whether a call the capacity made failed with it or the capacity raised it on purpose, travels up unchanged: same code, message and details. A transit error gives `not_found` when its reason is `not_found`, `invalid` otherwise, with its reason: a parameter the call does not carry or an `@object` never posted is `not_found`; an `@object` of another wrapper is `wrong_wrapper`; an `@file` that is not a transit file of the context tree (§17.3) or an unknown format is `invalid_reference`; a file that does not decode as its format is `unreadable`; a file above `BRIQUE_TRANSIT_MAX_BYTES` is `unsupported`. The corpus `wrapper/vectors/failures.json` fixes these answers for every runtime. Any other failure is `internal` with `wrapper capacity failed` and `wrapper_capacity_failed` (`wrapper matter operation failed` and `wrapper_matter_failed` for a Matter operation) and an `error_id`; its text stays in the wrapper log.

**Non-goals** — a wrapper must not duplicate engine behavior, implement routing logic, define bindings in JSON, create multiple runtimes per subcontext, or enforce business logic structure.

### 14.1 Shared Mechanisms of the Runtimes

The mechanisms below exist in every runtime with the same behavior. The rules that can be written as data are in `wrapper/vectors/` and every runtime runs them in its own test suite (see `vectors/README.md`); a runtime that disagrees is fixed to match the file. A mechanism that was found useful in one wrapper and is generic belongs here, once, instead of being copied from wrapper to wrapper.

| Mechanism | Python | Go | C++ | Rust | Vectors |
|---|---|---|---|---|---|
| Busy retry (§14.1.1) | automatic in `emit_and_wait` and `calls.call(busy_attempts=)` | automatic in `EmitAndWait`, `SendRawIntention`, `Call`; `OutboundParams.BusyAttempts` | automatic in `emit_and_wait`; `OutboundParams::busy_attempts` | automatic in `emit_and_wait`, `send_raw_intention`, `call`; `busy_attempts` of `OutboundParams` and `CallOptions` | `busy_retry.json` |
| Typed errors (§14.1.2) | `wrapper.errors` (`Busy`, `RevisionMismatch`, ...) | `*CallError`, `Kind()`, `IsBusy`... | `CallError`, `kind()` | `CallError`, `kind()`, `is_busy`... | `errors.json` |
| Settings (§14.1.3) | `wrapper.settings` | `Settings`, `DescribeSettings`, `DeclareSetting` | `declared_settings`, `describe_settings`, `declare_setting` | `describe_settings`, `declare_setting` | `settings.json` |
| Critical sections (§14.1.4) | `runtime.scheduler.critical(*keys)` | `params.Critical(keys...)` | `CriticalSection(runtime.scheduler(), {keys})` | `params.critical(&[keys])` | — |
| Matter client (§14.1.5) | `MatterClient(runtime, context)` | `params.Store(context)` | `MatterClient::over(runtime, context)` | `params.store(context)` | `matter_client.json` |
| Running and keepalive (§9.1) | `notify_running`, `keepalive()` | `NotifyRunning`, `Keepalive` | `notify_running`, `Keepalive` | `notify_running`, `keepalive` | `running_response.json` |
| Diagnostic on demand (§14.1.6) | `wrapper.diagnostic`, `scheduler.stats()` | `DumpState`, `Scheduler().Stats()` | `dump_state`, `scheduler().stats()` | `dump_state`, `scheduler().stats()` | — |

#### 14.1.1 Busy retry

A callee that is busy refuses a call **before running it**, with `details.reason: "busy"` and `details.outcome: "not_run"`: the pending-work queue of a wrapper (code `refused`), or a family loop, a delivery queue or an over-budget restricted wrapper in the engine (code `unavailable`). `"loop busy"` is the former spelling of the engine and is still read as busy. Asking again is therefore safe, whatever the call. A call that waits for an answer and is refused so is asked again by the runtime, up to `BRIQUE_BUSY_ATTEMPTS` attempts in all (the first included). The pause before each new attempt starts at `BRIQUE_BUSY_BASE_MS`, doubles up to `BRIQUE_BUSY_CAP_MS` and is multiplied by a random factor from 0.5 to 1.5, so that callers refused together do not come back together. The pause does not hold an execution slot. When the attempts are used up, the caller gets the last refusal as a `Busy` error (§14.1.2).

* A call that **timed out** is never asked again: it may have run. Neither is any other error, nor a call that awaits no answer (the refusal could not even be seen).
* An intention sent through the raw path (`SendRawIntention` in Go) is sent again with an `intention_id` of its own: the refused one is spent.
* A caller that must insist longer (a wake, whose message is already accepted) passes its own number of attempts with the call: `busy_attempts` in Python, C++ and Rust, `BusyAttempts` in Go.
* A callee is refused "busy" on purpose when it is saturated. Raising `BRIQUE_MAX_CONCURRENCY` of a wrapper whose capacities mostly wait for something remote (an inference, a download) is the usual remedy.

#### 14.1.2 Typed errors

An engine response with `status: "error"` carries `error`: a code, a message and `details`, whose `reason` says what happened. A call raises it as one error type per **kind**, which is what a caller reacts to:

| Kind | Reason (`details.reason`) | What the caller does |
|---|---|---|
| `busy` | `busy`, `loop busy` | nothing was done; the runtime already asked again |
| `revision_mismatch` | `revision_mismatch`, `revision not coherent` | read the Matter again |
| `line_count_mismatch` | `line_count_mismatch` | read the journal again (it is also a `revision_mismatch`) |
| `connection_lost` | `connection_lost` | the outcome is unknown: the call may have been executed, never ask again blindly (`outcome_unknown`) |
| `not_found` | code `not_found` when the reason is none of the above | |
| `other` | anything else | the caller's own handling |

Whatever the kind, `outcome_unknown` is also true when the engine says so with `details.outcome: "unknown"` (a signed send whose fate is unknown, an answer that never came): the call may have been executed, never ask it again blindly. `details.outcome: "not_run"` says that nothing was done.

The reason decides first, the code when the reason says nothing known (`vectors/errors.json`). In Python every type is a `CapacityCallError`, so code that catches that keeps working, and hosted code registers the reasons its own capacities answer with (`wrapper.errors.register`). In Go the error is a `*CallError` (`Code`, `Message`, `Details`, `Kind()`, `OutcomeUnknown()`) with `IsBusy`, `IsRevisionMismatch`, `IsLineCountMismatch`, `IsNotFound` and `IsOutcomeUnknown`. In C++ it is a `CallError` (`code()`, `details()`, `reason()`, `kind()`, `outcome_unknown()`), with the same helpers. In Rust it is a `CallError` (`code`, `message`, `details`, `reason()`, `kind()`, `outcome_unknown()`) with `is_busy`, `is_revision_mismatch`, `is_line_count_mismatch`, `is_not_found` and `is_outcome_unknown`. An awaited call that got no final response in time is a timeout of its own type in every runtime (Python `asyncio.TimeoutError`, Go `*TimeoutError`, C++ `TimeoutError`, Rust `Timeout`): it is never asked again.

#### 14.1.3 Settings

Every numeric setting of the runtime is read from the environment (`BRIQUE_<NAME>`), declared once with its default, its minimum and what an invalid value does. A **strict** setting stops the wrapper at start; a **tolerant** one ignores a value that is missing, not an integer or below its minimum, and the default holds. `vectors/settings.json` is the single source (name, default, minimum, unit, policy, what it sets); each runtime declares the same and its test compares them. The table below is generated from it (`python3 -m wrapper.settings table vectors/settings.json`).

| Variable | Default | Min. | Unit | Invalid value | What it sets |
|---|---|---|---|---|---|
| `BRIQUE_MAX_CONCURRENCY` | 16 | 1 | works | stops the start | Engine-routed capacity and Matter works that run at the same time in the wrapper (the execution slots). |
| `BRIQUE_QUEUE_LIMIT` | 256 | 1 | works | stops the start | Works that may wait for a slot; beyond it a call is refused 'busy' before it runs. |
| `BRIQUE_TRANSIT_MAX_BYTES` | 67108864 | 1 | bytes | stops the start | Largest serialized parameter sent as a transit file; above it a transient Matter is used. |
| `BRIQUE_TRANSIT_TTL_SECONDS` | 3600 | 1 | seconds | stops the start | Lifetime of an abandoned transit reference before it is swept. |
| `BRIQUE_BUSY_ATTEMPTS` | 8 | 1 | attempts | ignored | Attempts in all (the first included) of a call refused because its callee is busy. |
| `BRIQUE_BUSY_BASE_MS` | 20 | 0 | ms | ignored | Pause before the second attempt of a call refused 'busy'; doubled at each attempt, times a random factor from 0.5 to 1.5. |
| `BRIQUE_BUSY_CAP_MS` | 1000 | 0 | ms | ignored | Ceiling of the pause between two attempts of a call refused 'busy'. |
| `BRIQUE_LEASE_TIMEOUT_MS` | 30000 | 1 | ms | ignored | Time allowed to one HTTP transfer through a Matter lease. |
| `BRIQUE_LEASE_RETRIES` | 5 | 1 | reads | ignored | Reads of a Matter whose lease went stale (the substance changed meanwhile) before giving up. |
| `BRIQUE_CAS_ATTEMPTS` | 12 | 1 | attempts | ignored | Attempts of a read-recompute-write that keeps losing the race on the revision. |
| `BRIQUE_CAS_PAUSE_BASE_MS` | 2 | 0 | ms | ignored | After a lost race, a pause of random length up to this, doubled at each attempt. |
| `BRIQUE_CAS_PAUSE_CAP_MS` | 50 | 0 | ms | ignored | Ceiling of the pause after a lost race: writers that lost the same round do not come back together. |
| `BRIQUE_HEARTBEAT_MS` | 3000 | 50 | ms | ignored | Period of the `running` acknowledgement of a long capacity (it renews the inactivity budget of whoever waits for it). |
| `BRIQUE_CALL_SILENCE_MS` | 10000 | 50 | ms | ignored | Silence (no answer and no `running`) after which an awaited outbound call is given up as a timeout. |
| `BRIQUE_MAX_DURATION_MS` | 120000 | 1000 | ms | ignored | Longest run of a capacity that declares no `brique.max_duration_s`; past it the caller is answered `timeout`. |

What a running wrapper really uses is visible: the settings that are not at their default are written to its log at start and to the diagnostic dump (§14.1.6), and `describe()` (`DescribeSettings`, `describe_settings`) says for each one whether its value comes from the default, from the environment, or was given and ignored. The engine reads `run.env` when it starts: a change applies at its next start. Hosted code declares its own settings in the same registry (`settings.declare`, `DeclareSetting`, `declare_setting`) and gets the same visibility.

#### 14.1.4 Critical sections

A short "read, compute, guarded write" on shared state needs the writers of one process to take turns instead of racing on the revision. A critical section holds the lock of every key given for the length of its block. The keys are taken in sorted order, so two sections that name the same keys in a different order cannot wait for each other. **A wait for a taken lock does not hold an execution slot**: without that, as many sections waiting for the same key as there are slots would stop the wrapper, the one that holds the lock needing a slot itself to make progress. **The waits for one key are served in arrival order (FIFO)** in every runtime: a section that already waits gets the key before a newcomer, even before the holder asking for it again at once, so no writer can be passed over without end. The tests `lock_order` of each library fix it (vector V10).

A lock is local to the process and only reduces conflicts; the guard on the write (`expected_revision`, `expected_line_count`) stays the guarantee. Never hold one across a long wait (an inference, a call that may last) and never hold a parent's lock around a call on a child.

Python, Go, C++ and Rust expose `KeyedLocks` for wrappers that need their own table of locks. Supply the resource keys. C++ returns the current execution slot automatically while acquisition is blocked. In the other bindings, pass the wrapper’s slot-yield operation when working inside a capacity.

#### 14.1.5 Matter client

A capacity that keeps its state in Matters does the same few things; the Matter client does them once (`vectors/matter_client.json`):

* **read**: the parsed substance (a JSON object) with its revision, `read_text`, `read_many` (one engine request), `read_lines` (a range of a journal), `stat`, `exists`. A substance served through a one-shot HTTP lease that went stale (HTTP 409: the Matter changed meanwhile) is read again, `BRIQUE_LEASE_RETRIES` times at most. A lease URL carries a one-shot token: every runtime sends it straight to the engine, never through a proxy of the environment (`http_proxy`, `HTTPS_PROXY`, `ALL_PROXY`), whatever the engine's address (vector V13: `test_lease_proxy.py`, `lease_proxy_test.go`, `lease_proxy_test.cpp`, `tests/lease_proxy.rs`). Nor to the address of a redirect: a 3xx answer is refused as any status outside 2xx, never followed, and no error of a lease repeats its URL (`test_lease_redirect.py`, `lease_redirect_test.go`, `lease_redirect_test.cpp`, `tests/lease_redirect.rs`).
* **write**: `write` replaces the whole content, guarded by `expected_revision` sent as a **decimal string** (a revision is a nanosecond timestamp, above 2^53, which a float cannot hold); `append_lines` appends a block to a journal in one commit, guarded by `expected_line_count`, inline up to 240 KiB and through the engine's HTTP lease beyond; `create` and `delete`.
* **update**: read, recompute, write guarded, and start again after a short random pause (`BRIQUE_CAS_PAUSE_BASE_MS` doubled up to `BRIQUE_CAS_PAUSE_CAP_MS`) when another writer got there first, `BRIQUE_CAS_ATTEMPTS` times at most. `compute` returns the new content, or nothing when there is nothing to write. Run it inside a critical section when the writers of the process should take turns.

Errors are the typed ones of §14.1.2. The client needs a running capacity (its calls are children of the intention being served) and addresses the context of that capacity unless one is given.

In Go, the response payload keeps an integer above 2^53 exact (a `json.Number`; every other number stays a `float64`), because the revision of a Matter would not survive a `float64`.

The libraries also expose `retry_on_conflict` (`RetryOnConflict` in Go) for guarded operations outside the Matter client. The caller identifies revision conflicts and decides what to do when the retry budget is exhausted. Atomic file helpers replace the destination from a temporary file in the same directory, created readable and writable by its owner only (0600), as the transit files and every file the engine writes; a temporary file is removed when the replacement fails, and a directory as destination is refused. Use Python’s `wrapper.files.write_json_atomic` for JSON values (NaN and infinities are refused: the other runtimes cannot read them back) and Go’s `WriteAtomic`, C++’s `wrapper::write_atomic` from `files.hpp` or Rust’s `brique_wrapper::write_atomic` for serialized bytes.

#### 14.1.6 Diagnostic on demand

`kill -USR1 <pid of the wrapper>` writes `$TMPDIR/brique_wrapper_tasks_<pid>.txt`: the state of the execution slots (free, active, pending, queued, refused since the start, locks, ordered chains), the settings that are not at their default and, where the language allows, every task with what it awaits (Python: the chain of coroutines down to the future it is parked on; Go: every goroutine with its stack; C++ and Rust: the state only, since threads have no portable stack to read). It only reads, and does nothing until the signal comes. The same snapshot is available to code as `scheduler.stats()` (`Stats()` in Go, `stats()` in C++ and Rust), for a metric. Hosted code that holds state worth seeing in a stall adds a line to the dump (`diagnostic.install(extra=...)` in Python).


---

## 15. Python Implementation

This section is the mandatory, concrete pattern for the Python wrapper. It supersedes any older or looser pattern found in code that predates this document (see §15.6). If you are an LLM asked to write a new Brique capacity in Python, read this section fully before writing anything.

### 15.1 What Already Exists — Copy It, Don't Reinvent It

The generic runtime is a **library shared by every wrapper of the instance**, one copy per language under `<instance>/wrapper/<lang>/lib/` (`python/lib/wrapper/`, `go/lib/` with package `wrapper/`, `cpp/lib/wrapper/*.hpp`, `rust/lib/` with the crate `brique-wrapper`). A wrapper's own directory `<context_dir>/code/<wrapper_name>/` holds only its entry point (`main.*`), its `bindings.*` and the dependency file. Fixing or upgrading the library is done once and benefits every wrapper. For Python the library is `runtime.py`, `registry.py`, `router.py`, `execution.py`, `matter.py`, `outbound.py`, `correlator.py`, `scheduler.py`, `transit.py`, `transit_matter.py`, `calls.py`, `transport.py`, `constants.py`, `models.py`, `util.py`, the shared mechanisms of §14.1 (`busy.py`, `errors.py`, `settings.py`, `matter_client.py`, `keepalive.py`, `diagnostic.py`), plus `__init__.py` and `_ws_stdlib.py`; the tests live beside it in `python/lib/tests/`. This is the membrane described in §1–§14 and §17, implemented and tested.

**To create a new wrapper for a context**: copy `wrapper/python/code/main.py` and `wrapper/python/code/requirements.txt` verbatim into `<context_dir>/code/<wrapper_name>/`. Do **not** copy the library: `main.py` finds `<instance>/wrapper/python/lib` by walking up from its own directory (or from `BRIQUE_WRAPPER_LIB` when set). Do not rewrite, re-derive, or "improve" `main.py` or the library — every real wrapper in this instance uses them unmodified. The only file you write yourself is `bindings.py` (§15.2) and the capacity files it imports (§15.3).

How each language references the shared library (no copy, no per-wrapper duplicate):

| Language | Reference |
|---|---|
| Python | `main.py` inserts `<instance>/wrapper/python/lib` in `sys.path` (override: `BRIQUE_WRAPPER_LIB`) |
| Go | `go.mod` of the wrapper: `require brique/wrapper v0.0.0` and `replace brique/wrapper => <relative path to <instance>/wrapper/go/lib>`; one `../` per directory level between the wrapper and the instance root |
| C++ | add `-I<path to <instance>/wrapper/cpp/lib>` to the build command |
| Rust | `Cargo.toml` of the wrapper: `brique-wrapper = { path = "<relative path to <instance>/wrapper/rust/lib>" }`; one `../` per directory level between the wrapper and the instance root; build with `--target-dir "$BRIQUE_WRAPPER_BUILD_DIR/target"` so that nothing is written among the sources |

Source-change detection is **off by default**: a wrapper is built (compiled) or started once and keeps running until it is stopped. To enable it, set `"source_check_interval_ms": <ms>` on the wrapper entry of `context.json` (`execution.wrappers[]`); the source tree is then scanned at most once per interval, and on the next call a compiled wrapper (Go, C++, Rust) is rebuilt and restarted and an interpreted one (Python) is restarted. Only the wrapper's own `code/<wrapper_name>/` tree is watched by default (`__pycache__`, `*.pyc` and `.git` are ignored). To also react to changes of the shared library, list it in the wrapper entry of `context.json` under `execution.wrappers[]`: `"watch": ["<path relative to the wrapper's code directory>"]` (for a compiled wrapper, `build.watch` is equivalent and both lists are merged). Pending calls of a restarted process fail.

Declare the wrapper in the owning context's `context.json`:

```json
{
  "engine_config": {
    "communication": {
      "interfaces": [
        {
          "driver": "ws",
          "name": "<wrapper_name>",
          "type": "wrapper",
          "config": { "path": "/wrapper/<wrapper_name>", "egress_enabled": true, "ingress_enabled": true }
        }
      ],
      "wrapper_boundary": ["<wrapper_name>"]
    },
    "execution": {
      "wrappers": [
        {
          "wrapper_name": "<wrapper_name>",
          "mode": "interpreted",
          "ready_timeout_ms": 5000,
          "stop_timeout_ms": 1000,
          "run": {
            "cmd": ["python3", "main.py"],
            "env_name": "env1",
            "shell": false,
            "env": {
              "BRIQUE_WRAPPER_NAME": "<wrapper_name>",
              "BRIQUE_MAX_CONCURRENCY": "16",
              "BRIQUE_QUEUE_LIMIT": "256",
              "BRIQUE_TRANSIT_MAX_BYTES": "67108864",
              "BRIQUE_TRANSIT_TTL_SECONDS": "3600"
            }
          }
        }
      ]
    }
  }
}
```

For every runtime, `BRIQUE_MAX_CONCURRENCY` and `BRIQUE_QUEUE_LIMIT` are positive integers with defaults `16` and `256` (all the settings are in §14.1.3). They bound globally executing engine-routed capacity/matter work and pending work. Responses and `wrapper_stop` bypass that queue so a saturated wrapper can still make progress. Work on one matter remains ordered. Calls to a capacity run in parallel unless the capacity is declared serial, in which case they run one at a time in arrival order. A call that waits for the answer to a call it made gives its execution slot back for the time it waits, and takes it back in turn, so that capacities waiting for each other can never use up every slot. The slot belongs to the work, not to what it started: once the work has ended, a task or thread it started that still waits for a call (a background wake) neither gives back nor takes back any slot, so it can never keep one for ever. In Rust and C++ the threads follow the running work: they come from a pool, a work waiting in the queue holds no thread, a thread that ends a work takes the next ready one itself (a new thread is only for a slot no ending work frees: `tests/thread_reuse.rs`, `thread_reuse_test.cpp`), at most `BRIQUE_MAX_CONCURRENCY` threads are kept idle (30 s each), and a work whose thread cannot be created is refused with `refused` / `busy` while the wrapper goes on (Go and Python use goroutines and tasks, which cost no thread). A work that takes its slot back after a call has priority over the queued works. Background jobs that must not hold a slot (the wakes of the Rust agentic core) run on the same pool through `Scheduler::spawn`; a refused job is reported, never lost in silence. All of them consume `BRIQUE_TRANSIT_MAX_BYTES` and `BRIQUE_TRANSIT_TTL_SECONDS`: they cap one serialized `@file` payload and the lifetime of abandoned references. Above the file limit the runtime uses a transient Matter; durable data remains an explicit semantic Matter.

### 15.2 `bindings.py` Is a Pure Import File — Never Business Logic

This is the single most important rule in this section, and it is a rule this document deliberately enforces even though it is not what every wrapper in this instance currently does (§15.6).

`bindings.py`, the file the Runtime Registry loads at bootstrap (`<context_dir>/code/<wrapper_name>/bindings.py`), must contain **only**:

* imports of one Python module per capacity (§15.3)
* the assembly of those imported callables into the two dicts `RuntimeRegistry` expects
* a `build_bindings(runtime)` function returning `{"capacities": {...}, "matters": {...}, "startup": [...], "shutdown": [...]}`

It must never contain a class with business logic, a function that does real work, or any capacity implementation inline. If you find yourself writing `def recolte(self, params): ...` inside `bindings.py`, stop — that function belongs in its own file (§15.3).

`build_bindings` may be `async def` or plain `def` — the registry calls it and awaits the result only if it is awaitable (`inspect.isawaitable`), so either works. Prefer `async def` when any capacity module needs async setup at import/bootstrap time; plain `def` is fine otherwise.

The optional `startup` list declares callables with the same assembly discipline as `shutdown`. After the generic runtime connects
and sends `wrapper_ready`, it invokes startup hooks once, with wrapper authority, and schedules any awaitable they return.
The receive loop remains available for Responses to their outbound intentions. A synchronous hook can publish a Task holding a
startup resource so that Capacities depending on it can await that Task. Readiness announces the transport and binding availability.
When the connection closes, startup tasks are cancelled and awaited before shutdown hooks run. Unexpected asynchronous failures
are recorded by the runtime as `startup_hook_failed`.

### 15.3 One File Per Capacity, Named After the Capacity

Each capacity gets its own Python file, named after the capacity's Brique name with `.` replaced by `_`. A capacity named `import.recolte` lives in a file `import_recolte.py`. A capacity named `image.photo_au_hasard` lives in `photo_au_hasard.py` if it is the only capacity of that context, or `image_photo_au_hasard.py` if disambiguation against a sibling context's capacity is needed — but the mechanical rule is always: take the capacity's exact Brique name, replace every `.` with `_`, add `.py`.

Each capacity file exposes one callable — a plain function, an async function, or a bound method of a small local class if the capacity needs to share state with a handful of closely related helpers (private helper functions in the same file are fine; a full service class shared across many files is not — if you need that much shared state, it belongs in a matter, per §10, not smuggled into a shared object).

Wrap the callable's definition in the standard traceability tag from §16:

```python
# capacity/import_recolte.py
from __future__ import annotations
from pathlib import Path

# <brique:capacity name="import.recolte">
async def import_recolte(params: dict) -> dict:
    folder_path = str(params.get("folder_path", "")).strip()
    if not folder_path:
        raise ValueError("folder_path is required")
    # ... actual work ...
    return {"created_matter_ids": [...], "deleted_matter_ids": [...], "skipped": [...]}
# </brique:capacity>
```

Where these files live relative to `bindings.py` depends on whether the capacity belongs to the wrapper's own boundary context or to a contributing subcontext (§11.1). For a capacity owned directly by the boundary context, the file sits next to `bindings.py`:

```
<boundary_context_dir>/code/<wrapper_name>/
  bindings.py
  demo_echo.py
```

For a capacity owned by a contributing subcontext `child`, the file lives inside that subcontext's own tree — never physically inside the wrapper root's `code/<wrapper_name>/` directory, because the subcontext owns its own capacity descriptor (`child/capacity/<name>.json`) and its own code should sit next to it:

```
<boundary_context_dir>/                    (wrapper root, e.g. photographie/)
  code/<wrapper_name>/
    bindings.py                            (pure import + assembly, imports across into child/)
  child/                                    (e.g. image/)
    capacity/<cap_name>.json
    code/<wrapper_name>/
      <cap_name_with_underscores>.py
```

`bindings.py` imports each capacity file directly — flat, no intermediate aggregator file per contributor. Use `importlib` to load a module from an explicit path (this repository's contributing contexts are not on `sys.path`, so a plain `from child.code... import ...` does not resolve):

```python
# code/<wrapper_name>/bindings.py — PURE IMPORT, no business logic below this line
from __future__ import annotations
import importlib.util
from pathlib import Path
from typing import Any

THIS_DIR = Path(__file__).resolve().parent

def _load(rel_path: str, symbol: str):
    module_path = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(module_path.stem, module_path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"failed to load {module_path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    fn = getattr(module, symbol, None)
    if not callable(fn):
        raise RuntimeError(f"{module_path} does not export {symbol!r}")
    return fn

# capacities owned by this boundary context
demo_echo = _load("demo_echo.py", "demo_echo")

# capacities owned by the contributing subcontext "image"
import_recolte = _load("../../image/code/import/import_recolte.py", "import_recolte")
photo_au_hasard = _load("../../image/code/import/photo_au_hasard.py", "photo_au_hasard")

def build_bindings(runtime) -> dict[str, Any]:
    return {
        "capacities": {
            ("", "demo.echo"): demo_echo,
            ("image", "import.recolte"): import_recolte,
            ("image", "image.photo_au_hasard"): photo_au_hasard,
        },
        "matters": {},
        "shutdown": [],
    }
```

The tuple key's first element is always the capacity's own context, relative to the wrapper root (`""` for the boundary context itself, `"image"` for the `image` subcontext) — this must match `brique.rel_ctx` in that capacity's own `capacity/<name>.json` descriptor exactly, and it is also the value that capacity's own code must pass as `from_context` on every outbound intention it issues (§11.1).

### 15.4 Reading the Contract Before Writing the Capacity

Before writing a capacity file, read its descriptor — `capacity/<name>.json` in the context that owns it. This descriptor is the source of truth (§7), not a convention to guess. It tells you:

* `brique.rel_ctx` — the context-relative key to use in `bindings.py`
* `brique.wrapper` — which wrapper this capacity must be bound in
* `functional.#root.inputs.params` — exactly which params to read from the `params` dict, and nothing else
* `functional.#root.inputs` `@matter` entries, if any — which matter refs the capacity expects, and whether to read them natively (§10.1) or via `matter.read`
* `functional.#root.outputs.payload` — the exact shape of the dict to return
* `functional.#root.outputs.@matter` — which matters this capacity is expected to create/write/delete as a side effect

Do not invent params, do not invent output fields, and do not add matter side effects the contract does not declare (Rule 4 of the engine bootstrap applies here just as much as it does to engine-native capacities).

### 15.5 Matter Bindings Follow the Same One-Symbol-Per-Purpose Discipline

A matter binding is not a capacity, so it does not get its own file under the one-file-per-capacity rule — but it still must not be defined inline inside `bindings.py` beyond the dict entry itself. Put the read/write accessor functions in a small dedicated module (e.g. `<matter_name>_state.py`) next to the capacity files that use them, and import them into `bindings.py` the same way:

```python
# demo_cache_state.py
_cache = "cold"

def read_cache() -> str:
    return _cache

def write_cache(value: object) -> dict:
    global _cache
    _cache = str(value)
    return {"ok": True, "value": _cache}
```

```python
# bindings.py
read_cache = _load("demo_cache_state.py", "read_cache")
write_cache = _load("demo_cache_state.py", "write_cache")

def build_bindings(runtime):
    return {
        "capacities": {...},
        "matters": {
            ("", "demo_cache"): {"read": read_cache, "write": write_cache, "notify_on_write": True},
        },
        "shutdown": [],
    }
```

### 15.6 A Note on Older Code in This Instance

The wrappers of the template follow §15.2–§15.3, but an instance built from an older one may hold wrappers that predate this convention (recognizable by a single large `bindings.py` containing full service classes with business logic inline, or by one `capacities.py` grouping the capacities of a context). This document is the reference going forward: write new capacities following §15.2–§15.3, and if you are asked to touch an old-style wrapper, prefer extracting its capacities into the one-file-per-capacity layout over adding more inline logic to it.

### 15.7 Outbound Calls From Capacity Code

Inside a capacity file, reach the engine through the `runtime` object passed to `build_bindings` — capture it in a closure or pass it explicitly if the capacity function needs it:

```python
# capacity/import_recolte.py
async def import_recolte(runtime, params: dict) -> dict:
    response = await runtime.outbound.emit_and_wait(
        to_context="/root/photographie/image",
        to_cap="matter.create",
        to_type="matter",
        from_context="image",          # this capacity's own context, relative to the wrapper root — never ""
        from_cap="import.recolte",     # this capacity's own exact name — never a placeholder
        params={"matter_id": "photo_x", "matter": {...}},
        timeout_s=15,
    )
    ...
```

Bind it as `functools.partial(import_recolte, runtime)` in `bindings.py`, or wrap it in a one-line closure at load time — either way, `bindings.py` stays assembly-only; the closure/partial is mechanical wiring, not business logic.

`from_context` and `from_cap` are mandatory in practice (§11.1) — never rely on the `""` default once more than one context contributes to the same wrapper root.

---

## 16. Bindings as Traceability Metadata

This section defines how wrapper code binds to Brique abstractions for navigation and auditability. Bindings are **implementation metadata** — comments that establish traceability between Brique elements and native code. They do not affect runtime execution; the actual binding that the engine uses is the dictionary entry in `bindings.py` (§15), not the tag.

### 16.1 Scope

Bindings exist only for the wrapper layer. They describe:

* which Brique elements have native implementation
* which external elements are used as dependencies

They are used for:

* traceability
* auditability
* code navigation

### 16.2 Wrapper Root

The **wrapper root** defines a single native execution and linkage domain — a compiled binary, a script runtime, a loaded module. Two elements belong to the same wrapper root if they can interact directly through native code without using the Brique engine.

The wrapper root determines dependency resolution:

* `wrapper_internal` → native resolution possible
* `engine_external` → requires engine mediation

### 16.3 Bindable Elements

**Context** is not bindable. It is implicit through file location and project structure.

**Capacity** — a wrapper-implemented capacity must be bound:

```
# <brique:capacity name="...">
...
# </brique:capacity>
```

**Matter** — a wrapper-implemented matter must be bound when it has native representation:

```
# <brique:matter name="...">
...
# </brique:matter>
```

**Schema** — binding is optional; only bind if it has a native representation (for example a TypeScript type, interface, or validation function whose shape is meant to track a schema descriptor's `functional.fields`). A schema descriptor defines the expected shape of key-value pairs — field names, types, required/forbidden fields — not a matter's live content and not the physical substance behind a matter (that distinction belongs in the matter descriptor's own `functional`, e.g. `substance_type`/`substance_mode`, never in schema):

```
# <brique:schema name="...">
```

Do not reach for `<brique:matter>` to reference a schema, even informally in a comment — `matter` binds a wrapper's native representation of a matter's live content, a different element with a different nature. Use `<brique:schema>` for shape/contract references, `<brique:matter>` only for live-content bindings.

### 16.4 Section Binding

A section binding links a DSL section to a native implementation entry point:

```
<brique:section id="#...">
```

It binds only the entry point — not the full implementation, not internal helpers. Flow operators must never be bound.

### 16.5 Dependency Binding

Required when an element is used as input (invoked, read/written, used in computation, transformation, or validation) and is outside the current context — a parent context, a child context, or any other context. Comments, documentation references, and unused declarations do not count as usage.

Each dependency declares a signature: `capacity`, `matter`, `native`, or `schema` — describing what the wrapper expects, not how it is implemented.

```
<brique:import
  name="..."
  signature="..."
  description="..."
  resolution="wrapper_internal | engine_external">
```

* `wrapper_internal` — same wrapper root, resolved natively (import, include, direct call, interface, injection)
* `engine_external` — outside wrapper root, resolved via engine (intention, routing, execution family)

### 16.6 Non-Goals

Bindings do not define algorithms, enforce code structure, replicate DSL flow, define runtime routing, replace the engine registry, or guarantee correctness.

### 16.7 Binding Lifecycle and Maintenance

Bindings are created and maintained by the LLM as part of the bidirectional transformation between Brique metadata and wrapper code. The LLM is responsible for generating bindings when producing wrapper code from Brique elements, updating bindings when code evolves, updating bindings when Brique metadata evolves, and preserving semantic alignment between DSL, metadata, and implementation. Bindings are a living semantic artifact, not a static annotation.

They enable navigation in both directions: Brique → Code (identify where capacities, matter, and sections are implemented) and Code → Brique (reconstruct or update Brique elements from wrapper implementation).

Automated scripts, where used, verify structural consistency, not semantic correctness — presence of required bindings, validity of referenced names, existence of referenced Brique elements, section identifier consistency with the DSL, absence of forbidden bindings (e.g. flow bindings), consistency of dependency resolution (`wrapper_internal` vs `engine_external`). They must not attempt to validate algorithms, interpret morphing correctness, or infer missing bindings semantically.

> The LLM ensures semantic coherence. The verification layer, where present, ensures structural integrity.

---

## 17. Placement and Transit

This section is a decision aid. It tells a wrapper where state lives, in which form a parameter travels, and which path a call takes. Each chart ends in one answer.

> Status: the Python, Go, C++ and Rust reference runtimes implement address-driven parameter transit. Hosted code gives `call`/`Call` a destination address and ordinary values; it never selects `@object`, `@file` or a transient Matter. A semantic Matter still comes back as a `MatterRef` and remains explicit. Python additionally supports the optional direct in-process call path; Go, C++ and Rust currently route `Call` through the engine.

### 17.1 State Is Matter, Transit Is Not

* **State** is what must last beyond the call that produced it. It is always a matter.
* **Transit** is what one capacity hands to another so that the second can work. Its receiver consumes it. It is not durable state, although a cross-instance transfer may use an ephemeral Matter as its physical carrier.

A capacity stays stateless: a transit value that nobody consumed by the end of the call is released, never kept.

A temporary object that only lives for a call is therefore not a matter: it travels as `@object` (or `@file`), see §17.3.

### 17.2 Where Does This State Live?

Chart A, in order:

1. Must it outlive the call? No: it is transit, see §17.3.
2. Must it survive the wrapper process? No: `substance_mode=wrapper` (§10). Its content must be rebuildable from durable state.
3. Must anything other than the owning wrapper read or write it directly (another wrapper, a DSL plan, a UI)? Yes: `substance_mode=brique`, managed by the engine. No: `substance_mode=ext_ref`, a file managed by the owning wrapper.

Size, access frequency and write pattern do not change the mode. They select the file format: append-only data is a line-framed file (JSON Lines), data replaced as a whole is a JSON file, data written once is a plain file.

Wrapper-owned `ext_ref` matters:

* The locator is the absolute path of the file. The file lives in the matter directory, next to its descriptor.
* The engine does not serve the substance of an `ext_ref` matter. Readers outside the owning wrapper go through a capacity of that wrapper.
* For a JSON Lines matter, `functional.schema_ref` is the schema of **one line**.
* The owning wrapper is the only writer. Where the platform offers it, a file lock guards against a second writer during a restart.
* A line is committed only once its terminating LF is written, in a single append. At open, an unterminated last line is ignored and cut.
* A state replaced as a whole is written to a temporary file in the same directory, then renamed over the target.
* Durability: the `files` helpers flush the content (`fsync`) before the rename, then the folder after it (best effort: some platforms cannot sync a folder), so a replacement survives a power cut. The engine's own Matter writes are flushed only with `durable_writes` (root `context.json`, `matter` block): by default a write survives the process stopping, not a power cut.
* Deleting the matter removes its descriptor. The engine's delete operation takes an opt-in option that also removes the file at the locator of an `ext_ref` matter (engine support pending). Without it, the owning wrapper removes the file itself.

### 17.3 In Which Form Does This Parameter Travel?

A capacity declares what it needs: a parameter name and a schema. It declares nothing about how the parameter arrives. The caller chooses the form, the runtime resolves it.

| Form | On the wire | Use |
|---|---|---|
| value | the value itself | small, at most 64 KiB serialized |
| semantic Matter | an existing reference in `intention.matters`; in a result, `{"context","id"[,"mode"]}` in `payload` (§10.1) | the data is already state; the capacity receives a `MatterRef` |
| transient `@matter` | `{"@matter":"<id>","context":"...","consume":true,...}` | large or binary transfer to another Brique instance or engine |
| `@file` | `{"@file": "<absolute path>", "format": "json"}` | too large for the payload, or the receiver is in another wrapper of the same filesystem-backed instance |
| `@object` | `{"@object": "<name>", "wrapper": "<wrapper_name>", "type": "<type tag>"}` | the receiver is in the same wrapper |

`@matter`, `@file` and `@object` are reserved keys: an exact reference shape carrying one of them is transport metadata, never business data.

Chart B, in order:

1. Is it already a semantic Matter? Keep its `MatterRef` in `intention.matters`.
2. Is it null, boolean or numeric? Value. Is it text no larger than 64 KiB in UTF-8? Value. Larger text is bulk and continues below despite being a scalar.
3. Is the receiver a capacity bound in this wrapper? `@object`.
4. Is the address internal to this filesystem-backed Brique instance? Small: value; large text, structured data or binary: `@file`; above the configured safe file-transit ceiling, transient Matter.
5. Does the address cross an instance or engine boundary (`@ext_*`)? Small: value; large text, structured data or binary: a transient Matter created in the destination context.

The 64 KiB threshold is fixed. It is not configurable for now. Every runtime measures it the same way, so the same value takes the same form whatever the language of the wrapper or of the text: a text by its UTF-8 bytes; any other value by its reference serialization, **compact JSON in UTF-8** without ASCII or HTML escaping, a string escaping only the quote, the backslash and the control characters (`\b \f \n \r \t` in two bytes, the others as `\u00XX`). A C++ value is measured on that serialization, not on the JSON text the hosted code wrote (spacing and `\u` escapes do not count). The corpus `wrapper/vectors/transit_values.json` fixes values on both sides of the limit. The serialization of a message on the wire may differ (Python escapes non-ASCII there): only the measure is shared.

**`@file`** is transit only, never state. The producer writes it in `<context tree>/.../tmp/wrapper_<wrapper_name>/transit/`. `format` defaults to `json`. The receiver accepts only this path shape (an absolute path whose directory is `transit`, under `wrapper_<name>`, under `tmp`, and whose name starts with `transit_`) inside its instance context tree, rejects a symbolic link anywhere between the tree and the file, and deletes the file after reading it. Runtimes therefore write and exchange canonical paths. The same check guards the release of an unconsumed reference: a reference that does not point to a transit file is left alone, never deleted. Consequently `@file` requires the wrappers to share that context-tree filesystem.

**`@object`** is posted by the caller in a wrapper-local table and removed by the receiver with a single `take`. When the receiver supplies an expected type, the stored tag must match exactly; an absent tag is then a mismatch. The check happens before the entry is removed. The table is thread-safe. Names are unique and never start with `$`, because the DSL resolves strings that start with `$`. A reference is valid only in the posting wrapper: a different `wrapper` fails with a typed error.

**Transient `@matter`** is created automatically in the destination context with `substance_mode=brique` and `brique.transient=true`, uploaded through the Matter HTTP data plane, and carries its format, committed revision and byte size. `get` first verifies that descriptor marker, then reads the complete substance, verifies revision and size, decodes it, and calls guarded `matter.delete`. A forged reference cannot authorize deletion of an ordinary Matter, and a read or decoding failure never deletes its carrier. The producer deletes the transient Matter after a definitive delivery failure and records an expiry in its descriptor for abandoned-transfer cleanup.

**List parameters.** A parameter that is a list is the one case where the runtime looks inside a value, one level deep. When a list is too large to stay inline as a whole (more than 64 KiB serialized) and the receiver is not in this wrapper, each element is given the form its own size and nature call for (chart B), so a few large elements become references and the others stay inline. An element is decided as a whole: a list inside a list, or an object, is one element. The corpus `wrapper/vectors/transit_lists.json` fixes these rules for every runtime (emission, reception, locality of a target, Matters under one name). The per-element result is used only if it is small enough to travel inline; otherwise what was posted is released and the whole list travels as one `@file` or transient Matter, as for any large value. A receiver in this wrapper still gets the whole list as one `@object`. On the receiving side, `get(name)` on a list parameter resolves the references among its elements and returns the list; a list without reference is returned as it is. Unconsumed references inside a list are released at the end of the call like any other.

Runtime operations share the same semantics in every language:

* `get(name)` lazily resolves and memoizes inline values, `@object`, `@file`, and transient `@matter`; hosted code always receives the decoded value. Potentially large serialization, disk and HTTP work stays off the communication event loop.
* A result is plain data: no runtime emits the value a capacity returns as references (a result that could exceed the 4 MiB message returns a Matter reference). The result of a call is read like parameters: `get(name)` resolves any reference it holds, so a caller never needs to know how a value travelled. The agentic cores resolve the references of the results of their own calls the same way.
* A semantic Matter is different: `get(name)` returns its `MatterRef` without reading it, and `matter(name)` returns the typed reference of either an incoming Matter or a result field in the wire form of §10.1. Revision, range, append and lease semantics remain explicit.
* `emit(value, target_address)` picks the form from chart B. Hosted code never supplies `local` or a transport kind. A semantic `MatterRef` is moved to `intention.matters`; a transient Matter remains an ordinary parameter reference so `get` can consume it automatically.
* The caller is local when its origin context is under the wrapper's boundary context and its origin capacity is bound in the wrapper's registry. A DSL capacity is never local.

Lifecycle:

* A reference has a single consumer. To pass a value on, a capacity emits a new reference. To send it to several receivers, it emits several.
* If the target is not found, or answers with an error, the producer releases what it posted. If the call times out it does not: the callee may still be about to take it. Without a response to wait for (`await_response=false`) the producer cannot know and releases nothing. The receiving runtime releases the unconsumed transit references of a call when it ends, and so does the calling capacity for the references it received in the results of its own calls. At startup the wrapper deletes what is left in its transit directory.
* Transit references are never persisted in business data or journals. A transient Matter persists only its payload for the bounded lifetime of the transfer.
* The DSL relays these references as opaque values between calls and never resolves them.

### 17.4 Which Path Does This Call Take?

Chart C, in order:

1. The call comes from outside the wrapper: through the engine (imposed).
2. Internal call and tracing wanted: through the engine.
3. Otherwise, if the capacity is bound in this wrapper: direct call. If not: through the engine.

Whether to trace is a configuration and the architect's decision. The engine records intentions that pass through it according to the context trace level (`minimal`, `normal`, `debug`).

Hosted code calls with one address-driven operation: Python `await runtime.calls.call(to={...}, params=..., direct=False)`, Go `params.Call(Address{...}, values)`, C++ `runtime.call(TransitTarget{...}, values)`, Rust `params.call(&Address::user(context, cap), args)`. The runtime derives every parameter representation from that address. Python's `direct=True` makes a plain function call when the capacity is bound in the same wrapper; Go, C++ and Rust currently keep engine routing. Reading is respectively `await params.value(name)`, `params.Value(name)`, `params.value_raw(name)`/`string_value(name)`, and `params.value(name)`/`bytes(name)`.

The two paths behave the same for hosted code where the runtime is concerned:

* The timeout is an inactivity budget in both. On the direct path `notify_running` renews it, as a `running` response does on the engine path. With no `timeout_s`, the engine path uses `BRIQUE_CALL_SILENCE_MS` (10 s) and the direct path does not time out. When a direct call times out, its task is cancelled and awaited through its cleanup before its unconsumed transit references are released.
* The runtime's own errors are the same: unknown capacity, unresolvable reference, exhausted budget (`asyncio.TimeoutError`).
* The caller's intention stays the current one on the direct path, so `running` acknowledgements keep acknowledging the caller's own call.
* They differ on one point only: an exception raised by the called capacity propagates natively on the direct path, and arrives as a `CapacityCallError` carrying the engine's error code on the engine path.

---

## 18. Contractual Validation of Wrapper-Backed Capacities

A wrapper realizes a Capacity; it is not the source of that Capacity's behavioral guarantees. The exposed
`functional.#root.transformation_contract` remains the reference. Unit tests of hosted code stay beside the implementation and may use
the language's own test tools. Contract tests instead belong to the Context that declares the Capacity, are written in Python, target
the Capacity reference rather than a wrapper, and are executed through `/root/validation/capacity.validate`.

Use one file per Capacity, `test_<capacity_name>_contract.py` (dots become underscores). Shared test fixtures belong in support modules without contractual test methods.

Each contract test declares the clauses it exercises with `@covers`, using the generated guarantee `id` together with its complete
`description`; an array position alone is not a readable coverage reference. The association gives deterministic coverage of `morphing`,
`invariants`, `success`, and `failure`; it does not by itself judge whether the assertions adequately test their meaning. The validation
report keeps contract coverage, execution results, waivers, unsupported experiments, and implementation code coverage distinct.

Contractual validation belongs to the whole Capacity movement:

```text
current contract -> bound realization -> contractual experiment -> observations
       ^                                                        |
       +---------------- semantic review and evolution <--------+
```

During initial development, the contract supplies the guarantees, the descriptor selects the realization, and the tests construct
experiments that make each guarantee observable. During later maintenance or adoption of an existing wrapper, the same movement is read
in the other direction: start from the current contract, recover its associated tests from the validation report, inspect what those
tests actually arrange and assert, then follow the binding into the implementation. This permits separate findings for an uncovered
guarantee, an inadequate experiment, and behavior apparently absent from the implementation.

Neither passing tests nor complete declared coverage prove that the wrapper realizes the whole contract. The association is a navigable
relation between contract clauses and test results. A human or LLM still reviews the semantic adequacy of the test and the corresponding
implementation. Conversely, implementation behavior with no contractual guarantee is not made contractual merely because a test exists.

The test chooses and prepares its experimental world:

* `FakeEngine` starts without implicit real-world state. The test may create simulated Matters and Structures, establish revisions,
  invoke transformations to reach a precondition, substitute dependencies, inject errors or conflicts, and observe calls and effects.
* `RealEngine` uses the validation wrapper's normal connection to the running Instance. Preparation and observation use ordinary Brique
  transformations under the wrapper's actual authority; effects are real and no rollback is implied.
* A real wrapper can be launched from its existing Context configuration behind FakeEngine. It communicates through the ordinary wrapper
  WebSocket Intention/Response protocol and must not be modified to know about FakeEngine. Unsupported simulated operations fail
  explicitly; they never fall through to the nominal Instance.

This makes the wrapper language irrelevant to the contractual test. The test addresses the Capacity and observes its public behavior,
not a Python, Go, Rust, or C++ function directly. A direct host-function call is appropriate only for an implementation unit test or an
explicitly declared substitution, never as an implicit substitute for the realization selected by the Capacity descriptor.

The detailed test API, precondition patterns, result meanings, security consequences, and current experimental limitations are in
`root/validation/document/capacity_validation.md`.

---

## 19. Summary

A wrapper is:

* one runtime membrane
* one process per wrapper name
* one bridge to code
* one resolver of capacities and matters

It is:

* minimal
* execution-focused
* context-aware
* bidirectional

For Python specifically: copy `main.py` and `requirements.txt` from `wrapper/python/code/` verbatim and use the shared library `wrapper/python/lib` (§15.1); write `bindings.py` as pure import-and-assemble, never business logic (§15.2); write one file per capacity, named after the capacity (§15.3); read the capacity's own descriptor before writing its code (§15.4).

For placement and transit: decide where state lives with chart A (§17.2), in which form a parameter travels with chart B (§17.3), and which path a call takes with chart C (§17.4).
