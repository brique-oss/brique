"""Shared experimental setup for the two Context-owned preparation contracts."""
from __future__ import annotations

import asyncio
import copy
import json
import uuid
from contextlib import asynccontextmanager

from capacity_validation import RealEngine
from capacity_validation.inference_experiment import local_inference


class PreparationScenarios:
    # Each concrete test supplies the Capacity, formal schema, and a valid and invalid candidate.
    AGENTIC = "/root/agentic"

    @property
    def context(self):
        return self.CAPACITY_REF.rpartition("/")[0]

    @property
    def prefix(self):
        return self.CAPACITY_REF.rpartition("/")[2].split(".")[0]

    def task(self, **changes):
        return {**self.TASK, "evaluation": True, "max_corrections": 2, **changes}

    @staticmethod
    def formalized(candidate):
        return {"status": "formalized", "candidate_json": json.dumps(candidate), "issues": []}

    @staticmethod
    def accepted():
        return {"status": "accepted", "issues": [], "notes": ["private evaluator note"]}

    @staticmethod
    def issue(kind=None):
        issue = {"description": "A consequential discrepancy", "source": "the task", "path": "/query", "impact": "changes the result"}
        if kind is not None:
            issue["kind"] = kind
        return issue

    async def write(self, engine, name, content):
        view = await engine.matter_read(name, self.AGENTIC)
        await engine.matter_write(name, content=content, expected_revision=view.revision, context=self.AGENTIC)

    @asynccontextmanager
    async def continuity(self, engine, task):
        cid = "validation_prepare_" + uuid.uuid4().hex[:12]
        run = "validation_run_" + uuid.uuid4().hex[:12]
        message = {"id": cid + "_message", "from": "user:contract", "kind": "user", "content": task}
        await engine.call_capacity(f"{self.AGENTIC}/continuity/continuity.create", {
            "continuity_id": cid, "pilot_ref": {"context": self.context, "capacity": self.CAPACITY_REF.rpartition("/")[2]},
            "initial_intention": "Prepare a formal problem",
        })
        try:
            runtime = (await engine.matter_read(f"runtime_{cid}", self.AGENTIC)).content
            await self.write(engine, f"runtime_{cid}", {**runtime, "status": "suspended"})
            await engine.call_capacity(f"{self.AGENTIC}/mailbox/mailbox.send", {"continuity_id": cid, "message": message})
            mailbox = (await engine.matter_read(f"mailbox_{cid}", self.AGENTIC)).content
            mailbox["entries"][0].update(status="claimed", claimed_by=run)
            await self.write(engine, f"mailbox_{cid}", mailbox)
            await self.write(engine, f"runtime_{cid}", {**runtime, "status": "running", "run_id": run, "current_message_id": message["id"]})
            yield cid, {"continuity_id": cid, "run_id": run, "message": message, "max_inferences": 20}
        finally:
            await engine.call_capacity(f"{self.AGENTIC}/continuity/continuity.delete", {"continuity_id": cid, "cascade": True})

    async def journal(self, engine, cid):
        payload = await engine.call_capacity(f"{self.AGENTIC}/matter.read", {"matter_id": f"journal_{cid}", "read_mode": "data"}, to_type="matter")
        return [json.loads(line) for line in payload["data"]["bytes"].splitlines() if line.strip()]

    async def traces(self, engine, capacity):
        result = await engine.call_capacity(f"{self.context}/trace.inspect", {"mode": "statistics", "filters": {"cap": capacity}}, to_type="reflexive")
        return result["statistics"]["calls"]

    async def validate_calls(self, engine, before, expected):
        # Trace flush is asynchronous. Wait for the observed count, never for a guessed duration.
        for _ in range(100):
            actual = await self.traces(engine, f"{self.prefix}.validate") - before
            if actual >= expected:
                break
            await asyncio.sleep(0.03)
        self.assertEqual(actual, expected, "prepare validation calls (the isolated Context must have intention tracing enabled)")

    async def matter_names(self, engine, context):
        view = await engine.call_capacity(f"{context}/read.structure", {"depth": 1, "max_nodes": 5000, "max_per_path": 5000}, to_type="reflexive")
        self.assertFalse(view["truncated"])
        matter_dir = next((node for node in view["root"].get("children", []) if node["name"] == "matter"), {})
        self.assertFalse(matter_dir.get("children_truncated", False))
        return sorted(node["name"] for node in matter_dir.get("children", []))

    async def prompt_data(self, engine, line):
        step = line["content"]["step"]
        disposition = await engine.call_capacity(f"{self.context}/matter.read", {"matter_id": self.SCHEMA + "_" + step, "read_mode": "data"}, to_type="matter")
        text = disposition["data"]["bytes"]
        schema = await engine.call_capacity(f"{self.context}/read.meaning", {"input": [{"element_kind": "schema", "element_name": self.SCHEMA, "sections": ["objective", "functional"]}]}, to_type="reflexive")
        instructions = line["content"]["instructions"]
        self.assertTrue(instructions.startswith(text + "\n\n"))
        remainder = instructions[len(text) + 2:]
        descriptor, end = json.JSONDecoder().raw_decode(remainder)
        self.assertEqual(descriptor, schema["result"])
        return json.loads(remainder[end:].strip())

    def result(self, output):
        self.assertEqual(len(output["messages"]), 1)
        message = output["messages"][0]
        self.assertEqual((message["to"], message["kind"]), ("user:contract", "user"))
        return message["content"]

    async def ready_scenario(self):
        engine = RealEngine()
        task = self.task()
        source = {key: task[key] for key in ("problem", "objective", "knowledge")}
        async with local_inference(engine, self.INSTANCE_ROOT) as model:
            model.outputs = [self.formalized(self.INVALID), self.formalized(self.CANDIDATE), self.accepted()]
            async with self.continuity(engine, task) as (cid, params):
                before = await self.traces(engine, f"{self.prefix}.validate")
                solve = await self.traces(engine, f"{self.prefix}.solve")
                mutations = {name: await self.traces(engine, name) for name in ("matter.create", "matter.write", "matter.append", "matter.delete")}
                matters = await self.matter_names(engine, self.context)
                agentic_matters = await self.matter_names(engine, self.AGENTIC)
                output = await engine.call_capacity(self.CAPACITY_REF, params)
                result = self.result(output)
                self.assertEqual(result["status"], "ready")
                self.assertEqual(result["formalization"], self.CANDIDATE)
                self.assertEqual(result["validation"], {"valid": True, "errors": []})
                self.assertEqual(result["corrections"], 1)
                self.assertEqual(result["evaluation"], {"performed": True, "status": "accepted", "issues": []})
                lines = await self.journal(engine, cid)
                prompts = [line for line in lines if line["kind"] == "prompt"]
                completions = [line for line in lines if line["kind"] == "completion"]
                self.assertEqual([line["content"]["step"] for line in prompts], ["formalize", "formalize", "evaluate"])
                self.assertEqual([line["content"]["output"] for line in completions], [self.formalized(self.INVALID), self.formalized(self.CANDIDATE), self.accepted()])
                self.assertEqual([line["correlation"]["causation_id"] for line in completions], [line["id"] for line in prompts])
                first, second, evaluation = [await self.prompt_data(engine, line) for line in prompts]
                self.assertEqual(first, {**source, "attempt": 0, "previous_candidate": None, "diagnostics": []})
                self.assertEqual(second["previous_candidate"], self.INVALID)
                self.assertEqual(second["attempt"], 1)
                self.assertTrue(second["diagnostics"])
                self.assertEqual({key: second[key] for key in source}, source)
                self.assertEqual(evaluation, {**source, "attempt": 1, "candidate": self.CANDIDATE})
                for prompt, sent in zip(prompts, model.requests):
                    self.assertEqual(prompt["content"]["model"], {"provider": "contract-anthropic", "model": "claude-haiku-contract"})
                    self.assertEqual(sent["body"]["max_tokens"], 4000)
                    self.assertEqual(sent["body"]["temperature"], 0)
                    system = sent["body"]["system"]
                    text = system if isinstance(system, str) else "".join(block["text"] for block in system)
                    self.assertEqual(text, prompt["content"]["instructions"])
                    self.assertNotIn("## Cognitive vocabulary", text)
                self.assertEqual(len(model.requests), 3)
                self.assertEqual(model.errors, [])
                await self.validate_calls(engine, before, 2)
                self.assertEqual(await self.traces(engine, f"{self.prefix}.solve"), solve)
                self.assertEqual(await self.matter_names(engine, self.context), matters)
                self.assertEqual(await self.matter_names(engine, self.AGENTIC), agentic_matters)
                self.assertEqual({name: await self.traces(engine, name) for name in mutations}, mutations)
                # The same plan invocation reuses the recorded inferences.
                self.assertEqual(await engine.call_capacity(self.CAPACITY_REF, params), output)
                self.assertEqual(len(model.requests), 3)
                self.assertEqual(await self.journal(engine, cid), lines)
                await self.validate_calls(engine, before, 4)
                self.assertEqual(await self.traces(engine, f"{self.prefix}.solve"), solve)

    async def correction_limit_scenario(self):
        engine = RealEngine()
        async with local_inference(engine, self.INSTANCE_ROOT) as model:
            issue = self.issue(self.CORRECTABLE_KIND)
            rejection = {"status": "correction_required", "issues": [issue], "notes": []}
            model.outputs = [self.formalized(self.INVALID), self.formalized(self.CANDIDATE), rejection,
                             self.formalized(self.CANDIDATE), rejection]
            async with self.continuity(engine, self.task(max_corrections=2)) as (cid, params):
                before = await self.traces(engine, f"{self.prefix}.validate")
                result = self.result(await engine.call_capacity(self.CAPACITY_REF, params))
                self.assertEqual((result["status"], result["corrections"], result["formalization"]), ("correction_limit", 2, None))
                self.assertEqual(result["issues"], [issue])
                self.assertEqual(len(model.requests), 5)
                self.assertEqual(model.outputs, [])
                self.assertEqual(model.errors, [])
                prompts = [line for line in await self.journal(engine, cid) if line["kind"] == "prompt"]
                self.assertEqual([line["content"]["step"] for line in prompts], ["formalize", "formalize", "evaluate", "formalize", "evaluate"])
                correction = await self.prompt_data(engine, prompts[3])
                self.assertEqual(correction["diagnostics"], [issue])
                self.assertEqual(correction["previous_candidate"], self.CANDIDATE)
                await self.validate_calls(engine, before, 3)
            # The maximum is reached when each of the three candidates is valid
            # and each is rejected by its own evaluator.
            model.requests.clear()
            model.outputs = [item for _ in range(3) for item in (self.formalized(self.CANDIDATE), rejection)]
            async with self.continuity(engine, self.task(max_corrections=2)) as (cid, params):
                before = await self.traces(engine, f"{self.prefix}.validate")
                result = self.result(await engine.call_capacity(self.CAPACITY_REF, params))
                self.assertEqual((result["status"], result["corrections"], result["formalization"]), ("correction_limit", 2, None))
                self.assertEqual(len(model.requests), 6)
                self.assertEqual(model.outputs, [])
                self.assertEqual(model.errors, [])
                prompts = [line for line in await self.journal(engine, cid) if line["kind"] == "prompt"]
                self.assertEqual([line["content"]["step"] for line in prompts], ["formalize", "evaluate"] * 3)
                await self.validate_calls(engine, before, 3)

    async def ready_without_evaluation(self, candidate, task):
        engine = RealEngine()
        async with local_inference(engine, self.INSTANCE_ROOT) as model:
            model.outputs = [self.formalized(candidate)]
            async with self.continuity(engine, {**task, "evaluation": False, "max_corrections": 0}) as (cid, params):
                before = await self.traces(engine, f"{self.prefix}.validate")
                solve = await self.traces(engine, f"{self.prefix}.solve")
                result = self.result(await engine.call_capacity(self.CAPACITY_REF, params))
                self.assertEqual(result["status"], "ready")
                self.assertEqual(result["formalization"], candidate)
                self.assertEqual(result["corrections"], 0)
                self.assertEqual(result["evaluation"], {"performed": False, "status": "skipped", "issues": []})
                self.assertEqual(len(model.requests), 1)
                self.assertEqual(model.errors, [])
                self.assertEqual([line["content"]["step"] for line in await self.journal(engine, cid) if line["kind"] == "prompt"], ["formalize"])
                await self.validate_calls(engine, before, 1)
                self.assertEqual(await self.traces(engine, f"{self.prefix}.solve"), solve)

    async def blockage_scenario(self):
        engine = RealEngine()
        async with local_inference(engine, self.INSTANCE_ROOT) as model:
            for status, kind in (("insufficient_information", "missing_information"), ("ambiguous", "ambiguity"), ("unsupported", "schema_limitation")):
                with self.subTest(status=status):
                    issue = self.issue()
                    model.outputs = [{"status": status, "candidate_json": None, "issues": [issue]}]
                    async with self.continuity(engine, self.task()) as (_, params):
                        before = len(model.requests)
                        result = self.result(await engine.call_capacity(self.CAPACITY_REF, params))
                        self.assertEqual((result["status"], result["formalization"], result["issues"]), (status, None, [issue]))
                        self.assertEqual(len(model.requests), before + 1)
                    blocker = self.issue(kind)
                    model.outputs = [self.formalized(self.CANDIDATE), {"status": "blocked", "issues": [blocker], "notes": []}]
                    async with self.continuity(engine, self.task()) as (_, params):
                        before = len(model.requests)
                        result = self.result(await engine.call_capacity(self.CAPACITY_REF, params))
                        self.assertEqual((result["status"], result["formalization"], result["issues"]), (status, None, [blocker]))
                        self.assertEqual(len(model.requests), before + 2)
            self.assertEqual(model.errors, [])

    async def invalid_task_scenario(self):
        engine = RealEngine()
        async with self.continuity(engine, {"problem": "", "objective": "bad task"}) as (cid, params):
            response = await engine.call_capacity_response(self.CAPACITY_REF, params)
            self.assertEqual(response["status"], "error")
            self.assertEqual(response["error"]["code"], "invalid")
            self.assertFalse(any(line["kind"] in ("prompt", "completion") for line in await self.journal(engine, cid)))

    async def technical_failure_scenario(self):
        engine = RealEngine()
        async with local_inference(engine, self.INSTANCE_ROOT) as model:
            cases = [
                [RuntimeError("controlled provider failure")],
                [{"status": "formalized", "candidate_json": None, "issues": []}],
                [self.formalized(self.CANDIDATE), {"status": "accepted", "issues": [self.issue(self.CORRECTABLE_KIND)], "notes": []}],
            ]
            for outputs in cases:
                model.outputs = copy.deepcopy(outputs)
                async with self.continuity(engine, self.task()) as (_, params):
                    response = await engine.call_capacity_response(self.CAPACITY_REF, params)
                    self.assertEqual(response["status"], "error")
                    self.assertNotIn("messages", response.get("payload", {}))
                    self.assertEqual(model.outputs, [])
            self.assertEqual(model.errors, [])
