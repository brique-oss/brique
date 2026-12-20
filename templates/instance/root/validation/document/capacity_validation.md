# Contractual Capacity validation

`/root/validation/capacity.validate` observes a Capacity as a transformation of the world. It reads the exposed `functional.#root.transformation_contract`, discovers Python tests maintained by the Context that declares the Capacity, relates `@covers` declarations to the contract, executes the tests, and returns a time-stamped report. It creates no certification and changes no descriptor.

This is different from implementation-unit testing. A contractual test observes Responses, Matters, Structures, emitted Intentions, ordering, absence of forbidden effects, and failures promised by the contract. It should not import an implementation merely to inspect its internals. Language-specific unit tests may still live beside wrapper code, but they are outside this report.

## Capacity movement and re-entry

Contractual validation connects the Capacity's definition, realization, and observed behavior:

```text
formalize contract -> develop or recover realization -> construct experiments -> validate
       ^                                                               |
       +---------------- review, reconcile, evolve <--------------------+
```

For a new Capacity, first formalize its current contract. A first call to `capacity.validate` may legitimately be `incomplete`: its
`guarantees` list is the material from which the owning Context creates the `@covers` associations and test scenarios. Development then
relates those guarantees to the descriptor-selected realization, while the tests establish preconditions and public observations. Repeat
until the report and semantic review expose no unaddressed contractual behavior.

For an existing wrapper, validation is an entry point for introspection rather than proof inherited from the past. Use the current
descriptor as authority, obtain the current guarantee-to-test associations, read each associated test body, identify its environment and
observations, and then inspect the wrapper binding and implementation paths meant to realize the guarantee. Keep three questions
separate:

- Is the guarantee associated with an executed, successful test?
- Do the scenario and assertions adequately exercise the meaning of that guarantee?
- Does the selected realization implement the behavior, including paths the experiment may not reach?

The first question is calculated by validation. The latter two require cognitive review by a human or LLM. A `conformant` outcome is
therefore evidence about the declared experiments, not permission to skip implementation inspection when the objective is to audit or
take responsibility for an existing wrapper.

Contract evolution produces an explicit reconciliation queue:

| Contract change | Validation signal | Required review |
| --- | --- | --- |
| Clause moved without text change | Same content-derived id | No reassociation; verify context if the surrounding contract changed |
| Clause added | Guarantee is uncovered | Design an experiment and inspect/develop the realization |
| Clause removed | Old association is stale | Remove or relocate the test only after checking whether behavior remains required elsewhere |
| Clause reformulated | Old reference is stale and the new guarantee is uncovered | Reassess the test and implementation before adopting the new id |
| Test passes but assertions are insufficient | Programmatic coverage may remain complete | Strengthen the experiment; record the semantic finding explicitly |

Never update ids mechanically to make a report green. Reassociation is the conclusion of reviewing the changed meaning, not a substitute
for that review.

## Location and declaration

Contractual tests live in `test/` at the root of the Context that declares the Capacity. The Context `/root/atelier/validation_agentic/scenarios` owns the tools, pilots and scripted inferences used by Agentic validation scenarios. Shared test support belongs in `/root/agentic/test/`. Tests are Python tests of the Capacity reference and remain agnostic to the language of the realization selected by its descriptor. Wrapper-internal tests stay under `code/<wrapper>/tests` and are implementation unit tests, never contractual evidence. There is no Capacity-to-test registry.

Maintain one contractual test file per Capacity, named `test_<capacity_name>_contract.py` with dots replaced by underscores (for example `mailbox.send` uses `test_mailbox_send_contract.py`). Put reusable fixtures in separate support modules that contain no contractual test methods. Every test in the Capacity's file declares guarantees of that Capacity, even when its experiment invokes collaborators. Validation selects that file by default when it exists; `test_pattern` permits an explicit selection and legacy suites remain discoverable. The coverage audit still discovers associations throughout the owning Context.

Use the exported decorator. A class-level absolute `CAPACITY_REF` makes the Capacity association unambiguous. Each new coverage reference
copies the generated `id` and the complete `description` returned for that guarantee by `capacity.validate`; the pair identifies the
clause for the machine while keeping its meaning visible beside the test. The identifier is derived deterministically from the normative
section and clause text, not from its position in an array, and does not alter the Capacity descriptor. If the clause is reformulated,
the old pair becomes stale instead of silently covering another line. Leading-text strings remain accepted only for migration of the
existing Agentic suite.

```python
from capacity_validation import FakeEngine, covers

class CounterIncrementContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/counter/counter.increment"

    @covers({
        "id": "success:93090339c836",
        "description": "The counter increases by exactly one.",
    })
    async def test_increments_once(self):
        engine = FakeEngine()
        # The test constructs its own state and selects real or substituted dependencies.
```

One test may cover several guarantees and several tests may cover one guarantee. `@waive(reference, reason=...)` records an explicit dispensation or impossibility, but never counts as exercised coverage. Missing, stale, and ambiguous references are returned separately, with the id and description rather than an opaque array location. The deterministic calculation says what a test claims to cover; a human or LLM must still assess whether its assertions adequately test the meaning.

## Experimental environments

Every contractual scenario has three explicit phases: establish the preconditions, invoke the Capacity through the selected environment,
then observe its Response and effects. The test—not `capacity.validate`—chooses the environment and owns all three phases.

`FakeEngine` starts empty. A test creates Matters directly or through transformations, registers explicit substitutions with `substitute`, injects bounded faults with `inject`, and inspects `observations` or `snapshot()`. A controlled race is expressed with `transition(operation, target, change, times=...)`: the change is applied immediately after the selected successful operation, so the test can place the system in the exact post-operation state required by the contract without modifying the wrapper. Unknown Capacities fail with `unsupported`; FakeEngine never falls through to the real world. Revisions and conditional writes are enforced. `Experiment` closes tasks and resources even after failure.

`await engine.launch_wrapper(instance_root, capacity_ref)` reads the designated Capacity descriptor and its owning Context configuration, then builds/starts the configured interpreted or compiled wrapper against FakeEngine's WebSocket boundary. Calls use the wrapper's normal Intention/Response protocol; outbound user calls and the simulated Matter operations supported by FakeEngine are routed explicitly. An unsupported operation fails instead of reaching the real Instance. Large `matter.append` blocks use a real local, one-shot HTTP PUT lease backed by the same guarded fake Matter state; this validates the wrapper's nominal data-plane protocol rather than replacing it with an inline shortcut. Other unsupported HTTP substance operations require `RealEngine` or an explicit reported limitation.

`RealEngine()` uses the validation wrapper's normal authenticated connection to the running Instance. Calls remain ordinary Intentions and are subject to the usual authority and security policy. A real-engine test can change the Instance. The test owns preparation, restoration, and cleanup; the validator performs no implicit rollback.

To validate an alternative realization, prepare an isolated experimental Instance whose Capacity descriptors select that wrapper, then run the same Context-owned tests in that Instance. FakeEngine uses the selected wrapper's actual bindings and records the wrapper in its `wrapper_started` observations. RealEngine likewise uses the current Instance's configuration.

With FakeEngine, preconditions may be laid down directly or produced by setup transformations:

```python
from capacity_validation import Experiment, FakeEngine

async with Experiment(FakeEngine()) as engine:
    port = engine.port("counter.increment", "/root/counter")
    await port.matter_create(
        "counter", {"functional": {"format": "json"}, "brique": {}}, {"value": 4}
    )
    await engine.launch_wrapper(INSTANCE_ROOT, "/root/counter/counter.increment")
    before = engine.snapshot()
    result = await port.call_capacity("/root/counter/counter.increment", {})
    after = await port.matter_read("counter")
    assert result["value"] == 5 and after.content["value"] == 5
```

With RealEngine, setup goes through the Instance's ordinary transformations. The test must use isolated identities where its domain permits
them and clean up only what its contract and authority make safe to remove:

```python
from capacity_validation import Experiment, RealEngine, covers

@covers({
    "id": "success:91f95fde5779",
    "description": "A projection selecting no messages is a valid result.",
}, capacity="/root/agentic/continuity/continuity.project")
async def test_empty_projection():
    async with Experiment(RealEngine()) as engine:
        await engine.call_capacity(PREPARE_CAPACITY, {"continuity_id": "contract_fixture"})
        try:
            response = await engine.call_capacity(
                "/root/agentic/continuity/continuity.project",
                {"continuity_id": "contract_fixture", "projection": {"limit": 0}},
            )
            assert response["selected_message_ids"] == []
        finally:
            await engine.call_capacity(CLEANUP_CAPACITY, {"continuity_id": "contract_fixture"})
```

DSL Capacities are tested through `RealEngine`; FakeEngine does not reproduce the DSL interpreter. Tests may combine real wrappers and fake dependencies only through explicit experimental setup. A missing simulation or dependency is a limitation/preparation error, not a successful behavior.

For DSLs that depend on model inference, `capacity_validation.inference_experiment.local_inference` provides an HTTP provider bound to loopback. The experiment installs a temporary model configuration, restarts the descriptor-selected LLM wrappers, scripts provider responses and observes the actual HTTP requests. It restores the configuration through revision-guarded writes and restarts the wrappers on exit. Run these experiments sequentially in an isolated Instance because they share its model configuration. No external provider or API credential is needed.

The Reasoning preparation contracts also observe actual calls through `trace.inspect`. Prepare the isolated Instance with intention tracing enabled in `/root/reasoning/prolog` and `/root/reasoning/z3` (`trace.enabled: true`, `trace.level: "intentions"`, a short flush interval). This is necessary to distinguish a preparation that never invokes a solver from one that invokes it and discards the result. The experimental configuration is applied before the Instance starts.

## Results

The report contains the contract text, every normative root clause (`morphing`, `invariants`, `success`, `failure`), associations, per-test status and duration, uncovered clauses, waivers, stale or ambiguous references, limitations, and errors. Its `outcome` is:

- `conformant`: complete coverage, every associated test executed and passed, no blocking error;
- `non_conformant`: the experiment ran and an associated assertion/test failed;
- `incomplete`: coverage, execution, or a declared waiver leaves a guarantee unproved;
- `unverifiable`: loading, discovery, or execution could not be performed reliably.

A positive result means conformity observed under the tests' stated conditions, not universal correctness. Python test files are executable code with the wrapper process's operating-system access. Intention authority does not sandbox file, process, secret, or network access; only trusted Context content should be executed.

Extend FakeEngine only for a generic experimental behavior grounded in an existing Brique contract. Domain fixtures—Continuities, Mailboxes, Pilots, inference windows, and agentic journals—remain in the agentic Context.
