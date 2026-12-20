# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import functools

UNEXPECTED_ERRORS_MAX_BYTES = 1 << 20


def recorded(capacity):
    """An unexpected (untyped) failure reaches the caller as the generic one of the wrapper library, internal /
    wrapper_capacity_failed, with an error_id; its real text is kept under the same error_id in the working directory
    of the wrapper (the process output of the llm context is not kept). A typed error is the caller's answer and is not
    written (decision C of review K-05). Same rule as the Rust core."""
    import json, os, time, traceback
    from wrapper.errors import CapacityCallError
    from wrapper.transit import TransitError
    from wrapper.util import new_id

    @functools.wraps(capacity)
    async def run(runtime, params):
        try:
            return await capacity(runtime, params)
        except (CapacityCallError, TransitError):
            raise
        except Exception as exc:
            error_id = new_id()
            try:
                line = {"at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "error_id": error_id,
                        "capacity": getattr(capacity, "__name__", "capacity"), "type": type(exc).__name__,
                        "error": str(exc)[:2000], "traceback": traceback.format_exc()[-1500:]}
                path = os.path.join(os.environ.get("BRIQUE_WORKDIR") or ".", "unexpected_errors.jsonl")
                # Bounded like the wrapper log (Wrapper.md §14): 1 MiB, one previous file kept.
                if os.path.exists(path) and os.path.getsize(path) >= UNEXPECTED_ERRORS_MAX_BYTES:
                    os.replace(path, path + ".1")
                with open(path, "a", encoding="utf-8") as handle:
                    handle.write(json.dumps(line, ensure_ascii=False) + "\n")
            except Exception:
                pass
            raise CapacityCallError("internal", "wrapper capacity failed",
                                    {"reason": "wrapper_capacity_failed", "error_id": error_id}) from None
    return run
