"""Atomic JSON file replacement for wrapper capacities."""

from __future__ import annotations

import json
import os
import tempfile
from typing import Any


def write_json_atomic(path: str | os.PathLike[str], value: Any) -> None:
    """Replace a JSON file atomically.

    The value must be JSON: NaN and infinities are refused (the other runtimes cannot read them back). The file is created
    readable by its owner only (0600, mkstemp), as in every runtime and in the engine; the file and then its directory are
    synced, so the replacement survives a power cut (the directory sync is best effort).
    """
    directory = os.path.dirname(path) or "."
    data = json.dumps(value, ensure_ascii=False, allow_nan=False).encode("utf-8")
    fd, temporary = tempfile.mkstemp(prefix=".brique-write-", dir=directory)
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, path)
    except BaseException:
        try:
            os.unlink(temporary)
        except OSError:
            pass
        raise
    _sync_directory(directory)


def _sync_directory(directory: str) -> None:
    """Flush a directory's entries (a rename) to stable storage, best effort."""
    try:
        handle = os.open(directory, os.O_RDONLY)
    except OSError:
        return
    try:
        os.fsync(handle)
    except OSError:
        pass
    finally:
        os.close(handle)
