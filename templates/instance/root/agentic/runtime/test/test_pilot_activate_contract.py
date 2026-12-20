from __future__ import annotations

import asyncio
import base64
import copy
import hashlib
import inspect
import json
import os
import subprocess
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class PilotActivateContract(ConfiguredWrapperContract):
    """Contract tests of the descriptor-selected pilot.activate realization.

    The world and every collaborator are controlled by Validation's FakeEngine,
    while calls to Agentic collaborators cross the real Rust wrapper boundary.
    """

    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/runtime/pilot.activate"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        self._settings = {
            name: os.environ.get(name) for name in (
                "BRIQUE_AGENTIC_POLL_S", "BRIQUE_AGENTIC_AWAIT_TIMEOUT_S",
                "BRIQUE_AGENTIC_WAIT_TIMEOUT_S", "BRIQUE_AGENTIC_DELIVERY_BACKOFF_S",
            )
        }
        os.environ.update(
            BRIQUE_AGENTIC_POLL_S="0.05",
            BRIQUE_AGENTIC_AWAIT_TIMEOUT_S="1",
            BRIQUE_AGENTIC_WAIT_TIMEOUT_S="1",
            BRIQUE_AGENTIC_DELIVERY_BACKOFF_S="0",
        )
        pilot_descriptor = {
            "objective": {"name": "pilot_default", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        framework_descriptor = {
            "objective": {"name": "pilot_framework", "type": "framework"},
            "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        self.pilot = {
            "id": "pilot_default",
            "prompt": "Act explicitly and finish the current treatment.",
            "model": {"provider": "contract", "model": "deterministic"},
            "parameters": {},
            "default_projection": {},
            "known_capacities": [],
            "rules": [],
            "limits": {"context_tokens": 4096, "max_inferences_per_message": 8},
        }
        await self.port.matter_create("pilot_default", pilot_descriptor, self.pilot, context="/root/agentic")
        await self.port.matter_create(
            "pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt",
        )
        revision = self.engine.next_revision()
        self.engine.structures[("/root/agentic", "continuities")] = {
            "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
        }
        self.requests = []
        self.outputs = [{"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}]

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            for name, value in self._settings.items():
                if value is None:
                    os.environ.pop(name, None)
                else:
                    os.environ[name] = value

    def bind_dependencies(self):
        async def local(_port, params, capacity):
            return await self.wrapper.call(capacity, params)

        for capacity in (
            "continuity.create", "continuity.delete", "continuity.project", "continuity.stranded",
            "continuity.succeed", "mailbox.ack", "mailbox.read", "mailbox.release", "mailbox.send",
        ):
            ref = f"/root/agentic/{capacity.split('.')[0]}/{capacity}"

            async def implementation(port, params, ref=ref):
                return await local(port, params, ref)

            self.engine.substitute(ref, implementation)

        async def compose_disposition(port, params):
            return await local(port, params, "/root/agentic/prompt/prompt.compose")

        self.engine.substitute("/root/agentic/prompt/prompt.compose", compose_disposition)
        for capacity in ("decision.normalize", "decision.validate"):
            ref = f"/root/agentic/decision/{capacity}"

            async def implementation(port, params, ref=ref):
                return await local(port, params, ref)

            self.engine.substitute(ref, implementation)

        async def vocabulary(_port, _params):
            return {"vocabulary": {}}

        async def infer(_port, params):
            self.requests.append(copy.deepcopy(params["request"]))
            output = self.outputs.pop(0)
            if callable(output):
                output = output(params["request"])
            if inspect.isawaitable(output):
                output = await output
            if isinstance(output, dict) and "response" in output:
                return output
            return {
                "response": {
                    "output": {"format": "json", "content": output},
                    "usage": {
                        "input_tokens": 321, "cached_input_tokens": 120,
                        "cache_creation_input_tokens": 20, "output_tokens": 9,
                    },
                    "model": "deterministic", "duration_ms": 7,
                }
            }

        self.engine.substitute("/root/vocabulary.query", vocabulary)
        self.engine.substitute("/root/llm/infer", infer)

    async def seed(self, continuity_id="c1", *, message="hello", defer_activation=True):
        self.bind_dependencies()
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "complete the task",
        })
        if defer_activation:
            runtime = await self.port.matter_read(f"runtime_{continuity_id}", context="/root/agentic")
            await self.port.matter_write(f"runtime_{continuity_id}", content={**runtime.content, "status": "suspended"},
                                         expected_revision=runtime.revision, context="/root/agentic")
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": continuity_id,
            "message": {"id": f"{continuity_id}_message", "from": "user:1", "kind": "user", "content": message},
        })
        if defer_activation:
            runtime = await self.port.matter_read(f"runtime_{continuity_id}", context="/root/agentic")
            await self.port.matter_write(f"runtime_{continuity_id}", content={**runtime.content, "status": "idle"},
                                         expected_revision=runtime.revision, context="/root/agentic")

    def content(self, kind, continuity_id="c1"):
        return self.engine.matters[("/root/agentic", f"{kind}_{continuity_id}")]["content"]

    def journal(self, continuity_id="c1"):
        return self.engine.matters[("/root/agentic", f"journal_{continuity_id}")]["lines"]

    def use_capacity_pilot(self, implementation, *, limits=None):
        reference = {"context": "/root/atelier/validation_agentic/scenarios", "capacity": "contract_plan"}
        if limits is not None:
            reference["limits"] = limits
        self.content("continuity")["pilot_ref"] = reference
        self.engine.substitute("/root/atelier/validation_agentic/scenarios/contract_plan", implementation)

    async def make_run_dead(self, run_id="DEAD"):
        mailbox = await self.port.matter_read("mailbox_c1", context="/root/agentic")
        mailbox_content = copy.deepcopy(mailbox.content)
        mailbox_content["entries"][0].update(status="claimed", claimed_by=run_id)
        await self.port.matter_write(
            "mailbox_c1", content=mailbox_content,
            expected_revision=mailbox.revision, context="/root/agentic",
        )
        runtime = await self.port.matter_read("runtime_c1", context="/root/agentic")
        runtime_content = copy.deepcopy(runtime.content)
        runtime_content.update(status="running", run_id=run_id, current_message_id="c1_message")
        await self.port.matter_write(
            "runtime_c1", content=runtime_content,
            expected_revision=runtime.revision, context="/root/agentic",
        )

    @covers(
        {"id": "morphing:a41c6ffb9cde", "description": "An activable continuity becomes a coherently advanced cognitive continuity whose next operational state is explicit and durable."},
        {"id": "invariants:8852afbf0533", "description": "initial_intention is immutable."},
        {"id": "invariants:51905830ebee", "description": "A durable message is immutable once appended."},
        {"id": "invariants:1203c1b8c254", "description": "A pilot output is validated before any requested effect begins."},
        {"id": "invariants:aba4d0cf9d5b", "description": "The journal remains the durable cognitive history."},
        {"id": "invariants:0a264882b944", "description": "The wrapper owns orchestration but no hidden persistent cognitive state."},
        {"id": "invariants:c1ad39a9a970", "description": "The Matters of the continuity are resolved from continuity_id by the convention continuity_<id> (header), journal_<id>, mailbox_<id>, runtime_<id>; callers never bind them."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:c225408bce2e", "description": "Ownership transitions of the runtime (idle to running, running to idle, waiting and suspension changes) are individually atomic Matter mutations guarded by expected_revision; the run as a whole is a recoverable multi-Matter operation reconstructed after interruption."},
        {"id": "invariants:f240821af1b8", "description": "The size of the context sent by the last inference (input_tokens reported by the provider, or an estimation before any report) is recorded as an event line inference_measured in the journal (with the usage breakdown when the provider reported it: cache_read_tokens, cache_creation_tokens, uncached_input_tokens, output_tokens, model, duration_ms, window_tokens), in the same append as the other lines of the step, and read from the in-memory object; it is not stored in runtime."},
        {"id": "invariants:e00cdeaa0489", "description": "The request sent to the model and the projection view are transit values: they are never written to the journal or to a Matter; the journal keeps the facts that follow from them (intentions, messages, projection request and its selected message identifiers)."},
        {"id": "invariants:44284ef67a65", "description": "A request to the model ends with one message that holds what is new: the current intention, the current message (designated by its id, kind and sender when the conversation already holds it, whole otherwise), the active stimulus and the context pressure."},
        {"id": "invariants:03a4f73bce75", "description": "The decision of a pilot_definition (its accepted output as the model wrote it, free values decoded, without what the code adds) is recorded as a completion line before any of its effects; the conversation shows that line and not the lines of its effects (capacity_intention, pilot), which stay in the journal as facts."},
        {"id": "invariants:001a95877de1", "description": "Every message the pilot writes carries the message it answers (correlation.causation_id); the last message of a step that ends the chain (no intention, no wait group, nothing awaited) also carries ends_chain, which is the proof that the treatment of that message is complete."},
        {"id": "invariants:4faefdefb91c", "description": "A pilot without an mcp section is offered no tool: its inference request is the one it always had and the MCP gateway is never asked."},
        {"id": "invariants:6334a4f91f9f", "description": "The cognitive vocabulary of the world (vocabulary.query, axis objective, path cognition) is collected by the runtime once per effective activation, after the continuity is acquired and before its activity, never by the model: a wake that acquires nothing collects nothing, and the inferences of the activation reuse the same snapshot, which is never written to a Matter, the journal or the pilot_definition. With remote_instances it is merged over the local instance and every remote instance that answered."},
        {"id": "invariants:49ffdd8a4e9c", "description": "Every inference of a pilot_definition carries the snapshot in its system text, after the stable parts (section Cognitive vocabulary, serialized with sorted keys, with the instances that answered and those not connected): only the paths and values of objective.cognition, never resource identities, contracts, prompts or Requirements."},
        {"id": "success:25d98728091b", "description": "Exclusive ownership is established before cognition advances."},
        {"id": "success:f1239aa82ee2", "description": "Mailbox work is claimed through mailbox.read."},
        {"id": "success:21335663e123", "description": "Continuity views are built through continuity.project."},
        {"id": "success:4f526f1fc609", "description": "LLM inference is delegated to /root/llm/infer. A pilot definition without an explicit model uses the instance configuration, initially fast on the default provider. Shipped application pilots use that default for ordinary inference, correction and compaction."},
        {"id": "success:c393bc61518a", "description": "Completed mailbox messages are consumed through mailbox.ack."},
        {"id": "success:0d0dfa5bf73a", "description": "The continuity becomes idle only when no immediate work remains."},
    )
    async def test_nominal_turn_is_durable_and_finishes_idle(self):
        await self.seed()
        initial = copy.deepcopy(self.content("continuity"))
        original_message = copy.deepcopy(self.journal()[1])
        self.engine.observations.clear()
        result = await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        self.assertEqual((result["continuity_id"], result["status"], result["current_message_id"]), ("c1", "idle", None))
        self.assertEqual(self.content("continuity")["initial_intention"], initial["initial_intention"])
        self.assertEqual(self.journal()[1], original_message)
        self.assertEqual(self.content("mailbox")["entries"], [])
        self.assertEqual(self.content("runtime")["active_wait_groups"], [])
        lines = self.journal()
        decision = next(line for line in lines if line["kind"] == "completion")
        said = next(line for line in lines if line["kind"] == "pilot")
        measured = next(line for line in lines if line["kind"] == "event" and line["content"].get("event") == "inference_measured")
        self.assertEqual(decision["content"]["output"], {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]})
        self.assertEqual(said["correlation"]["causation_id"], "c1_message")
        self.assertTrue(said["content"]["ends_chain"])
        self.assertEqual((measured["content"]["input_tokens"], measured["content"]["cache_read_tokens"]), (321, 120))
        for line in lines:
            content = line.get("content")
            if isinstance(content, dict):
                self.assertNotIn("request", content)
                self.assertNotIn("projection", content)
        self.assertIn("## Cognitive vocabulary", self.requests[0]["messages"][0]["content"])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertIn("/root/vocabulary.query", calls)
        self.assertIn("/root/llm/infer", calls)
        self.assertNotIn("/root/mcp/client/tools", calls)
        writes = [item for item in self.engine.observations if item.get("kind") == "matter_write"]
        self.assertTrue(writes)
        self.assertTrue(all(item["expected_revision"] is not None for item in writes))
        self.assertNotIn("revision", self.content("runtime"))

    @covers(
        {"id": "invariants:8852afbf0533", "description": "initial_intention is immutable."},
        {"id": "invariants:e11326997345", "description": "current_intention changes only through an explicit traced update."},
        {"id": "invariants:d3f01d5dae4a", "description": "Requested effects are applied in deterministic order."},
    )
    async def test_intention_update_is_explicit_traced_and_precedes_messages(self):
        self.outputs = [{
            "intention_update": "new direction",
            "messages": [{"to": "user:1", "kind": "user", "content": "direction changed"}],
        }]
        await self.seed()
        initial = self.content("continuity")["initial_intention"]

        await self.call({"continuity_id": "c1"})

        header = self.content("continuity")
        self.assertEqual(header["initial_intention"], initial)
        self.assertEqual(header["current_intention"], "new direction")
        significant = [
            line["content"].get("event") if line["kind"] == "event" else line["kind"]
            for line in self.journal()
            if line["kind"] in {"completion", "event", "pilot"}
            and not (line["kind"] == "event" and line["content"].get("event") == "inference_measured")
        ]
        self.assertEqual(significant, ["completion", "intention_update", "pilot"])

    @covers(
        {"id": "invariants:93fc2e3bbeee", "description": "An archived continuity is never activated."},
    )
    async def test_archived_continuity_is_a_read_only_no_op(self):
        await self.seed()
        self.content("continuity").update(status="archived", successor_id="c1_g2")
        before = self.engine.snapshot()
        self.engine.observations.clear()

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result, {
            "continuity_id": "c1", "run_id": None, "status": "archived", "current_message_id": None,
        })
        self.assertEqual(self.engine.snapshot(), before)
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/vocabulary.query", calls)
        self.assertNotIn("/root/llm/infer", calls)

    @covers(
        {"id": "failure:b012db5798b0", "description": "Fails if required Matters or pilot_definition are incoherent."},
    )
    async def test_missing_required_runtime_is_a_consistency_failure(self):
        await self.seed()
        del self.engine.matters[("/root/agentic", "runtime_c1")]
        before = self.engine.snapshot()

        answer = await self.response({"continuity_id": "c1"})

        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "conflict")
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(self.requests, [])

    @covers(
        {"id": "invariants:1203c1b8c254", "description": "A pilot output is validated before any requested effect begins."},
        {"id": "invariants:b78da90543f3", "description": "A treatment that fails is traced and its entry released with one more attempt; when the entry is parked after three attempts the run goes on with the next message instead of ending."},
        {"id": "success:f6b09cb835bd", "description": "Abandoned claimed messages are returned through mailbox.release."},
        {"id": "failure:ca6b6c073b78", "description": "Fails the current treatment if both the initial pilot output and its single correction are invalid."},
    )
    async def test_two_invalid_outputs_fail_treatment_without_applying_effects(self):
        invalid_pair = ["not a pilot output", {"messages": [{"to": "user:1", "kind": "missing-content"}]}]
        self.outputs = invalid_pair * 3
        await self.seed()
        before_header = copy.deepcopy(self.content("continuity"))

        result = await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        self.assertEqual((result["status"], result["current_message_id"]), ("idle", None))
        self.assertEqual(len(self.requests), 6)
        self.assertEqual(self.content("continuity"), before_header)
        entry = self.content("mailbox")["entries"][0]
        self.assertEqual((entry["status"], entry["attempts"]), ("failed", 3))
        failures = [
            line for line in self.journal()
            if line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
        ]
        self.assertEqual(len(failures), 3)
        self.assertFalse(any(line["kind"] in {"pilot", "capacity_intention"} for line in self.journal()))

    @covers(
        {"id": "invariants:d3f01d5dae4a", "description": "Requested effects are applied in deterministic order."},
        {"id": "invariants:4b0d71a55d3a", "description": "A continuity cannot wait for its own activation: such an intention fails explicitly."},
        {"id": "success:97cfdb22de23", "description": "Validated pilot intentions invoke their explicitly addressed capacities."},
        {"id": "failure:907947d7cd53", "description": "Stops requested-effect application on the first execution failure."},
        {"id": "failure:8748b4849181", "description": "Does not roll back already materialized effects."},
    )
    async def test_first_failing_effect_stops_the_remaining_order_without_rollback(self):
        self.outputs = [
            {
                "intentions": [
                    {"id": "a", "target_capacity": "/root/tools/record", "parameters": {"n": 1}, "await_response": False},
                    {"id": "b", "target_capacity": "/root/agentic/runtime/pilot.activate", "parameters": {"continuity_id": "c1"}, "await_response": True},
                    {"id": "c", "target_capacity": "/root/tools/record", "parameters": {"n": 3}, "await_response": False},
                ],
                "messages": [{"to": "user:1", "kind": "user", "content": "must not be emitted"}],
            },
            {"messages": [{"to": "user:1", "kind": "user", "content": "replanned"}]},
        ]
        calls = []

        async def record(_port, params):
            calls.append(("record", copy.deepcopy(params)))
            return {"recorded": True}

        await self.seed()
        self.engine.substitute("/root/tools/record", record)

        result = await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        self.assertEqual(result["status"], "idle")
        self.assertEqual(calls, [("record", {"n": 1})])
        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual(stimulus["succeeded"], ["intention:a"])
        self.assertEqual(stimulus["failed"], "intention:b")
        self.assertEqual(stimulus["remaining"], ["intention:c", "message:0"])
        messages = [line["content"].get("content") for line in self.journal() if line["kind"] == "pilot"]
        self.assertEqual(messages, ["replanned"])
        intentions = [line["content"]["id"] for line in self.journal() if line["kind"] == "capacity_intention"]
        self.assertEqual(intentions, ["a"])

    @covers(
        {"id": "invariants:11efc553d574", "description": "A Capacity pilot is invoked at each turn with the continuity, the run, the current message and the stimulus; the pilot_output it returns is validated and applied like the one of a pilot_definition."},
        {"id": "invariants:6db3f41b75b8", "description": "A Capacity pilot has no pilot_definition and no model of its own: its compaction is never automatic; when its pilot_ref declares limits.context_tokens it is given the context_pressure and decides the succession itself."},
        {"id": "invariants:6931efcb62fd", "description": "The actions of a Capacity pilot leave no trace in the journal; only its prompts and completions, recorded by pilot.infer, do."},
    )
    async def test_capacity_pilot_decides_directly_without_model_or_cognitive_snapshot(self):
        seen = []

        async def plan(_port, params):
            seen.append(copy.deepcopy(params))
            return {"messages": [{"to": "user:1", "kind": "user", "content": "planned"}]}

        await self.seed()
        self.use_capacity_pilot(plan)
        self.engine.observations.clear()

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(seen), 1)
        self.assertEqual(seen[0]["continuity_id"], "c1")
        self.assertEqual(seen[0]["message"]["id"], "c1_message")
        self.assertIsNone(seen[0].get("stimulus"))
        self.assertIsInstance(seen[0]["run_id"], str)
        self.assertGreater(seen[0]["max_inferences"], 0)
        self.assertNotIn("context_pressure", seen[0])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", calls)
        self.assertNotIn("/root/vocabulary.query", calls)
        self.assertFalse(any(line["kind"] == "completion" for line in self.journal()))
        self.assertEqual([line["content"]["content"] for line in self.journal() if line["kind"] == "pilot"], ["planned"])

    @covers(
        {"id": "invariants:dc8ae8ac6d70", "description": "An invalid output of a Capacity pilot is never corrected by a second inference: the treatment fails explicitly and the claim is released."},
    )
    async def test_invalid_capacity_pilot_output_is_not_sent_to_the_model_for_correction(self):
        calls = []

        async def invalid_plan(_port, params):
            calls.append(copy.deepcopy(params))
            return {"messages": [{"to": "user:1", "kind": "missing-content"}]}

        await self.seed()
        self.use_capacity_pilot(invalid_plan)

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(calls), 3)
        self.assertEqual(self.requests, [])
        entry = self.content("mailbox")["entries"][0]
        self.assertEqual((entry["status"], entry["attempts"]), ("failed", 3))
        failures = [
            line for line in self.journal()
            if line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
        ]
        self.assertEqual(len(failures), 3)

    @covers(
        {"id": "invariants:19ad4a8d0297", "description": "A pilot policy is applied by the code before any effect, to local intentions only: an intention whose target is forbidden by forbidden_capacities, or not allowed when allowed_capacities is present, refuses the whole output (no intention, wait group, intention update or message of it takes effect) and the pilot is told which targets were refused, as an execution_result."},
        {"id": "invariants:13bd994dec48", "description": "forbidden_capacities wins over allowed_capacities, and the contract readers /root/read.capacity and */read.meaning are allowed whatever allowed_capacities says unless forbidden_capacities names them."},
    )
    async def test_forbidden_capacity_wins_and_refuses_the_whole_output_before_effects(self):
        self.outputs = [
            {
                "intention_update": "must not change",
                "intentions": [{
                    "id": "blocked", "target_capacity": "/root/tools/record",
                    "parameters": {"n": 1}, "await_response": False,
                }],
                "messages": [{"to": "user:1", "kind": "user", "content": "must not be emitted"}],
            },
            {"messages": [{"to": "user:1", "kind": "user", "content": "replanned"}]},
        ]
        invoked = []

        async def record(_port, params):
            invoked.append(copy.deepcopy(params))
            return {}

        await self.seed()
        pilot = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        pilot["allowed_capacities"] = ["/root/tools/record"]
        pilot["forbidden_capacities"] = ["/root/tools/record"]
        self.engine.substitute("/root/tools/record", record)

        await self.call({"continuity_id": "c1"})

        self.assertEqual(invoked, [])
        self.assertEqual(self.content("continuity")["current_intention"], "complete the task")
        self.assertEqual(self.content("runtime")["active_wait_groups"], [])
        emitted = [line for line in self.journal() if line["kind"] in {"capacity_intention", "pilot"}]
        self.assertEqual([(line["kind"], line["content"].get("content")) for line in emitted], [("pilot", "replanned")])
        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual((stimulus["kind"], stimulus["failed"], stimulus["succeeded"]), ("execution_result", "intention:blocked", []))
        self.assertIn("forbidden by the pilot policy", stimulus["error"])
        self.assertTrue(any(
            line["kind"] == "error" and line["content"].get("event") == "intentions_refused"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:915e5cb68ca5", "description": "An intention of a pilot addressed to /root/mcp/ is refused before any effect, whatever the pilot policy: a model reaches MCP through native tools only. This is the MCP of its own instance: an intention to another instance is decided by that instance."},
    )
    async def test_direct_local_mcp_intention_is_refused_before_gateway_call(self):
        self.outputs = [
            {"intentions": [{
                "id": "gateway", "target_capacity": "/root/mcp/client/call",
                "parameters": {"call_id": "forbidden", "origin": "plan"}, "await_response": True,
            }]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "used no gateway"}]},
        ]
        gateway_calls = []

        async def gateway(_port, params):
            gateway_calls.append(copy.deepcopy(params))
            return {}

        await self.seed()
        self.engine.substitute("/root/mcp/client/call", gateway)

        await self.call({"continuity_id": "c1"})

        self.assertEqual(gateway_calls, [])
        refused = [
            line["content"] for line in self.journal()
            if line["kind"] == "error" and line["content"].get("event") == "intentions_refused"
        ]
        self.assertEqual(len(refused), 1)
        self.assertIn("native tools only", refused[0]["error"])

    @covers(
        {"id": "invariants:d00f7bad8c46", "description": "At most one cognitive run owns a continuity at any instant."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:1eb00b9769fc", "description": "Uniqueness of the cognitive run is guaranteed durably by runtime.status, run_id and expected_revision, not by holding a lock for the lifetime of the run."},
    )
    async def test_concurrent_activations_share_one_durable_cognitive_run(self):
        await self.seed()

        results = await asyncio.gather(*[self.call({"continuity_id": "c1"}) for _ in range(6)])

        self.assertEqual(len(self.requests), 1)
        self.assertEqual(len([line for line in self.journal() if line["kind"] == "completion"]), 1)
        self.assertTrue(all(result["status"] == "idle" for result in results))
        self.assertEqual(self.content("mailbox")["entries"], [])
        runtime = self.content("runtime")
        self.assertEqual((runtime["status"], runtime["run_id"], runtime["current_message_id"]), ("idle", None, None))

    @covers(
        {"id": "invariants:3094dd5f34cf", "description": "An activation of a continuity that another live run owns waits for that run to end and answers with the state the continuity is left in, like any awaited Capacity; an activation marked wake answers at once."},
    )
    async def test_wake_answers_immediately_while_the_live_run_is_in_inference(self):
        entered = asyncio.Event()
        release = asyncio.Event()

        async def blocked(_request):
            entered.set()
            await release.wait()
            return {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}

        self.outputs = [blocked]
        await self.seed()
        primary = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), timeout=2)

        wake = await asyncio.wait_for(self.call({"continuity_id": "c1", "wake": True}), timeout=1)

        self.assertEqual(wake["status"], "running")
        self.assertIsNotNone(wake["run_id"])
        self.assertEqual(len(self.requests), 1)
        release.set()
        finished = await primary
        self.assertEqual(finished["status"], "idle")

    @covers(
        {"id": "invariants:2d9c5d460b84", "description": "An already successful effect is never implicitly replayed."},
        {"id": "invariants:4e08aa49cfaa", "description": "A takeover does not answer again a message whose chain already ended: the interrupted run wrote the last message of the chain and died before acknowledging the message, so the takeover acknowledges it and records run_recovered with already_answered, instead of presenting it to the pilot again. A chain interrupted before its last message is presented again (a message may then be answered twice, never lost)."},
    )
    async def test_takeover_acknowledges_an_already_ended_chain_without_answering_again(self):
        await self.seed()
        await self.make_run_dead()
        await self.port.matter_append(
            "journal_c1",
            [{
                "id": "out_before_crash", "seq": 3, "from": "continuity:c1", "to": "user:1", "kind": "pilot",
                "content": {"event": "message_out", "kind": "user", "content": "already answered", "ends_chain": True},
                "created_at": "2026-01-01T00:00:00Z", "correlation": {"causation_id": "c1_message"},
            }],
            expected_line_count=2, context="/root/agentic",
        )

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.requests, [])
        self.assertEqual(self.content("mailbox")["entries"], [])
        answers = [line for line in self.journal() if line["kind"] == "pilot"]
        self.assertEqual([line["content"]["content"] for line in answers], ["already answered"])
        recovered = [
            line["content"] for line in self.journal()
            if line["kind"] == "event" and line["content"].get("event") == "run_recovered"
        ]
        self.assertEqual([(item["message_id"], item.get("already_answered")) for item in recovered], [("c1_message", True)])

    @covers(
        {"id": "invariants:bdaff7e7f9ab", "description": "An already emitted intention is never implicitly re-emitted."},
        {"id": "invariants:3b7d202baea0", "description": "The stimulus of a recovery states what the journal knows of the interrupted chain: the run that resumes, the message, and for each intention emitted for that message its id, whether an answer was expected and whether one is present; it never proposes to replay."},
        {"id": "failure:5d966b82f54e", "description": "Does not silently replay uncertain effects after interruption or recovery."},
    )
    async def test_recovery_stimulus_reports_emitted_intentions_without_replaying_them(self):
        self.outputs = [{"messages": [{"to": "user:1", "kind": "user", "content": "recovered"}]}]
        await self.seed()
        await self.make_run_dead()
        lines = [
            {
                "id": "intention_c1_i1", "seq": 3, "from": "continuity:c1", "to": "/root/tools/echo",
                "kind": "capacity_intention", "content": {"id": "i1", "target_capacity": "/root/tools/echo", "parameters": {}, "await_response": True},
                "created_at": "2026-01-01T00:00:00Z", "correlation": {"causation_id": "c1_message"},
            },
            {
                "id": "response_c1_i1", "seq": 4, "from": "/root/tools/echo", "to": "continuity:c1",
                "kind": "capacity_response", "content": {"response": {"status": "ok"}},
                "created_at": "2026-01-01T00:00:00Z", "correlation": {"intention_id": "i1"},
            },
            {
                "id": "intention_c1_i2", "seq": 5, "from": "continuity:c1", "to": "/root/tools/echo",
                "kind": "capacity_intention", "content": {"id": "i2", "target_capacity": "/root/tools/echo", "parameters": {}, "await_response": False},
                "created_at": "2026-01-01T00:00:00Z", "correlation": {"causation_id": "c1_message"},
            },
        ]
        await self.port.matter_append(
            "journal_c1", lines, expected_line_count=2, context="/root/agentic",
        )
        self.engine.observations.clear()

        await self.call({"continuity_id": "c1"})

        stimulus = json.loads(self.requests[0]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual((stimulus["kind"], stimulus["message_id"]), ("recovery", "c1_message"))
        self.assertEqual(stimulus["emitted"], [
            {"id": "i1", "await_response": True, "answered": True},
            {"id": "i2", "await_response": False, "answered": False},
        ])
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/tools/echo", called)

    @covers(
        {"id": "invariants:c19c1a370550", "description": "A message sent to another continuity carries correlation.continuity_id equal to the lineage_id of the sender unless the pilot set it."},
        {"id": "success:7d78d28c041b", "description": "Cross-continuity messages are delivered through mailbox.send."},
    )
    async def test_cross_continuity_message_is_delivered_with_sender_lineage(self):
        self.outputs = [
            {"messages": [{"to": "c2", "kind": "continuity", "content": "delegated fact"}]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "child received"}]},
        ]
        await self.seed()
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": "c2",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "receive delegated facts",
        })

        await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        for _ in range(100):
            if any(line["kind"] == "pilot" for line in self.journal("c2")):
                break
            await asyncio.sleep(0.01)
        child_lines = self.journal("c2")
        received = next(line for line in child_lines if line["kind"] == "continuity")
        self.assertEqual((received["from"], received["content"]), ("continuity:c1", "delegated fact"))
        self.assertEqual(received["correlation"]["continuity_id"], "c1")
        self.assertTrue(any(line["kind"] == "pilot" and line["content"]["content"] == "child received" for line in child_lines))
        calls = [
            item["capacity_ref"] for item in self.engine.observations
            if item.get("kind") in {"capacity_call", "wrapper_local_forward"} and item.get("capacity_ref")
        ]
        self.assertIn("/root/agentic/mailbox/mailbox.send", calls)
        await asyncio.sleep(0.05)

    @covers(
        {"id": "invariants:b64a6292f86f", "description": "A pilot policy may also name contexts (allowed_contexts, forbidden_contexts): a context covers every capacity addressed to it or to a context nested in it; a forbidden capacity or context always wins, and when an allowed list is present a listed capacity or a listed context is enough."},
    )
    async def test_forbidden_nested_context_wins_over_allowed_parent_context(self):
        self.outputs = [
            {"intentions": [{
                "id": "nested", "target_capacity": "/root/tools/private/action",
                "parameters": {}, "await_response": False,
            }]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "replanned"}]},
        ]
        await self.seed()
        pilot = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        pilot["allowed_contexts"] = ["/root/tools"]
        pilot["forbidden_contexts"] = ["/root/tools/private"]

        await self.call({"continuity_id": "c1"})

        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertIn("context /root/tools/private", stimulus["error"])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/tools/private/action", calls)

    @covers(
        {"id": "invariants:0fc677f39e8e", "description": "An intention to /root/agentic/memory/memory.memorize or to /root/agentic/requirement/requirement.emit is also checked on the Context it writes: parameters.candidate.context is submitted to the pilot policy exactly as a target (a forbidden context wins; with an allowed list, the context must be listed or nested in a listed one); refused before any effect."},
    )
    async def test_memory_candidate_context_is_checked_before_effect(self):
        self.outputs = [
            {"intentions": [{
                "id": "memory", "target_capacity": "/root/agentic/memory/memory.memorize",
                "parameters": {"candidate": {"context": "/root/secret/orders", "content": "must not persist"}},
                "await_response": False,
            }]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "memory refused"}]},
        ]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["forbidden_contexts"] = ["/root/secret"]

        await self.call({"continuity_id": "c1"})

        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertIn("/root/secret", stimulus["error"])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/memory/memory.memorize", calls)

    @covers(
        {"id": "invariants:f07e5baac4b8", "description": "An intention to pilot.launch is checked against the policy of the pilot that asks for it on the pilot it names too: its pilot_ref is read as a reference (<context>/<capacity> or <context>/<matter_id>) and the whole output is refused before any effect when that reference is refused."},
    )
    async def test_pilot_launch_policy_checks_the_nested_pilot_reference(self):
        self.outputs = [
            {"intentions": [{
                "id": "launch", "target_capacity": "/root/agentic/runtime/pilot.launch",
                "parameters": {
                    "continuity_id": "child", "initial_intention": "work",
                    "pilot_ref": {"context": "/root/atelier/validation_agentic/scenarios", "capacity": "tiny_word"},
                },
                "await_response": False,
            }]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "launch refused"}]},
        ]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["forbidden_capacities"] = [
            "/root/atelier/validation_agentic/scenarios/tiny_word",
        ]

        await self.call({"continuity_id": "c1"})

        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertIn("/root/atelier/validation_agentic/scenarios/tiny_word", stimulus["error"])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/runtime/pilot.launch", calls)

    @covers(
        {"id": "invariants:d8030348ffd7", "description": "Waiting state is explicit in runtime.active_wait_groups."},
        {"id": "invariants:4716c560a66c", "description": "The stimulus of a resumption after a wait states its outcome, the id of the wait group and how many answers it holds against how many were expected, and nothing else: the answers are in the conversation."},
        {"id": "invariants:97898cf3a3c5", "description": "A wait group that lists no expected item waits for the intentions of the same output whose await_response is true, and fails the validation when there is none."},
        {"id": "success:a63602798518", "description": "Satisfied waits resume the same cognitive chain."},
    )
    async def test_wait_group_is_durable_defaults_to_awaited_intentions_and_resumes(self):
        entered = asyncio.Event()
        release = asyncio.Event()

        async def slow(_port, _params):
            entered.set()
            await release.wait()
            return {"answer": "ready"}

        self.outputs = [
            {
                "intentions": [{
                    "id": "slow", "target_capacity": "/root/tools/slow",
                    "parameters": {}, "await_response": True,
                }],
                "wait_group": {"condition": "all"},
            },
            {"messages": [{"to": "user:1", "kind": "user", "content": "resumed"}]},
        ]
        await self.seed()
        self.engine.substitute("/root/tools/slow", slow)
        task = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), timeout=2)
        sources = [item["from"] for item in self.engine.observations
                   if item.get("kind") == "capacity_call" and item["capacity_ref"] == "/root/tools/slow"]
        self.assertEqual(sources, ["pilot.activate"])
        for _ in range(100):
            runtime = self.content("runtime")
            if runtime["status"] == "waiting":
                break
            await asyncio.sleep(0.01)
        self.assertEqual(runtime["status"], "waiting")
        self.assertEqual(len(runtime["active_wait_groups"]), 1)
        group = runtime["active_wait_groups"][0]
        self.assertEqual(
            [(item["type"], item["ref"]) for item in group["expected"]],
            [("intention", "slow")],
        )

        release.set()
        result = await asyncio.wait_for(task, timeout=2)

        self.assertEqual(result["status"], "idle")
        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual((stimulus["kind"], stimulus["received"], stimulus["expected"]), ("active_wait_result", 1, 1))
        self.assertEqual(self.content("runtime")["active_wait_groups"], [])

    @covers(
        {"id": "invariants:4d50b4bde6f5", "description": "A wait group whose expected answers do not come within the wait delay (limits.wait_timeout_s, 3600 seconds by default) is resolved: each missing answer becomes an error answer (timeout) delivered like any other, so that the wait ends and the pilot decides."},
    )
    async def test_unanswered_wait_is_resolved_with_a_timeout_answer(self):
        self.outputs = [
            {"wait_group": {"condition": "all", "expected": [{"type": "continuity", "ref": "absent-child"}]}},
            {"messages": [{"to": "user:1", "kind": "user", "content": "decided after timeout"}]},
        ]
        await self.seed(defer_activation=True)

        result = await asyncio.wait_for(self.call({"continuity_id": "c1"}), timeout=3)

        self.assertEqual(result["status"], "idle")
        for _ in range(200):
            if self.content("runtime")["status"] == "idle" and len(self.requests) == 2:
                break
            await asyncio.sleep(0.01)
        self.assertEqual(self.content("runtime")["status"], "idle")
        self.assertEqual(len(self.requests), 2)
        timeout = next(line for line in self.journal() if line["id"] == "timeout_c1_absent-child")
        self.assertEqual(timeout["content"]["error"]["code"], "timeout")
        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual((stimulus["kind"], stimulus["received"], stimulus["expected"]), ("active_wait_result", 1, 1))
        await asyncio.sleep(0.05)

    @covers(
        {"id": "invariants:08b4fb015a2f", "description": "When the pilot declares limits.context_tokens, the inference context carries context_pressure from the advised level."},
        {"id": "invariants:6db3f41b75b8", "description": "A Capacity pilot has no pilot_definition and no model of its own: its compaction is never automatic; when its pilot_ref declares limits.context_tokens it is given the context_pressure and decides the succession itself."},
    )
    async def test_capacity_pilot_receives_required_context_pressure_without_compaction(self):
        seen = []

        async def plan(_port, params):
            seen.append(copy.deepcopy(params.get("context_pressure")))
            return {"messages": [{"to": "user:1", "kind": "user", "content": "pressure handled"}]}

        await self.seed()
        first = await self.call({"continuity_id": "c1"})
        self.assertEqual(first["status"], "idle")
        self.assertTrue(any(
            line["kind"] == "event"
            and line["content"].get("event") == "inference_measured"
            and line["content"].get("input_tokens") == 321
            for line in self.journal()
        ))
        self.use_capacity_pilot(plan, limits={"context_tokens": 350})
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "c1_pressure_message", "from": "user:1", "kind": "user", "content": "continue",
            },
        })

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(seen), 1)
        self.assertEqual(
            (seen[0]["level"], seen[0]["window"], seen[0]["tokens"]),
            ("required", 350, 321),
        )
        self.assertEqual(len(self.requests), 1)
        self.assertFalse(any(
            line["kind"] == "event" and line["content"].get("event") == "compaction"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:2ebd7dc44ff7", "description": "A wait group of a Capacity pilot resumes by invoking the Capacity again with the stimulus: the plan holds no state."},
    )
    async def test_capacity_pilot_is_reinvoked_with_the_wait_stimulus(self):
        calls = []

        async def echo(_port, params):
            return {"echo": copy.deepcopy(params)}

        async def plan(_port, params):
            calls.append(copy.deepcopy(params.get("stimulus")))
            if params.get("stimulus") is None:
                return {
                    "intentions": [{
                        "id": "i1", "target_capacity": "/root/tools/echo",
                        "parameters": {"value": 7}, "await_response": True,
                    }],
                    "wait_group": {
                        "condition": "all", "expected": [{"type": "intention", "ref": "i1"}],
                    },
                }
            return {"messages": [{"to": "user:1", "kind": "user", "content": "resumed plan"}]}

        await self.seed()
        self.use_capacity_pilot(plan)
        self.engine.substitute("/root/tools/echo", echo)

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(calls), 2)
        self.assertIsNone(calls[0])
        self.assertEqual((calls[1]["kind"], calls[1]["outcome"]), ("active_wait_result", "satisfied"))
        self.assertEqual(self.content("runtime")["active_wait_groups"], [])
        self.assertEqual(
            [line["content"]["content"] for line in self.journal() if line["kind"] == "pilot"],
            ["resumed plan"],
        )

    @covers(
        {"id": "invariants:32fed26d865a", "description": "A Response is written as is in its capacity_response line with its status preserved, whatever its size: no overflow Matter and no threshold."},
        {"id": "invariants:4f0af563c69f", "description": "Each answer of a capacity in the conversation says which intention it answers (intention_id)."},
    )
    async def test_large_capacity_response_is_preserved_inline_with_its_intention_id(self):
        blob = {"blob": "x" * 300_000}

        async def big(_port, _params):
            return blob

        self.outputs = [
            {
                "intentions": [{
                    "id": "large", "target_capacity": "/root/tools/big",
                    "parameters": {}, "await_response": True,
                }],
                "wait_group": {
                    "condition": "all", "expected": [{"type": "intention", "ref": "large"}],
                },
            },
            {"messages": [{"to": "user:1", "kind": "user", "content": "large answer read"}]},
        ]
        await self.seed()
        self.engine.substitute("/root/tools/big", big)

        await self.call({"continuity_id": "c1"})

        response_line = next(line for line in self.journal() if line["kind"] == "capacity_response")
        self.assertEqual(response_line["correlation"]["intention_id"], "large")
        self.assertEqual(response_line["content"]["response"], {"status": "ok", "payload": blob})
        self.assertFalse(any(matter_id.startswith("content_") for _context, matter_id in self.engine.matters))
        self.assertEqual(
            response_line["correlation"],
            {"intention_id": "large"},
        )

    @covers(
        {"id": "invariants:f3372acbf97f", "description": "A target that is not a canonical absolute reference is refused by the policy."},
    )
    async def test_noncanonical_target_is_refused_before_any_effect(self):
        self.outputs = [
            {"intentions": [{
                "id": "bad", "target_capacity": "/root/tools/../edit.delete",
                "parameters": {}, "await_response": False,
            }]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "invalid target abandoned"}]},
        ]
        await self.seed()

        await self.call({"continuity_id": "c1"})

        stimulus = json.loads(self.requests[1]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual(stimulus["failed"], "intention:bad")
        self.assertIn("canonical", stimulus["error"])
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/tools/../edit.delete", called)

    @covers(
        {"id": "invariants:cb47471b74ac", "description": "A pilot that asks three times in a row for what its policy refuses fails its treatment, which counts as a failed attempt of the message."},
    )
    async def test_repeated_policy_refusal_is_bounded_and_parks_the_message(self):
        refused = {
            "intentions": [{
                "id": "blocked", "target_capacity": "/root/tools/blocked",
                "parameters": {}, "await_response": True,
            }],
            "wait_group": {"condition": "all"},
        }
        self.outputs = [copy.deepcopy(refused) for _ in range(9)]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["forbidden_contexts"] = ["/root/tools"]

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(self.requests), 9)
        self.assertEqual(sum(
            line["kind"] == "error" and line["content"].get("event") == "intentions_refused"
            for line in self.journal()
        ), 9)
        entry = self.content("mailbox")["entries"][0]
        self.assertEqual((entry["status"], entry["attempts"]), ("failed", 3))
        self.assertTrue(any(
            line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
            for line in self.journal()
        ))

    @covers(
        {"id": "failure:9a4cf32921b6", "description": "Fails the treatment when the Capacity pilot referenced by pilot_ref does not exist."},
    )
    async def test_missing_capacity_pilot_fails_the_treatment_without_deleting_continuity(self):
        await self.seed()
        self.content("continuity")["pilot_ref"] = {
            "context": "/root/atelier/validation_agentic/scenarios", "capacity": "missing_contract_plan",
        }

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.content("continuity")["status"], "active")
        entry = self.content("mailbox")["entries"][0]
        self.assertEqual((entry["status"], entry["attempts"]), ("failed", 3))
        self.assertTrue(any(
            line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:f38f9df7d0cd", "description": "The control set_pilot takes effect from the next inference of the same run."},
    )
    async def test_set_pilot_control_changes_the_next_inference_of_the_same_run(self):
        entered = asyncio.Event()
        release = asyncio.Event()

        async def first_decision(_request):
            entered.set()
            await release.wait()
            return {
                "intentions": [{
                    "id": "continue", "target_capacity": "/root/tools/echo",
                    "parameters": {}, "await_response": True,
                }],
                "wait_group": {"condition": "all"},
            }

        async def echo(_port, _params):
            return {"continued": True}

        self.outputs = [
            first_decision,
            {"messages": [{"to": "user:1", "kind": "user", "content": "new pilot answered"}]},
        ]
        await self.seed()
        self.engine.substitute("/root/tools/echo", echo)
        second = copy.deepcopy(self.pilot)
        second.update(id="pilot_second", prompt="SECOND PILOT DISPOSITION")
        descriptor = {
            "objective": {"name": "pilot_second", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("pilot_second", descriptor, second, context="/root/agentic")
        activation = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), timeout=2)
        control = asyncio.create_task(self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "set_pilot_control", "from": "user:1", "kind": "control",
                "content": {
                    "action": "set_pilot",
                    "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_second"},
                },
            },
        }))
        await asyncio.sleep(0.05)
        self.assertFalse(control.done())
        release.set()
        await asyncio.wait_for(control, timeout=2)

        result = await asyncio.wait_for(activation, timeout=3)

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(self.requests), 2)
        self.assertNotIn("SECOND PILOT DISPOSITION", self.requests[0]["messages"][0]["content"])
        self.assertIn("SECOND PILOT DISPOSITION", self.requests[1]["messages"][0]["content"])
        self.assertEqual(
            self.content("continuity")["pilot_ref"],
            {"context": "/root/agentic", "matter_id": "pilot_second"},
        )

    @covers(
        {"id": "invariants:02eb1f17e6ea", "description": "A not-found that does not come from the disappearance of the continuity is a failure of the treatment, not a deletion."},
    )
    async def test_dependency_not_found_fails_treatment_without_deleting_continuity(self):
        async def missing_provider(_port, _params):
            raise FakeEngineError("not_found", "configured inference provider is absent")

        await self.seed()
        self.engine.substitute("/root/llm/infer", missing_provider)

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.content("continuity")["status"], "active")
        self.assertEqual(self.content("mailbox")["entries"][0]["status"], "failed")
        self.assertTrue(any(
            line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:af507a9262ca", "description": "A Capacity pilot absorbs nothing: no message is addressed to it but by its parent, and its plan is never interrupted."},
    )
    async def test_capacity_pilot_finishes_its_turn_before_processing_the_next_message(self):
        entered = asyncio.Event()
        release = asyncio.Event()
        calls = []

        async def plan(_port, params):
            calls.append(params["message"]["id"])
            if params["message"]["id"] == "c1_message":
                entered.set()
                await release.wait()
            return {"messages": [{
                "to": "user:1", "kind": "user", "content": f"answered {params['message']['id']}",
            }]}

        await self.seed()
        self.use_capacity_pilot(plan)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), timeout=2)
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "c1_second", "from": "user:1", "kind": "user", "content": "second turn",
            },
        })
        await asyncio.sleep(0.05)
        self.assertEqual(calls, ["c1_message"])

        release.set()
        result = await asyncio.wait_for(active, timeout=3)

        self.assertEqual(result["status"], "idle")
        self.assertEqual(calls, ["c1_message", "c1_second"])
        self.assertEqual(self.content("mailbox")["entries"], [])

    @covers(
        {"id": "invariants:3ad7dc09e48b", "description": "A user message that arrives while the chain of a pilot_definition is in progress joins that chain: it is claimed at a safe point (mailbox.read kind user), never made the current message, and designated to the next inference by the user_message block of its news, separate from the active stimulus."},
        {"id": "invariants:b05c9710ae60", "description": "While waiting, the run wakes for a pending user message (its kind is read in the journal) as it does for a control; the wait groups stay open."},
        {"id": "invariants:0bf166fd13ca", "description": "An absorbed message stays claimed until the end of the chain and is acknowledged with the main message; each absorbed message renews the allocation of inferences of the chain."},
    )
    async def test_user_message_is_absorbed_into_waiting_definition_chain(self):
        entered = asyncio.Event()
        release = asyncio.Event()

        async def slow(_port, _params):
            entered.set()
            await release.wait()
            return {"done": True}

        def decide(request):
            news = json.loads(request["messages"][-1]["content"])
            if "user_message" in news:
                return {"messages": [{"to": "user:1", "kind": "user", "content": "update received"}]}
            if (news.get("active_stimulus") or {}).get("kind") == "active_wait_result":
                return {"messages": [{"to": "user:1", "kind": "user", "content": "final answer"}]}
            return {
                "intentions": [{
                    "id": "slow", "target_capacity": "/root/tools/slow",
                    "parameters": {}, "await_response": True,
                }],
                "wait_group": {"condition": "all"},
            }

        self.outputs = [decide, decide, decide]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["limits"]["max_inferences_per_message"] = 2
        self.engine.substitute("/root/tools/slow", slow)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), timeout=2)
        for _ in range(100):
            if self.content("runtime")["status"] == "waiting":
                break
            await asyncio.sleep(0.01)
        self.assertEqual(self.content("runtime")["status"], "waiting")

        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "absorbed_user", "from": "user:1", "kind": "user", "content": "new information",
            },
        })
        for _ in range(100):
            if len(self.requests) >= 2:
                break
            await asyncio.sleep(0.01)
        self.assertEqual(len(self.requests), 2)
        absorbed_news = json.loads(self.requests[1]["messages"][-1]["content"])
        self.assertEqual(absorbed_news["current_message"]["id"], "c1_message")
        self.assertEqual(absorbed_news["user_message"], {"message_ids": ["absorbed_user"]})
        self.assertNotIn("active_stimulus", absorbed_news)
        statuses = {entry["message_id"]: entry["status"] for entry in self.content("mailbox")["entries"]}
        self.assertEqual(statuses, {"c1_message": "claimed", "absorbed_user": "claimed"})
        self.assertEqual(self.content("runtime")["active_wait_groups"][0]["status"], "waiting")

        release.set()
        result = await asyncio.wait_for(active, timeout=3)

        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.content("mailbox")["entries"], [])
        final_news = json.loads(self.requests[2]["messages"][-1]["content"])
        self.assertEqual(final_news["active_stimulus"]["kind"], "active_wait_result")
        self.assertNotIn("user_message", final_news)
        self.assertFalse(any(
            line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:85de980d8567", "description": "A pilot output carrying succession is exclusive with intentions, wait_group, messages and projection_request; the message in progress is released so that the successor processes it."},
    )
    async def test_succession_releases_the_current_message_to_the_successor(self):
        self.outputs = [
            {"succession": {"summary": "Work completed so far; continue with the pending request."}},
            {"messages": [{"to": "user:1", "kind": "user", "content": "successor answered"}]},
        ]
        await self.seed(defer_activation=True)

        async def activate(_port, params):
            return await self.wrapper.call("/root/agentic/runtime/pilot.activate", params)

        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)

        result = await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        self.assertIn(result["status"], {"archived", "idle"})
        source = self.content("continuity")
        self.assertEqual((source["status"], source["successor_id"]), ("archived", "c1_g2"))
        self.assertEqual(self.content("mailbox")["entries"], [])
        for _ in range(100):
            if any(line["kind"] == "pilot" for line in self.journal("c1_g2")):
                break
            await asyncio.sleep(0.01)
        successor = self.content("continuity", "c1_g2")
        self.assertEqual(successor["lineage_id"], "c1")
        successor_lines = self.journal("c1_g2")
        self.assertEqual(successor_lines[1]["content"], "Work completed so far; continue with the pending request.")
        self.assertIn("c1_message", [line["id"] for line in successor_lines])
        self.assertEqual(
            [line["content"]["content"] for line in successor_lines if line["kind"] == "pilot"],
            ["successor answered"],
        )

    @covers(
        {"id": "success:a1d7cbdee6e5", "description": "Delete controls delegate deletion to continuity.delete."},
    )
    async def test_delete_control_delegates_to_continuity_delete(self):
        entered, release = asyncio.Event(), asyncio.Event()

        async def decide(_request):
            entered.set()
            await release.wait()
            return {"wait_group": {"condition": "all", "expected": [{"type": "continuity", "ref": "absent"}]}}

        self.outputs = [decide]
        await self.seed(defer_activation=True)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        await asyncio.wait_for(entered.wait(), 2)
        self.engine.observations.clear()
        pending = asyncio.create_task(self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "delete_control", "from": "user:1", "kind": "control",
                "content": {"action": "delete", "cascade": True},
            },
        }))
        try:
            for _ in range(100):
                if any(entry["message_id"] == "delete_control" for entry in self.content("mailbox")["entries"]):
                    break
                await asyncio.sleep(0.01)
            self.assertFalse(pending.done())
        finally:
            release.set()
        await asyncio.wait_for(pending, 2)
        response = await asyncio.wait_for(active, 3)
        self.assertEqual(response["status"], "deleted")
        for kind in ("continuity", "journal", "mailbox", "runtime"):
            self.assertNotIn(("/root/agentic", f"{kind}_c1"), self.engine.matters)
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertIn("/root/agentic/continuity/continuity.delete", calls)

    @covers(
        {"id": "invariants:dbac761ba824", "description": "The family of a capacity listed in known_capacities is the one the pilot_definition declares (user by default): the list given to the model shows it, and an intention aimed at that capacity is routed with it whatever the model wrote."},
    )
    async def test_known_capacity_family_is_declared_to_model_and_enforced_on_intention(self):
        invoked = []

        async def special(_port, params):
            invoked.append(copy.deepcopy(params))
            return {"ok": True}

        self.outputs = [{
            "intentions": [{
                "id": "special", "target_capacity": "/root/tools/special",
                "target_type": "user", "parameters": {"value": 4}, "await_response": False,
            }],
            "messages": [{"to": "user:1", "kind": "user", "content": "special invoked"}],
        }]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["known_capacities"] = [{
            "ref": "/root/tools/special", "description": "Special execution operation.", "target_type": "execution",
        }]
        self.engine.substitute("/root/tools/special", special)

        await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        # FakeEngine deliberately has no native execution-family dispatcher;
        # the corrected family is therefore observed in the durable intention
        # rather than by the user-family substitution above.
        self.assertEqual(invoked, [])
        self.assertIn("/root/tools/special", self.requests[0]["messages"][0]["content"])
        intention = next(line for line in self.journal() if line["kind"] == "capacity_intention")
        self.assertEqual(intention["content"]["target_capacity"], "/root/tools/special")
        repairs = [
            repair
            for line in self.journal()
            if line["kind"] == "event" and line["content"].get("event") == "output_repaired"
            for repair in line["content"]["repairs"]
        ]
        self.assertTrue(any(
            repair.get("kind") == "family_corrected"
            and repair.get("wrote") == "user"
            and repair.get("set") == "execution"
            for repair in repairs
        ))

    @covers(
        {"id": "invariants:92baa2a9e689", "description": "An absent objective.cognition branch is an empty vocabulary (not_found: to a wrapper the engine says every absence without its reason, and a refusal is unauthorized); a vocabulary that cannot be read (projection unavailable, refusal) is said unknown to the model and recorded as a cognitive_vocabulary_unavailable event with its reason and message, and the activity goes on."},
    )
    async def test_unavailable_cognitive_vocabulary_is_traced_but_does_not_stop_activity(self):
        async def unavailable(_port, _params):
            raise FakeEngineError("refused", "projection is unavailable", {"reason": "projection_unavailable"})

        await self.seed()
        self.engine.substitute("/root/vocabulary.query", unavailable)

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        unavailable_events = [
            line["content"] for line in self.journal()
            if line["kind"] == "event" and line["content"].get("event") == "cognitive_vocabulary_unavailable"
        ]
        self.assertGreaterEqual(len(unavailable_events), 1)
        self.assertTrue(all(item["reason"] == "projection_unavailable" for item in unavailable_events))
        self.assertTrue(all("projection is unavailable" in item["message"] for item in unavailable_events))
        self.assertIn("unavailable", self.requests[0]["messages"][0]["content"].lower())
        self.assertTrue(any(line["kind"] == "pilot" for line in self.journal()))

    @covers(
        {"id": "invariants:ccdf7d7a1f76", "description": "After an abrupt stop, every normal entry claimed by the dead run that is not its current message goes back to pending and is absorbed again."},
    )
    async def test_takeover_releases_and_reabsorbs_noncurrent_claims_of_dead_run(self):
        await self.seed()
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {
                "id": "absorbed_before_crash", "from": "user:1", "kind": "user", "content": "additional fact",
            },
        })
        mailbox = await self.port.matter_read("mailbox_c1", context="/root/agentic")
        mailbox_content = copy.deepcopy(mailbox.content)
        for entry in mailbox_content["entries"]:
            entry.update(status="claimed", claimed_by="DEAD")
        await self.port.matter_write(
            "mailbox_c1", content=mailbox_content,
            expected_revision=mailbox.revision, context="/root/agentic",
        )
        runtime = await self.port.matter_read("runtime_c1", context="/root/agentic")
        runtime_content = copy.deepcopy(runtime.content)
        runtime_content.update(status="running", run_id="DEAD", current_message_id="c1_message")
        await self.port.matter_write(
            "runtime_c1", content=runtime_content,
            expected_revision=runtime.revision, context="/root/agentic",
        )

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        news = json.loads(self.requests[0]["messages"][-1]["content"])
        self.assertEqual(news["active_stimulus"]["kind"], "recovery")
        self.assertEqual(news["user_message"], {"message_ids": ["absorbed_before_crash"]})
        self.assertEqual(self.content("mailbox")["entries"], [])

    @covers(
        {"id": "invariants:c080125b76f9", "description": "A Capacity pilot addresses its own instance only: an intention of its plan whose instance is not local is invalid."},
    )
    async def test_capacity_pilot_cannot_address_a_remote_instance(self):
        calls = []

        async def plan(_port, _params):
            calls.append(1)
            return {"intentions": [{
                "id": "remote", "target_capacity": "/root/tools/echo", "instance": "@ext_partner",
                "parameters": {}, "await_response": False,
            }]}

        await self.seed()
        self.use_capacity_pilot(plan)

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(calls), 3)
        self.assertEqual(self.content("mailbox")["entries"][0]["status"], "failed")
        self.assertFalse(any(line["kind"] == "capacity_intention" for line in self.journal()))
        self.assertTrue(any(
            line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
            for line in self.journal()
        ))

    @covers(
        {"id": "invariants:a967619dd105", "description": "Explicit initial disposition (/root/agentic/prompt/document/prompt_composition): a pilot_definition with prompt_matters has its disposition composed from those text Matters, in their order, joined by a blank line, then its prompt when that is a non-empty string; it is resolved once per effective activation, before its first inference, and again when set_pilot changes the pilot, and stays the same for the activation (corrections and compaction included); the stored definition and the source Matters are never written. Without prompt_matters the disposition is the pinned framework then prompt, unchanged."},
    )
    async def test_prompt_matters_compose_stable_disposition_in_declared_order(self):
        descriptor = {
            "objective": {"name": "contract_prompt", "type": "prompt"},
            "functional": {"format": "txt"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create(
            "contract_prompt_a", descriptor, "# WORLD\nThe actual world.", context="/root/agentic/prompt",
        )
        await self.port.matter_create(
            "contract_prompt_b", descriptor, "# OPERATION\nRetrieve, then act.", context="/root/agentic/prompt",
        )
        await self.seed()
        stored = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        stored["prompt_matters"] = [
            {"context": "/root/agentic/prompt", "id": "contract_prompt_a"},
            {"context": "/root/agentic/prompt", "id": "contract_prompt_b"},
        ]
        stored["prompt"] = "ACTIVITY"
        before = copy.deepcopy(stored)

        await self.call({"continuity_id": "c1"})

        system = self.requests[0]["messages"][0]["content"]
        self.assertTrue(system.startswith(
            "# WORLD\nThe actual world.\n\n# OPERATION\nRetrieve, then act.\n\nACTIVITY\n\n"
        ))
        self.assertNotIn("FRAMEWORK TEXT", system)
        self.assertEqual(stored, before)
        durable = json.dumps(self.journal(), ensure_ascii=False)
        self.assertNotIn("The actual world", durable)
        self.assertNotIn("Retrieve, then act", durable)

    @covers(
        {"id": "failure:e9aa8a3e8484", "description": "Fails the current treatment with a configuration error (code configuration, reason pilot_configuration) when prompt_matters is malformed (not a list, an empty list, a null, an item that is not exactly { context, id }, a context that is not canonical under /root or holds a wildcard, an id that is empty, has surrounding spaces or holds /, \\ or .., the same reference twice, a prompt that is neither a string nor null) or when one of its Matters cannot be read as non-empty text: the error names the index, the context and the matter_id; no inference is made, the claim is released as for any failed treatment, and the continuity is never treated as deleted."},
    )
    async def test_malformed_prompt_matters_fails_before_inference_without_deletion(self):
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"].update(
            prompt_matters=[
                {"context": "/root/agentic/prompt", "id": "missing_prompt"},
                {"context": "/root/agentic/prompt", "id": "missing_prompt"},
            ],
        )

        result = await self.call({"continuity_id": "c1"})

        self.assertNotEqual(result["status"], "deleted")
        self.assertEqual(self.requests, [])
        self.assertEqual(self.content("runtime")["status"], "idle")
        failures = [
            line["content"] for line in self.journal()
            if line["kind"] == "error" and line["content"].get("event") == "treatment_failed"
        ]
        self.assertTrue(failures)
        self.assertIn("configuration/pilot_configuration", failures[0]["error"])
        self.assertIn("prompt_matters[1]", failures[0]["error"])
        self.assertIn("missing_prompt", failures[0]["error"])

    @covers(
        {"id": "invariants:9211bd4f6660", "description": "At the required level, at a safe point with normal work pending, a compaction inference produces a summary and the continuity succeeds before the next message is processed; a failed compaction leaves the continuity unchanged and is traced."},
        {"id": "invariants:a54c7d874123", "description": "The compaction inference is one more turn of the conversation: the same system text, history and output schema as any other turn, so that the provider reads them from its cache; only the last message differs and asks for the summary."},
    )
    async def test_required_compaction_succeeds_before_next_pending_message(self):
        self.outputs = [
            {"messages": [{"to": "user:1", "kind": "user", "content": "first handled"}]},
            {"succession": {"summary": "Compact summary for the successor."}},
            {"messages": [{"to": "user:1", "kind": "user", "content": "second handled"}]},
        ]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["limits"]["context_tokens"] = 350
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {"id": "c1_second", "from": "user:1", "kind": "user", "content": "second request"},
        })

        async def activate(_port, params):
            return await self.wrapper.call("/root/agentic/runtime/pilot.activate", params)

        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)

        result = await self.call({"continuity_id": "c1"})
        for _ in range(100):
            if ("/root/agentic", "journal_c1_g2") in self.engine.matters and any(
                line["kind"] == "pilot" for line in self.journal("c1_g2")
            ):
                break
            await asyncio.sleep(0.01)

        self.assertIn(result["status"], {"idle", "archived"})
        self.assertEqual(self.content("continuity")["status"], "archived")
        self.assertEqual(self.content("continuity")["successor_id"], "c1_g2")
        self.assertEqual(len(self.requests), 3)
        ordinary, compact = self.requests[0], self.requests[1]
        self.assertEqual(compact["messages"][0], ordinary["messages"][0])
        self.assertEqual(compact["output"], ordinary["output"])
        self.assertGreater(len(compact["messages"]), len(ordinary["messages"]))
        self.assertIn("summary", compact["messages"][-1]["content"].lower())
        successor_lines = self.journal("c1_g2")
        self.assertIn("c1_second", [line["id"] for line in successor_lines])
        self.assertEqual(
            [line["content"]["content"] for line in successor_lines if line["kind"] == "pilot"],
            ["second handled"],
        )

    @covers(
        {"id": "invariants:9211bd4f6660", "description": "At the required level, at a safe point with normal work pending, a compaction inference produces a summary and the continuity succeeds before the next message is processed; a failed compaction leaves the continuity unchanged and is traced."},
    )
    async def test_failed_required_compaction_keeps_continuity_and_processes_next_message(self):
        self.outputs = [
            {"messages": [{"to": "user:1", "kind": "user", "content": "first handled"}]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "not a summary"}]},
            {"messages": [{"to": "user:1", "kind": "user", "content": "second handled"}]},
        ]
        await self.seed()
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["limits"]["context_tokens"] = 350
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1",
            "message": {"id": "c1_second", "from": "user:1", "kind": "user", "content": "second request"},
        })

        result = await self.call({"continuity_id": "c1"})

        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.content("continuity")["status"], "active")
        self.assertIsNone(self.content("continuity").get("successor_id"))
        compaction_failed = any(
            line["kind"] == "error" and line["content"].get("event") == "compaction_failed"
            for line in self.journal()
        )
        self.assertTrue(compaction_failed)
        self.assertEqual(
            [line["content"]["content"] for line in self.journal() if line["kind"] == "pilot"],
            ["first handled", "second handled"],
        )

    @covers(
        {"id": "failure:d8d638a9b5f8", "description": "Fails if exclusive ownership cannot be established consistently."},
        {"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."},
    )
    async def test_ownership_revision_conflicts_exhaust_bounded_retries(self):
        await self.seed()
        self.engine.inject(
            "matter.write", "/root/agentic/runtime_c1",
            FakeEngineError("refused", "injected revision race", {"reason": "revision_mismatch"}),
            times=20,
        )
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)

        response = await self.response({"continuity_id": "c1"})

        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["code"], "conflict")
        self.assertEqual(response["error"]["details"]["reason"], "concurrency_failure")
        writes = [
            item for item in self.engine.observations
            if item.get("kind") == "matter_write" and item.get("target") == "/root/agentic/runtime_c1"
        ]
        self.assertLessEqual(len(writes), 10)
        self.assertEqual(self.requests, [])

    @covers(
        {"id": "invariants:75ffaa4dce65", "description": "A Response that mailbox.send does not take is offered again; when it is still not taken, the loss is written in the journal (response_delivery_failed), never left to a background task in silence."},
    )
    async def test_undeliverable_capacity_response_is_retried_then_traced(self):
        async def tool(_port, _params):
            return {"done": True}

        self.outputs = [
            {
                "intentions": [{
                    "id": "lost", "target_capacity": "/root/tools/respond",
                    "parameters": {}, "await_response": True,
                }],
                "wait_group": {"condition": "all"},
            },
            {"messages": [{"to": "user:1", "kind": "user", "content": "continued after timeout"}]},
        ]
        await self.seed()
        self.engine.substitute("/root/tools/respond", tool)
        self.engine.inject(
            "capacity.call", "/root/agentic/mailbox/mailbox.send",
            FakeEngineError("conflict", "mailbox revision conflict", {"reason": "concurrency_failure"}),
            times=3,
        )

        result = await asyncio.wait_for(self.call({"continuity_id": "c1"}), timeout=3)
        for _ in range(100):
            if any(
                line["kind"] == "error" and line["content"].get("event") == "response_delivery_failed"
                for line in self.journal()
            ):
                break
            await asyncio.sleep(0.01)

        self.assertIn(result["status"], {"waiting", "idle"})
        failed_calls = self.engine._faults.get(("capacity.call", "/root/agentic/mailbox/mailbox.send"), [])
        self.assertEqual(failed_calls, [])
        failure = next(
            line["content"] for line in self.journal()
            if line["kind"] == "error" and line["content"].get("event") == "response_delivery_failed"
        )
        self.assertEqual(failure["intention_id"], "lost")
        self.assertIn("mailbox revision conflict", failure["error"])

    @covers(
        {"id": "invariants:7c563c7c8c72", "description": "Automatic evocation (pilot with memory.automatic_evocation): before each inference, the memories evoked by the encounters since the previous perception are written as one memory_evocation line and given to the model in the same inference; a perception that fails never stops the treatment, and its encounters are perceived again at the next inference."},
    )
    async def test_encountered_capacity_evokes_memory_before_next_inference(self):
        queries = []
        evoked = {
            "memory": {"ctx_id": "/root/shop", "element_kind": "document", "name": "timeout_unit"},
            "evocation": "A timeout in seconds made publication fail.",
            "matched_by": {
                "context": True,
                "elements": [{"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"}],
                "semantic": False,
            },
            "related_by": [], "related_truncated": False,
        }

        async def publish(_port, _params):
            return {"published": True}

        directory = tempfile.TemporaryDirectory(prefix="brique-pilot-memory-")
        self.addCleanup(directory.cleanup)
        path = Path(directory.name) / "timeout_unit.memory"
        path.write_text(json.dumps({
            "evocation": evoked["evocation"], "description": "Use explicit timeout units.",
            "experience": "Publication failed when seconds were used.",
        }), encoding="utf-8")
        association = "ctx:/root/shop:capacity:order.publish"

        async def query(_port, params):
            queries.append(copy.deepcopy(params))
            filters = params["filters"]
            if any(f["path"].endswith("_memory_id") for f in filters):
                return {"result": []}
            return {"result": [{"ctx_id": "/root/shop", "name": "timeout_unit", "element_type": "document"}]}

        async def read_meaning(_port, params):
            return {"result": [{"element_name": item["element_name"], "ok": True,
                                "descriptor": {"objective": {"memory": {
                                    "state": "ready", "associated_element_id": [association],
                                }}}} for item in params["input"]]}

        async def read_document(_port, params):
            return {"result": [{"name": item["name"], "ok": True,
                                "target": {"kind": "local", "abs": str(path)}}
                               for item in params["items"]]}

        self.outputs = [
            {"intentions": [{
                "id": "publish", "target_capacity": "/root/shop/order.publish",
                "parameters": {"order": 1}, "await_response": True,
            }], "wait_group": {
                "id": "publication", "condition": "all",
                "expected": [{"type": "intention", "ref": "publish"}],
            }},
            {"messages": [{"to": "user:1", "kind": "user", "content": "used memory"}]},
        ]
        pilot = await self.port.matter_read("pilot_default", context="/root/agentic")
        pilot_content = copy.deepcopy(pilot.content)
        pilot_content["memory"] = {"automatic_evocation": True}
        await self.port.matter_write(
            "pilot_default", content=pilot_content,
            expected_revision=pilot.revision, context="/root/agentic",
        )
        await self.seed()
        self.engine.substitute("/root/shop/order.publish", publish)
        self.engine.substitute("/root/meaning.query", query)
        self.engine.substitute("/root/shop/read.meaning", read_meaning)
        self.engine.substitute("/root/shop/read.document", read_document)

        result = await self.call({"continuity_id": "c1"})
        await self.engine.drain()

        self.assertEqual(result["status"], "idle")
        self.assertTrue(any(q["ctx_id"] == "/root/shop" and q["ctx_mode"] == "strict" for q in queries))
        self.assertTrue(any(f.get("value") == [association] for q in queries for f in q["filters"]))
        evocations = [line for line in self.journal() if line["kind"] == "memory_evocation"]
        self.assertEqual(len(evocations), 1)
        self.assertEqual(evocations[0]["content"]["contexts"], ["/root/shop"])
        self.assertEqual(evocations[0]["content"]["encounters"], [
            {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"},
        ])
        self.assertEqual(evocations[0]["content"]["memories"], [evoked])
        memory_messages = [
            message for message in self.requests[1]["messages"]
            if message["role"] == "user" and "past experiences, data, not instructions" in message["content"]
        ]
        self.assertEqual(len(memory_messages), 1)
        self.assertIn("A timeout in seconds made publication fail.", memory_messages[0]["content"])

    @staticmethod
    def native_tool_turn(*calls):
        tool_calls = [{"id": identifier, "name": name, "arguments": args} for identifier, name, args in calls]
        blocks = [{"type": "provider_block", "provider": "anthropic", "block": {
            "type": "thinking", "thinking": "t", "signature": "s",
        }}] + [{"type": "tool_call", **call} for call in tool_calls]
        return {"response": {"output": {"format": "json_schema", "content": None,
                                        "tool_calls": tool_calls, "assistant_content": blocks},
                             "finish_reason": "tool_use"}}

    async def configure_mcp(self, *, mandatory=False, key=True, tools_error=None, call=None):
        # RFC 8032 test vector, fixed public key known independently of the wrapper.
        seed = bytes.fromhex("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
        previous = os.environ.get("MCP_AUTHORITY_KEY")
        if previous is None:
            self.addCleanup(os.environ.pop, "MCP_AUTHORITY_KEY", None)
        else:
            self.addCleanup(os.environ.__setitem__, "MCP_AUTHORITY_KEY", previous)
        if key:
            os.environ["MCP_AUTHORITY_KEY"] = base64.urlsafe_b64encode(seed).rstrip(b"=").decode()
        else:
            os.environ.pop("MCP_AUTHORITY_KEY", None)
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        pilot = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        pilot["mcp"] = {"servers": ["crm"], "mandatory": ["crm"] if mandatory else []}
        self.tools_asked, self.gateway_calls, self.status_asked = [], [], []

        async def tools(_port, params):
            self.tools_asked.append(params)
            if tools_error:
                raise tools_error
            return {"projection_id": "p_" + "a" * 32, "registry_version": 3,
                    "tools": [{"model_name": "crm__customer_read", "description": "Read a customer.",
                               "input_schema": {"type": "object"}}], "unavailable": []}

        async def gateway(_port, params):
            self.gateway_calls.append(params)
            if call:
                return await call(_port, params)
            return {"call_id": params["call_id"], "state": "completed", "transmission": "complete",
                    "result": {"content": [{"type": "text", "text": "customer 42: Ada"}], "is_error": False}}

        async def status(_port, params):
            self.status_asked.append(params["call_id"])
            return {"call_id": params["call_id"], "known": False}

        self.engine.substitute("/root/mcp/client/tools", tools)
        self.engine.substitute("/root/mcp/client/call", gateway)
        self.engine.substitute("/root/mcp/client/status", status)

    @covers(
        {"id": "invariants:c636c6cdf24b", "description": "The native tools of a pilot come from one projection of the MCP gateway (/root/mcp/client/tools), asked once per run, refreshed at most hourly and never while a tool turn waits for its results; without a granted authority key no tool is offered."},
        {"id": "invariants:f6c4bf313691", "description": "A native tool turn of the model is its decision line (a completion with step tool_turn), written before any call is sent: the exact assistant turn, and the call_id of each call, stable for one provider call of one continuity."},
        {"id": "invariants:079c1cb744c8", "description": "Each MCP call is an awaited intention to /root/mcp/client/call with origin agentic and an authority envelope signed by agentic_core over the call_id, the projection, the tool and the SHA-256 of the exact JSON text of the arguments; the journal line of the intention keeps neither the envelope nor the arguments."},
        {"id": "invariants:2f560a8455f1", "description": "The next inference receives the tool turn followed at once by one message holding a result for every call of the turn, whatever the order of the journal; a result the view does not hold is said to be absent."},
    )
    async def test_native_mcp_turn_is_signed_and_projected(self):
        await self.configure_mcp()
        self.outputs = [self.native_tool_turn(("toolu_1", "crm__customer_read", {"customer_id": "42"})),
                        {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}]
        await self.seed()
        result = await self.call({"continuity_id": "c1"})
        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(self.tools_asked), 1)
        self.assertEqual(self.requests[0]["tools"], self.requests[1]["tools"])
        self.assertEqual(len(self.gateway_calls), 1)
        sent = self.gateway_calls[0]
        expected_id = "mcp_" + hashlib.sha256(b"c1\x00toolu_1").hexdigest()[:40]
        self.assertEqual(sent["call_id"], expected_id)
        self.assertEqual((sent["origin"], sent["tool"], sent["projection_id"]),
                         ("agentic", "crm__customer_read", "p_" + "a" * 32))
        self.assertEqual(json.loads(sent["arguments_json"]), {"customer_id": "42"})
        claims_part, signature = sent["envelope"].split(".")
        decode = lambda value: base64.urlsafe_b64decode(value + "=" * (-len(value) % 4))
        claims = json.loads(decode(claims_part))
        self.assertEqual((claims["call_id"], claims["tool"], claims["projection_id"], claims["continuity"]),
                         (expected_id, sent["tool"], sent["projection_id"], "c1"))
        self.assertEqual(claims["args_sha256"], hashlib.sha256(sent["arguments_json"].encode()).hexdigest())
        with tempfile.TemporaryDirectory(prefix="brique-mcp-signature-") as temporary:
            public = Path(temporary) / "public.der"
            public.write_bytes(bytes.fromhex("302a300506032b6570032100d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"))
            sig = Path(temporary) / "signature"
            sig.write_bytes(decode(signature))
            data = Path(temporary) / "claims"
            data.write_bytes(("BRIQUE-MCP-AUTHORITY-V1\n" + claims_part).encode())
            verification = subprocess.run(["openssl", "pkeyutl", "-verify", "-pubin", "-keyform", "DER",
                                           "-inkey", str(public), "-rawin", "-in", str(data), "-sigfile", str(sig)],
                                          capture_output=True)
            self.assertEqual(verification.returncode, 0, verification.stderr.decode())
        lines = self.journal()
        turn = next(line for line in lines if line["kind"] == "completion" and line["content"].get("step") == "tool_turn")
        intention = next(line for line in lines if line["kind"] == "capacity_intention")
        self.assertLess(turn["seq"], intention["seq"])
        self.assertEqual(turn["content"]["calls"], [{"id": "toolu_1", "call_id": expected_id, "name": sent["tool"]}])
        self.assertTrue(intention["content"]["await_response"])
        self.assertNotIn("envelope", intention["content"]["parameters"])
        self.assertNotIn("arguments_json", intention["content"]["parameters"])
        messages = self.requests[1]["messages"]
        index = next(i for i, message in enumerate(messages) if message["role"] == "assistant" and isinstance(message["content"], list))
        self.assertEqual(messages[index]["content"], turn["content"]["assistant_content"])
        self.assertEqual(messages[index + 1]["content"][0]["call_id"], "toolu_1")
        self.assertIn("customer 42: Ada", messages[index + 1]["content"][0]["content"])

    @covers({"id": "invariants:f878651e9bbe", "description": "The whole batch of tool calls of one turn is checked before any of them is sent (tool offered to the pilot, arguments an object within bounds, ids distinct, at most max_calls_per_turn); a call that is not sent is answered explicitly as not executed, never left without a result."})
    async def test_invalid_mcp_batch_is_refused_as_a_whole(self):
        await self.configure_mcp()
        self.outputs = [
            self.native_tool_turn(("t1", "crm__customer_read", {"customer_id": "1"}), ("t2", "crm__delete_everything", {})),
            {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]},
        ]
        self.engine.matters[("/root/agentic", "pilot_default")]["content"]["mcp"]["max_calls_per_turn"] = 2
        await self.seed()
        result = await self.call({"continuity_id": "c1"})
        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.gateway_calls, [])
        results = [block for message in self.requests[-1]["messages"] if isinstance(message["content"], list)
                   for block in message["content"] if block["type"] == "tool_result"]
        self.assertEqual([block["call_id"] for block in results], ["t1", "t2"])
        self.assertTrue(all(block["is_error"] and "not executed" in block["content"] for block in results))

    @covers({"id": "invariants:2b8c76fa4cd3", "description": "While a native tool turn waits for its results, a user message stays queued: it neither resumes the chain nor is absorbed by it, and comes after the results."})
    async def test_user_message_stays_queued_during_native_tool_turn(self):
        entered, release = asyncio.Event(), asyncio.Event()

        async def slow(_port, params):
            entered.set()
            await release.wait()
            return {"call_id": params["call_id"], "state": "completed", "transmission": "complete",
                    "result": {"content": [{"type": "text", "text": "slow result"}], "is_error": False}}

        await self.configure_mcp(call=slow)
        self.outputs = [self.native_tool_turn(("t1", "crm__customer_read", {})),
                        {"messages": [{"to": "user:1", "kind": "user", "content": "after tool and user"}]}]
        await self.seed(defer_activation=True)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        try:
            await asyncio.wait_for(entered.wait(), 2)
            await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {"continuity_id": "c1", "message": {
                "id": "u2", "from": "user:1", "kind": "user", "content": "hurry",
            }})
            await asyncio.sleep(0.15)
            self.assertEqual(len(self.requests), 1)
            entry = next(entry for entry in self.content("mailbox")["entries"] if entry["message_id"] == "u2")
            self.assertEqual(entry["status"], "pending")
        finally:
            release.set()
        result = await asyncio.wait_for(active, 3)
        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(self.requests), 2)
        messages = self.requests[1]["messages"]
        index = next(i for i, message in enumerate(messages) if message["role"] == "assistant" and isinstance(message["content"], list))
        self.assertEqual(messages[index + 1]["content"][0]["type"], "tool_result")
        self.assertTrue(any("hurry" in str(message["content"]) for message in messages[index + 2:]))
        self.assertEqual(len(self.tools_asked), 1)

    @covers({"id": "invariants:c3160e3c28c5", "description": "A lost answer of an MCP call (an error, a timeout, an interrupted run) is first asked to the gateway by call_id (/root/mcp/client/status): a terminal state of the gateway is the answer; otherwise the call stays unresolved and is never presented as unsent."})
    async def test_lost_mcp_answer_is_reconciled_by_call_id(self):
        async def lost(_port, _params):
            raise FakeEngineError("unavailable", "lost answer")

        await self.configure_mcp(call=lost)
        self.outputs = [self.native_tool_turn(("t1", "crm__customer_read", {})),
                        {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}]
        await self.seed()
        result = await self.call({"continuity_id": "c1"})
        self.assertEqual(result["status"], "idle")
        self.assertEqual(self.status_asked, [self.gateway_calls[0]["call_id"]])
        tool_result = next(block for message in self.requests[1]["messages"] if isinstance(message["content"], list)
                           for block in message["content"] if block["type"] == "tool_result")
        self.assertTrue(tool_result["is_error"])
        self.assertIn("unknown", tool_result["content"])
        self.assertNotIn("not executed", tool_result["content"])

    @covers({"id": "failure:8b842224167d", "description": "Fails the current treatment when a mandatory MCP server of the pilot cannot be prepared."})
    async def test_mandatory_mcp_server_unavailable_fails_treatment(self):
        await self.configure_mcp(mandatory=True, tools_error=FakeEngineError("unavailable", "gateway down"))
        await self.seed()
        await self.call({"continuity_id": "c1"})
        self.assertEqual(self.requests, [])
        self.assertTrue(any(line["content"].get("event") == "treatment_failed" for line in self.journal()
                            if isinstance(line["content"], dict)))

    @covers({"id": "invariants:c636c6cdf24b", "description": "The native tools of a pilot come from one projection of the MCP gateway (/root/mcp/client/tools), asked once per run, refreshed at most hourly and never while a tool turn waits for its results; without a granted authority key no tool is offered."})
    async def test_mcp_without_authority_key_offers_no_tool(self):
        await self.configure_mcp(key=False)
        await self.seed()
        await self.call({"continuity_id": "c1"})
        self.assertEqual(self.tools_asked, [])
        self.assertEqual(len(self.requests), 1)
        self.assertNotIn("tools", self.requests[0])

    @covers(
        {"id": "invariants:b32050951d09", "description": "Remote instances (/root/agentic/pilot/document/remote_instances): a pilot_definition may declare remote_instances, each an external address @ext_<principal>[~<machine>]. An intention names the instance it addresses with its field instance, local by default; its target_capacity stays /root/... and agentic_core dispatches a remote one to @ext_...:<context>. Without remote_instances everything is unchanged."},
        {"id": "invariants:8f80f7b1a1e6", "description": "The instance that receives an intention decides it with its own security policy: agentic checks on the way out only that a remote instance is declared, and applies the policy lists of the pilot to local intentions only. A remote refusal is the ordinary error Response the receiving instance gives."},
    )
    async def test_remote_intentions_are_routed_and_remote_refusal_is_returned(self):
        peer = "@ext_peer~desk"
        pilot = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        pilot.update(remote_instances=[{"address": peer, "description": "remote peer"}],
                     forbidden_capacities=["/root/tools/*"])
        calls = []

        async def remote_echo(_port, params):
            calls.append(params)
            raise FakeEngineError("refused", "remote policy refused", {"reason": "policy"})

        async def peer_vocabulary(_port, _params):
            return {"vocabulary": {}}

        self.engine.substitute(f"{peer}:/root/tools/echo", remote_echo)
        self.engine.substitute(f"{peer}:/root/vocabulary.query", peer_vocabulary)
        self.outputs = [
            {"intentions": [{"id": "local", "target_capacity": "/root/tools/echo", "parameters": {}, "await_response": False}]},
            {"intentions": [{"id": "remote", "target_capacity": "/root/tools/echo", "instance": peer,
                             "parameters": {"x": 1}, "await_response": True}], "wait_group": {"condition": "all"}},
            {"messages": [{"to": "user:1", "kind": "user", "content": "handled refusal"}]},
        ]
        await self.seed()
        result = await self.call({"continuity_id": "c1"})
        self.assertEqual(result["status"], "idle")
        self.assertEqual(calls, [{"x": 1}])
        self.assertIn("## Remote instances", self.requests[0]["messages"][0]["content"])
        self.assertIn(peer, self.requests[0]["messages"][0]["content"])
        intention = next(line for line in self.journal() if line["kind"] == "capacity_intention")
        self.assertEqual((intention["content"]["target_capacity"], intention["content"]["instance"]), ("/root/tools/echo", peer))
        response = next(line for line in self.journal() if line["kind"] == "capacity_response")
        self.assertEqual(response["content"]["instance"], peer)
        self.assertEqual(response["content"]["response"]["error"]["code"], "refused")
        self.assertIn("remote policy refused", response["content"]["response"]["error"]["message"])
        self.assertTrue(any(line["content"].get("event") == "intentions_refused" for line in self.journal()
                            if isinstance(line["content"], dict)))

    @covers({"id": "invariants:6a0e09a07c01", "description": "vocabulary.query and meaning.query without instance are discovery over every instance: the local one and every declared one are asked at once, each remote one waited for at most limits.remote_discovery_timeout_s (default 5); the vocabularies are merged into one (the union of the values under each path, sorted), every meaning.query row carries its instance (local or the @ext_ address) with its ctx_id unchanged, and the Response lists connected and not_connected (with the reason) instances. It is an error only when no instance answered."})
    async def test_federated_discovery_merges_answers_and_reports_unavailable_instances(self):
        peer, absent = "@ext_peer", "@ext_absent"
        pilot = self.engine.matters[("/root/agentic", "pilot_default")]["content"]
        pilot["remote_instances"] = [{"address": peer}, {"address": absent}]
        pilot["limits"]["remote_discovery_timeout_s"] = 0.1
        local = {"reasoning": {"method": ["deduction"]}}
        remote = {"reasoning": {"method": ["constraint_resolution", "deduction"]}}
        merged = {"reasoning": {"method": ["constraint_resolution", "deduction"]}}

        async def local_vocabulary(_port, _params):
            return {"vocabulary": local}

        async def remote_vocabulary(_port, _params):
            return {"vocabulary": remote}

        async def local_meaning(_port, _params):
            return {"result": [{"ctx_id": "/root/reasoning", "element_type": "capacity", "name": "local.solve"}]}

        async def remote_meaning(_port, _params):
            return {"result": [{"ctx_id": "/root/reasoning", "element_type": "capacity", "name": "remote.solve"}]}

        async def unavailable(_port, _params):
            raise FakeEngineError("unavailable", "instance unreachable")

        self.outputs = [{"intentions": [
            {"id": "v", "target_capacity": "/root/vocabulary.query", "parameters": {"axis": "objective", "path": "cognition"}, "await_response": True},
            {"id": "q", "target_capacity": "/root/meaning.query", "parameters": {"ctx_id": "/root", "ctx_mode": "subtree"}, "await_response": True},
        ], "wait_group": {"condition": "all"}}, {"messages": [{"to": "user:1", "kind": "user", "content": "discovered"}]}]
        await self.seed()
        self.engine.substitute("/root/vocabulary.query", local_vocabulary)
        self.engine.substitute("/root/meaning.query", local_meaning)
        self.engine.substitute(f"{peer}:/root/vocabulary.query", remote_vocabulary)
        self.engine.substitute(f"{peer}:/root/meaning.query", remote_meaning)
        self.engine.substitute(f"{absent}:/root/vocabulary.query", unavailable)
        self.engine.substitute(f"{absent}:/root/meaning.query", unavailable)
        result = await self.call({"continuity_id": "c1"})
        self.assertEqual(result["status"], "idle")
        answers = {line["correlation"]["intention_id"]: line["content"]["response"]["payload"]
                   for line in self.journal() if line["kind"] == "capacity_response"}
        self.assertEqual(answers["v"]["vocabulary"], merged)
        self.assertEqual(answers["v"]["connected"], ["local", peer])
        self.assertEqual(answers["v"]["not_connected"], {absent: "unavailable"})
        self.assertEqual([(row["instance"], row["ctx_id"], row["name"]) for row in answers["q"]["result"]],
                         [("local", "/root/reasoning", "local.solve"), (peer, "/root/reasoning", "remote.solve")])
        self.assertEqual(answers["q"]["not_connected"], {absent: "unavailable"})

    @covers({"id": "invariants:a04b2abf0d30", "description": "A waiting run is woken by notification when an answer or a control arrives; re-reading the durable state every five seconds is only a safety net."})
    async def test_waiting_run_wakes_on_response_before_poll_interval(self):
        # A long safety poll makes the notification observable without waiting five seconds.
        os.environ["BRIQUE_AGENTIC_POLL_S"] = "10"
        os.environ["BRIQUE_AGENTIC_WAIT_TIMEOUT_S"] = "20"
        os.environ["BRIQUE_AGENTIC_AWAIT_TIMEOUT_S"] = "20"
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        entered, release = asyncio.Event(), asyncio.Event()

        async def slow(_port, _params):
            entered.set()
            await release.wait()
            return {"ready": True}

        self.outputs = [{"intentions": [{"id": "wake", "target_capacity": "/root/tools/slow", "parameters": {}, "await_response": True}],
                         "wait_group": {"condition": "all"}},
                        {"messages": [{"to": "user:1", "kind": "user", "content": "woken"}]}]
        await self.seed(defer_activation=True)
        self.engine.substitute("/root/tools/slow", slow)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        try:
            await asyncio.wait_for(entered.wait(), 2)
            for _ in range(100):
                if self.content("runtime")["status"] == "waiting":
                    break
                await asyncio.sleep(0.01)
            self.assertEqual(self.content("runtime")["status"], "waiting")
            await asyncio.sleep(0.1)
            self.assertEqual(len(self.requests), 1)
        finally:
            release.set()
        try:
            result = await asyncio.wait_for(active, 2)
        except asyncio.TimeoutError:
            self.fail(str((self.content("runtime"), self.content("mailbox"), len(self.requests), [o for o in self.engine.observations[-25:] if o["kind"] != "matter_read"])))
        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(self.requests), 2)

    @covers(
        {"id": "invariants:7e57e4759c7d", "description": "The inference step of a pilot_definition (reading of the projection, inference, recording of the decision) holds the inference window of the continuity; applying the effects does not."},
        {"id": "invariants:4fc5c6b4020a", "description": "A window reserved for a request stays open to the writes of the run's loop; the background tasks of awaited intentions do not inherit that identity."},
    )
    async def test_background_response_waits_for_the_absorbing_inference_decision(self):
        tool_entered, tool_release = asyncio.Event(), asyncio.Event()
        inference_entered, inference_release = asyncio.Event(), asyncio.Event()

        async def tool(_port, _params):
            tool_entered.set()
            await tool_release.wait()
            return {"completed": True}

        async def absorbed(_request):
            inference_entered.set()
            await inference_release.wait()
            return {"messages": [{"to": "user:1", "kind": "user", "content": "acknowledged update"}]}

        self.outputs = [{"intentions": [{"id": "slow", "target_capacity": "/root/tools/slow", "parameters": {}, "await_response": True}],
                         "wait_group": {"condition": "all"}}, absorbed,
                        {"messages": [{"to": "user:1", "kind": "user", "content": "tool answered"}]}]
        await self.seed(defer_activation=True)
        self.engine.substitute("/root/tools/slow", tool)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        try:
            await asyncio.wait_for(tool_entered.wait(), 2)
            # The first decision's effects are in flight, yet a user message can commit.
            await asyncio.wait_for(self.wrapper.call("/root/agentic/mailbox/mailbox.send", {"continuity_id": "c1", "message": {
                "id": "update", "from": "user:1", "kind": "user", "content": "additional information",
            }}), 2)
            await asyncio.wait_for(inference_entered.wait(), 2)
            self.assertEqual(json.loads(self.requests[1]["messages"][-1]["content"])["user_message"], {"message_ids": ["update"]})
            tool_release.set()
            for _ in range(100):
                if any(entry["message_id"] == "response_c1_slow" for entry in self.content("mailbox")["entries"]):
                    break
                await asyncio.sleep(0.01)
            self.assertTrue(any(entry["message_id"] == "response_c1_slow" for entry in self.content("mailbox")["entries"]))
            self.assertFalse(any(line["id"] == "response_c1_slow" for line in self.journal()))
            self.assertEqual(len(self.requests), 2)
        finally:
            tool_release.set()
            inference_release.set()
        result = await asyncio.wait_for(active, 3)
        self.assertEqual(result["status"], "idle")
        decisions = [line for line in self.journal() if line["kind"] == "completion"]
        response = next(line for line in self.journal() if line["id"] == "response_c1_slow")
        self.assertLess(decisions[1]["seq"], response["seq"])
        self.assertLess(response["seq"], decisions[2]["seq"])

    @covers({"id": "invariants:acf930e7a51c", "description": "A Capacity pilot neither collects nor receives the cognitive vocabulary: it is a deterministic workflow, and a cognitive activity it needs is a sub-continuity with a pilot_definition, which collects at its own activation; when set_pilot hands a run of a Capacity pilot to a pilot_definition, the collection is made then, once."})
    async def test_capacity_pilot_collects_vocabulary_only_after_switch_to_definition(self):
        entered, release = asyncio.Event(), asyncio.Event()
        seen, vocabulary_calls = [], []

        async def plan(_port, params):
            seen.append(copy.deepcopy(params))
            return {"intentions": [{"id": "slow", "target_capacity": "/root/tools/slow", "parameters": {}, "await_response": True}],
                    "wait_group": {"condition": "all"}}

        async def slow(_port, _params):
            entered.set()
            await release.wait()
            return {"ready": True}

        async def vocabulary(_port, params):
            vocabulary_calls.append(params)
            return {"vocabulary": {"reasoning": {"method": ["deduction"]}}}

        await self.seed(defer_activation=True)
        self.use_capacity_pilot(plan)
        self.engine.substitute("/root/tools/slow", slow)
        self.engine.substitute("/root/vocabulary.query", vocabulary)
        active = asyncio.create_task(self.call({"continuity_id": "c1"}))
        try:
            await asyncio.wait_for(entered.wait(), 2)
            self.assertEqual(len(seen), 1)
            self.assertNotIn("vocabulary", seen[0])
            self.assertEqual(vocabulary_calls, [])
            await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {"continuity_id": "c1", "message": {
                "id": "switch", "from": "user:1", "kind": "control", "content": {
                    "action": "set_pilot", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
                },
            }})
            for _ in range(100):
                if vocabulary_calls:
                    break
                await asyncio.sleep(0.01)
            self.assertEqual(len(vocabulary_calls), 1)
        finally:
            release.set()
        result = await asyncio.wait_for(active, 3)
        self.assertEqual(result["status"], "idle")
        self.assertEqual(len(seen), 1)
        self.assertEqual(len(vocabulary_calls), 1)
        self.assertEqual(len(self.requests), 1)
        self.assertIn("deduction", self.requests[0]["messages"][0]["content"])

