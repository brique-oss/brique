from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class PilotLaunchMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/runtime/pilot.launch'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:879807aad3af", "description": "Fails with an invalid request when continuity_id, pilot_ref or initial_intention is missing, or when message has no content."}, capacity="/root/agentic/runtime/pilot.launch")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class PilotLaunchContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/runtime/pilot.launch"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        self._launch_env = {name: os.environ.get(name) for name in (
            "BRIQUE_AGENTIC_LAUNCH_WAIT_TIMEOUT_S", "BRIQUE_AGENTIC_LAUNCH_POLL_S", "BRIQUE_AGENTIC_LAUNCH_SETTLE_S",
        )}
        os.environ.update(
            BRIQUE_AGENTIC_LAUNCH_WAIT_TIMEOUT_S="1",
            BRIQUE_AGENTIC_LAUNCH_POLL_S="0.05",
            BRIQUE_AGENTIC_LAUNCH_SETTLE_S="0.02",
        )
        pilot_descriptor = {
            "objective": {"name": "pilot_default", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        framework_descriptor = {
            "objective": {"name": "pilot_framework", "type": "framework"},
            "functional": {"format": "text"}, "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("pilot_default", pilot_descriptor, {}, context="/root/agentic")
        await self.port.matter_create("pilot_other", pilot_descriptor, {}, context="/root/agentic")
        await self.port.matter_create("pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt")
        revision = self.engine.next_revision()
        self.engine.structures[("/root/agentic", "continuities")] = {
            "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
        }
        self.activations = []

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            for name, value in self._launch_env.items():
                if value is None:
                    os.environ.pop(name, None)
                else:
                    os.environ[name] = value

    def bind_dependencies(self):
        async def create(_port, params):
            return await self.wrapper.call("/root/agentic/continuity/continuity.create", params)

        async def send(_port, params):
            return await self.wrapper.call("/root/agentic/mailbox/mailbox.send", params)

        async def activate(_port, params):
            self.activations.append(params)
            return {}

        self.engine.substitute("/root/agentic/continuity/continuity.create", create)
        self.engine.substitute("/root/agentic/mailbox/mailbox.send", send)
        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)

    async def seed_parent(self, continuity_id="p1"):
        self.bind_dependencies()
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "parent",
        })

    async def launch(self, **overrides):
        self.bind_dependencies()
        params = {
            "continuity_id": "k1",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "Do the task.",
        }
        params.update(overrides)
        return await self.call(params)

    async def wait_created(self, continuity_id="k1"):
        for _ in range(300):
            if ("/root/agentic", f"runtime_{continuity_id}") in self.engine.matters:
                return
            await asyncio.sleep(0.01)
        self.fail(f"continuity {continuity_id} was not created")

    def state(self, kind, continuity_id="k1"):
        return self.engine.matters[("/root/agentic", f"{kind}_{continuity_id}")]["content"]

    def lines(self, continuity_id="k1"):
        return self.engine.matters[("/root/agentic", f"journal_{continuity_id}")]["lines"]

    def append_line(self, continuity_id, line):
        lines = self.lines(continuity_id)
        value = dict(line)
        value.setdefault("id", f"test_{continuity_id}_{len(lines) + 1}")
        value.setdefault("seq", len(lines) + 1)
        value.setdefault("from", "pilot:test")
        value.setdefault("to", f"continuity:{continuity_id}")
        value.setdefault("created_at", "2026-01-01T00:00:00Z")
        value.setdefault("correlation", {})
        lines.append(value)

    async def finish(self, continuity_id="k1", *, said=(), failed=None, later_failed=None):
        await self.wait_created(continuity_id)
        await asyncio.sleep(0.08)
        for target, kind, content in said:
            self.append_line(continuity_id, {
                "kind": "pilot", "to": target,
                "content": {"event": "message_out", "kind": kind, "content": content},
            })
        if failed:
            self.append_line(continuity_id, {
                "kind": "error", "content": {"event": "treatment_failed", "message_id": f"{continuity_id}_launch", "error": failed},
            })
        mailbox = self.state("mailbox", continuity_id)
        if failed:
            mailbox["entries"][0].update(status="failed", attempts=3)
        elif later_failed:
            mailbox["entries"] = [{"message_id": "later", "priority": "normal", "status": "failed", "attempts": 3}]
            self.append_line(continuity_id, {
                "kind": "error", "content": {"event": "treatment_failed", "message_id": "later", "error": later_failed},
            })
        else:
            mailbox["entries"] = []
        self.state("runtime", continuity_id).update(status="idle", run_id=None, current_message_id=None, active_wait_groups=[])

    @covers(
        {"id": "morphing:9185bf1dd037", "description": "A pilot reference, a founding intention and an optional first message become a new continuity whose pilot has started on that message; when the call waits, the answer is what the pilot said while treating it."},
        {"id": "invariants:2d1c41b54365", "description": "The continuity is created by continuity.create from the pilot_ref, the founding intention and the parent_id given; a Matter pilot and a Capacity pilot are launched the same way."},
        {"id": "invariants:08af3a922f8d", "description": "The first message, when given, is of kind user; its sender is continuity:<parent_id> when there is a parent and user:1 for a root; its identifier is the one given or <continuity_id>_launch."},
        {"id": "invariants:1d8cffbf638d", "description": "Without a message the continuity is created and waits for its first message."},
        {"id": "invariants:0574af74d152", "description": "pilot.launch writes no Matter itself: every mutation goes through the capacities it composes."},
        {"id": "invariants:c4e18597b7a9", "description": "The first message is handed over by mailbox.send, which wakes the pilot: pilot.launch never activates the pilot explicitly."},
        {"id": "success:aa2d8c377c95", "description": "The continuity exists, attached to its parent, and its first message is accepted in its journal."},
    )
    async def test_launch_composes_creation_and_handover_for_root_and_child(self):
        await self.seed_parent()
        self.engine.observations.clear()
        child = await self.launch(parent_id="p1", message={"content": "work"}, wait=False)
        self.assertEqual((child["continuity_id"], child["created"], child["message_id"], child["seq"]), ("k1", True, "k1_launch", 2))
        header = self.state("continuity")
        self.assertEqual((header["parent_id"], header["initial_intention"], header["pilot_ref"]["matter_id"]), ("p1", "Do the task.", "pilot_default"))
        first = self.lines()[-1]
        self.assertEqual((first["kind"], first["from"], first["id"], first["content"]), ("user", "continuity:p1", "k1_launch", "work"))
        calls = [item["capacity_ref"] for item in self.engine.observations
                 if item.get("kind") in {"capacity_call", "wrapper_local_forward"} and item.get("capacity_ref")]
        self.assertIn("/root/agentic/continuity/continuity.create", calls)
        self.assertIn("/root/agentic/mailbox/mailbox.send", calls)
        self.assertEqual(self.activations, [{"continuity_id": "k1", "wake": True}])
        self.assertLess(calls.index("/root/agentic/mailbox/mailbox.send"), calls.index("/root/agentic/runtime/pilot.activate"))
        await self.launch(continuity_id="root-chat", message={"id": "mine", "content": "hello"}, wait=False)
        root_first = self.lines("root-chat")[-1]
        self.assertEqual((root_first["from"], root_first["id"]), ("user:1", "mine"))
        bare = await self.launch(continuity_id="bare")
        self.assertEqual((bare["message_id"], bare["seq"], [line["kind"] for line in self.lines("bare")]), (None, None, ["framework"]))

    @covers(
        {"id": "invariants:3000083226ea", "description": "Every step is idempotent: the same call again creates nothing twice and sends nothing twice."},
        {"id": "invariants:d65dc48460cb", "description": "The same continuity_id with another pilot, intention or parent is an identity conflict, refused."},
        {"id": "invariants:df276f35da48", "description": "No message is sent when the creation failed."},
        {"id": "failure:879807aad3af", "description": "Fails with an invalid request when continuity_id, pilot_ref or initial_intention is missing, or when message has no content."},
        {"id": "failure:21ae90f7519e", "description": "Fails when the pilot named by pilot_ref or the parent named by parent_id does not exist, before any message is sent."},
    )
    async def test_idempotence_identity_and_validation_fail_before_extra_effects(self):
        await self.seed_parent()
        first = await self.launch(parent_id="p1", message={"content": "work"}, wait=False)
        second = await self.launch(parent_id="p1", message={"content": "work"}, wait=False)
        self.assertEqual((first["created"], second["created"]), (True, False))
        self.assertEqual([line["kind"] for line in self.lines()], ["framework", "user"])
        self.assertEqual(len(self.state("mailbox")["entries"]), 1)
        stable = self.engine.snapshot()
        for overrides, code in (
            ({"initial_intention": "other", "parent_id": "p1"}, "conflict"),
            ({"pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_other"}, "parent_id": "p1"}, "conflict"),
            ({"continuity_id": "bad", "message": {}}, "invalid"),
            ({"continuity_id": "bad", "pilot_ref": {"context": "/root/agentic", "matter_id": "missing"}, "message": {"content": "x"}}, "invalid"),
            ({"continuity_id": "bad", "parent_id": "ghost", "message": {"content": "x"}}, "not_found"),
        ):
            answer = await self.response({
                "continuity_id": "k1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
                "initial_intention": "Do the task.", **overrides,
            })
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            self.assertEqual(self.engine.snapshot(), stable)

    @covers(
        {"id": "invariants:7e18e8ca3146", "description": "Without wait the answer comes at once and carries no result of the pilot; with wait the answer is given when the pilot has finished the first message and is at rest: its continuity is idle, its mailbox is empty, no wait group is active and no awaited intention is still without its Response, and it stays so for a short moment (LAUNCH_SETTLE_S); acknowledging the first message is not enough, since a pilot that emits an awaited intention without a wait group ends its turn and goes on with new messages."},
        {"id": "invariants:1377316e5d20", "description": "wait defaults to true only when both parent_id and message are given; a root launch (an interface opening a chat) answers at once."},
        {"id": "invariants:19eec247644e", "description": "The result is read from the journal of the launched continuity, never from a field the model must aim at: the messages of kind pilot written after the first message, whoever they are addressed to, in order. A pilot that said nothing gives an empty result."},
        {"id": "invariants:a5165276603b", "description": "While it waits the call acknowledges itself as running at regular intervals and yields its execution slot; it is bounded (setting LAUNCH_WAIT_TIMEOUT_S) and a bound reached is a refusal, not a silent stop."},
    )
    async def test_wait_returns_ordered_pilot_messages_only_after_stable_rest(self):
        await self.seed_parent()
        finisher = asyncio.create_task(self.finish(said=[("user:1", "user", "first"), ("continuity:p1", "continuity", "final")]))
        result = await self.launch(parent_id="p1", message={"content": "work"})
        await finisher
        self.assertTrue(result["treated"])
        self.assertEqual(result["result"]["text"], "first\n\nfinal")
        self.assertEqual([item["to"] for item in result["result"]["messages"]], ["user:1", "continuity:p1"])
        immediate = await self.launch(continuity_id="chat", message={"content": "hello"})
        self.assertNotIn("result", immediate)
        timeout = await self.response({
            "continuity_id": "timeout", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "wait", "parent_id": "p1", "message": {"content": "never"},
        })
        self.assertEqual((timeout["status"], timeout["error"]["code"], timeout["error"]["details"]["reason"]), ("error", "refused", "timeout"))

    @covers(
        {"id": "invariants:d45951e7cd07", "description": "A message the pilot could not treat (set aside after its attempts), the first one or a later one of the same task, is an error answer, not a result, and it carries the cause: the error of the last failed attempt."},
        {"id": "failure:2d1dd6a27fcc", "description": "Fails refused (reason message_parked) when the pilot could not treat the first message and set it aside; refused (reason timeout) when the wait bound is reached; invalid when wait is not a boolean."},
    )
    async def test_parked_messages_and_invalid_wait_are_typed_errors(self):
        await self.seed_parent()
        parked = asyncio.create_task(self.finish(failed="invalid: missing expedition_id"))
        answer = await self.response({
            "continuity_id": "k1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "Do the task.", "parent_id": "p1", "message": {"content": "work"},
        })
        await parked
        self.assertEqual((answer["status"], answer["error"]["code"], answer["error"]["details"]["reason"]), ("error", "refused", "message_parked"))
        self.assertIn("expedition_id", answer["error"]["details"]["last_error"])
        invalid_wait = await self.response({
            "continuity_id": "other", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "x", "message": {"content": "x"}, "wait": "yes",
        })
        self.assertEqual((invalid_wait["status"], invalid_wait["error"]["code"]), ("error", "invalid"))

    @covers({"id": "invariants:cc69c6959991", "description": "The wait follows a succession: if the continuity is replaced by its successor while treating the message, the successor's treatment is awaited and its messages are part of the result."})
    async def test_wait_follows_succession_and_collects_successor_result(self):
        await self.seed_parent()

        async def succeed():
            await self.wait_created("k1")
            await self.wrapper.call("/root/agentic/continuity/continuity.create", {
                "continuity_id": "k1_g2", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
                "initial_intention": "continue", "predecessor_id": "k1", "lineage_id": "k1", "generation": 2,
            })
            self.state("continuity", "k1")["successor_id"] = "k1_g2"
            self.append_line("k1_g2", {"kind": "pilot", "to": "user:1", "content": {"event": "message_out", "kind": "user", "content": "continued"}})

        transition = asyncio.create_task(succeed())
        result = await self.launch(parent_id="p1", message={"content": "work"})
        await transition
        self.assertEqual(result["result"]["text"], "continued")
