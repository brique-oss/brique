# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import os
import json
import time
import traceback
from pathlib import Path

UNEXPECTED_ERRORS_MAX_BYTES = 1 << 20


def record_unexpected(name: str, exc: BaseException) -> None:
    """The detail of an unexpected failure goes to a file of the wrapper's working directory: the process error stream may be discarded."""
    try:
        path = Path(os.environ.get("BRIQUE_WORKDIR") or ".") / "unexpected_errors.jsonl"
        line = {"at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "capacity": name, "type": type(exc).__name__,
                "error": str(exc), "traceback": traceback.format_exc()}
        # Bounded like the wrapper log (Wrapper.md §14): 1 MiB, one previous file kept.
        if path.exists() and path.stat().st_size >= UNEXPECTED_ERRORS_MAX_BYTES:
            os.replace(path, str(path) + ".1")
        with path.open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(line, ensure_ascii=False) + "\n")
    except Exception:
        pass


def typed(capacity, runtime):
    """Bind a capacity so that its expected errors reach the caller as typed errors.

    An AgenticError carries the code, the reason and the details the caller maps back to the most
    specific error (substrate.errors.from_engine_error). Any other exception stays unexpected: the
    wrapper library answers it with a generic failure and an error_id, and keeps the detail in its log.
    """
    from substrate.errors import AgenticError
    from wrapper.calls import CapacityCallError

    async def run(params):
        try:
            return await capacity(runtime, params)
        except AgenticError as err:
            raise CapacityCallError(err.code, err.message, {**err.details, "reason": err.reason}) from err
        except CapacityCallError:
            raise
        except Exception as exc:
            record_unexpected(getattr(capacity, "__name__", "capacity"), exc)
            raise

    return run
