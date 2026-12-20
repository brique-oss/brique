from __future__ import annotations

from typing import Any

from capacity_validate import build_validator


def build_bindings(runtime) -> dict[str, Any]:
    return {
        "capacities": {("", "capacity.validate"): build_validator(runtime)},
        "matters": {},
        "shutdown": [],
    }
