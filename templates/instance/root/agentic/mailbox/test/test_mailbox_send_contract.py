from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_agentic_contract_support.py"
_support_spec = importlib.util.spec_from_file_location("_agentic_contract_support", _support_path)
_support = importlib.util.module_from_spec(_support_spec)
_support_spec.loader.exec_module(_support)
configure_experiment = _support.configure_experiment
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MailboxSendContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/mailbox/mailbox.send"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)
        self.activations = []

    def bind_dependencies(self):
        async def activate(_port, params):
            self.activations.append({"params": params, "snapshot": self.engine.snapshot()})
            return {}

        async def delete(_port, params):
            return await self.wrapper.call("/root/agentic/continuity/continuity.delete", params)

        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)
        self.engine.substitute("/root/agentic/continuity/continuity.delete", delete)

    async def seed_continuity(self, continuity_id="c1", **create_overrides):
        self.bind_dependencies()
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        }
        params.update(create_overrides)
        await self.wrapper.call("/root/agentic/continuity/continuity.create", params)

    @staticmethod
    def message(identifier="n1", kind="user", content="hello", **extra):
        value = {"id": identifier, "from": "user:1", "kind": kind, "content": content}
        value.update(extra)
        return value

    async def send(self, message=None, continuity_id="c1"):
        return await self.call({"continuity_id": continuity_id, "message": message or self.message()})

    async def wait_activation(self, count=1):
        for _ in range(200):
            if len(self.activations) >= count:
                return
            await asyncio.sleep(0.01)
        self.fail("pilot.activate was not requested")

    async def wait_journal_event(self, event):
        for _ in range(300):
            lines = self.engine.matters.get(("/root/agentic", "journal_c1"), {}).get("lines", [])
            found = [line for line in lines if line.get("kind") == "error" and line.get("content", {}).get("event") == event]
            if found:
                return found
            await asyncio.sleep(0.01)
        self.fail(f"journal event {event} was not written")

    async def wait_mailbox_ids(self, expected, continuity_id="c1"):
        wanted = set(expected)
        for _ in range(300):
            entries = self.content("mailbox", continuity_id)["entries"]
            if wanted.issubset({entry["message_id"] for entry in entries}):
                return entries
            await asyncio.sleep(0.01)
        self.fail(f"mailbox entries {sorted(wanted)} were not reserved")

    def content(self, matter_id, continuity_id="c1"):
        return self.engine.matters[("/root/agentic", f"{matter_id}_{continuity_id}")]["content"]

    @covers(
        {"id": "morphing:9d5368f711a0", "description": "An external message becomes a durable continuity event and a deterministically routed mailbox stimulus."},
        {"id": "invariants:f2af9657fa77", "description": "A successfully sent new message exists in the journal."},
        {"id": "invariants:98dd2a80786b", "description": "A successfully sent message has at most one mailbox entry."},
        {"id": "invariants:0d36892c03a6", "description": "Message seq is the line number of the message in the journal: the number of lines already committed plus one, computed under the continuity lock and guarded by expected_line_count on the append; seq is monotonic and never derived from revision."},
        {"id": "invariants:72f15d680a38", "description": "Durable messages are immutable after append."},
        {"id": "invariants:5f59b7fb5ce2", "description": "Mailbox entries never duplicate message content."},
        {"id": "invariants:01fe3dd00bc1", "description": "A message is classified exactly once when first accepted."},
        {"id": "invariants:371f5c946194", "description": "An idempotent retry does not append, enqueue or capture twice; it may repeat the idempotent pilot.activate wake request to repair a crash or an unknown wake outcome after the durable commit."},
        {"id": "invariants:4ee63c5e0da9", "description": "pilot.activate is invoked only after persistence is coherent."},
        {"id": "invariants:354e3d1e57f0", "description": "The Matters of the target continuity are resolved from continuity_id by the convention continuity_<id> (header), journal_<id>, mailbox_<id>, runtime_<id>; callers never bind them."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:9ea0151396a1", "description": "Each Matter mutation is individually atomic; the operation as a whole is a recoverable multi-Matter operation with no rollback, whose global consistency is reconstructed through deterministic, idempotent steps and optimistic concurrency."},
        {"id": "invariants:c069594666cd", "description": "Ordered steps: validation, idempotence decision, reservation of the mailbox entry, append to the journal (semantic commit point), completion of routing (normal, control, or expected capture into the wait group), wake."},
        {"id": "invariants:fe645950c624", "description": "Before the append the message does not exist and the operation may be abandoned or cleaned; after the append it is durably accepted, a crash never leads to appending it again, and all routing steps are idempotent and repairable from the durable message and the runtime state."},
        {"id": "invariants:bb813ab60a48", "description": "The journal is the durable stream of accepted messages; mailbox.entries holds only active consumption state."},
        {"id": "invariants:e92a9b475ede", "description": "Activation through pilot.activate is non-blocking (await_response false): mailbox.send never waits for a cognitive run."},
        {"id": "invariants:0478f8623337", "description": "The reservation is a pending mailbox entry; no provisional status is introduced."},
        {"id": "invariants:9c033ab1c87c", "description": "The activation requested after a message is marked wake: it answers at once and never waits for another run."},
        {"id": "success:81bb09c33dbb", "description": "The message is validated and normalized before durable mutation."},
        {"id": "success:a39b37e1a7b3", "description": "A new message is accepted by reserving its mailbox entry then appending it to the journal (semantic commit point), after which routing is completed, as one recoverable multi-Matter operation composed of individually atomic Matter mutations."},
        {"id": "success:2697dedf5de6", "description": "Normal messages remain pending until mailbox.read claims them."},
        {"id": "success:4763602bba42", "description": "An idle continuity with newly available normal work may be activated through pilot.activate."},
    )
    async def test_normal_message_is_committed_once_before_nonblocking_activation(self):
        await self.seed_continuity()
        content = "x" * 10_000
        self.engine.observations.clear()
        result = await self.send(self.message(content=content))
        self.assertEqual((result["continuity_id"], result["message_id"], result["seq"], result["priority"], result["status"]), ("c1", "n1", 2, "normal", "pending"))
        await self.wait_activation()
        journal = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
        self.assertEqual((len(journal), journal[-1]["id"], journal[-1]["content"]), (2, "n1", content))
        entries = self.content("mailbox")["entries"]
        self.assertEqual(len(entries), 1)
        self.assertEqual({key: entries[0][key] for key in ("message_id", "priority", "status")}, {"message_id": "n1", "priority": "normal", "status": "pending"})
        self.assertNotIn("content", entries[0])
        self.assertEqual(self.activations[0]["params"], {"continuity_id": "c1", "wake": True})
        activation_state = self.activations[0]["snapshot"]
        self.assertIn("n1", activation_state)
        before = self.engine.snapshot()
        again = await self.send(self.message(content=content))
        self.assertEqual(again["seq"], 2)
        await asyncio.sleep(0.05)
        self.assertEqual(self.engine.snapshot(), before)
        self.assertGreaterEqual(len(self.activations), 1)

    @covers(
        {"id": "invariants:e72c3d6e89ba", "description": "The identity of a message is its id and the fingerprint of its content (from, kind, content, correlation): the same id with the same fingerprint is an idempotent retry, the same id with another fingerprint is an identity conflict, whether the first message is only reserved, accepted and active, or consumed."},
        {"id": "invariants:1621aa0f04fe", "description": "An acknowledged historical message cannot be reinserted with the same id."},
        {"id": "failure:cce25f1b05a2", "description": "Fails when a historical consumed message id is reused."},
        {"id": "failure:015f90e6cb35", "description": "Fails with an identity conflict, changing nothing, when a message id is reused with a different content."},
    )
    async def test_message_identity_is_immutable_in_active_and_consumed_states(self):
        await self.seed_continuity()
        await self.send(self.message("same", content={"a": 1}))
        before = self.engine.snapshot()
        changed = await self.response({"continuity_id": "c1", "message": self.message("same", content={"a": 2})})
        self.assertEqual((changed["status"], changed["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), before)
        self.content("mailbox")["entries"] = []
        consumed = self.engine.snapshot()
        reused = await self.response({"continuity_id": "c1", "message": self.message("same", content={"a": 1})})
        self.assertEqual((reused["status"], reused["error"]["code"]), ("error", "refused"))
        self.assertEqual(self.engine.snapshot(), consumed)

    @covers(
        {"id": "invariants:d52943fba7d9", "description": "One incoming message can satisfy at most one active wait group."},
        {"id": "invariants:496f31cd434d", "description": "Expected is contextual and exists only when an active wait group actually matches."},
        {"id": "success:1333f6e85946", "description": "Expected messages are captured directly into the matching wait group."},
        {"id": "failure:513cb4071e12", "description": "Fails when correlation matches more than one active wait group."},
    )
    async def test_expected_response_is_captured_by_exactly_one_wait_group(self):
        await self.seed_continuity()
        runtime = self.content("runtime")
        runtime.update(status="waiting", run_id="R1", current_message_id="m0", active_wait_groups=[{
            "id": "g1", "condition": "all", "status": "waiting", "received": [],
            "expected": [{"type": "intention", "ref": "i1", "correlation": {"intention_id": "i1"}}],
        }])
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()
        response_message = self.message("r1", "capacity_response", {"response": {"status": "ok"}}, correlation={"intention_id": "i1"})
        result = await self.send(response_message)
        self.assertEqual((result["priority"], result["status"], result["wait_group_id"], result["claimed_by"]), ("expected", "claimed", "g1", "R1"))
        received = self.content("runtime")["active_wait_groups"][0]["received"]
        self.assertEqual(received, [{"expected_ref": "i1", "message_id": "r1", "outcome": "success"}])

        await self.seed_continuity("ambiguous")
        rt = self.content("runtime", "ambiguous")
        group = {"condition": "all", "status": "waiting", "received": [], "expected": [{"type": "intention", "ref": "i1", "correlation": {"intention_id": "i1"}}]}
        rt.update(status="waiting", run_id="R1", active_wait_groups=[{"id": "g1", **group}, {"id": "g2", **group}])
        before = self.engine.snapshot()
        answer = await self.response({"continuity_id": "ambiguous", "message": response_message})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers(
        {"id": "invariants:dc4615707389", "description": "A message addressed to a continuity that names a successor is redirected to the active continuity of its lineage; the response carries redirected_to."},
        {"id": "invariants:f3aa94fe8dcc", "description": "A message id already accepted and consumed by an archived continuity is never reinserted in its successor."},
    )
    async def test_archived_continuity_redirects_without_reinserting_consumed_ids(self):
        await self.seed_continuity()
        await self.seed_continuity("c1_g2", predecessor_id="c1", lineage_id="c1", generation=2)
        self.engine.matters[("/root/agentic", "journal_c1")]["lines"].append(
            journal_message(2, "consumed", content="already handled")
        )
        self.content("continuity").update(status="archived", successor_id="c1_g2")
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()
        redirected = await self.send(self.message("late"))
        self.assertEqual((redirected["continuity_id"], redirected["redirected_to"]), ("c1_g2", "c1_g2"))
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_c1_g2")]["lines"][-1]["id"], "late")
        consumed = await self.response({"continuity_id": "c1", "message": self.message("consumed", content="already handled")})
        self.assertEqual((consumed["status"], consumed["error"]["code"]), ("error", "refused"))
        self.assertNotIn("consumed", [line["id"] for line in self.engine.matters[("/root/agentic", "journal_c1_g2")]["lines"]])

    @covers({"id": "invariants:f47f9c6afba2", "description": "A message accepted by a continuity while a succession switches its routing is forwarded to the successor, never stranded."})
    async def test_succession_switch_after_commit_forwards_without_stranding(self):
        await self.seed_continuity()
        await self.seed_continuity("c1_g2", predecessor_id="c1", lineage_id="c1", generation=2)

        def switch_after_commit(engine, _observation):
            header = engine.matters[("/root/agentic", "continuity_c1")]["content"]
            header["successor_id"] = "c1_g2"

        self.engine.transition("matter.append", "/root/agentic/journal_c1", switch_after_commit)
        result = await self.send(self.message("during-switch", content={"kept": "exactly"}))
        self.assertEqual((result["continuity_id"], result["redirected_to"]), ("c1_g2", "c1_g2"))
        source_lines = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
        successor_lines = self.engine.matters[("/root/agentic", "journal_c1_g2")]["lines"]
        self.assertEqual([line["id"] for line in source_lines], ["framework_c1", "during-switch"])
        self.assertEqual(successor_lines[-1]["id"], "during-switch")
        self.assertEqual(successor_lines[-1]["content"], {"kept": "exactly"})
        self.assertNotIn("during-switch", [entry["message_id"] for entry in self.content("mailbox")["entries"]])
        self.assertEqual([entry["message_id"] for entry in self.content("mailbox", "c1_g2")["entries"]], ["during-switch"])

    @covers({"id": "invariants:cf034e14f38d", "description": "A message is written as is in one journal line, whatever its size: there is no threshold of 64 KB, no carrying by reference and no size limit imposed by agentic."})
    async def test_large_message_is_one_exact_journal_line_through_http_lease(self):
        await self.seed_continuity()
        content = "payload:" + ("é" * (260 * 1024))
        result = await self.send(self.message("large", content=content))
        self.assertEqual((result["message_id"], result["seq"]), ("large", 2))
        stored = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
        self.assertEqual(len(stored), 2)
        self.assertEqual(stored[-1]["content"], content)
        opened = [item for item in self.engine.observations if item.get("kind") == "append_lease_opened"]
        committed = [item for item in self.engine.observations if item.get("kind") == "append_lease_committed"]
        self.assertEqual((len(opened), len(committed)), (1, 1))
        self.assertGreater(committed[0]["bytes"], 240 * 1024)
        self.assertEqual(self.engine._append_leases, {})

    @covers(
        {"id": "invariants:3fec4ccd25af", "description": "The append waits for the inference window of the continuity unless the writer is its holder, and the wait happens after the reservation of the entry and before the critical-section lock of the journal."},
        {"id": "invariants:98bf10d986d2", "description": "Writers waiting for the inference window are served in arrival order; a response of a tool that arrived before a user message is written before it."},
    )
    async def test_inference_window_reserves_waiters_and_serves_them_fifo(self):
        await self.seed_continuity()
        await self.send(self.message("current"))
        current = self.content("mailbox")["entries"][0]
        current.update(status="claimed", claimed_by="R1")
        self.content("runtime").update(status="running", run_id="R1", current_message_id="current")
        entered, release = asyncio.Event(), asyncio.Event()

        async def slow_inference(_port, _params):
            entered.set()
            await release.wait()
            return {"response": {"output": {"format": "json", "content": {"verdict": "ok"}}, "usage": {"input_tokens": 1}}}

        self.engine.substitute("/root/llm/infer", slow_inference)
        inference = asyncio.create_task(self.wrapper.call("/root/agentic/cognition/pilot.infer", {
            "continuity_id": "c1", "run_id": "R1", "step": "held-window",
            "instructions": "Keep the journal contiguous.",
            "output_schema": {
                "type": "object", "properties": {"verdict": {"type": "string"}},
                "required": ["verdict"], "additionalProperties": False,
            },
            "model": {"provider": "fake", "model": "controlled"},
        }))
        await asyncio.wait_for(entered.wait(), 2)
        tool = asyncio.create_task(self.send(self.message(
            "tool-first", "capacity_response", {"response": {"status": "ok"}},
            correlation={"intention_id": "unmatched"},
        )))
        await self.wait_mailbox_ids({"current", "tool-first"})
        # The durable reservation precedes registration in the window's FIFO;
        # let the first sender reach that boundary before starting the second.
        await asyncio.sleep(0.02)
        user = asyncio.create_task(self.send(self.message("user-second")))
        await self.wait_mailbox_ids({"current", "tool-first", "user-second"})
        await asyncio.sleep(0.05)
        self.assertFalse(tool.done())
        self.assertFalse(user.done())
        ids_before_release = [line["id"] for line in self.engine.matters[("/root/agentic", "journal_c1")]["lines"]]
        self.assertNotIn("tool-first", ids_before_release)
        self.assertNotIn("user-second", ids_before_release)
        release.set()
        await asyncio.wait_for(asyncio.gather(inference, tool, user), 3)
        written = [line["id"] for line in self.engine.matters[("/root/agentic", "journal_c1")]["lines"]]
        self.assertLess(written.index("tool-first"), written.index("user-second"))

    @covers({"id": "invariants:2fe2475d8233", "description": "A user message sent to a continuity whose pilot is a pilot_definition and whose run is running or waiting opens the inference window in the very operation that writes it, before the append, except while a native MCP tool turn is waiting for its results; the window is handed to the run that absorbs the message, or expires after a few tens of seconds, on suspension and on deletion, and the message then stays a normal one."})
    async def test_user_message_opens_a_bounded_window_only_for_a_working_matter_pilot(self):
        for continuity_id in ("running", "waiting", "idle", "suspended", "deleted", "mcp"):
            await self.seed_continuity(continuity_id)
        for status in ("running", "waiting", "idle", "suspended"):
            runtime = self.content("runtime", status)
            runtime.update(status=status, run_id=f"R-{status}@remote" if status in {"running", "waiting"} else None)
        self.content("runtime", "mcp").update(
            status="waiting", run_id="R-mcp@remote",
            active_wait_groups=[{"id": "wg_mcp_test", "condition": "all", "status": "waiting", "received": [],
                                 "expected": [{"type": "intention", "ref": "tool", "correlation": {"intention_id": "tool"}}]}],
        )

        previous = os.environ.get("BRIQUE_AGENTIC_RESERVATION_TTL_S")
        os.environ["BRIQUE_AGENTIC_RESERVATION_TTL_S"] = "0.15"
        try:
            await self.engine.stop_wrapper(self.wrapper)
            self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
            self.bind_dependencies()

            async def remote_live(_port, _params):
                return {"live": True}

            self.engine.substitute("/root/agentic/runtime/liveness.remote", remote_live)
            for status in ("running", "waiting", "idle", "suspended", "mcp"):
                await self.send(self.message(f"user-{status}"), continuity_id=status)
                follower = asyncio.create_task(self.send(
                    self.message(
                        f"response-{status}", "capacity_response", {"response": {"status": "ok"}},
                        correlation={"intention_id": f"none-{status}"},
                    ),
                    continuity_id=status,
                ))
                await self.wait_mailbox_ids({f"user-{status}", f"response-{status}"}, status)
                await asyncio.sleep(0.04)
                if status in {"running", "waiting"}:
                    self.assertFalse(follower.done(), status)
                else:
                    self.assertTrue(follower.done(), status)
                await asyncio.wait_for(follower, 1)
                lines = self.engine.matters[("/root/agentic", f"journal_{status}")]["lines"]
                ids = [line["id"] for line in lines]
                self.assertLess(ids.index(f"user-{status}"), ids.index(f"response-{status}"))

            # A long reservation is explicitly cleared by nominal deletion; a writer waiting
            # behind it is released and observes the now-absent continuity instead of hanging.
            os.environ["BRIQUE_AGENTIC_RESERVATION_TTL_S"] = "5"
            await self.engine.stop_wrapper(self.wrapper)
            self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
            self.bind_dependencies()
            self.engine.substitute("/root/agentic/runtime/liveness.remote", remote_live)
            self.content("runtime", "deleted").update(status="running", run_id="R-deleted@remote")
            await self.send(self.message("user-deleted"), continuity_id="deleted")
            blocked = asyncio.create_task(self.send(
                self.message(
                    "response-deleted", "capacity_response", {"response": {"status": "ok"}},
                    correlation={"intention_id": "none-deleted"},
                ),
                continuity_id="deleted",
            ))
            await self.wait_mailbox_ids({"user-deleted", "response-deleted"}, "deleted")
            await asyncio.sleep(0.04)
            self.assertFalse(blocked.done())
            deleted = await self.wrapper.call("/root/agentic/continuity/continuity.delete", {"continuity_id": "deleted"})
            self.assertTrue(deleted["deleted"])
            with self.assertRaises(FakeEngineError):
                await asyncio.wait_for(blocked, 1)
        finally:
            if previous is None:
                os.environ.pop("BRIQUE_AGENTIC_RESERVATION_TTL_S", None)
            else:
                os.environ["BRIQUE_AGENTIC_RESERVATION_TTL_S"] = previous

    @covers({"id": "success:3c96dc0cd0fb", "description": "A running or waiting continuity never receives a competing activation."})
    async def test_live_running_and_waiting_continuities_receive_no_competing_activation(self):
        for continuity_id, status in (("live-running", "running"), ("live-waiting", "waiting")):
            await self.seed_continuity(continuity_id)
            self.content("runtime", continuity_id).update(status=status, run_id=f"R-{status}@remote")
        self.activations.clear()

        async def remote_live(_port, params):
            self.assertIn(params["continuity_id"], {"live-running", "live-waiting"})
            return {"live": True}

        self.engine.substitute("/root/agentic/runtime/liveness.remote", remote_live)
        for continuity_id, status in (("live-running", "running"), ("live-waiting", "waiting")):
            result = await self.send(self.message(
                f"result-{status}", "capacity_response", {"response": {"status": "ok"}},
                correlation={"intention_id": f"none-{status}"},
            ), continuity_id=continuity_id)
            self.assertFalse(result["wake"])
        await asyncio.sleep(0.05)
        self.assertEqual(self.activations, [])

    @covers(
        {"id": "invariants:5a1ddf99c2bc", "description": "Messages of kind summary, prompt, completion, event, projection and error are history only: agentic_core records them, they never reach a mailbox and are never accepted from outside."},
        {"id": "failure:2ad5be96847a", "description": "Fails if continuity, mailbox, or runtime are inconsistent."},
        {"id": "failure:6db17d41eee0", "description": "Fails before mutation when incoming message data is invalid."},
        {"id": "failure:4ef9d6423567", "description": "Does not activate cognition when persistence or routing failed."},
        {"id": "failure:544d709183a9", "description": "Fails when the message kind is history only."},
        {"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."},
    )
    async def test_invalid_inconsistent_and_conflicted_sends_fail_before_activation(self):
        await self.seed_continuity()
        before = self.engine.snapshot()
        for message in (self.message(kind="event"), self.message(kind="unknown"), {"id": "x", "kind": "user", "content": "missing sender"}):
            answer = await self.response({"continuity_id": "c1", "message": message})
            self.assertEqual(answer["status"], "error")
            self.assertEqual(self.engine.snapshot(), before)
        self.engine.inject(
            "matter.append", "/root/agentic/journal_c1",
            FakeEngineError("refused", "injected line mismatch", {"reason": "line_count_mismatch"}), times=12,
        )
        conflict = await self.response({"continuity_id": "c1", "message": self.message("conflict")})
        self.assertEqual((conflict["status"], conflict["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.activations, [])
        self.engine.matters.pop(("/root/agentic", "runtime_c1"))
        inconsistent = await self.response({"continuity_id": "c1", "message": self.message("missing-runtime")})
        self.assertEqual((inconsistent["status"], inconsistent["error"]["code"]), ("error", "conflict"))

    @covers({"id": "invariants:20d26fb4fdfd", "description": "A mailbox entry whose message_id matches no durable message in the journal is a pre-commit reservation: it is never eligible for claim, and a retry with the same message_id resumes the reservation."})
    async def test_retry_resumes_a_precommit_reservation(self):
        await self.seed_continuity()
        self.content("mailbox")["entries"] = [{"message_id": "reserved", "priority": "normal", "status": "pending"}]
        result = await self.send(self.message("reserved", content="payload"))
        self.assertEqual(result["seq"], 2)
        self.assertEqual([item["message_id"] for item in self.content("mailbox")["entries"]], ["reserved"])
        self.assertEqual([line["id"] for line in self.engine.matters[("/root/agentic", "journal_c1")]["lines"]], ["framework_c1", "reserved"])

    @covers({"id": "success:bf2d5bc85f21", "description": "Control messages follow control semantics."})
    async def test_idle_control_is_applied_and_consumed(self):
        await self.seed_continuity()
        result = await self.send(self.message("control-1", "control", {"action": "set_intention", "intention": "new goal"}))
        self.assertEqual((result["priority"], result["status"]), ("control", "consumed"))
        self.assertEqual(self.content("continuity")["current_intention"], "new goal")
        self.assertEqual(self.content("mailbox")["entries"], [])

    @covers({"id": "success:df5720beda8e", "description": "A suspended continuity remains asleep until resume."})
    async def test_suspended_continuity_persists_work_without_activation(self):
        await self.seed_continuity()
        self.content("runtime").update(status="suspended", run_id=None)
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()
        result = await self.send(self.message("sleeping"))
        await asyncio.sleep(0.05)
        self.assertEqual((result["status"], result["wake"]), ("pending", False))
        self.assertEqual(self.activations, [])

    @covers({"id": "invariants:bd89d2a1303d", "description": "mailbox.send never refuses a user message addressed to a continuity whose pilot is a Capacity: that a human does not write to it is a convention of use, not a check."})
    async def test_user_message_to_capacity_pilot_is_accepted(self):
        await self.seed_continuity()
        self.content("continuity")["pilot_ref"] = {"context": "/root/shop", "capacity": "plan"}
        self.content("runtime").update(status="running", run_id="R1")
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()
        result = await self.send(self.message("human"))
        self.assertEqual((result["message_id"], result["status"]), ("human", "pending"))

    @covers({"id": "invariants:04ec78d801f7", "description": "A wake that is refused because the callee is busy is asked again, a bounded number of times; if it is still refused, the refusal is written in the journal of the continuity as a wake_refused error line, never lost in silence."})
    async def test_persistent_busy_wake_is_retried_then_recorded(self):
        await self.seed_continuity()
        previous = {name: os.environ.get(name) for name in ("BRIQUE_AGENTIC_WAKE_ATTEMPTS", "BRIQUE_BUSY_BASE_MS", "BRIQUE_BUSY_CAP_MS")}
        os.environ.update(BRIQUE_AGENTIC_WAKE_ATTEMPTS="2", BRIQUE_BUSY_BASE_MS="0", BRIQUE_BUSY_CAP_MS="0")
        try:
            await self.engine.stop_wrapper(self.wrapper)
            self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
            calls = []

            async def busy(_port, params):
                calls.append(params)
                raise FakeEngineError("refused", "busy", {"reason": "busy"})

            self.engine.substitute("/root/agentic/runtime/pilot.activate", busy)
            await self.send(self.message("busy-wake"))
            lines = await self.wait_journal_event("wake_refused")
            self.assertEqual((lines[0]["content"]["reason"], lines[0]["content"]["attempts"]), ("busy", 2))
            self.assertEqual(len(calls), 2)
            self.assertEqual(self.content("mailbox")["entries"][0]["status"], "pending")
        finally:
            for name, value in previous.items():
                if value is None:
                    os.environ.pop(name, None)
                else:
                    os.environ[name] = value

    @covers({"id": "invariants:db5599e9f293", "description": "A wake transport failure is reconciled with durable state and, if work is still idle and pending, is written as a wake_failed error with outcome unknown; it is never replayed blindly."})
    async def test_unknown_wake_failure_is_reconciled_and_recorded(self):
        await self.seed_continuity()
        calls = []

        async def unavailable(_port, params):
            calls.append(params)
            raise FakeEngineError("unavailable", "transport failed", {"reason": "transport_error", "outcome": "unknown"})

        self.engine.substitute("/root/agentic/runtime/pilot.activate", unavailable)
        await self.send(self.message("failed-wake"))
        lines = await self.wait_journal_event("wake_failed")
        self.assertEqual((lines[0]["content"]["reason"], lines[0]["content"]["outcome"]), ("transport_error", "unknown"))
        self.assertEqual(len(calls), 1)
