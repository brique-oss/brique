# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""A Matter lease goes straight to the engine, never through a proxy of the environment: its URL carries a one-shot token
(Wrapper.md section 14.1, vector V13)."""

import http.server
import os
import threading
import unittest
from unittest import mock

from wrapper import matter_client
from wrapper.transit_matter import TransientMatterClient


class _Engine(http.server.BaseHTTPRequestHandler):
    def do_GET(self) -> None:
        body = b"hello"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_PUT(self) -> None:
        self.rfile.read(int(self.headers.get("Content-Length", "0")))
        body = b"{}"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args) -> None:
        pass


class _Proxy(http.server.BaseHTTPRequestHandler):
    seen: list = []

    def _refuse(self) -> None:
        _Proxy.seen.append(self.path)
        self.rfile.read(int(self.headers.get("Content-Length", "0") or "0"))
        self.send_response(502)
        self.send_header("Content-Length", "0")
        self.end_headers()

    do_GET = do_PUT = do_CONNECT = _refuse

    def log_message(self, *args) -> None:
        pass


def _serve(handler):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


class LeaseProxyTests(unittest.TestCase):
    def setUp(self) -> None:
        _Proxy.seen = []
        self.engine, self.proxy = _serve(_Engine), _serve(_Proxy)
        proxy = f"http://127.0.0.1:{self.proxy.server_address[1]}"
        names = ("http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY")
        cleared = {name: "" for name in ("no_proxy", "NO_PROXY")}
        self.env = mock.patch.dict(os.environ, {**{name: proxy for name in names}, **cleared})
        self.env.start()
        self.base = f"http://127.0.0.1:{self.engine.server_address[1]}"

    def tearDown(self) -> None:
        self.env.stop()
        for server in (self.engine, self.proxy):
            server.shutdown()
            server.server_close()

    def test_a_read_lease_goes_straight_to_the_engine(self) -> None:
        self.assertEqual(matter_client._http_get(self.base + "/lease?tok=one-shot", 5), "hello")
        matter_client._http_put(self.base + "/lease?tok=one-shot", b"line\n", 5)
        self.assertEqual(_Proxy.seen, [])

    def test_a_transient_matter_lease_goes_straight_to_the_engine(self) -> None:
        handle = {"base_url": self.base, "path": "/lease", "tok": "one-shot"}
        self.assertEqual(TransientMatterClient._http_get(handle, 5), b"hello")
        self.assertEqual(TransientMatterClient._http_put(handle, b"data"), {})
        self.assertEqual(_Proxy.seen, [])


if __name__ == "__main__":
    unittest.main()
