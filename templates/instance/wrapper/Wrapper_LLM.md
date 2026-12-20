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

# Wrapper — LLM Reference

Condensed operational reference. Full rationale: `wrapper/Wrapper.md`. Read that once if anything here is ambiguous; use this file for fast lookup while coding.

## Core facts

- Wrapper = runtime membrane, engine ↔ code. One process per `wrapper_name` per boundary context.
- Engine projects only capacities + matters. Descriptors carry no runtime symbols — bindings live in code (`bindings.py`), never JSON.
- Binding key: `(context_relative_path, brique_name) → live callable/accessor`. Dict lookup, static, loaded once at bootstrap.
- Wrapper resolution uses the explicit `brique.wrapper` name and the instance-wide registered wrapper boundary. A child Context can declare Capacities served by its parent's named wrapper: keep the descriptors, code contributions and contract tests in the declaring Context, set `brique.rel_ctx` to its path relative to the boundary, and register the matching binding. Each named wrapper has its own process. Shared source code may serve several identities, while each Capacity descriptor selects one wrapper. Agentic uses this arrangement for Rust and Python.
- Hosted code stays Brique-agnostic: no transport, no envelopes, no routing logic inside capacity code.
- Capacity is stateless between calls. Anything persistent → matter, not capacity-local state.
- An engine-delivered external call may arrive in `brique.wrapper/1`. The
  runtime propagates its opaque handle; never copy it into params, identity,
  correlation, logs, or capacity code. Python/C++ do this through execution
  context. Go capacity children must use `params.Call`, `params.Emit`, or
  `params.Outbound()`; `Runtime.Outbound()` is only for independent local work.
  Rust likewise: `params.call`, `params.emit`, `params.outbound()` or
  `params.store()`; `runtime.outbound()` is only for independent local work.
- Every capacity and Matter call is answered, even one with `await_response:false`; every runtime does it.

## Setting up a new Python wrapper

1. Copy verbatim into `<context_dir>/code/<wrapper_name>/`:
   - `wrapper/python/code/main.py`
   - `wrapper/python/code/requirements.txt`
   - **Never copy the runtime library.** It lives once in `<instance>/wrapper/python/lib/wrapper/` and `main.py` finds it by itself (walks up to `wrapper/python/lib`; `BRIQUE_WRAPPER_LIB` overrides).
   - **Never modify these files or the library.** They are the generic runtime, shared by every wrapper in this instance.
   - Go: copy `wrapper/go/code/{main.go,bindings.go,go.mod,go.sum}`; `go.mod` references the library with `replace brique/wrapper => <relative path to <instance>/wrapper/go/lib>` (one `../` per level between the wrapper and the instance root). List it in `build.watch` of the wrapper's `context.json` so a library change triggers a rebuild.
   - C++: copy `wrapper/cpp/code/{main.cpp,bindings.hpp}` and build with `-I<path to <instance>/wrapper/cpp/lib>`.
   - Rust: copy `wrapper/rust/code/{main.rs,bindings.rs,Cargo.toml,Cargo.lock}`; `Cargo.toml` references the crate with `brique-wrapper = { path = "<relative path to <instance>/wrapper/rust/lib>" }` (one `../` per level). Mode `compiled`, build `cargo build --release --quiet --locked --target-dir "$BRIQUE_WRAPPER_BUILD_DIR/target" && cp "$BRIQUE_WRAPPER_BUILD_DIR/target/release/wrapper_main" "$BRIQUE_WRAPPER_BUILD_DIR/<wrapper_name>"` (never a `target/` among the sources), run `./<wrapper_name>`. See `wrapper/rust/rust_wrapper.md`.
2. Declare in `context.json`:
```json
{
  "engine_config": {
    "communication": {
      "interfaces": [{"driver":"ws","name":"<wrapper_name>","type":"wrapper","config":{"path":"/wrapper/<wrapper_name>","egress_enabled":true,"ingress_enabled":true}}],
      "wrapper_boundary": ["<wrapper_name>"]
    },
    "execution": {
      "wrappers": [{"wrapper_name":"<wrapper_name>","mode":"interpreted","ready_timeout_ms":5000,"stop_timeout_ms":1000,
        "watch":["../../../../wrapper/python/lib"],"run":{"cmd":["python3","main.py"],"env_name":"env1","shell":false,"env":{"BRIQUE_WRAPPER_NAME":"<wrapper_name>","BRIQUE_MAX_CONCURRENCY":"16","BRIQUE_QUEUE_LIMIT":"256","BRIQUE_TRANSIT_MAX_BYTES":"67108864","BRIQUE_TRANSIT_TTL_SECONDS":"3600"}}}]
    }
  }
}
```
Source-change detection is off unless the wrapper entry sets `"source_check_interval_ms"` (e.g. `1000`). `watch` is relative to `<context_dir>/code/<wrapper_name>/` (the example assumes a context directly under the instance's `root/`; one `../` per directory level) and makes the engine restart the wrapper when the shared library changes.
Wrapper output is discarded unless `"run":{"log":{"enabled":true,"max_bytes":1048576}}` is set on the wrapper entry (off by default): the stdout/stderr of the process then go to `<context_dir>/tmp/wrapper_<wrapper_name>/wrapper.log` (bounded by `max_bytes`, one `.1` file kept; `/k/<secret>` is redacted), and a wrapper that exits before it is ready reports its exit status and last output lines in `ready_error`. Turn it on when a wrapper dies at startup without an explanation. Independently of that option, the LLM and agentic wrappers keep the real reason of an unexpected capacity failure in `<BRIQUE_WORKDIR>/unexpected_errors.jsonl` (one JSON line per failure), bounded the same way: 1 MiB, one `.1` file kept. In the LLM wrappers, only untyped failures are written, each under the `error_id` that the caller received with `internal / wrapper_capacity_failed`: search the file for that `error_id`. A refusal of the provider is typed (`inference`, with `details.reason`, `details.status` and `details.provider_message`, the provider's own message cut at 300 characters with the key and any key-like word masked) and is not written.
Wrapper defaults shown above: globally bounded execution, bounded pending queue, 64 MiB maximum serialized `@file` payload, one-hour transient lifetime. Responses and stop control bypass the work queue. A full queue refuses an awaited call with `code:"refused", details.reason:"busy"`, before running it; the runtime already asks again with a growing random pause (`BRIQUE_BUSY_ATTEMPTS`, 8 by default), so never write a retry loop for it. Python, Go, C++ and Rust automatically switch transit above the file limit to a transient Matter; use a semantic Matter explicitly only when data must survive.
3. Capacity descriptor (`capacity/<name>.json`) must set `brique.kind:"interpreted"`, `brique.lang:"python"`, `brique.wrapper:"<wrapper_name>"`, `brique.rel_ctx:"<context relative to wrapper root, "" if same as boundary>"`.

## The one rule that matters most

**`bindings.py` = pure import + assembly. Zero business logic.**

The Python runtime validates binding keys and callables at bootstrap. Invalid capacity symbols, matter accessors or lifecycle hooks fail startup immediately.

If `bindings.py` contains a function or class that does real work → wrong. Extract it.

## File layout — one file per capacity

Capacity name → filename: replace every `.` with `_`, add `.py`.
`import.recolte` → `import_recolte.py`. `image.photo_au_hasard` → `photo_au_hasard.py` (or `image_photo_au_hasard.py` if name collision across contributing contexts).

```
<boundary_ctx>/code/<wrapper_name>/
  bindings.py                 # pure import/assembly only
  <own_capacity>.py           # one per capacity owned by boundary ctx itself
<child_ctx>/                  # contributing subcontext, no wrapper of its own
  capacity/<name>.json
  code/<wrapper_name>/
    <child_capacity>.py       # one per capacity owned by child, physically lives here
```

`bindings.py` imports every capacity file directly and flat — no per-contributor aggregator module, no `capacities.py` grab-bag. Use `importlib` (contributing contexts are not on `sys.path`):

```python
# bindings.py — PURE IMPORT, nothing else
from __future__ import annotations
import importlib.util
from pathlib import Path
from typing import Any

THIS_DIR = Path(__file__).resolve().parent

def _load(rel_path: str, symbol: str):
    p = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(p.stem, p)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return getattr(module, symbol)

demo_echo = _load("demo_echo.py", "demo_echo")
import_recolte = _load("../../image/code/import/import_recolte.py", "import_recolte")

def build_bindings(runtime) -> dict[str, Any]:
    return {
        "capacities": {
            ("", "demo.echo"): demo_echo,
            ("image", "import.recolte"): import_recolte,
        },
        "matters": {},
        "startup": [],
        "shutdown": [],
    }
```

`build_bindings` may be `def` or `async def` — registry awaits it only if awaitable.

Use the optional `startup` list for wrapper-owned initialization that needs the engine. Bind a dedicated callable (for example
`functools.partial(start_configuration, runtime)`). After connecting and sending `wrapper_ready`, the generic runtime invokes the
hooks once with wrapper authority, before receiving requests. It schedules returned awaitables while the receive loop services
their Responses. A Capacity that needs an initialized resource awaits its initialization task. Keep the callable and the resource
initialization in their own module. Startup tasks are cancelled and awaited when the connection closes, before shutdown hooks.
Unexpected asynchronous hook failures are logged as `startup_hook_failed`.

Tuple key `(rel_ctx, cap_name)`: `rel_ctx` must equal that capacity's own `brique.rel_ctx` in its descriptor, exactly.

## Writing one capacity file

```python
# import_recolte.py
from __future__ import annotations

# <brique:capacity name="import.recolte">
async def import_recolte(params: dict) -> dict:
    folder_path = str(params.get("folder_path", "")).strip()
    if not folder_path:
        raise ValueError("folder_path is required")
    # ... work ...
    return {"created_matter_ids": [...], "deleted_matter_ids": [...], "skipped": [...]}
# </brique:capacity>
```

Rules:
- Sync or async function, or bound method of a small local class (helpers OK; shared cross-file service object NOT OK — that much shared state belongs in a matter).
- Params: read exactly what the capacity descriptor's `functional.#root.inputs.params` declares. Never invent extra fields.
- Return dict shape must match `functional.#root.outputs.payload` exactly.
- `@matter` side effects only if declared in `functional.#root.outputs.@matter`.
- **Always read the capacity's own `capacity/<name>.json` before writing its body.** It is the contract, not a convention to guess.
- Wrap the function body in `# <brique:capacity name="...">` / `# </brique:capacity>` comment tags (traceability metadata, not runtime-read).

## Calling out from a capacity (outbound intentions)

Native direct access only within the same wrapper root for a bound matter (`./...` ref). Everything else → outbound intention via `runtime.outbound.emit_intention(...)` / `emit_and_wait(...)`. To call another **capacity** with parameters, prefer `runtime.calls.call(...)` (next section).

```python
async def import_recolte(runtime, params: dict) -> dict:
    resp = await runtime.outbound.emit_and_wait(
        to_context="/root/photographie/image",
        to_cap="matter.create",
        to_type="matter",
        from_context="image",        # THIS capacity's own ctx, relative to wrapper root — never "" if shared wrapper
        from_cap="import.recolte",   # THIS capacity's exact name — never a placeholder
        params={"matter_id": "photo_x", "matter": {...}},
        timeout_s=15,
    )
```

Bind `runtime` via `functools.partial(import_recolte, runtime)` or a closure at load time in `bindings.py` — still assembly, not logic.

**Critical failure mode**: `from_context=""` / `from_cap=""` defaults are only safe when the wrapper root is the sole owner of the calling capacity. In a shared wrapper root (§ contributing subcontext above), omitting these silently breaks response routing — the call hangs to timeout, no error pointing at the real cause. Always pass both explicitly once more than one context contributes to a wrapper.

## Passing data between capacities (Wrapper.md §17)

**State and transit differ by lifecycle.** State must outlive the call. Transit is consumed by its receiver; across instances its physical carrier may be an automatically consumed Matter.

Chart A — where does this state live? In order:
1. Must outlive the call? No → transit (chart B).
2. Must survive the wrapper process? No → `substance_mode=wrapper`.
3. Does anyone but the owning wrapper read/write it directly (other wrapper, DSL plan, UI)? Yes → `brique`. No → `ext_ref`: absolute locator, file next to the descriptor, owned and written only by this wrapper.
Size and write pattern pick the file format only: append-only → JSON Lines, replaced as a whole → JSON via temp file + rename, written once → plain file. JSONL: a line counts only after its LF, written in one append; ignore and cut an unterminated last line at open. `schema_ref` of a JSONL matter = schema of one line.

Chart B — in which form does a parameter travel? In order:
1. Already a semantic Matter → `MatterRef` in `intention.matters` (untouched).
2. Scalar → value.
3. Receiver bound in this wrapper → `@object`: `{"@object","wrapper","type"}`, posted by the caller, taken once by the receiver.
4. Same instance/filesystem: small (≤ 64 KiB) → value; large or binary → consumed `@file`; above the safe file limit → transient Matter.
5. Address `@ext_*`: small → value; large or binary → transient `@matter`, created in the destination, read and guarded-deleted by `get`.
`@matter` / `@file` / `@object` are reserved exact reference shapes. Never persist them in business data or a journal.

In the capacity body you only declare the parameter name and schema. The form is the caller's choice:

```python
async def summarize(runtime, params: dict) -> dict:
    doc = await params.value("document")      # inline/@object/@file/transient @matter — same value
    src = await params.value("source")        # semantic matter → MatterRef, NOT read
    ...
```

- `await params.value(name, expect_type=None)` is lazy and memoized. A transient `@matter` is fully read, decoded, revision/size checked, then deleted. A semantic Matter still returns `MatterRef` and is never implicitly consumed.
- A semantic Matter has one wire form, in and out: `{"context","id"[,"mode"]}`. Incoming entries of `intention.matters` arrive under their `repr` (or `id`). `params.matter(name)` (Python) / `params.Matter(name)` (Go) / `params.matter(name)` (C++, Rust) gives a typed `MatterRef` for an incoming Matter or for a result field in that exact form, never reading it. A capacity returns a Matter by putting that object in its `payload`. A reference nested in a structured value is plain data.
- A reference has one consumer. To pass it on, emit a new one.
- Unconsumed references are released at the end of the call, by the runtime. You do not clean up.

Chart C — which path does a call take? From outside the wrapper → engine. Internal and trace wanted → engine. Otherwise capacity bound here → direct, else engine. Tracing is the architect's configuration, not your choice.

```python
res = await runtime.calls.call(
    to={"context":"image", "cap":"resize", "type":"user"},
    params={"image": big_bytes, "width": 256},
    direct=False,          # True = plain function call, only for a capacity bound in this wrapper
    timeout_s=30,          # inactivity budget; renewed by runtime.notify_running()
)
out = await res.value("image")
```

`call` emits each parameter in the right form, moves every `MatterRef` to `intention.matters` with the parameter name as `repr`, picks the path, and releases what it posted if the callee is not found or answers with an error (not on an engine timeout). A timed-out direct call is cancelled and awaited through cleanup before release. Errors: a typed `CapacityCallError` (engine path: `Busy`, `RevisionMismatch`, `LineCountMismatch`, `ConnectionLost`, `NotFound`; carries the engine code, message and details), the callee's own exception (direct path), `asyncio.TimeoutError`. Use `emit_intention` / `emit_and_wait` directly only for non-capacity targets (`matter.*`, `meaning.query`, traces).

Returns are plain data in every runtime; do not return `@file`/`@object` yourself. The serialized control message is capped at 4 MiB; return a matter reference when a result could exceed it.

A temporary object remains transit. The runtime may create an ephemeral destination Matter only to cross an instance boundary; it is not a semantic binding and is deleted after successful `get`.

## Matter bindings

Same discipline: accessor functions in a small dedicated file, imported into `bindings.py`, never inlined there. Matter bindings are static, like capacity bindings.

```python
# demo_cache_state.py
_cache = "cold"
def read_cache() -> str: return _cache
def write_cache(value: object) -> dict:
    global _cache; _cache = str(value)
    return {"ok": True, "value": _cache}
```
```python
# bindings.py
"matters": {
    ("", "demo_cache"): {"read": read_cache, "write": write_cache, "notify_on_write": True},
}
```
`notify_on_write: True` → after the writer commits and releases the matter lock, the runtime emits `matter_written` to subscribers. Notification failure is logged and reported as `notification_failed:true`, but never turns the already committed write into a write failure. Don't hand-roll notification in the accessor.

## Long-running capacities

Say that you are still working, zero/one/many times, before the final `return`: Python `await runtime.notify_running()`, Go `params.NotifyRunning()`, C++ `runtime.notify_running()`, Rust `params.notify_running()`. No-op outside capacity execution — always safe. Does not replace the final return value. No descriptor flag needed.

For work that may last, ask for a heartbeat (a `running` at once, then one every `BRIQUE_HEARTBEAT_MS`, 3 s, until the block ends): Python `async with runtime.keepalive():`, Go `stop := params.Keepalive(); defer stop()`, C++ `wrapper::Keepalive alive(runtime);`, Rust `let _alive = params.keepalive();`. It is never automatic: ask for it where the work may last, never around code that could be stuck.

## Shared mechanisms — same behavior in Python, Go, C++ and Rust (Wrapper.md §14.1)

Use these; never rewrite them in a capacity. Rules are fixed in `wrapper/vectors/`.

| Need | Python | Go | C++ | Rust |
|---|---|---|---|---|
| Read/write Matters, guarded | `MatterClient(runtime, ctx)`: `read`, `read_text`, `read_many`, `read_lines`, `stat`, `exists`, `create`, `write(expected_revision=)`, `append_lines(lines, expected_line_count)`, `update(id, compute)` | `params.Store(ctx)`: `Read`, `ReadText`, `ReadMany`, `ReadLines`, `Stat`, `Exists`, `Create`, `Write(&rev)`, `AppendLines`, `Update` | `MatterClient::over(runtime, ctx)` (`matter_client.hpp`): same names, raw JSON strings | `params.store(ctx)`: `read`, `read_text`, `read_many`, `read_lines`, `stat`, `exists`, `create`, `write(id, content, Some(rev))`, `append_lines`, `update` |
| Take turns on shared state | `async with runtime.scheduler.critical(key, ...):` | `release := params.Critical(key, ...); defer release()` | `CriticalSection s(runtime.scheduler(), {key, ...});` | `let _section = params.critical(&[key, ...]);` |
| React to an error | `except Busy / RevisionMismatch / LineCountMismatch / ConnectionLost / NotFound` (all `CapacityCallError`) | `IsBusy`, `IsRevisionMismatch`, `IsLineCountMismatch`, `IsNotFound`, `IsOutcomeUnknown`; `err.(*CallError).Kind()` | `e.kind()`, `is_busy`, `is_revision_mismatch`, `is_line_count_mismatch`, `is_not_found`, `e.outcome_unknown()` | `is_busy`, `is_revision_mismatch`, `is_line_count_mismatch`, `is_not_found`, `is_outcome_unknown`; `CallError::kind()`; a `Timeout` |
| Declare a setting | `settings.declare(name, default, minimum, what=)` | `DeclareSetting(name, default, minimum, what)` | `declare_setting(name, default, minimum, what)` | `declare_setting(name, default, minimum, what)` |
| Look at the scheduler | `runtime.scheduler.stats()` | `runtime.Scheduler().Stats()` | `runtime.scheduler().stats()` |
 `runtime.scheduler()` then `stats()` |

Rules that go with them:
- A write is guarded: `expected_revision` (sent as a decimal string; a revision is above 2^53) or `expected_line_count`. A `RevisionMismatch` means read again; `update` does it for you, `BRIQUE_CAS_ATTEMPTS` times with a short random pause.
- A critical section is short: "read, compute, guarded write". Never hold it across an inference or a call that may last; never hold a parent's lock around a call on a child. Waiting for it gives the execution slot back.
- `ConnectionLost` (`outcome_unknown`): the call may have been executed — never ask again blindly. A timeout is the same.
- A large Matter is read through a one-shot lease (HTTP 409 = it changed meanwhile, the client reads again); a journal block above 240 KiB is appended through a lease.
- Settings are `BRIQUE_<NAME>` in `run.env`; the engine reads them at its start. `kill -USR1 <pid>` writes `$TMPDIR/brique_wrapper_tasks_<pid>.txt` (slots, settings not at their default, tasks). The table of settings is in Wrapper.md §14.1.3.

## User traces from wrapper code

Model as an outbound intention to a trace-writing capability (`trace_kind:"user"`, optional `intention_id`/`reason_code`/`user_text`). Never target `trace.inspect` (read-only reflexive capability).

## Traceability tags (comments only, not runtime bindings)

```
# <brique:capacity name="...">   ...   # </brique:capacity>
# <brique:matter name="...">     ...   # </brique:matter>
# <brique:schema name="...">                      (optional, only if schema has native repr — e.g. a type)
<brique:section id="#...">                          (DSL section entry point only, never internals, never flow ops)
<brique:import name="..." signature="capacity|matter|native|schema" resolution="wrapper_internal|engine_external">
```
`wrapper_internal` = same wrapper root, native call. `engine_external` = outside root, via intention.

## Contractual validation of a Capacity

The Capacity contract, not the hosted function, is the validation reference. Keep implementation unit tests in the implementation's
language. Put contractual tests in the Context that declares the Capacity and write them in Python for
`/root/validation/capacity.validate`; they target the Capacity reference, not a wrapper implementation.

Use one contractual test file per Capacity, `test_<capacity_name>_contract.py` with dots replaced by underscores. Keep shared preconditions and fixtures in support modules. The file associated with the Capacity contains its `@covers` declarations; interactions with other Capacities may be part of a scenario.

### The movement the LLM must preserve

Treat definition, realization, and validation as one traceable movement, not as independent files:

1. **Define and formalize.** Retrieve the current Capacity descriptor and read its complete `transformation_contract`. The contract fixes
   the guarantees to preserve; neither existing code nor existing tests may silently redefine them.
2. **Develop or inspect the realization.** Follow the descriptor's resolution and wrapper binding into the hosted implementation. Relate
   each contract guarantee to observable behavior and to the implementation paths that are meant to realize it. Keep language-level unit
   tests beside that implementation.
3. **Construct the contractual experiment.** Run `capacity.validate` once to obtain the current guarantees and their `{id, description}`
   pairs. In the declaring Context, associate tests with those guarantees and choose the necessary preconditions, FakeEngine or RealEngine,
   substitutions, observations, and cleanup.
4. **Interpret and iterate.** Run validation, then inspect uncovered, stale, ambiguous, skipped, failing, and unsupported results. Passing
   associations establish observations under their declared conditions; they do not replace semantic review of the assertions or
   inspection of the realization.

When taking over an existing wrapper, begin again from the current Capacity contract. Do not assume that its tests still describe the
current Capacity merely because they execute. Use the validation report to recover the guarantee-to-test map, read the associated test
body and its experimental world, then inspect the bound implementation. For every guarantee, ask separately whether a relevant test
exists, whether its assertions actually exercise the guarantee, and whether the implementation contains the behavior those assertions
are intended to observe. Report missing tests, insufficient experiments, and apparently unimplemented guarantees as distinct findings.

After a contract change, rerun validation before updating annotations. An unchanged clause keeps its content-derived id even if moved; an
added clause is uncovered; a removed clause leaves a stale reference; a reformulated clause produces a new id. Never replace an old id
mechanically just to restore green coverage: first decide whether the existing test and implementation still satisfy the new meaning.

- Associate every exercised `morphing`, `invariants`, `success`, or `failure` clause with `@covers`, copying both its generated `id` and
  complete `description` from the validation report. Never use an opaque array position by itself.
- Let the test choose `FakeEngine` or `RealEngine`; this is not a parameter chosen by the caller of `capacity.validate`.
- In either environment, the test owns its preconditions, action, observations, and cleanup.
- FakeEngine may construct state directly, invoke setup transformations, substitute dependencies, inject failures/conflicts, or launch the
  real configured wrapper through its normal protocol. It never falls back implicitly to the nominal Instance.
- RealEngine prepares state through ordinary Brique transformations with the validation wrapper's real authority. Its effects are real;
  there is no implicit rollback.
- Validate the realization named by the Capacity descriptor. Do not call a convenient host-language function directly unless the test
  explicitly declares that substitution.
- Contract coverage is not code coverage and is not proof that assertions are semantically sufficient.

Read `root/validation/document/capacity_validation.md` before implementing or validating contractual tests.

## Invariants (do not violate)

- One wrapper runtime process per wrapper name + boundary context. No per-subcontext process.
- Every binding resolves to a live symbol — no dynamic runtime registration (`register_capacity(...)` doesn't exist; bindings load once from `bindings.py` at bootstrap).
- Ordering is guaranteed per matter. A capacity runs its calls in parallel, and may wait for another call of itself; declare it serial (`@serial` in Python, `Serial: true` in Go, `serial = true` in C++, `serial_capacity` in Rust) to run one call at a time, in arrival order.
- Matter writes: no intermediate invalid state exposed — visible only as completed. Writes from a wrapper are guarded by revision or line count; use the Matter client.
- Communication loop must stay responsive; never block it on outbound waits.
- Excess concurrent work queues; never breaks the runtime. A saturated callee refuses "busy" before running; the runtime asks again, the capacity does not.
- State = matter, transit = `@file`/`@object`, never the reverse. A capacity keeps nothing between calls.
- Wrapper-owned files (`ext_ref`): single writer, atomic replace for state, a JSONL line is committed by its LF.
- Wrapper never does global routing / global context reconstruction / meaning interpretation — that's the engine's job.

## Known-bad patterns of older wrappers — do not copy

An instance built from an older template may hold wrappers that predate the one-file-per-capacity rule above:

- a `bindings.py` that implements full service classes with business logic inline (hundreds of lines);
- a `bindings.py` that is pure aggregation, but over one `capacities.py` per contributing context that groups several capacities in one
  file or class.

Do not use them as a template. If asked to touch one, prefer extracting its capacities into the layout above over adding more inline
logic or more capacities to the grouped file.
