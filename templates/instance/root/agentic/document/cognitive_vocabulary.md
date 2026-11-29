# Cognitive vocabulary injection

## Specification

### 1. Responsibility

When a pilot is activated, the runtime builds, deterministically, a representation of the cognitive vocabulary present in the Brique world.

This representation joins the inference context of the pilot.

The LLM takes no part in collecting it, building it or injecting it.

### 2. Integration point in the existing runtime

The run of `pilot.activate` already distinguishes:

- `_resolve_pilot()`: resolution of the pilot definition;
- `_acquire()`: acquisition of the responsibility for running the Continuity;
- `_drive()`: conduct of the activity;
- `_chain_step()`: one cognitive step;
- `build_request()`: construction of the inference request.

The vocabulary is collected after the Continuity is effectively acquired and before `_drive()`. A wake activation, which only notes that an activity is already running, therefore never triggers a new collection.

```
pilot.activate        activation of the Continuity
_resolve_pilot()      resolution of the pilot
_acquire()            effective acquisition of the activity
collection            the cognitive vocabulary (new deterministic operation)
_drive()              conduct of the activity
build_request()       injection into the inference context
```

### 3. Deterministic collection

The native contract of `vocabulary.query` already returns a complete semantic branch with all its paths and their values. One intention is enough:

```json
{"target_capacity": "/root/vocabulary.query", "parameters": {"axis": "objective", "path": "cognition"}}
```

No recursive walk of the vocabulary and no query of every Capacity is needed. The answer carries, for example:

```json
{
  "axis": "objective",
  "path": "cognition",
  "vocabulary": {
    "reasoning": {"method": ["deduction", "constraint_resolution"]},
    "planning": {"method": ["strategic_decomposition"]}
  }
}
```

The example shows the shape of the data; the real values depend on the Brique world. The existing contract needs no change.

### 4. Keeping it during the activation

`pilot_activate` already holds the local state of an activation in its class `Ctx`. It gains one property, `cognitive_vocabulary`, set once after the Continuity is acquired, through the existing Port (`call_capacity("/root/vocabulary.query", {"axis": "objective", "path": "cognition"}, to_type="reflexive")`).

The vocabulary stays stable for the whole activation and is renewed at the next effective activation. It is therefore never stored in a Matter, in the journal or in the pilot definition.

### 5. Injection in `build_request()`

The system text is built from: the cognitive frame (shared frame), the pilot prompt (particular disposition), the rules of the pilot, the output guide (production contract), the known capacities, the policy (restrictions) and the initial intention.

A section **Cognitive vocabulary** is added after the stable parts of the system text:

```
## Cognitive vocabulary
Semantic paths and values present under objective.cognition:
<the vocabulary as JSON, keys sorted>
```

The deterministic serialization keeps a stable prefix across inferences and lets the prompt caching already in use apply. The vocabulary is present in every inference of the activation, but collected once.

### 6. Capacity Pilots

A conversational pilot goes through `build_request()`, whereas a Capacity Pilot runs a deterministic workflow and may call `pilot.infer` with its own prompt.

| Kind of pilot | Collection and injection of the vocabulary |
|---|---|
| Conversational pilot (pilot_definition) | Yes |
| Capacity Pilot | No |

A Capacity Pilot is a deterministic workflow, not an autonomous cognitive activity. When one of its steps needs a cognitive activity that should know the cognitive possibilities of the world, that activity is a sub-continuity driven by a prompt pilot (a pilot_definition), which receives the vocabulary at its own activation. Nothing is transmitted to `pilot.infer`.

### 7. Lifecycle

| Event | Collection |
|---|---|
| `pilot.launch` | No |
| First effective activation | Yes |
| New inference during the activation | No |
| Response of a Capacity during the activation | No |
| Wake of an already active Continuity | No |
| Reactivation after the Continuity went idle | Yes |
| Recovery after an interruption | Yes |
| End of the activation | The snapshot is released |

A pilot that wishes to discover a more recent vocabulary during a long activation can always call `vocabulary.query` itself.

**Remote instances.** When the pilot_definition declares `remote_instances`, the collection asks the local instance and every declared instance at once, waits for each remote one at most `limits.remote_discovery_timeout_s`, and merges the vocabularies into one (the union of the values under each path, sorted). The section names the instances it is merged over and those not connected, with the reason. An instance that does not answer never fails the collection; only when none answered is the vocabulary unavailable. Without `remote_instances` nothing changes. See `remote_instances`.

### 8. Particular situations

| Situation | Behaviour |
|---|---|
| Branch `objective.cognition` absent | Empty vocabulary |
| Branch present but empty | Empty vocabulary |
| Semantic projection unavailable | Report the unavailability and go on |
| Authorization error | Respect the refusal and go on without vocabulary |
| New cognitive Requirement | Must not pollute the vocabulary of the resources |
| New cognitive Capacity published | Visible at the next collection, once indexed |

An empty vocabulary must be told apart from an unavailable one. `vocabulary.query` returns a global projection: it does not guarantee that every qualified resource is reachable by the pilot. Discovery and mobilization stay under the existing authorizations.

### 9. Invariants

- No LLM call to produce the vocabulary.
- No new Capacity.
- No change to the Go engine.
- No additional cognitive registry.
- No change to the contract of `pilot.activate`.
- No injection of the identities of resources.
- No injection of contracts or of the content of prompts.
- No injection of Requirements.
- No interpretation or synthesis of the vocabulary.
- One collection per effective activation.

### 10. Conformance tests

| Test | Expected result |
|---|---|
| Initial activation | Vocabulary injected |
| Ten successive inferences | One collection |
| Concurrent activation without acquisition | No additional collection |
| Reactivation after the world was enriched | New vocabulary injected |
| Absent cognitive branch | Activity goes on |
| Collection error | Activity goes on, unavailability reported |
| Capacity Pilot | No collection, no injection |
| Capacity Pilot handing over to a pilot_definition (set_pilot) | One collection, then injection |
| Creation of a cognitive Requirement | No new cognitive possibility announced |
| Repeated serialization | Identical result for identical data |

## Implementation

Realized in `pilot_activate` of both wrappers (`agentic_core_python`, `agentic_core_rust`), and formalized in the descriptor of `pilot.activate` (section `#cognitive_vocabulary` between `#resolve_pilot` and `#work_cycle`, the invariants of the root contract and of `#build_context`); its inputs and outputs are unchanged.

- **Where.** The collection runs once the run holds the continuity (`_acquire` succeeded, fresh or recovered) and its loop window is entered, before `_drive`. The re-acquisition that `_settle` makes when work appeared while the run was publishing idle continues the same activation: it does not collect again.
- **Empty and unknown.** `not_found` is the absent branch: an empty vocabulary, shown as `{}`. The engine answers `path_not_found` to the architect, but to a wrapper it says every absence the same way, a `not_found` without its reason (`refusal.Canonicalize`); a refusal comes back as `unauthorized`, never as `not_found`, so a `not_found` of `vocabulary.query` is an absence. Any other failure (projection unavailable, refusal) leaves the vocabulary unknown: the system text says that the paths could not be read for this activation and are unknown, not absent, and the journal receives one event `cognitive_vocabulary_unavailable` with the reason and the message. The activity goes on.
- **Compaction.** The compaction inference carries the same section, so that its system text stays the cached prefix of the other turns.
- **Requirements.** A Requirement is qualified under `objective.requirement.meaning`: it never enters `objective.cognition`.
- **Capacity Pilots: decided.** A Capacity Pilot is a deterministic workflow, not an autonomous cognitive activity: it neither collects nor receives the vocabulary, and nothing is transmitted to `pilot.infer`. When one of its steps needs a cognitive activity that should know the cognitive possibilities of the world, that activity is a sub-continuity driven by a pilot_definition (a prompt pilot), which receives the vocabulary at its own activation. When `set_pilot` gives a run of a Capacity Pilot to a pilot_definition, the collection is made at that change, once.
