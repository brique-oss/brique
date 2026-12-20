from __future__ import annotations

import asyncio
import json
import sys
import tempfile
import unittest
from pathlib import Path

CODE = Path(__file__).resolve().parents[1] / "code" / "validation_capacity_validation"
sys.path.insert(0, str(CODE))

from capacity_validation.coverage import Association, calculate_coverage, contract_guarantees, covers
from capacity_validation.discovery import default_test_pattern, discover
from capacity_validation.execution import run_tests
from capacity_validation.fake_engine import FakeEngine, FakeEngineError
from capacity_validate import _outcome

CAPACITY_REF = "/root/validation/capacity.validate"


class ContractAndCoverage(unittest.TestCase):
    CAPACITY_REF = CAPACITY_REF

    @covers(
        {
            "id": "morphing:aa47c62c9f10",
            "description": "A Capacity reference and the tests owned by its Context become a time-stamped, detailed observation of contractual coverage and conformance.",
        },
        {
            "id": "invariants:e107ef4b59cb",
            "description": "The exposed Capacity contract is the sole source of contractual guarantees; validation never modifies the contract, implementation, or tests.",
        },
        {
            "id": "invariants:92a7f3f83873",
            "description": "Coverage records declared associations between tests and guarantees and is distinct from code coverage or a semantic judgment about assertion quality.",
        },
        {
            "id": "invariants:ea5c1e6db2e6",
            "description": "Each reported guarantee has a deterministic content-derived id and its complete contract description; coverage references use the pair rather than an array position alone.",
        },
        {
            "id": "invariants:7729f066f55c",
            "description": "A waiver or experimental impossibility is reported and never counted as an effectively exercised guarantee.",
        },
        capacity=CAPACITY_REF,
    )
    def test_contract_is_the_source_and_all_normative_sections_are_addressable(self):
        contract = {
            "morphing": "world changes",
            "invariants": ["state is coherent", "state stays bounded"],
            "success": ["result is observable"],
            "failure": ["invalid input is refused"],
            "notes": ["not normative"],
        }
        guarantees = contract_guarantees(contract)
        self.assertEqual([item.section for item in guarantees], ["morphing", "invariants", "invariants", "success", "failure"])
        state = guarantees[1]
        association = Association("test.example", CAPACITY_REF, ({"id": state.id, "description": state.text},))
        report = calculate_coverage(guarantees, [association])
        self.assertEqual(report.matched[state.id], ["test.example"])
        self.assertEqual(state.as_dict()["description"], "state is coherent")
        self.assertNotIn("notes", [item.section for item in guarantees])

    @covers(
        {
            "id": "success:400713bc3d2b",
            "description": "The result identifies the Capacity, contract, guarantees, associated tests, execution results, uncovered guarantees, stale or ambiguous associations, waivers, limitations, and execution errors.",
        },
        {
            "id": "success:1ae8b3f8b7e9",
            "description": "outcome is conformant only when every guarantee is covered by at least one test that was executed successfully and no validation error prevents the experiment.",
        },
        {
            "id": "success:896963e9aefc",
            "description": "outcome is non_conformant when the experiment was performed and at least one associated test failed.",
        },
        {
            "id": "success:73210db8a7b6",
            "description": "outcome is incomplete when tests can run but coverage is incomplete, stale, ambiguous, waived, skipped, or not executed.",
        },
        {
            "id": "success:0d183586d4c9",
            "description": "outcome is unverifiable when discovery, contract loading, or execution cannot be performed reliably.",
        },
        capacity=CAPACITY_REF,
    )
    def test_outcomes_are_distinct(self):
        guarantees = contract_guarantees({"success": ["observable"]})
        guarantee = guarantees[0]
        complete = calculate_coverage(guarantees, [Association("x", CAPACITY_REF, ({"id": guarantee.id, "description": guarantee.text},))])
        self.assertEqual(_outcome(complete, [{"status": "passed"}], [], [], []), "conformant")
        self.assertEqual(_outcome(complete, [{"status": "failed"}], [], [], []), "non_conformant")
        self.assertEqual(_outcome(complete, [{"status": "skipped"}], [], [], []), "incomplete")
        self.assertEqual(_outcome(complete, [{"status": "running"}], [], [], []), "incomplete")
        self.assertEqual(_outcome(complete, [{"status": "expected_failure"}], [], [], []), "incomplete")
        self.assertEqual(_outcome(complete, [], [], [{"kind": "discovery"}], []), "unverifiable")

    @covers(
        {
            "id": "failure:4ce8439d3afe",
            "description": "Fails as an invalid request when capacity_ref is not an absolute Brique Capacity reference.",
        },
        {
            "id": "failure:acd726c63f0b",
            "description": "Fails as not found when the owning Context or Capacity descriptor does not exist.",
        },
        {
            "id": "failure:70e3a395f365",
            "description": "A test assertion failure is an observation in a successful validation response, not a failure of capacity.validate itself.",
        },
        capacity=CAPACITY_REF,
    )
    def test_stale_and_ambiguous_references_are_deterministic(self):
        guarantees = contract_guarantees({"failure": ["Fails for invalid x.", "Fails for invalid y."]})
        report = calculate_coverage(guarantees, [Association("x", CAPACITY_REF, ("missing", "Fails for invalid",))])
        self.assertEqual(len(report.stale), 1)
        self.assertEqual(len(report.ambiguous), 1)
        mismatch = calculate_coverage(
            guarantees,
            [Association("x", CAPACITY_REF, ({"id": guarantees[0].id, "description": "old wording"},))],
        )
        self.assertEqual(mismatch.stale[0]["reason"], "description_mismatch")


class DiscoveryContract(unittest.TestCase):
    CAPACITY_REF = CAPACITY_REF

    def test_default_execution_selects_the_capacity_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "test_other_contract.py").write_text("raise AssertionError('unrelated capacity')\n", encoding="utf-8")
            (root / "test_example_do_contract.py").write_text(
                "import unittest\nclass Example(unittest.TestCase):\n    def test_runs(self): self.assertTrue(True)\n", encoding="utf-8",
            )
            self.assertEqual(default_test_pattern([root], "/root/example/legacy"), "test*.py")
            pattern = default_test_pattern([root], "/root/example/example.do")
            self.assertEqual(pattern, "test_example_do_contract.py")
            result = run_tests([root], pattern)
            self.assertEqual(result.errors, [])
            self.assertEqual([test["status"] for test in result.tests], ["passed"])

    @covers(
        {
            "id": "invariants:d23baa6c3fe4",
            "description": "Test discovery is rooted in the test directory of the Capacity's owning Context and requires no central Capacity-to-test registry.",
        },
        {
            "id": "success:400713bc3d2b",
            "description": "The result identifies the Capacity, contract, guarantees, associated tests, execution results, uncovered guarantees, stale or ambiguous associations, waivers, limitations, and execution errors.",
        },
        capacity=CAPACITY_REF,
    )
    def test_owner_test_directory_needs_no_registry(self):
        with tempfile.TemporaryDirectory() as temporary:
            context = Path(temporary)
            (context / "test").mkdir()
            (context / "test" / "test_example.py").write_text(
                "class Example:\n"
                "    CAPACITY_REF = '/root/example/do'\n"
                "    @covers('does work')\n"
                "    def test_work(self): pass\n",
                encoding="utf-8",
            )
            scenario_context = context / "validation"
            (scenario_context / "test").mkdir(parents=True)
            (scenario_context / "context.json").write_text("{}", encoding="utf-8")
            (scenario_context / "test" / "test_scenario.py").write_text(
                "class Scenario:\n"
                "    CAPACITY_REF = '/root/example/do'\n"
                "    @covers('belongs to the scenario Context')\n"
                "    def test_scenario(self): pass\n",
                encoding="utf-8",
            )
            result = discover(context, "/root/example/do")
            self.assertEqual(len(result.associations), 1)
            self.assertEqual(result.associations[0].references, ("does work",))

    def test_child_context_named_test_uses_context_level_plural_suite(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / "root"
            child = root / "child"
            (child / "capacity").mkdir(parents=True)
            (root / "context.json").write_text("{}", encoding="utf-8")
            (child / "capacity" / "do.json").write_text(json.dumps({"brique": {}}), encoding="utf-8")
            (child / "test").mkdir()
            (child / "test" / "context.json").write_text("{}", encoding="utf-8")
            suite = child / "tests" / "contract"
            suite.mkdir(parents=True)
            (suite / "test_contract.py").write_text(
                "class Contract:\n"
                "    CAPACITY_REF = '/root/child/do'\n"
                "    @covers('owned')\n"
                "    def test_work(self): pass\n",
                encoding="utf-8",
            )
            result = discover(child, "/root/child/do")
            self.assertEqual([item.references for item in result.associations], [("owned",)])

    @covers(
        {
            "id": "invariants:d23baa6c3fe4",
            "description": "Test discovery is rooted in the test directory of the Capacity's owning Context and requires no central Capacity-to-test registry.",
        },
        {
            "id": "success:400713bc3d2b",
            "description": "The result identifies the Capacity, contract, guarantees, associated tests, execution results, uncovered guarantees, stale or ambiguous associations, waivers, limitations, and execution errors.",
        },
        capacity=CAPACITY_REF,
    )
    def test_non_package_contract_root_is_executable(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / "test"
            root.mkdir()
            (root / "test_plain.py").write_text(
                "import unittest\n"
                "class Plain(unittest.TestCase):\n"
                "    def test_runs(self): self.assertTrue(True)\n",
                encoding="utf-8",
            )
            execution = run_tests([root], "test_plain.py")
            self.assertEqual(execution.errors, [])
            self.assertEqual([(item["test_id"], item["status"]) for item in execution.tests], [("test_plain.Plain.test_runs", "passed")])

    def test_import_failure_is_reported_as_an_execution_error(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "test_broken_import.py").write_text("raise ImportError('controlled import failure')\n", encoding="utf-8")
            execution = run_tests([root])
            self.assertEqual(execution.errors[0]["kind"], "test_discovery")
            self.assertIn("controlled import failure", execution.errors[0]["message"])

    def test_subtest_failure_marks_parent_test_failed(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "test_subtest_failure.py").write_text(
                "import unittest\n"
                "class Scenario(unittest.TestCase):\n"
                "    def test_cases(self):\n"
                "        with self.subTest(case='bad'):\n"
                "            self.assertTrue(False)\n"
                "        with self.subTest(case='good'):\n"
                "            self.assertTrue(True)\n",
                encoding="utf-8",
            )
            execution = run_tests([root])
            self.assertEqual(len(execution.tests), 1)
            self.assertEqual(execution.tests[0]["status"], "failed")
            self.assertIn("case='bad'", execution.tests[0]["detail"])


class FakeEngineContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = CAPACITY_REF

    @covers(
        {
            "id": "invariants:7f74d81bc670",
            "description": "Tests choose their initial state, dependencies, substitutions, observations, use of FakeEngine, and use of the connected real engine.",
        },
        {
            "id": "invariants:d0b06d73abac",
            "description": "Validation grants no additional authority and creates no persistent certification or validity status.",
        },
        capacity=CAPACITY_REF,
    )
    async def test_test_chooses_state_substitution_observation_and_faults(self):
        engine = FakeEngine()

        async def echo(_port, params):
            return {"value": params["value"]}

        engine.substitute("/root/example/echo", echo)
        port = engine.port("contract", "/root/example")
        descriptor = {"functional": {"format": "json"}, "brique": {}}
        revision = await port.matter_create("sample", descriptor, {"value": 1})
        self.assertEqual((await port.matter_read("sample")).content, {"value": 1})
        await port.matter_write("sample", content={"value": 2}, expected_revision=revision)
        self.assertEqual(await port.call_capacity("/root/example/echo", {"value": 3}), {"value": 3})
        engine.inject("capacity.call", "/root/example/echo", FakeEngineError("injected", "planned"))
        with self.assertRaises(FakeEngineError):
            await port.call_capacity("/root/example/echo", {"value": 4})
        self.assertTrue(any(item["kind"] == "injected_error" for item in engine.observations))
        await engine.close()

    @covers(
        {
            "id": "success:400713bc3d2b",
            "description": "The result identifies the Capacity, contract, guarantees, associated tests, execution results, uncovered guarantees, stale or ambiguous associations, waivers, limitations, and execution errors.",
        },
        capacity=CAPACITY_REF,
    )
    async def test_real_configured_wrapper_uses_its_normal_protocol(self):
        instance_root = Path(__file__).resolve().parents[2]
        engine = FakeEngine()
        port = engine.port("fixture", "/root/atelier/validation_agentic/scenarios")
        await port.matter_create(
            "tool_calls",
            {"functional": {"format": "json"}, "brique": {}},
            {"calls": []},
        )
        await engine.launch_wrapper(instance_root, "/root/atelier/validation_agentic/scenarios/test.echo")
        result = await port.call_capacity("/root/atelier/validation_agentic/scenarios/test.echo", {"payload": {"value": 7}})
        self.assertEqual(result, {"echo": {"value": 7}, "call_index": 1})
        self.assertEqual((await port.matter_read("tool_calls")).content["calls"][0]["tool"], "test.echo")
        self.assertTrue(any(item["kind"] == "wrapper_started" for item in engine.observations))
        await engine.close()

    async def test_wrapper_state_can_be_prepared_before_process_start(self):
        instance_root = Path(__file__).resolve().parents[2]
        engine = FakeEngine()
        port = engine.port("fixture", "/root/atelier/validation_agentic/scenarios")
        await port.matter_create(
            "tool_calls",
            {"functional": {"format": "json"}, "brique": {}},
            {"calls": []},
        )

        async def prepare(wrapper):
            self.assertIsNone(wrapper.process)
            (wrapper.work / "precondition").write_text("ready", encoding="utf-8")

        wrapper = await engine.launch_wrapper(
            instance_root,
            "/root/atelier/validation_agentic/scenarios/test.echo",
            prepare=prepare,
        )
        self.assertEqual((wrapper.work / "precondition").read_text(encoding="utf-8"), "ready")
        self.assertEqual((await port.call_capacity("/root/atelier/validation_agentic/scenarios/test.echo", {"payload": 1}))["echo"], 1)
        await engine.close()

    async def test_agentic_state_primitives_are_available_through_the_wrapper_protocol(self):
        engine = FakeEngine()

        def intention(cap, params):
            return {
                "intention_id": f"i-{cap}",
                "to": {"context": "/root/agentic", "cap": cap, "type": "matter"},
                "from": {"context": "/root/validation", "cap": "capacity.validate", "type": "user"},
                "params": params,
            }

        created = await engine._wrapper_intention(intention("matter.create", {
            "matter_id": "journal", "matter": {"functional": {"format": "jsonl"}},
        }))
        self.assertEqual(created["response"]["status"], "ok")
        transitions = []
        engine.transition(
            "matter.append", "/root/agentic/journal",
            lambda _engine, observation: transitions.append(observation["total_lines"]),
        )
        appended = await engine._wrapper_intention(intention("matter.append", {
            "matter_id": "journal", "expected_line_count": 0, "data": '{"seq":1}\n',
        }))
        self.assertEqual(appended["response"]["payload"]["total_lines"], 1)
        self.assertEqual(transitions, [1])
        self.assertTrue(any(item["kind"] == "state_transition" for item in engine.observations))
        read = await engine._wrapper_intention(intention("matter.read", {
            "matter_id": "journal", "read_mode": "data|brique",
            "data_range": {"unit": "lines", "offset": 0, "length": 10},
        }))
        self.assertEqual(json.loads(read["response"]["payload"]["data"]["bytes"]), {"seq": 1})
        stale = await engine._wrapper_intention(intention("matter.append", {
            "matter_id": "journal", "expected_line_count": 0, "data": '{"seq":2}\n',
        }))
        self.assertEqual(stale["response"]["error"]["details"]["reason"], "line_count_mismatch")
        await engine.close()
