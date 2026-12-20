from __future__ import annotations

import functools
import importlib.util
import json
from pathlib import Path
from capacity_errors import recorded
from model_configuration import start_configuration
from typing import Any

THIS_DIR = Path(__file__).resolve().parent

# The selected connection determines the BriqueSec key supplied to the wrapper at launch.


def _load(rel_path: str, symbol: str):
    p = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(p.stem, p)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return getattr(module, symbol)


infer_provider = _load("infer_request.py", "infer")
tokens_count = _load("tokens_count.py", "tokens_count")
infer_configured = _load("infer_configured.py", "infer_configured")
infer_resolve = _load("infer_resolve.py", "select")


def build_bindings(runtime) -> dict[str, Any]:
    capacities = {
        ("", "infer.request"): infer_provider,
        ("", "tokens.count"): tokens_count,
        ("", "infer.configured"): infer_configured,
        ("", "infer.resolve"): infer_resolve,
    }
    selected = {}
    for key, capacity in capacities.items():
        descriptor = runtime.ctx_dir / "capacity" / f"{key[1]}.json"
        try:
            with descriptor.open(encoding="utf-8") as handle:
                wrapper_name = json.load(handle)["brique"].get("wrapper")
        except FileNotFoundError:
            continue
        if wrapper_name == runtime.wrapper_name:
            selected[key] = functools.partial(recorded(capacity), runtime)
    return {
        "capacities": selected,
        "matters": {},
        "startup": [functools.partial(start_configuration, runtime)],
        "shutdown": [],
    }
