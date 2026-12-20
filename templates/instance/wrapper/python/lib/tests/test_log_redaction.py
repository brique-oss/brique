# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""A failed connection never writes the launch secret: the wrapper URL carries it in /k/<secret>/, and the error, which the
wrapper logs, keeps only the cause (Wrapper.md section 14, vector V12)."""

import asyncio
import socket
import threading
import unittest

from wrapper.transport import TransportClient

SECRET = "v12-launch-secret-0123456789abcdef"


def _closed_port() -> int:
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


class LogRedactionTests(unittest.TestCase):
    def setUp(self) -> None:
        self.rejecting = socket.socket()
        self.rejecting.bind(("127.0.0.1", 0))
        self.rejecting.listen(8)

        def serve() -> None:
            while True:
                try:
                    client, _ = self.rejecting.accept()
                except OSError:
                    return
                with client:
                    client.recv(4096)
                    client.sendall(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")

        threading.Thread(target=serve, daemon=True).start()

    def tearDown(self) -> None:
        self.rejecting.close()

    def test_a_connection_failure_never_carries_the_launch_secret(self) -> None:
        cases = {
            "refused": f"ws://127.0.0.1:{_closed_port()}/k/{SECRET}/ws",
            "handshake refused": f"ws://127.0.0.1:{self.rejecting.getsockname()[1]}/k/{SECRET}/ws",
            "no port": f"ws://engine.invalid/k/{SECRET}/ws",
            "not ws": f"http://127.0.0.1:1/k/{SECRET}/ws",
        }
        for name, url in cases.items():
            with self.subTest(case=name):
                with self.assertRaises(Exception) as raised:
                    asyncio.run(TransportClient(url, connect_attempts=2).connect())
                text = f"{type(raised.exception).__name__}: {raised.exception}"
                self.assertNotIn("/k/", text)
                self.assertNotIn(SECRET, text)


if __name__ == "__main__":
    unittest.main()
