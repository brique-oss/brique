from __future__ import annotations

import functools
import importlib.util
from pathlib import Path
from typing import Any

THIS_DIR = Path(__file__).resolve().parent

# The selected connection determines the BriqueSec key supplied to the wrapper at launch.


def _load(rel_path: str, symbol: str):
    p = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(p.stem, p)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return getattr(module, symbol)


infer_provider = _load("provider_sdk.py", "infer")
tokens_count = _load("tokens_count.py", "tokens_count")
infer_configured = _load("model_configuration.py", "infer_configured")
infer_resolve = _load("model_configuration.py", "select")


def recorded(capacity):
    """An unexpected failure reaches the caller as a generic one: its real reason is kept in the working directory of the wrapper."""
    import json, os, time, traceback

    @functools.wraps(capacity)
    async def run(runtime, params):
        try:
            return await capacity(runtime, params)
        except Exception as exc:
            try:
                line = {"at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "capacity": getattr(capacity, "__name__", "capacity"),
                        "type": type(exc).__name__, "error": str(exc)[:2000], "traceback": traceback.format_exc()[-1500:]}
                with open(os.path.join(os.environ.get("BRIQUE_WORKDIR") or ".", "unexpected_errors.jsonl"), "a", encoding="utf-8") as handle:
                    handle.write(json.dumps(line, ensure_ascii=False) + "\n")
            except Exception:
                pass
            raise
    return run


def build_bindings(runtime) -> dict[str, Any]:
    bind = lambda capacity, rt: functools.partial(recorded(capacity), rt)        # noqa: E731  each capacity receives the runtime first
    return {
        "capacities": {
            ("", "infer.request"): bind(infer_provider, runtime),
            ("", "tokens.count"): bind(tokens_count, runtime),
            ("", "infer.configured"): bind(infer_configured, runtime),
            ("", "infer.resolve"): bind(infer_resolve, runtime),
        },
        "matters": {},
        "shutdown": [],
    }
