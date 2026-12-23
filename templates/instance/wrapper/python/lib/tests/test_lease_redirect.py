# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""A lease is answered by the engine itself: a redirect is refused, never followed, and no error repeats the lease URL,
which carries a one-shot token (as in every runtime)."""

import http.server
import socket
import threading
import unittest

from wrapper import matter_client
from wrapper.transit_matter import TransientMatterClient

TOKEN = "one-shot-lease-token-0123456789"


class _Redirecting(http.server.BaseHTTPRequestHandler):
    followed = 0

    def _answer(self) -> None:
        if self.path.startswith("/elsewhere"):
            type(self).followed += 1
            self.send_response(200)
            self.send_header("Content-Length", "2")
            self.end_headers()
            self.wfile.write(b"{}")
            return
        self.send_response(307)
        self.send_header("Location", "/elsewhere")
        self.send_header("Content-Length", "0")
        self.end_headers()

    do_GET = do_PUT = _answer

    def log_message(self, *args) -> None:
        pass


def _closed_port() -> int:
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


class LeaseRedirectTests(unittest.TestCase):
    def test_a_redirect_is_refused_and_never_followed(self) -> None:
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _Redirecting)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            base = f"http://127.0.0.1:{server.server_address[1]}"
            url = f"{base}/lease?tok={TOKEN}"
            handle = {"base_url": base, "path": "/lease", "tok": TOKEN}
            for what, call in {
                "matter read": lambda: matter_client._http_get(url, 5),
                "matter append": lambda: matter_client._http_put(url, b"line\n", 5),
                "transit download": lambda: TransientMatterClient._http_get(handle, 5),
                "transit upload": lambda: TransientMatterClient._http_put(handle, b"data"),
            }.items():
                with self.subTest(what=what), self.assertRaises(Exception) as raised:
                    call()
                self.assertIn("307", str(raised.exception))
            self.assertEqual(_Redirecting.followed, 0)
        finally:
            server.shutdown()
            server.server_close()

    def test_a_lease_error_never_carries_the_token(self) -> None:
        for name, base in {"refused": f"http://127.0.0.1:{_closed_port()}", "bad host": "http://engine.invalid",
                           "bad URL": "nothttp://engine", "no scheme": "engine"}.items():
            url = f"{base}/lease?tok={TOKEN}"
            handle = {"base_url": base, "path": "/lease", "tok": TOKEN}
            for what, call in {
                "matter read": lambda: matter_client._http_get(url, 5),
                "matter append": lambda: matter_client._http_put(url, b"line\n", 5),
                "transit download": lambda: TransientMatterClient._http_get(handle, 5),
                "transit upload": lambda: TransientMatterClient._http_put(handle, b"data"),
            }.items():
                with self.subTest(case=name, what=what), self.assertRaises(Exception) as raised:
                    call()
                text = f"{type(raised.exception).__name__}: {raised.exception}"
                self.assertNotIn(TOKEN, text)
                self.assertNotIn("/lease", text)


if __name__ == "__main__":
    unittest.main()
