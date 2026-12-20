# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The transport to a provider, as code/llm_core_rust/provider_sdk.rs (its tests transport_*):
- a provider that cannot be reached is provider_unreachable, whatever the SDK says (X4-13);
- a proxy given to the wrapper (run.inherit_env) is followed by every protocol (X4-14)."""
import asyncio
import http.server
import os
import socket
import sys
import threading
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
for path in (os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")),
             os.path.normpath(os.path.join(HERE, ".."))):
    if path not in sys.path:
        sys.path.insert(0, path)

import provider_sdk  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402

BODIES = {
    "anthropic": {"model": "m", "messages": [{"role": "user", "content": "hi"}], "max_tokens": 8},
    "openai-responses": {"model": "m", "input": "hi", "max_output_tokens": 16},
    "openai-chat": {"model": "m", "messages": [{"role": "user", "content": "hi"}], "max_tokens": 8},
}
PROTOCOLS = tuple(BODIES)


def _closed_port():
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


class _Proxy(http.server.BaseHTTPRequestHandler):
    seen = []

    def _answer(self):
        _Proxy.seen.append(self.path)
        self.rfile.read(int(self.headers.get("Content-Length", "0") or "0"))
        body = b'{"error": {"message": "proxy says no"}}'
        self.send_response(403)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    do_GET = do_POST = do_CONNECT = _answer

    def log_message(self, *args):
        pass


@unittest.skipUnless(all(__import__("importlib").util.find_spec(m) for m in ("litellm", "openai")), "the instance venv")
class ProviderTransport(unittest.TestCase):
    def invoke(self, protocol, endpoint):
        with self.assertRaises(CapacityCallError) as raised:
            asyncio.run(provider_sdk._invoke(protocol, endpoint, None, dict(BODIES[protocol])))
        return raised.exception

    def test_a_provider_that_refuses_the_connection_is_unreachable(self):
        endpoint = f"http://127.0.0.1:{_closed_port()}/v1"
        for protocol in PROTOCOLS:
            with self.subTest(protocol=protocol), mock.patch.object(provider_sdk, "delay_s", lambda *_: 0):
                error = self.invoke(protocol, endpoint)
                self.assertEqual((error.code, error.details), ("inference", {"reason": "provider_unreachable"}))

    def test_a_proxy_given_to_the_wrapper_is_followed(self):
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Proxy)
        server.daemon_threads = True
        threading.Thread(target=server.serve_forever, daemon=True).start()
        proxy = f"http://127.0.0.1:{server.server_address[1]}"
        names = ("http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY")
        try:
            for protocol in PROTOCOLS:
                _Proxy.seen = []
                with self.subTest(protocol=protocol), \
                        mock.patch.dict(os.environ, {**{name: proxy for name in names}, "no_proxy": "", "NO_PROXY": ""}):
                    error = self.invoke(protocol, "http://provider.invalid/v1")
                    self.assertTrue(_Proxy.seen, "the request did not go through the proxy")
                    self.assertEqual(error.details.get("status"), 403)
        finally:
            server.shutdown()
            server.server_close()


if __name__ == "__main__":
    unittest.main()
