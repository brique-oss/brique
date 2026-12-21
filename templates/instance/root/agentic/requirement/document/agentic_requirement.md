# Brique — Situated and semantically qualified Requirements

## Design and implementation specification — V1

Reference baseline: `memory.zip` supplied on 29 November 2026, especially the four Capacity descriptors, six Schemas and Python/Rust resolutions. This is a specification for the development agent, not an implemented or tested module. The current repository must be checked before integrating bindings and Context declarations.

## 1. Purpose and invariants

A Requirement crystallises a situated need for an evolution of the Brique world, identified by a pilot or expressed by a user. An architect can discover, understand and satisfy it using existing architectural transformations. A Requirement is a Document, not a new engine primitive or an executable intention. Its creation grants no authority to implement the requested evolution.

Keep Requirement independent of Memory: no shared domain Core, no database, no workflow manager, no automatic architect activation, no inference inside the five deterministic Capacities. Reuse existing generic substrate services when appropriate. Keep the original need unchanged after resolution.

## 2. Architectural location

Create `/root/agentic/requirement` as a child Context parallel to `/root/agentic/memory`. It holds Capacity descriptors, Schemas and design documentation. Requirements themselves are Documents in the Context responsible for the need, not necessarily in the requirement Context. Resolutions are served by the parent agentic Wrappers, exactly as Memory: `rel_ctx: requirement`, `wrapper: agentic_core_rust`, `kind: compiled`, `lang: rust` in the reference configuration; the alternative Python binding uses `agentic_core_python`, `interpreted`, `python`. Follow the actual names in the target repository. A single descriptor selects one implementation at a time. Register both bindings through the existing conventions, and declare the child Context in the parent if necessary. No engine change.

Proposed files in the new Context: `context.json`, `capacity/requirement.{prepare,emit,perceive,read,resolve}.json`, `schema/{element_ref,requirement_candidate,requirement_document,requirement_substance,requirement_evocation}.json`, `document/agentic_requirement.{json,md}`, `code/agentic_core_python/requirement_*.py`, `code/agentic_core_rust/requirement_*.rs`. Follow actual repository placement and shared substrate conventions. Put the formulation Prompt alongside Memory's Prompt in `/root/agentic/prompt`, as Matter `requirement_emit`. Do not create a journal perception schema: Requirement has no automatic evocation.

## 3. Candidate and document

The pilot supplies a candidate, using the Brique Schema gabarit convention (`functional`, `[]`, `_field_note`, `schema_ref`, `cardinality`), not JSON Schema. `element_ref` is the same situated reference used by Memory: `{ctx_id, element_kind, name}`. Use the same canonical name/path validation and JSON canonicalisation as Memory. Proposed association kinds: capacity, matter, document, schema, structure (existing elements only); a Context is represented by the candidate context, or by its native Context reference if supported by the actual engine; do not invent a new element kind. A future element is described in the need, not represented by a fictitious existing reference.

```json
{
  "id": "constraint_resolution_missing",
  "context": "/root/agentic",
  "evocation": "No formal constraint solver available.",
  "description": "Pilots cannot delegate explicit constraint satisfaction.",
  "requirement": {
    "situation": "A planning activity must satisfy simultaneous constraints.",
    "need": "A configurable transformation that resolves explicit constraints.",
    "purpose": "Improve reliability of planning.",
    "constraints": ["Configurable at invocation"],
    "expected_results": ["Distinguish satisfiable, unsatisfiable and unknown"]
  },
  "associations": [{"ctx_id":"/root/agentic/runtime","element_kind":"capacity","name":"pilot.activate"}],
  "semantic": {"cognition":{"reasoning":{"method":"constraint_resolution"}}}
}
```

Require nonempty identity, context, evocation, description, situation, need, purpose; expected_results nonempty; constraints and associations may be empty; semantic is a free nested object, possibly empty. Validate runtime types explicitly. The exact full-content object is a proposed Requirement-specific contract, not inherited from Memory.

Descriptor `<id>.json` and substance `<id>.requirement` (JSON despite extension) in the target Context document folder. Build the descriptor, never trust one supplied by the pilot:

```json
{
  "brique":{"kind":"document","file":"document/constraint_resolution_missing.requirement","ref":""},
  "objective":{
    "name":"constraint_resolution_missing",
    "description":"No formal constraint solver available.",
    "requirement":{
      "state":"pending",
      "status":"open",
      "associated_element_id":["ctx:/root/agentic/runtime:capacity:pilot.activate"],
      "candidate_hash":"<SHA-256 of canonical candidate>",
      "meaning":{"cognition":{"reasoning":{"method":"constraint_resolution"}}}
    }
  },
  "functional":{"content_kind":"json","source_kind":"local","mime_type":"application/json"},
  "subjective":{}
}
```

Substance stores exactly `evocation`, `description`, `requirement` from the candidate. Keep it immutable. Store the resolution in the descriptor under `objective.requirement.resolution` (a proposal specific to Requirement): this allows one semantic patch to set terminal status and resolution together, avoids two-file consistency problems, and does not change the original candidate hash. Resolution is not under `meaning`; use native element identities for resolution elements as for associations. Check whether the projection excludes appropriate metadata paths; do not let resolution metadata enter the cognitive vocabulary. No `objective.cognition` on Requirements: missing resources must not be advertised as available. Requirement vocabulary is `objective.requirement.meaning`; resource vocabulary remains `objective.cognition`.

Technical publication `pending|ready` is independent of satisfaction `open|satisfied|obsolete`. A ready Document can be read even when closed. A pending Document is never perceived or read.

## 4. Capacity contracts

Use `functional.#root` role, inputs.params, outputs.payload, transformation_contract and resolution, mirroring Memory. All calls use the existing BriquePort or Rust equivalent with `from_context="requirement"`. Native reflective calls use `to_type="reflexive"`; calls to user Capacities use the existing user target convention. Respect the caller's delegated policy; do not acquire wider rights through file access.

### 4.1 requirement.prepare

Inputs: `context` required, `elements` optional list of element_ref, `limit` default 20, `vocabulary_bytes` default 8192. Validate like Memory.

Outputs: `context`, `elements`, `prompt`, `schema`, `referenced_schemas`, `vocabulary` (Requirement vocabulary), `vocabulary_truncated`, `requirements`, `truncated`, `unavailable`, `emit: {ref: "/root/agentic/requirement/requirement.emit", target_type: "user"}`. Add `cognitive_vocabulary` and `cognitive_vocabulary_truncated` as separate optional preparation fields if needed (the pilot already receives this vocabulary at startup; do not duplicate it unnecessarily).

Read Prompt Matter, candidate and referenced Schemas via `read.meaning`, strip documentation keys in the gabarit as Memory does, query `vocabulary.query` axis objective path requirement.meaning, call perceive for context and elements with open status. Parallelise independent reads. Missing Prompt or Schema is an error; absent vocabulary is normal; inaccessible searches are reported in unavailable. Enforce vocabulary budget, never silently imply completeness.

### 4.2 requirement.emit

Input `{candidate}`. Output `{requirement: element_ref, state, created, indexed, status}`. Copy the deterministic publication pattern in memory.memorize: validate, canonicalise and fingerprint; `edit.create` with item type document and content_json; check per-item success; on exists read descriptor and compare hash, reject a different candidate or ordinary Document; resolve path via read.document; atomically write immutable substance; patch state ready with native semantic patch; poll meaning.query within the same bounded policy as Memory, relying on projection_sync_on_edit. Do NOT require meaning.update. Report indexed false and state pending if discoverability not established, even if descriptor already says ready, as Memory does. Same-candidate retry resumes pending, confirms ready, and may restore missing/corrupt original substance subject to the same authority checks. Never reset a satisfied or obsolete Requirement to open on retry. No inference and no architect invocation.

### 4.3 requirement.perceive

Inputs: `contexts` optional list (strict Contexts as in Memory), `elements` optional list of element_ref, `semantic_filters` optional (`EQ`, `LIKE`, `EXISTS`, paths strictly below objective.requirement.meaning; `EXISTS` takes no `value`, or keys under the path as `value`, as in `meaning.query`), `exclude_requirements` optional list of document refs, `limit` default 10/max 100, `max_report_bytes` default 8192, `status` optional list default [open]. Proposed additional explicit `scope` value `world` permits an architect to browse all accessible open Requirements; absent scope requires a nonempty situation just like Memory. A Context subtree can be supported by explicit `context_mode: subtree` (default strict); do not silently broaden Context searches.

Outputs `{requirements: [{requirement: element_ref, evocation, status, matched_by:{context,elements,semantic}}], truncated, unavailable}`. Query ready AND requested status; union situated and associative matches, intersect semantic matches if a situation is given; semantic-only search allowed; explicit world scope uses the ready/status filters. Exclude before limiting; deterministic association-first then situated then other ordering, tie by Context/name. Group descriptor reads by Context and delegate reading to requirement.read. Preserve failure reporting and report truncation for scan cap, query pagination, count and size. Recheck state/status against current descriptor before reporting to avoid stale index results. Do not silently drop inaccessible results or return an oversized first item. The Memory implementation uses a scan cap of 400; keep a bounded scan but make incompleteness visible.

### 4.4 requirement.read

Input `{requirements:[element_ref,...], depth: evocation|description|full}`. Output `{results:[{requirement,depth,content,ok:true,status} or {requirement,ok:false,error:{code,message,reason}}],total}`. Group by Context, two native calls per Context for descriptor and file target as in Memory. Check Document type and ready state. Read only resolved canonical paths. Preserve order and duplicates, decode each unique substance once, return per-item errors. Evocation and description are stored strings, full content is `{evocation,description,requirement,semantic,associated_element_id,resolution?}` with metadata copied from descriptor. No inference, no writes. Full extension beyond Memory is intentional to serve the architect.

### 4.5 requirement.resolve

Input `{requirement: element_ref, status: satisfied|obsolete, resolution:{description:string,elements:[element_ref,...]}}`. Output `{requirement,status,indexed}`. Require explicit permission to edit the target Document, ready state, and a valid nonempty resolution description; resulting elements optional (e.g. obsolete). Validate references where provided. Permit open -> terminal only; identical repeat confirms, conflicting repeat rejects. Persist terminal status and resolution together in one `edit.patch_meaning` operation batch, checking per-item success, then confirm by bounded meaning.query polling. Do not alter candidate_hash, meaning, original substance, or state. Do not claim objective proof of satisfaction: it is the authorized architect's recorded assessment.

Concurrency: verify actual engine patch atomicity and support for conditional revision or compare-and-set. If no conditional mutation is available, serialize resolutions by Requirement identity and explicitly document the limitation across different Wrapper processes; V1 must use one active resolution binding and a single authorized resolving activity per Requirement, not claim distributed CAS. Do not add a new engine primitive for this.

## 5. Prompt disposition (Matter requirement_emit)

A Requirement expresses a situated need for an evolution of the Brique world. When you identify a missing or insufficient resource, transformation, substance or architectural organisation, consider the available resources and existing Requirements. Formulate a candidate conforming to the supplied Schema. Locate it where the need takes its meaning. Associate existing relevant elements. Express the lack briefly, explain its purpose, then describe its circumstances, desired evolution, constraints and expected results. Distinguish the need from its implementation. Reuse existing semantic meanings where appropriate; extend them when needed. For a cognitive lack, use the cognition vocabulary. A Requirement does not confer authority to realise the requested evolution. Do not present an incomplete discovery as proof of absence.

## 6. Pilot and architect integration

The pilot guide explains voluntary prepare/emit and how to identify a missing resource using the semantic field. No automatic requirement capture, no journal changes, no inference loop changes. The architect framework explains explicit perception of open Requirements, full reading, examination of existing resources, architectural construction and validation, then resolve. An architect may satisfy several Requirements with a single evolution. Do not prescribe a scheduler, automatic launch, priority, assignment or additional knowledge taxonomy.

## 7. Implementation and qualification

1. Read the framework, Memory descriptors and both implementations, actual substrate and binding conventions. Check native contracts, authorization and projection behavior.
2. Add child Context, schemas, Prompt and five complete Capacity descriptors with real resolution descriptions. Keep the same architecture for Python and Rust. Implement Python first or Rust first according to current development practice, then establish parity. No engine edits.
3. Test: valid/invalid candidate; ordinary Document conflict; identical retry; retry after resolution; canonical association IDs/hash parity; pending invisibility; atomic write failure and restart; delayed projection; permissions; Context/association/semantic intersections; explicit world scope; exclusions before limit; truncation including scan cap; unavailable search; grouped read and partial errors; original substance preservation; resolve satisfied/obsolete; identical/conflicting resolve; status and resolution patch consistency; stale projection; missing result reference; no pollution of objective.cognition. Run the same fixtures in both languages and verify inter-Wrapper selection by descriptor.
4. Cognitive test: pilot identifies lack of formal reasoning, emits Requirement; architect perceives and constructs Z3 Capacity, qualifies it under objective.cognition, resolves Requirement; new pilot receives updated vocabulary and discovers the Capacity. Measure behavior rather than presume it.
5. Report files modified, contracts checked, tests actually run and failures; distinguish proposals from implemented behavior.

## 8. Decisions and limitations

This version aligns with the supplied Memory implementation, rather than the earlier conceptual ZIP. It deliberately adds explicit world browsing and terminal satisfaction, which Memory does not need. Immutable substance plus descriptor resolution is a proposed simplification; confirm semantic patch atomicity and metadata indexing in the actual engine. Association kinds are broader than Memory because architectural evolution may concern schemas or documents; check supported identities. No code generated or executed here. The exact Prompt Matter descriptor and complete Capacity resolution DSL are to be produced against the target repository. The uploaded Memory archive includes implementations, but this study did not run them or establish their full parity.

## 9. Implementation

What is realized, against this specification, in both wrappers, with shared contractual tests in the declaring Context.
The five descriptors are served by `agentic_core_rust`.

- **Location.** `root/agentic/requirement`: `context.json`, five capacity descriptors, five Schemas, this document; the code in
  `code/agentic_core_python/requirement_*.py` and `code/agentic_core_rust/requirement_*.rs`, bound by the wrappers of `/root/agentic`;
  the shared validation and the descriptor in the substrate (`substrate/requirement.py`, `substrate/requirement.rs`), which reuses the generic
  services of the memory substrate (name and Context rules, element_ref and engine identity, nested meanings, batched reads, substance files).
  The prompt Matters `requirement_emit` (the disposition of `requirement.prepare`) and `requirement_guide` (the pilot guide) are in
  `/root/agentic/prompt`.
- **Engine checks.** `edit.patch_meaning` applies one item atomically, under the edit lock, on a clone; its `test` operation fails the
  item (`invalid`, message "semantic patch test operation failed") when the value differs. The vocabulary filter excludes the segments
  `description` and the suffixes `_id` and `_hash`: the resolution is stored as `{ description, resolved_element_id }`, the associations as
  `associated_element_id`, so neither enters the vocabulary; `state` and `status` do.
- **Resolution: a compare-and-set.** `requirement.resolve` writes one item: `test state = ready`, `test status = open`, `set status`,
  `set resolution`. Two resolutions of one Requirement, in one process or two, cannot both succeed: the loser re-reads the descriptor and
  is confirmed (the same resolution) or a conflict (another one). No serialization of process and no new engine primitive.
- **Resolution elements** are checked as element_ref, not for their existence: `read.meaning` refuses Matters and Structures, and the
  projection may not show an element just built yet.
- **Emission** never touches the status: a retry of a resolved Requirement confirms it with its status (`status` is in the output).
- **Perception.** `scope: world` browses with the ready and status filters only; `context_mode: subtree` only when asked. A search that
  returns its bound (`SCAN`, 400) reports `truncated`; the status is checked again against the descriptor (through `requirement.read`) and a
  Requirement resolved since it was indexed is left out; a first evocation over the size bound is not returned.
- **Errors.** `not_a_requirement` (`invalid`) and `not_ready` (`refused`) are reasons of their own, in `requirement.read` per entry and in
  `requirement.resolve`.
- **Policy.** `pilot.activate` submits `parameters.candidate.context` of an intention to `requirement.emit` to the pilot policy, as for
  `memory.memorize`.
- **Cognitive vocabulary.** The pilot receives it at each activation (`root/agentic/runtime/document/cognitive_vocabulary.md`): `requirement.prepare`
  does not repeat it.
- **Pilot and architect.** No requirement section in `pilot_definition` and no change of the inference loop: a pilot assembles
  `requirement_guide` into its prompt and lists the two capacities; the architect framework (`/root/mcp/matter/brique_framework.md`,
  section 6) describes explicit perception, full reading, construction, validation and resolution.
- **Contract and implementation tests.** Each Requirement Capacity has its contract file under `requirement/test/`, run against the descriptor-selected wrapper through `/root/validation/capacity.validate`. The Python implementation scenarios and Rust unit tests exercise internal behavior separately.
