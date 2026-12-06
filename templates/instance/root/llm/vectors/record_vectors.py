"""Records what the Python implementation of the LLM wrapper produces for the inputs of llm_adapters.json.

The corpus is shared by the two implementations of the LLM capacities (code/llm_core_python, code/llm_core_rust): each runs every case in
its own test suite and must give exactly the recorded answer, the key order of an object included (it is the JSON text a provider
receives). The inputs are the corpus; the expectations are what Python produces. After a deliberate change of the Python adapters, run

    <instance venv>/bin/python root/llm/vectors/record_vectors.py

review the diff of llm_adapters.json, then make the Rust implementation agree (cargo test in code/llm_core_rust).

An error is part of the behavior: a typed error (CapacityCallError) is recorded with its code, message and details, as the caller
receives it; any other error is a generic failure for the caller, recorded with its message (null when the text is Python's own, such
as a JSON decoding error, which the other implementation cannot reproduce word for word).
"""
from __future__ import annotations

import asyncio
import copy
import importlib.util
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
CORPUS = os.path.join(HERE, "llm_adapters.json")
LLM_DIR = os.path.normpath(os.path.join(HERE, "..", "code", "llm_core_python"))
WRAPPER_LIB = os.path.normpath(os.path.join(HERE, "..", "..", "..", "wrapper", "python", "lib"))
for path in (WRAPPER_LIB, LLM_DIR):
    if path not in sys.path:
        sys.path.insert(0, path)

from wrapper.calls import CapacityCallError  # noqa: E402


def module(name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(LLM_DIR, f"{name}.py"))
    loaded = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(loaded)
    return loaded


ADAPTERS = {
    "anthropic": module("anthropic_messages"),
    "openai": module("openai_responses"),
    "mistral": module("chat_completions"),
    "scaleway": module("chat_completions"),
}
TOKENS = module("tokens_count")
RETRY = module("retry")


def outcome(function, *args):
    try:
        return {"ok": function(*copy.deepcopy(args))}
    except CapacityCallError as exc:
        return {"error": {"kind": "typed", "code": exc.code, "message": str(exc), "details": exc.details}}
    except Exception as exc:              # a generic failure for the caller
        own = type(exc).__name__ == "ValueError"
        return {"error": {"kind": "failure", "message": str(exc) if own else None}}


def token_count_body(request):
    request = copy.deepcopy(request)
    request.setdefault("parameters", {}).setdefault("max_output_tokens", 1)
    return TOKENS._body_of(ADAPTERS["anthropic"]._adapt_request(request))


class Answer:
    def __init__(self, status, headers):
        self.status_code, self.headers = status, headers


def run_retry(case):
    answers, posts, waits = list(case["answers"]), [0], []

    class Client:
        async def post(self, url, headers=None, json=None):
            posts[0] += 1
            answer = answers.pop(0)
            if answer == "connect_error":
                raise RETRY.httpx.ConnectError("connection failed")
            return Answer(answer, case.get("headers") or {})

    async def sleep(seconds):
        waits.append(seconds)

    async def go():
        try:
            response = await RETRY.post_with_retry(Client(), "http://provider.test", headers={}, json={}, attempts=case["attempts"], sleep=sleep)
            return {"status": response.status_code, "posts": posts[0], "waits": waits}
        except RETRY.httpx.TransportError:
            return {"raised": "transport", "posts": posts[0], "waits": waits}

    return asyncio.run(go())


def record():
    with open(CORPUS, encoding="utf-8") as handle:
        corpus = json.load(handle)
    for case in corpus["adapt"]:
        case["expect"] = outcome(ADAPTERS[case["provider"]]._adapt_request, case["request"])
    for case in corpus["normalize"]:
        case["expect"] = outcome(ADAPTERS[case["provider"]]._normalize_response, case["response"], case["duration_ms"], case["format"],
                                 *([case["native_tools"]] if case["provider"] == "anthropic" else ([case["provider"]] if case["provider"] in ("mistral", "scaleway") else [])))
    for case in corpus["token_count_body"]:
        case["expect"] = outcome(token_count_body, case["request"])
    for case in corpus["uses_native_tools"]:
        case["expect"] = module("native_tools").uses_native_tools(case["request"])
    for case in corpus["retry_delay"]:
        case["expect"] = RETRY.delay_s(case["attempt"], case["retry_after"])
    for case in corpus["retry"]:
        case["expect"] = run_retry(case)
    corpus["retriable_status"] = sorted(RETRY.RETRIABLE_STATUS)
    with open(CORPUS, "w", encoding="utf-8") as handle:
        json.dump(corpus, handle, ensure_ascii=False, indent=1)
        handle.write("\n")


if __name__ == "__main__":
    record()
