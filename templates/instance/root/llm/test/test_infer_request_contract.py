from __future__ import annotations

import asyncio
import hashlib
import json
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[2]
CONFIGURATION = {
    "default_provider": "anthropic",
    "default_level": "fast",
    "providers": {
        "anthropic": {
            "levels": {
                "fast": {"model": "claude-haiku-test", "effort": "low"},
                "deep": {"model": "claude-deep-test", "effort": "high"},
            }
        }
    },
}

if __package__:
    from ._llm_contract_support import LlmContract, CONFIGURATION
else:
    from _llm_contract_support import LlmContract, CONFIGURATION


class InferRequestContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.request"

    @covers(
        {"id": "invariants:1f6ebfd7ce7d", "description": "Use the connection loaded at wrapper startup."},
        {"id": "failure:e4b7a94a175a", "description": "A missing connection, missing key or rejected provider request produces an explicit refusal."},
    )
    async def test_missing_startup_connection_is_explicit(self):
        response = await self.response({"provider": "anthropic", "request": {"provider": "anthropic", "model": "claude-haiku-test", "messages": []}})
        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["code"], "configuration")
        self.assertEqual(response["error"]["details"]["reason"], "missing_connection")


class InferRequestProviderContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.request"

    async def configure_experiment(self):
        self.requests = []
        self.status = 200
        self.statuses = []
        self.answer = None

        async def connected(reader, writer):
            head = await reader.readuntil(b"\r\n\r\n")
            lines = head.decode("ascii").split("\r\n")
            method, path, _ = lines[0].split(" ", 2)
            headers = {}
            for line in lines[1:]:
                if ":" in line:
                    key, value = line.split(":", 1)
                    headers[key.lower()] = value.strip()
            body = json.loads(await reader.readexactly(int(headers.get("content-length", "0"))))
            self.requests.append({"method": method, "path": path, "headers": headers, "body": body})
            answer = {"id": "msg_1", "type": "message", "role": "assistant", "model": body["model"],
                      "content": [{"type": "thinking", "thinking": "considered", "signature": "sig"},
                                  {"type": "text", "text": "done"}],
                      "stop_reason": "end_turn", "usage": {"input_tokens": 5, "output_tokens": 2}}
            if self.answer is not None:
                answer = self.answer
            status = self.statuses.pop(0) if self.statuses else self.status
            if status != 200:
                answer = {"type": "error", "error": {"type": "invalid_request_error", "message": self.provider_message}}
            payload = json.dumps(answer).encode()
            writer.write(f"HTTP/1.1 {status} {'OK' if status == 200 else 'Bad Request'}\r\nRetry-After: 0\r\nContent-Type: application/json\r\nContent-Length: {len(payload)}\r\nConnection: close\r\n\r\n".encode() + payload)
            await writer.drain()
            writer.close()
            await writer.wait_closed()

        self.server = await asyncio.start_server(connected, "127.0.0.1", 0)
        port = self.server.sockets[0].getsockname()[1]
        base_url = f"http://127.0.0.1:{port}"
        configured = json.loads(json.dumps(CONFIGURATION))
        configured["providers"]["anthropic"]["connection"] = {
            "protocol": "anthropic", "base_url": base_url, "authentication": "api_key",
        }
        for provider, protocol in (("responses-test", "openai-responses"), ("chat-test", "openai-chat")):
            configured["providers"][provider] = {
                "connection": {"protocol": protocol, "base_url": base_url, "authentication": "none"},
            }
        view = await self.port.matter_read("model_configuration", context="/root/llm")
        await self.port.matter_write("model_configuration", content=configured, expected_revision=view.revision, context="/root/llm")
        digest = hashlib.sha256(f"anthropic\nanthropic\n{base_url}".encode()).digest()[:24].hex()
        self.secret_name = f"llm-{digest}"
        self.previous_secrets = os.environ.get("BRIQUE_WRAPPER_SECRETS")
        os.environ["BRIQUE_WRAPPER_SECRETS"] = json.dumps({self.secret_name: "contract-secret"})

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            if self.previous_secrets is None:
                os.environ.pop("BRIQUE_WRAPPER_SECRETS", None)
            else:
                os.environ["BRIQUE_WRAPPER_SECRETS"] = self.previous_secrets
            self.server.close()
            await self.server.wait_closed()

    @staticmethod
    def request():
        return {"provider": "anthropic", "model": "claude-haiku-test",
                "messages": [{"role": "system", "content": "stable", "cache": True}, {"role": "user", "content": "hello"}],
                "requirements": {"reasoning": "low"}, "parameters": {"max_output_tokens": 77, "temperature": 0.3},
                "output": {"format": "text"},
                "tools": [{"name": "lookup", "description": "Find it", "input_schema": {"type": "object", "properties": {}}}],
                "tool_choice": "auto"}

    @covers(
        {"id": "morphing:2b3d62f8d48e", "description": "A canonical request and a provider identifier become a normalized inference response."},
        {"id": "invariants:cc1b3f5a18ed", "description": "The SDK adapts generation options for the resolved model. The configured protocol determines the request endpoint."},
        {"id": "invariants:6c6ca28d9e9a", "description": "Deliver a credential only to the base URL and protocol it was authorized for."},
        {"id": "invariants:7e5589f9b2af", "description": "Preserve requested tools, output format and output limit. Preserve native continuation blocks in the provider's order."},
        {"id": "invariants:5f97b9e84503", "description": "Keep requests and responses transient."},
    )
    async def test_configured_protocol_adapts_and_normalizes_one_transient_request(self):
        self.engine.observations.clear()
        before = self.engine.snapshot()
        result = await self.call({"provider": "anthropic", "request": self.request()})
        self.assertEqual(result["response"]["output"]["content"], "done")
        assistant = result["response"]["output"]["assistant_content"]
        self.assertEqual([block["type"] for block in assistant], ["provider_block", "text"])
        self.assertEqual(assistant[0]["provider"], "anthropic")
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(len(self.requests), 1)
        request = self.requests[0]
        self.assertEqual((request["method"], request["path"]), ("POST", "/messages"))
        self.assertEqual(request["headers"]["x-api-key"], "contract-secret")
        self.assertEqual(request["body"]["max_tokens"], 77)
        self.assertEqual(request["body"]["temperature"], 0.3)
        self.assertEqual(request["body"]["tools"][0]["name"], "lookup")
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "invariants:cc1b3f5a18ed", "description": "The SDK adapts generation options for the resolved model. The configured protocol determines the request endpoint."},
        {"id": "invariants:6c6ca28d9e9a", "description": "Deliver a credential only to the base URL and protocol it was authorized for."},
        {"id": "invariants:7e5589f9b2af", "description": "Preserve requested tools, output format and output limit. Preserve native continuation blocks in the provider's order."},
    )
    async def test_responses_round_trip_preserves_reasoning_and_tool_results(self):
        request = self.request()
        request.update(provider="responses-test", model="o3", output={"format": "json_schema", "schema": {
            "type": "object", "properties": {"ok": {"type": "boolean"}}, "required": ["ok"], "additionalProperties": False,
        }})
        request["parameters"] = {"max_output_tokens": 128, "temperature": 0.3}
        self.answer = {"id": "resp_test", "object": "response", "model": "o3", "created_at": 123,
                       "status": "completed", "output": [
                           {"type": "reasoning", "id": "rs_test", "encrypted_content": "sealed", "summary": []},
                           {"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "lookup", "arguments": "{}"},
                       ], "usage": {"input_tokens": 7, "output_tokens": 3, "total_tokens": 10,
                                    "input_tokens_details": {"cached_tokens": 2}}}
        result = await self.call({"provider": "responses-test", "request": request})
        response = result["response"]
        blocks = response["output"]["assistant_content"]
        self.assertEqual([b["type"] for b in blocks], ["provider_block", "tool_call"])
        self.assertEqual(response["usage"]["cached_input_tokens"], 2)
        first = self.requests[0]
        self.assertEqual(first["path"], "/responses")
        self.assertNotIn("authorization", first["headers"])
        self.assertNotIn("x-api-key", first["headers"])
        self.assertEqual(first["body"]["max_output_tokens"], 128)
        self.assertEqual(first["body"]["reasoning"]["effort"], "low")
        self.assertEqual(first["body"]["text"]["format"]["type"], "json_schema")
        self.assertIn("reasoning.encrypted_content", first["body"]["include"])
        self.assertNotIn("temperature", first["body"])
        request["messages"].extend([
            {"role": "assistant", "content": blocks},
            {"role": "user", "content": [{"type": "tool_result", "call_id": "call_test", "content": "done"}]},
        ])
        self.answer = {**self.answer, "output": [{"type": "message", "id": "msg_test", "role": "assistant",
            "status": "completed", "content": [{"type": "output_text", "text": '{"ok":true}', "annotations": []}]}]}
        result = await self.call({"provider": "responses-test", "request": request})
        self.assertEqual(result["response"]["output"]["content"], {"ok": True})
        history = self.requests[-1]["body"]["input"]
        self.assertTrue(any(item.get("type") == "reasoning" and item.get("encrypted_content") == "sealed" for item in history))
        self.assertTrue(any(item.get("type") == "function_call_output" and item.get("call_id") == "call_test"
                            and item.get("output") == "done" for item in history))

    @covers({"id": "invariants:7e5589f9b2af", "description": "Preserve requested tools, output format and output limit. Preserve native continuation blocks in the provider's order."})
    async def test_anthropic_tool_results_continue_the_original_ordered_blocks(self):
        request = self.request()
        self.answer = {"id": "msg_tools", "type": "message", "role": "assistant", "model": request["model"],
                       "content": [{"type": "thinking", "thinking": "considered", "signature": "sig"},
                                   {"type": "tool_use", "id": "tool_first", "name": "lookup", "input": {}},
                                   {"type": "tool_use", "id": "tool_second", "name": "lookup", "input": {}}],
                       "stop_reason": "tool_use", "usage": {"input_tokens": 5, "output_tokens": 2}}
        first = await self.call({"provider": "anthropic", "request": request})
        blocks = first["response"]["output"]["assistant_content"]
        self.assertEqual([block["type"] for block in blocks], ["provider_block", "tool_call", "tool_call"])
        self.assertEqual([block["id"] for block in blocks[1:]], ["tool_first", "tool_second"])
        request["messages"].extend([
            {"role": "assistant", "content": blocks},
            {"role": "user", "content": [{"type": "tool_result", "call_id": "tool_second", "content": "second"},
                                        {"type": "tool_result", "call_id": "tool_first", "content": "first"}]},
        ])
        self.answer = {**self.answer, "content": [{"type": "text", "text": "finished"}], "stop_reason": "end_turn"}
        second = await self.call({"provider": "anthropic", "request": request})
        self.assertEqual(second["response"]["output"]["content"], "finished")
        messages = self.requests[-1]["body"]["messages"]
        self.assertEqual([b["type"] for b in messages[-2]["content"]], ["thinking", "tool_use", "tool_use"])
        self.assertEqual(messages[-2]["content"][0]["signature"], "sig")
        self.assertEqual([b["id"] for b in messages[-2]["content"][1:]], ["tool_first", "tool_second"])
        self.assertEqual([b["tool_use_id"] for b in messages[-1]["content"]], ["tool_second", "tool_first"])

    @covers({"id": "failure:e4b7a94a175a", "description": "A missing connection, missing key or rejected provider request produces an explicit refusal."})
    async def test_invalid_tool_continuation_does_not_reach_provider(self):
        request = self.request()
        request["messages"].extend([
            {"role": "assistant", "content": [{"type": "tool_call", "id": "pending", "name": "lookup", "arguments": {}}]},
            {"role": "user", "content": [{"type": "tool_result", "call_id": "unknown", "content": "result"}]},
        ])
        response = await self.response({"provider": "anthropic", "request": request})
        self.assertEqual(response["status"], "error")
        self.assertEqual(self.requests, [])

    @covers(
        {"id": "invariants:cc1b3f5a18ed", "description": "The SDK adapts generation options for the resolved model. The configured protocol determines the request endpoint."},
        {"id": "invariants:6c6ca28d9e9a", "description": "Deliver a credential only to the base URL and protocol it was authorized for."},
    )
    async def test_openai_compatible_chat_uses_the_configured_endpoint(self):
        request = self.request()
        request.update(provider="chat-test", model="local-model-high", requirements={})
        self.answer = {"id": "chat_test", "object": "chat.completion", "created": 123, "model": "local-model-high",
                       "choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "local answer"}}]}
        result = await self.call({"provider": "chat-test", "request": request})
        self.assertEqual(result["response"]["output"]["content"], "local answer")
        sent = self.requests[0]
        self.assertEqual(sent["path"], "/chat/completions")
        self.assertNotIn("authorization", sent["headers"])
        self.assertNotIn("x-api-key", sent["headers"])
        self.assertEqual(sent["body"]["model"], "local-model-high")
        self.assertEqual(sent["body"]["temperature"], 0.3)
        self.assertEqual(sent["body"].get("max_tokens", sent["body"].get("max_completion_tokens")), 77)
        self.assertNotIn("reasoning_effort", sent["body"])
        self.assertEqual(sent["body"]["tools"][0]["function"]["name"], "lookup")

    @covers({"id": "morphing:2b3d62f8d48e", "description": "A canonical request and a provider identifier become a normalized inference response."})
    async def test_transient_refusals_are_retried_before_returning_a_response(self):
        self.statuses = [429, 503, 200]
        self.provider_message = "temporarily unavailable"
        result = await self.call({"provider": "anthropic", "request": self.request()})
        self.assertEqual(result["response"]["output"]["content"], "done")
        self.assertEqual(len(self.requests), 3)
        self.assertEqual([item["body"] for item in self.requests], [self.requests[0]["body"]] * 3)

    @covers({"id": "failure:44697d1f2cc4", "description": "A provider refusal is code inference with details.reason (authentication_refused, model_unavailable, rate_limit, provider_refused, provider_unreachable), details.status when the provider answered (a provider that was not reached, by a refused connection, a timeout or a refused URL, is provider_unreachable without status, whatever the SDK says), and its own message in details.provider_message: at most 300 characters, the key and any key-like word masked."})
    async def test_provider_refusal_is_classified_and_diagnostic_is_redacted(self):
        token = "sk-contract-" + "b" * 40
        self.provider_message = f"Rejected contract-secret and {token} " + "detail " * 100
        for status, reason in [(400, "provider_refused"), (401, "authentication_refused"), (404, "model_unavailable"), (429, "rate_limit")]:
            with self.subTest(status=status):
                self.status = status
                response = await self.response({"provider": "anthropic", "request": self.request()})
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "inference"))
                details = response["error"]["details"]
                self.assertEqual((details["reason"], details["status"]), (reason, status))
                message = details["provider_message"]
                self.assertTrue(message.startswith("Rejected "), message)
                self.assertNotIn("contract-secret", message)
                self.assertNotIn(token, message)
                self.assertIn("[redacted]", message)
                self.assertEqual(len(message), 300)
        self.assertFalse((self.wrapper.work / "unexpected_errors.jsonl").exists())

    @covers({"id": "failure:44697d1f2cc4", "description": "A provider refusal is code inference with details.reason (authentication_refused, model_unavailable, rate_limit, provider_refused, provider_unreachable), details.status when the provider answered (a provider that was not reached, by a refused connection, a timeout or a refused URL, is provider_unreachable without status, whatever the SDK says), and its own message in details.provider_message: at most 300 characters, the key and any key-like word masked."})
    async def test_unreachable_provider_has_no_http_status(self):
        self.server.close()
        await self.server.wait_closed()
        response = await self.response({"provider": "anthropic", "request": self.request()})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "inference"))
        self.assertEqual(response["error"]["details"]["reason"], "provider_unreachable")
        self.assertNotIn("status", response["error"]["details"])
        self.assertEqual(self.requests, [])

    @covers({"id": "failure:472159ee0348", "description": "Any other failure is internal / wrapper_capacity_failed with an error_id; its text is kept under the same error_id in unexpected_errors.jsonl in the working directory of the wrapper (1 MiB, one previous file kept)."})
    async def test_untyped_failure_links_error_id_to_rotated_diagnostic(self):
        log = self.wrapper.work / "unexpected_errors.jsonl"
        previous = log.with_name(log.name + ".1")
        previous.write_text("older diagnostic", encoding="utf-8")
        full = "x" * (1 << 20)
        log.write_text(full, encoding="utf-8")
        request = self.request()
        del request["parameters"]["max_output_tokens"]
        response = await self.response({"provider": "anthropic", "request": request})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "internal"))
        details = response["error"]["details"]
        self.assertEqual(details["reason"], "wrapper_capacity_failed")
        self.assertTrue(details["error_id"])
        records = [json.loads(line) for line in log.read_text(encoding="utf-8").splitlines()]
        self.assertEqual(len(records), 1)
        self.assertEqual(records[0]["error_id"], details["error_id"])
        self.assertIn("max_tokens", records[0]["error"])
        self.assertEqual(previous.read_text(encoding="utf-8"), full)
        self.assertEqual(self.requests, [])
