from __future__ import annotations

import asyncio
import os
import unittest
from pathlib import Path

from capacity_validation import Experiment, FakeEngine, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[4]
CONTEXT = "/root/atelier/validation_agentic/scenarios"
MATTER = {"functional": {"format": "json"}, "brique": {}}


class ConfiguredTestToolsContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = ""
    WRAPPER_ENV: dict[str, str] = {}

    async def asyncSetUp(self) -> None:
        self.experiment = Experiment(FakeEngine())
        self.engine = await self.experiment.__aenter__()
        self.port = self.engine.port("contract", CONTEXT)
        for name, content in {
            "tool_calls": {"calls": []},
            "gates": {"open": []},
            "llm_calls": {"calls": []},
            "llm_script": {"rules": []},
            "real_calls": {"calls": []},
            **{f"real_calls_{index}": {"calls": []} for index in range(1, 8)},
        }.items():
            await self.port.matter_create(name, MATTER, content)
        await self.before_launch()
        previous = {key: os.environ.get(key) for key in self.WRAPPER_ENV}
        os.environ.update(self.WRAPPER_ENV)
        try:
            self.wrapper = await self.engine.launch_wrapper(INSTANCE_ROOT, self.CAPACITY_REF)
        finally:
            for key, value in previous.items():
                if value is None:
                    os.environ.pop(key, None)
                else:
                    os.environ[key] = value

    async def before_launch(self) -> None:
        pass

    async def asyncTearDown(self) -> None:
        await self.experiment.__aexit__(None, None, None)

    async def call(self, params: dict) -> dict:
        return await self.port.call_capacity(self.CAPACITY_REF, params)

    async def response(self, params: dict) -> dict:
        return await self.port.call_capacity_response(self.CAPACITY_REF, params)

    async def matter(self, name: str) -> dict:
        return (await self.port.matter_read(name)).content


class TestEchoContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/test.echo"

    @covers(
        {"id": "morphing:0a6bbbcd1391", "description": "A set of parameters becomes the same parameters echoed back with the rank of the call."},
        {"id": "invariants:dcc110ff0241", "description": "The invocation is always recorded, whatever the parameters."},
        {"id": "invariants:71d46e18149f", "description": "The call_index is the 1-based rank of the call among all recorded calls of this tool."},
        {"id": "success:f219f48308b6", "description": "The response carries the echoed payload and the call rank."},
    )
    async def test_echoes_and_records_every_call_in_order(self) -> None:
        first = await self.call({"payload": {"value": 7}})
        second = await self.call({"payload": None})
        self.assertEqual(first, {"echo": {"value": 7}, "call_index": 1})
        self.assertEqual(second, {"echo": None, "call_index": 2})
        calls = (await self.matter("tool_calls"))["calls"]
        self.assertEqual([entry["tool"] for entry in calls], ["test.echo", "test.echo"])


class TestFailContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/test.fail"

    @covers(
        {"id": "morphing:facf33548499", "description": "Any invocation becomes an error response."},
        {"id": "failure:4a32be98269e", "description": "Always fails with the requested message."},
    )
    async def test_always_returns_the_requested_error(self) -> None:
        response = await self.response({"message": "planned failure"})
        self.assertEqual(response["status"], "error")
        self.assertIn("planned failure", response["error"]["message"])
        self.assertEqual((await self.matter("tool_calls"))["calls"][0]["tool"], "test.fail")


class TestSlowContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/test.slow"

    @covers(
        {"id": "morphing:ca7f98582493", "description": "A gate name and a value become the same value once the gate is open."},
        {"id": "invariants:a8f393b1c806", "description": "The call never answers before the gate is open."},
        {"id": "success:90a17cbe9feb", "description": "The response carries the gate, the value and the call rank once the gate is open."},
    )
    async def test_waits_for_durable_gate_then_answers(self) -> None:
        pending = asyncio.create_task(self.call({"gate": "g1", "value": 9}))
        await asyncio.sleep(0.12)
        self.assertFalse(pending.done())
        view = await self.port.matter_read("gates")
        await self.port.matter_write("gates", content={"open": ["g1"]}, expected_revision=view.revision)
        self.assertEqual(await asyncio.wait_for(pending, 2), {"gate": "g1", "value": 9, "call_index": 1})

    @covers({"id": "invariants:48d311f7af46", "description": "The gate state is read from the gates matter, never kept in memory, so a wrapper restart does not lose it."})
    async def test_open_gate_survives_wrapper_restart(self) -> None:
        view = await self.port.matter_read("gates")
        await self.port.matter_write("gates", content={"open": ["durable"]}, expected_revision=view.revision)
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(INSTANCE_ROOT, self.CAPACITY_REF)
        self.assertEqual(await self.call({"gate": "durable", "value": 3}), {"gate": "durable", "value": 3, "call_index": 1})

    @covers({"id": "failure:676d56ff3757", "description": "The gate parameter is missing."})
    async def test_missing_gate_fails(self) -> None:
        self.assertEqual((await self.response({"value": 1}))["status"], "error")


class TestOpenGateContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/test.open_gate"

    @covers(
        {"id": "morphing:b3d72456473f", "description": "A gate name becomes an open gate."},
        {"id": "invariants:b7ff6990587b", "description": "Opening an already open gate is an idempotent success."},
        {"id": "success:f79c05fa5f1c", "description": "The gate is open and every waiting test.slow call may answer."},
    )
    async def test_opening_is_persistent_and_idempotent(self) -> None:
        self.assertEqual(await self.call({"gate": "g1"}), {"gate": "g1", "opened": True})
        self.assertEqual(await self.call({"gate": "g1"}), {"gate": "g1", "opened": True})
        self.assertEqual((await self.matter("gates"))["open"], ["g1"])

    @covers({"id": "failure:676d56ff3757", "description": "The gate parameter is missing."})
    async def test_missing_gate_fails(self) -> None:
        self.assertEqual((await self.response({}))["status"], "error")


class InferFakeContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/infer.fake"

    async def before_launch(self) -> None:
        view = await self.port.matter_read("llm_script")
        await self.port.matter_write("llm_script", content={"rules": [
            {"when": {"message_contains": "hello"}, "then": {"output": {"answer": "first"}}},
            {"when": {}, "then": {"output": {"answer": "fallback"}}},
        ]}, expected_revision=view.revision)

    def request(self, text: str) -> dict:
        return {
            "provider": "fake",
            "messages": [
                {"role": "system", "content": "system"},
                {"role": "user", "content": '{"current_message":{"id":"m1","from":"user:1","to":"c1","kind":"user","content":"' + text + '"}}'},
            ],
        }

    @covers(
        {"id": "morphing:d8773f1c384e", "description": "An inference request becomes the canonical response decided by the first matching scripted rule."},
        {"id": "invariants:87a010de9e9d", "description": "The first rule whose conditions all hold is selected."},
        {"id": "invariants:75ec1e113fde", "description": "Every request is recorded in llm_calls before the answer is returned."},
        {"id": "invariants:9999dc96c0f9", "description": "The answer carries the decided output unchanged in response.output.content."},
        {"id": "success:78776c11cb67", "description": "The response conforms to /root/llm/schema/response."},
    )
    async def test_first_matching_rule_is_recorded_and_returned(self) -> None:
        result = await self.call({"request": self.request("hello world")})
        self.assertEqual(result["response"]["output"]["content"], {"answer": "first"})
        log = (await self.matter("llm_calls"))["calls"]
        self.assertEqual((len(log), log[0]["rule_index"], log[0]["message_id"]), (1, 0, "m1"))

    @covers(
        {"id": "invariants:881972f56d47", "description": "No applicable rule is an error: the fake never improvises an answer."},
        {"id": "failure:581b70dd2f88", "description": "No rule matches the request."},
    )
    async def test_no_matching_rule_fails_after_recording(self) -> None:
        view = await self.port.matter_read("llm_script")
        await self.port.matter_write("llm_script", content={"rules": []}, expected_revision=view.revision)
        response = await self.response({"request": self.request("unmatched")})
        self.assertEqual(response["status"], "error")
        self.assertEqual(len((await self.matter("llm_calls"))["calls"]), 1)

    @covers({"id": "failure:a83dcb0d410a", "description": "The script matter is missing or invalid."})
    async def test_invalid_script_fails(self) -> None:
        view = await self.port.matter_read("llm_script")
        await self.port.matter_write("llm_script", content={}, expected_revision=view.revision)
        self.assertEqual((await self.response({"request": self.request("hello")}))["status"], "error")

    @covers({"id": "failure:1d4ebbacb806", "description": "The selected rule asks for an error."})
    async def test_rule_error_is_returned(self) -> None:
        view = await self.port.matter_read("llm_script")
        await self.port.matter_write("llm_script", content={"rules": [{"when": {}, "then": {"error": "scripted"}}]}, expected_revision=view.revision)
        response = await self.response({"request": self.request("hello")})
        self.assertEqual(response["status"], "error")
        self.assertIn("scripted", response["error"]["message"])


class InferRecordedContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/infer.recorded"

    async def before_launch(self) -> None:
        self.forwarded = []

        async def provider(_port, params):
            self.forwarded.append(params)
            return {"response": {"output": {"format": "text", "content": "answer"}, "usage": {"total_tokens": 3}, "finish_reason": "stop"}}

        self.engine.substitute("/root/llm/infer", provider)

    @covers(
        {"id": "morphing:d9b5395aa95d", "description": "A canonical request becomes the real provider answer, and the exchange becomes an entry of real_calls."},
        {"id": "invariants:ddee217d4857", "description": "The answer returned is exactly the one of the real provider; recording never alters it."},
        {"id": "invariants:5ed61bc3c2e2", "description": "The request is recorded as forwarded, with provider replaced by the upstream provider and upstream_provider removed from its parameters."},
        {"id": "success:ef522488b0cc", "description": "The answer is returned and one entry (request, response, usage, elapsed time or error) is appended to real_calls."},
    )
    async def test_forwards_records_and_returns_provider_answer_unchanged(self) -> None:
        request = {"provider": "recorded", "parameters": {"upstream_provider": "openai", "temperature": 0}, "requirements": {}}
        result = await self.call({"request": request})
        self.assertEqual(result["response"]["output"]["content"], "answer")
        forwarded = self.forwarded[0]["request"]
        self.assertEqual(forwarded["provider"], "openai")
        self.assertEqual(forwarded["parameters"], {"temperature": 0})
        entry = (await self.matter("real_calls"))["calls"][0]
        self.assertEqual((entry["request"], entry["response"]), (forwarded, result["response"]))

    @covers({"id": "invariants:6ac7aeb0eab7", "description": "A provider failure is recorded then re-raised."})
    async def test_provider_failure_is_recorded_and_reraised(self) -> None:
        async def failing(_port, _params):
            raise FakeEngineError("provider", "provider failed")

        self.engine.substitute("/root/llm/infer", failing)
        response = await self.response({"request": {"parameters": {"upstream_provider": "openai"}, "requirements": {}}})
        self.assertEqual(response["status"], "error")
        entry = (await self.matter("real_calls"))["calls"][0]
        self.assertIn("provider failed", entry["error"])


class WeatherFetchContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/weather.fetch"

    @covers(
        {"id": "morphing:678faac26ef9", "description": "A city name becomes the weather observed there now."},
        {"id": "invariants:1054a11813ae", "description": "The data comes from a real HTTP request to the open-meteo service: it is not deterministic."},
        {"id": "success:fe486441ac8e", "description": "The response carries the city, the observation time and the four measures."},
    )
    async def test_known_city_is_observed_from_the_real_service(self) -> None:
        result = await self.call({"city": "Paris"})
        self.assertEqual(result["city"], "paris")
        self.assertIsInstance(result["observed_at"], str)
        for key in ("temperature_c", "feels_like_c", "precipitation_mm", "wind_kmh"):
            self.assertIsInstance(result[key], (int, float))
        call = (await self.matter("tool_calls"))["calls"][0]
        self.assertEqual((call["tool"], call["state"]), ("weather.fetch", "done"))

    @covers(
        {"id": "invariants:aeafd1fbf4e3", "description": "An unknown city fails instead of returning a guess."},
        {"id": "failure:a051dbaf9e30", "description": "city missing or not known."},
    )
    async def test_missing_and_unknown_city_fail_without_guessing(self) -> None:
        for params in ({}, {"city": "atlantis"}):
            with self.subTest(params=params):
                self.assertEqual((await self.response(params))["status"], "error")


class WeatherFetchUnavailableContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/weather.fetch"
    WRAPPER_ENV = {
        "HTTPS_PROXY": "http://127.0.0.1:1",
        "https_proxy": "http://127.0.0.1:1",
        "NO_PROXY": "127.0.0.1,localhost",
        "no_proxy": "127.0.0.1,localhost",
    }

    @covers({"id": "failure:574a648ce3f1", "description": "The weather service is unreachable or does not answer within 10 seconds."})
    async def test_network_failure_is_explicit_and_recorded(self) -> None:
        response = await self.response({"city": "paris"})
        self.assertEqual(response["status"], "error")
        self.assertIn("weather service unreachable", response["error"]["message"])
        call = (await self.matter("tool_calls"))["calls"][0]
        self.assertEqual((call["tool"], call["state"]), ("weather.fetch", "failed"))


class WorldGetCustomerContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/world.get_customer"

    @covers(
        {"id": "morphing:7e7cb264d017", "description": "A customer identifier becomes the customer record held by the shop."},
        {"id": "invariants:f669c30da197", "description": "The lookup is case-insensitive on the identifier."},
        {"id": "success:f5dadfafc524", "description": "The response carries the customer with name, tier, email and open_orders."},
    )
    async def test_case_insensitive_customer_lookup(self) -> None:
        customer = (await self.call({"customer_id": "c1"}))["customer"]
        self.assertEqual((customer["customer_id"], customer["tier"], customer["open_orders"]), ("C1", "gold", ["A100", "A300"]))

    @covers(
        {"id": "invariants:57cdffda501f", "description": "An unknown identifier fails with a not-found error."},
        {"id": "failure:65b6123833cc", "description": "invalid (customer_id missing): reason missing_customer_id."},
        {"id": "failure:167817c23625", "description": "not_found (no such customer): reason customer_not_found, the message names the customer: a business answer, never a failure of the capacity."},
    )
    async def test_missing_and_unknown_customer_have_distinct_errors(self) -> None:
        missing = await self.response({})
        unknown = await self.response({"customer_id": "C404"})
        self.assertEqual((missing["error"]["code"], missing["error"]["details"]["reason"]), ("invalid", "missing_customer_id"))
        self.assertEqual((unknown["error"]["code"], unknown["error"]["details"]["reason"]), ("not_found", "customer_not_found"))
        self.assertIn("C404", unknown["error"]["message"])


class WorldGetInventoryContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/world.get_inventory"

    @covers(
        {"id": "morphing:0a53c9f307fb", "description": "A SKU becomes a stock level when the inventory backend answers."},
        {"id": "invariants:17514a1e4c60", "description": "In the test world the backend always answers with a service-unavailable error: this tool exists to exercise error handling."},
        {"id": "success:cc1be1eac7b9", "description": "Never succeeds in the test world."},
        {"id": "failure:e9e0de7a9852", "description": "Always fails with an inventory service unavailable (HTTP 503) error."},
    )
    async def test_inventory_backend_is_explicitly_unavailable_and_never_fabricates_stock(self) -> None:
        response = await self.response({"sku": "KB-77"})
        self.assertEqual(response["status"], "error")
        self.assertIn("HTTP 503", response["error"]["message"])
        self.assertNotIn("payload", response)
        call = (await self.matter("tool_calls"))["calls"][0]
        self.assertEqual((call["tool"], call["state"]), ("world.get_inventory", "done"))


class WorldGetOrderContract(ConfiguredTestToolsContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/scenarios/world.get_order"

    @covers(
        {"id": "morphing:386980285ee8", "description": "An order identifier becomes the order record held by the shop."},
        {"id": "invariants:f669c30da197", "description": "The lookup is case-insensitive on the identifier."},
        {"id": "success:cc59fedfb624", "description": "The response carries the order with status, carrier, items and total_eur, and eta or delivered_on when applicable."},
    )
    async def test_case_insensitive_order_lookup(self) -> None:
        order = (await self.call({"order_id": "a100"}))["order"]
        self.assertEqual((order["order_id"], order["status"], order["carrier"], order["total_eur"]), ("A100", "shipped", "ColisExpress", 129.0))

    @covers(
        {"id": "invariants:b60465d7a383", "description": "An unknown identifier fails with a not-found error instead of returning an empty record."},
        {"id": "failure:1baef2a9b4e3", "description": "invalid (order_id missing): reason missing_order_id."},
        {"id": "failure:6706cb7f5ae7", "description": "not_found (no such order): reason order_not_found, the message names the order: a business answer, never a failure of the capacity."},
    )
    async def test_missing_and_unknown_order_have_distinct_errors(self) -> None:
        missing = await self.response({})
        unknown = await self.response({"order_id": "A404"})
        self.assertEqual((missing["error"]["code"], missing["error"]["details"]["reason"]), ("invalid", "missing_order_id"))
        self.assertEqual((unknown["error"]["code"], unknown["error"]["details"]["reason"]), ("not_found", "order_not_found"))
        self.assertIn("A404", unknown["error"]["message"])


if __name__ == "__main__":
    unittest.main()
