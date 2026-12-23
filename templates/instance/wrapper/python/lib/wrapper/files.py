"""Atomic JSON file replacement for wrapper capacities."""

from __future__ import annotations

import json
import os
import tempfile
import time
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
        replace_retrying(temporary, path)
    except BaseException:
        try:
            os.unlink(temporary)
        except OSError:
            pass
        raise
    _sync_directory(directory)


# The waits between attempts to replace a file another process holds open. On Windows a file being read (by the engine,
# an editor, an antivirus) cannot be replaced until it is closed: the replacement is retried for about two seconds, as
# the engine and every runtime do.
REPLACE_DELAYS_S = (0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.4, 0.6, 0.8)


def _held_open(error: OSError) -> bool:
    return os.name == "nt" and getattr(error, "winerror", None) in (5, 32, 33)


def replace_retrying(source, target, replace=os.replace, held=_held_open, sleep=time.sleep) -> None:
    """os.replace, retried while the target is held open by another process (Windows)."""
    for delay in REPLACE_DELAYS_S:
        try:
            replace(source, target)
            return
        except OSError as error:
            if not held(error):
                raise
        sleep(delay)
    replace(source, target)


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
