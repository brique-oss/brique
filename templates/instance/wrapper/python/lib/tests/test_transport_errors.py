# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio
import errno
import socket
import unittest

from wrapper.transport import TransportClient


class TransportErrorsTest(unittest.TestCase):
    """A refused connection is known by the kind of the error, not by its words (review X3-10)."""

    def test_a_refused_connection_is_known_by_its_kind(self) -> None:
        listener = socket.socket()
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
        listener.close()

        async def dial() -> Exception:
            try:
                await asyncio.open_connection("127.0.0.1", port)
            except Exception as exc:  # noqa: BLE001 - the error itself is what is checked
                return exc
            raise AssertionError("the closed port accepted a connection")

        refused = asyncio.run(dial())
        self.assertTrue(TransportClient._is_connection_refused(refused), refused)
        self.assertTrue(TransportClient._is_connection_refused(OSError(errno.ECONNREFUSED, "x")))
        self.assertFalse(TransportClient._is_connection_refused(RuntimeError("Connect call failed: connection refused")))


if __name__ == "__main__":
    unittest.main()
