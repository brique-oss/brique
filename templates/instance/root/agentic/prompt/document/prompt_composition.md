# Composable Matter pilot prompts

Specification: composable Matter Pilot prompts, extended generic disposition, revision 4.1 (architect, 30 November 2026). This Document keeps
its contract and the decisions taken to realize it; the exact texts of the generic disposition are the substances of the Prompt Matters
themselves (section 5), never copied here.

## 1. Intention

A Matter pilot can compose its initial disposition from an ordered list of existing text Matters. The same Matters serve different pilots;
the activity-specific disposition of a pilot is one more Matter of its list, or its inline `prompt`. The generic disposition makes Brique
intelligible and actionable to a model; the trajectory stays the model's, within its intention, responsibilities and permissions.

Out of scope: a level selector, automatic or semantic prompt selection, a registry of resources, remote prompt Matters, recursive
expansion, template interpolation, a new runtime, a new kind of pilot. Depth (here the extended depth) is a convention of the corpus only.

## 2. Contract (`pilot_definition_data.prompt_matters`)

`prompt_matters` is an optional list of `prompt_matter_ref` `{ context, id }`: `context` a canonical absolute Context path, `id` the
Matter identifier, as a bound Matter of `pilot.infer`. A persistent reference list, not an Intention and not an `@matter` binding.

- **Absent**: the legacy disposition, unchanged: the pinned framework of the continuity, then `prompt` (still required).
- **Present**: the explicit and complete initial disposition: the substances in the given order, verbatim, joined by `\n\n`, then `prompt`
  when it is a non-empty string (optional; any other type is invalid). No implicit generic Matter is added.
- **Invalid**: an empty list, `null`, a malformed item (not an object, an extra field, a missing `id`, an `id` that is empty, has
  surrounding spaces or holds `/`, `\` or `..`, a `context` that is not canonical under `/root` or holds a wildcard or a backslash), the
  same reference twice (rejected, never deduplicated), a `prompt` that is neither a string nor `null`. The order is kept, never sorted.
- **Unreadable**: a missing, refused, empty or whitespace-only substance. Never dropped, never replaced by the legacy prompt.

Both are a configuration failure: code `configuration`, reason `pilot_configuration`, details `{ problem, index, context, matter_id }` (the
coordinates of the first faulty reference; `problem` is `invalid_prompt_matters`, `prompt_matter_unreadable`, with the `cause` of the
read failure, or `prompt_matter_empty`). The message of the error names the same coordinates, as the `treatment_failed` line records it. The runtime knows nothing of the meaning or depth of a part; any readable local text Matter
may be referenced.

## 3. Lifecycle

The Capacity `/root/agentic/prompt/prompt.compose` owns the composition and validation of the ordered references. `pilot.activate` invokes it and retains the resulting transient disposition or configuration failure for the activation.

The composition is resolved once per effective activation of a Matter pilot, with the cognitive vocabulary, after ownership; again when
`set_pilot` gives the run another pilot_definition; never for a Capacity pilot. It stays the same for the whole activation (corrections
and compaction included): an edit of a source Matter is seen at the next effective activation or pilot switch. Nothing is written back.

A configuration failure makes the first treatment of the activation fail before any inference, as a mandatory MCP server that cannot be
prepared does: `treatment_failed` in the journal with the coordinates, the claim released, the message retried then parked by the
ordinary rule. It is never read as the deletion of the continuity.

A successor (succession), a sub-continuity and a switched pilot each resolve their own current definition: no fragment of a previous
composition survives.

## 4. System text

For a pilot_definition with `prompt_matters`, the composed disposition takes the place of the pinned framework and `prompt`. The
`framework` line still opens every journal (it is created by `continuity.create` from `/root/agentic/prompt/pilot_framework`, which stays
required) and is still removed from the ordinary history, but it is not given to the model: otherwise the old framework and the new
generic Matters would both be injected. It is a historical snapshot of the legacy framework, not a record of an explicit composition.

Order of the system text, the runtime-owned parts unchanged:

1. the composed disposition (generic and activity-specific Matters, then the inline prompt);
2. rules; the output guide (provider style); MCP guidance; memory guidance;
3. known capacities; remote instances; the allow and forbid policy;
4. the initial intention; the cognitive vocabulary of the activation.

Authorization is independent of the disposition: a Matter reference grants nothing. Prompt Matters are trusted configuration chosen by
the architect.

## 5. The extended generic disposition

Nine text Matters of `/root/agentic/prompt`, format `md`, installed verbatim from the reviewed V4.1 texts:

| Matter | Responsibility |
|---|---|
| `brique_world_extended` | World, elements, responsibility and accessible instances |
| `brique_operation_extended` | Contract discovery, invocation, effects and routing across instances |
| `brique_native_capacities_extended` | Native Capacity entry points and their responsibilities |
| `brique_search_extended` | Structural and semantic discovery |
| `distributed_cognition_extended` | Distributing cognition through accessible resources |
| `activity_dynamics_extended` | Situated activity, intention, volition, fractality, recursion, direct resolution |
| `pilot_activity_extended` | Runtime supports of the activity of a pilot and of its continuity |
| `memory_extended` | Experience, evocation, recall, publication of memories |
| `requirement_extended` | Expression and discovery of needs of evolution |

The existing Prompt Matters (`brique_search`, `pilot_framework`, the dispositions of memory and requirement) stay as they are. Like them,
the new Matters carry a name and a description and no other qualification.

## 6. The guide (`guide_brique`)

The guide definition lives in `/root/agentic/pilot`; its first full composition uses the nine generic Matters of `/root/agentic/prompt` then `guide_brique_activity`, its activity-specific disposition (its role, the
explicit-request restriction, the objective-only search, its reports, launching and the single report of a delegated task). Its model,
parameters, projection, known capacities, rules and limits are unchanged; its inline prompt is removed. Other pilot definitions are not
migrated.

## 7. Discrepancies found against the installed contracts (30 November 2026), corrected with the architect's agreement

1. `brique_search_extended` says the native `meaning.query` returns `element_kind`, `ctx_id`, `name`. The engine returns `ctx_id`,
   `element_id`, `element_type`, `name` (observed); its descriptor stated `element_kind` and was the one in error. Corrected: the descriptor of `meaning.query` now states the actual fields, and the sentence of `brique_search_extended` says them. A
   second verification found the sentence on remote rows without `element_id`: it now names it, and the descriptor of `meaning.query`
   now states the default `limit` of 50 that the engine applies.
2. `memory_extended` describes relations between memories as depending on contracts not yet installed. They are installed: a memory
   may name earlier memories it `revises`, `complements` or `contradicts` (the target is always a memory of the same instance); a
   revised memory is evoked with its `related_by`; `memory.read` with `relations: true` gives both directions. Remote associations are
   not installed. Corrected: the two sentences of `memory_extended` that said otherwise describe the installed relations.

## 8. Invariants

1. A legacy pilot_definition and a Capacity pilot behave exactly as before, byte for byte in the request.
2. The composed text is exactly the substances in order, joined by a blank line, then the inline prompt when non-empty.
3. A configuration failure stops before any inference, names its coordinates, and is never a deletion.
4. The composition is stable for an activation and re-resolved on a pilot switch.
5. The Python and Rust implementations behave the same.

## 9. Acceptance

Legacy unchanged; explicit A, B then C exactly; list only; another local Context and a long Unicode substance read through the port;
missing, refused, empty and malformed references failing with coordinates and no inference; empty list, null, duplicate, malformed
path rejected alike in Python and Rust; a source edited during an activation; `set_pilot` across explicit, legacy and Capacity pilots;
compaction, successor, sub-continuity; the pinned frame kept out of the history and out of the explicit system text; the runtime parts
still present; the guide composed of the ten Matters exactly once each with its restrictions; token counts reported.
