# Remote instances of a pilot

## Specification

### 1. Responsibility

A pilot_definition may name other Brique instances it can reach. Its pilot then discovers what those instances offer as it discovers its own instance, and addresses an intention to one of them by saying which instance it means. The capacity references do not change: a pilot always writes `/root/...`; the instance is a separate statement.

Two words name every instance, in the declaration, in the intentions and in every result:

- `local`: the instance where the pilot runs.
- `@ext_<principal>` (or `@ext_<principal>~<machine>`): another instance, under the principal name this instance registered for it (`brique-sec principal add`, `peer add`).

Only a pilot_definition (a Matter pilot) declares remote instances. A Capacity pilot is a deterministic workflow: an intention of its plan is always local.

### 2. Who decides

The sending instance has no policy for what another instance does. The instance that receives an intention decides it, with its own security policy (`brique-sec`): a principal, its grants, its peer. Agentic applies nothing more on the way out than the check that the instance is declared, because it must know where to send.

- The policy of the pilot (`allowed_capacities`, `forbidden_capacities`, `allowed_contexts`, `forbidden_contexts`) applies to local intentions only, as before.
- A remote refusal is an ordinary error Response, as the receiving instance gives it: `unauthorized` for a capacity that is not granted, `not_found` for a resource that may not be read or does not exist (the two are indistinguishable by design).
- A user capacity of another instance runs with the rights of its caller there, unless the receiving instance grants it `--as-owner`. A remote capacity that writes anything needs that grant.

### 3. Declaration

In the pilot_definition (`/root/agentic/pilot/schema/pilot_definition_data`):

```json
"remote_instances": [
  { "address": "@ext_peer", "description": "Instance of the partner team: formal reasoning resources." }
],
"limits": { "remote_discovery_timeout_s": 5 }
```

- `address` is `@ext_<principal>` or `@ext_<principal>~<machine>`: letters, digits, `_`, `-`, `.` in the names, no `:` and no `/`. Each address appears once. `local` is reserved.
- `description` says to the pilot what the instance is for. It is optional.
- `remote_discovery_timeout_s` (default 5, from 1 to 60) bounds how long a discovery waits for one remote instance.

Being declared does not make an instance reachable: it must also be a peer of this instance (`brique-sec peer add`), and grant something to it.

On this side, a restricted agentic wrapper (`local.agentic_core_python`, `local.agentic_core_rust`) sends to another instance only when it holds `send` on that peer (engine/SECURITY.md §3.11): `brique-sec grant add local.agentic_core_rust send @ext_peer`. Without it every remote intention, discovery included, is refused at once by this instance (`unauthorized`, journaled `egress_denied`) and the instance is reported not connected.

### 4. Addressing an intention

A `pilot_intention` gains one optional field, `instance`: `local` or the address of a declared remote instance.

```json
{ "target_capacity": "/root/reasoning/z3/constraint.solve", "instance": "@ext_peer", "parameters": {...}, "await_response": true }
```

- `agentic_core` turns it into the external address at dispatch: the context `/root/reasoning/z3` becomes `@ext_peer:/root/reasoning/z3`. The model never writes an `@ext_` address in `target_capacity`: there it stays invalid.
- Absent `instance` means `local`, except for the two discovery capacities (section 5).
- An instance that is neither `local` nor declared makes the output invalid (a correctable validation error, before any effect).
- `read.meaning` and the other readers are addressed like any capacity: with `instance`, they read the element on that instance.
- `read.document` with `instance` reads a Document of that instance: its content comes back in `data` (inline, at most 256 KiB per call, range after range with `data_range` for a larger one), never as a path of the other machine. A local pilot asks `data: true` to receive the content the same way.
- An intention to `/root/agentic/runtime/pilot.launch` with a remote instance launches a pilot on that instance: an ordinary remote call, whose continuity lives over there. The local check of the launched pilot's reference against the policy applies to a local launch only.

### 5. Discovery across instances

Two capacities are discovery: `/root/vocabulary.query` and `/root/meaning.query`. Without `instance`, `agentic_core` sends the same query to the local instance and to every declared instance at once, waits for each remote one at most `remote_discovery_timeout_s`, and gives the pilot one Response. With `instance`, only that instance is asked, and the Response has the same shape.

Every discovery Response says which instances answered:

```json
"connected": ["local", "@ext_peer"],
"not_connected": { "@ext_bob": "timeout" }
```

`not_connected` gives the reason of each instance that gave nothing: `timeout`, or the error code of its Response (`unauthorized`, `unavailable`, ...). An instance that is not connected is information, never a failure of the query: the Response is an error only when no instance answered.

**vocabulary.query: one merged vocabulary.** The vocabularies of the connected instances are merged into one: the same nested paths, and under each path the union of the values, sorted and without duplicates. The pilot sees one world of possibilities; where a value lives, `meaning.query` says.

```json
{ "axis": "objective", "path": "cognition",
  "vocabulary": { "reasoning": { "method": ["constraint_resolution", "deduction"] } },
  "connected": ["local", "@ext_peer"], "not_connected": {} }
```

**meaning.query: every result says where it comes from.** The rows of all the connected instances are given together, local first then in the declared order, each with its `instance`. Its `ctx_id` is the path on that instance, unchanged.

```json
{ "result": [
    { "instance": "local", "ctx_id": "/root/reasoning/prolog", "element_type": "capacity", "name": "logic.solve", ... },
    { "instance": "@ext_peer", "ctx_id": "/root/reasoning/prolog", "element_type": "capacity", "name": "logic.solve", ... } ],
  "connected": ["local", "@ext_peer"], "not_connected": {} }
```

To use a row, the pilot addresses its `ctx_id` with its `instance`. `limit` applies to each instance; `truncated` lists the instances whose own answer was truncated.

### 6. The cognitive vocabulary of the activation

The collection made at each effective activation (`/root/agentic/runtime/document/cognitive_vocabulary`) is the same discovery: one merged vocabulary of the local and the declared instances, with the same bounded wait. The section of the system text gives it, then which instances answered:

```
## Cognitive vocabulary
Semantic paths and values present under objective.cognition, merged over the instances: local, @ext_peer.
Not connected: @ext_bob (timeout).
<the merged vocabulary as JSON, keys sorted>
```

When remote instances are declared, the stable system text also lists them, with their description, and says how to address one: the field `instance`, `local` by default; discovery asks every instance when `instance` is absent.

### 7. Responses in the continuity

- The `capacity_intention` line of the journal carries `instance` when it is not local.
- The `capacity_response` message of a remote intention has `from` set to the external address of the capacity (`@ext_peer:/root/reasoning/z3/constraint.solve`) and `content.instance` set to the instance. `content.response` stays the Response as it came.
- An explicit remote intention keeps the ordinary inactivity budget of an awaited call (60 s, renewed by every `running` of the callee): a stopped instance gives no answer at all, and the pilot gets a timeout error when that budget runs out.

### 8. What stays local

- Memory: an element of another instance is never captured as an encounter, memorized or evoked. A memory candidate names a local Context.
- Requirements: a Requirement expresses a need of this instance.
- The policy of the pilot (section 2).
- The vocabulary of Requirements (`objective.requirement.meaning`), which never enters the cognitive vocabulary.

### 9. Measured behaviour (29 November 2026, two local instances)

| Call from the local instance to `@ext_peer` | Result | Time |
|---|---|---|
| `vocabulary.query`, `meaning.query`, `read.meaning`, `read.capacity` | answered by the other instance | 0.01 s |
| A granted user capacity that writes a Matter, without `--as-owner` | refused by the receiver (`matter.write` in its denial journal) | 0.01 s |
| The same with `--as-owner` | answered | 0.01 s |
| A capacity that is not granted | `unauthorized` | 0.01 s |
| `read.document` | `refused/external_instance_not_supported` before the change of 29 November 2026; since, the content in `data` | 0.01 s |
| An undeclared peer (`@ext_nobody`) | `unavailable/external_peer_unknown` | 0 s |
| The same calls made by a restricted agentic wrapper without `send` | `unauthorized`, journaled `egress_denied` by the sending instance | 0 s |
| A stopped instance | no answer until the caller's own timeout | the timeout |

**At the pilot level (30 November 2026).** A pilot on one instance, its agentic wrapper restricted and holding `send` (engine/SECURITY.md §3.11), the fake model, ten messages per line:

| Declared remote instances | One message (median, max) | Each intention (median) |
|---|---|---|
| none | 121 ms, 128 ms | `vocabulary.query` 6 ms, `meaning.query` 7 ms |
| one, answering | 164 ms, 173 ms | merged `vocabulary.query` 15 ms, tagged `meaning.query` 18 ms, a remote `logic.solve` 20 ms |
| one answering, one that accepts and never answers (on its own outbound interface) | 4.2 s, 14.6 s | discovery 2 s (the bound), the answering one reported connected |

* A peer that refuses the connection is reported `timeout` within the bound; a `send` withdrawn by a reload makes the next discovery report the peer `unauthorized` at once, and its intentions are refused at once.
* A peer that accepts and never answers, on the shared `outerCtx` interface, holds back the sends to every other peer: the answering instance is then reported `timeout` too and a message takes 15 s. Give such a peer its own outbound interface (engine/SECURITY.md §11.3): the answering instance stays connected. With its default wait (5 s for a place in a full queue) the routing loops of the instance still wait for that peer and every message waits with them (up to 12 s for an intention to the answering instance, 23 s of waiting in all over ten messages); with a short wait on that interface (`"egress_wait_ms": 100`) its queue gives up at once: every message 4.2 s at most (the two bounds of 2 s, the collection of the activation and the discovery), an intention to the answering instance 209 ms at most.
* A restricted agentic wrapper over its request budget (100 per second, burst 200 by default) has its requests dropped without an answer: an explicit intention then waits for its whole inactivity budget (60 s), a discovery for its bound. A pilot activation makes dozens of calls: give the agentic wrappers a budget that fits (`brique-sec principal limits local.agentic_core_python <rate> <burst>`).

### 10. Invariants

1. A capacity reference written by a pilot is always `/root/...`; the instance is only ever in the field `instance`.
2. Every discovery result and every remote Response names its instance: `local` or the declared `@ext_` address.
3. The receiving instance decides; agentic checks only that a remote instance is declared.
4. A remote instance that is stopped, unreachable or refusing never fails a discovery that another instance answered, and never holds it longer than `remote_discovery_timeout_s`.
5. The merged vocabulary of the same answers is the same text: the cached prefix holds for the activation.
6. No remote instance declared: everything behaves exactly as before (same requests, same Responses, same system text).
7. The Python and Rust implementations behave the same.

### 11. Conformance tests

1. No `remote_instances`: discovery and dispatch unchanged, byte for byte in the request to the model.
2. `instance` absent on `vocabulary.query`: the local and every declared instance are asked; one merged vocabulary; `connected` lists them.
3. A remote instance that does not answer in time: `not_connected` with `timeout`, the merged vocabulary of the others, within the bound.
4. `meaning.query`: rows tagged by instance, local first then the declared order; `ctx_id` unchanged.
5. `instance: "@ext_peer"` on a user capacity: dispatched to `@ext_peer:<context>`; the capacity_response carries `from` and `content.instance`.
6. An undeclared instance, or an `@ext_` address in `target_capacity`: invalid output, nothing dispatched.
7. The local policy does not apply to a remote intention, and still applies to a local one.
8. The activation vocabulary: merged, with the connected and not connected instances in the section.
9. A Capacity pilot: `instance` other than `local` is invalid.
10. Memory ignores an encounter of another instance.
11. A real exchange between two instances: granted, not granted, `--as-owner`, stopped instance.
