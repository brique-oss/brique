"""Implementation of /root/validation/capacity.validate."""
from __future__ import annotations

import asyncio
import json
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from capacity_validation.coverage import calculate_coverage, contract_guarantees
from capacity_validation.discovery import default_test_pattern, discover
from capacity_validation.environment import bind_real_engine, unbind_real_engine
from capacity_validation.execution import associated_results, run_tests
from capacity_validation.real_port import RuntimePort


def _value(params: Any, name: str, default: Any = None) -> Any:
    return params.get(name, default) if hasattr(params, "get") else default


async def _resolved(params: Any, name: str, default: Any = None) -> Any:
    raw = _value(params, name, default)
    resolver = getattr(params, "value", None)
    if callable(resolver) and isinstance(raw, dict) and any(key in raw for key in ("@file", "@object", "@matter")):
        return await resolver(name)
    return raw


def _target(instance_root: Path, capacity_ref: str) -> tuple[Path, Path, str]:
    parts = [part for part in capacity_ref.split("/") if part]
    if len(parts) < 3 or parts[0] != instance_root.name or not parts[-1]:
        raise ValueError("capacity_ref must be an absolute reference below this Instance root")
    context_dir = instance_root.joinpath(*parts[1:-1])
    descriptor = context_dir / "capacity" / f"{parts[-1]}.json"
    return context_dir, descriptor, parts[-1]


def _load_contract(descriptor_path: Path) -> tuple[dict[str, Any], dict[str, Any]]:
    document = json.loads(descriptor_path.read_text(encoding="utf-8"))
    root = (((document.get("functional") or {}).get("#root")) or {})
    contract = root.get("transformation_contract")
    if not isinstance(contract, dict):
        raise ValueError("Capacity descriptor has no functional.#root.transformation_contract")
    return document, contract


def _outcome(coverage, tests: list[dict[str, Any]], waivers, discovery_errors, execution_errors) -> str:
    statuses = {test.get("status") for test in tests}
    if discovery_errors or execution_errors:
        return "unverifiable"
    if statuses & {"failed", "error", "unexpected_success"}:
        return "non_conformant"
    if coverage.uncovered or coverage.stale or coverage.ambiguous or waivers or statuses - {"passed"}:
        return "incomplete"
    return "conformant"


def build_validator(runtime: Any):
    port = RuntimePort(runtime)

    # <brique:capacity name="capacity.validate">
    # <brique:section id="#root">
    async def capacity_validate(params: Any) -> dict[str, Any]:
        from wrapper.errors import CapacityCallError

        capacity_ref = str(await _resolved(params, "capacity_ref", "") or "").strip()
        if not capacity_ref.startswith("/"):
            raise CapacityCallError("invalid", "capacity_ref must be an absolute Brique Capacity reference", {"reason": "invalid_capacity_ref"})
        try:
            context_dir, descriptor_path, _ = _target(runtime.context_tree_dir(), capacity_ref)
        except ValueError as exc:
            raise CapacityCallError("invalid", str(exc), {"reason": "invalid_capacity_ref"}) from exc
        if not context_dir.is_dir() or not descriptor_path.is_file():
            raise CapacityCallError("not_found", f"Capacity not found: {capacity_ref}", {"capacity_ref": capacity_ref})
        try:
            descriptor, contract = _load_contract(descriptor_path)
        except (OSError, ValueError, json.JSONDecodeError) as exc:
            raise CapacityCallError("invalid", f"invalid Capacity contract: {exc}", {"capacity_ref": capacity_ref}) from exc

        guarantees = contract_guarantees(contract)
        discovery = discover(context_dir, capacity_ref)
        coverage = calculate_coverage(guarantees, discovery.associations)
        default_pattern = default_test_pattern(discovery.roots, capacity_ref)
        pattern = str(await _resolved(params, "test_pattern", default_pattern) or default_pattern)
        if "/" in pattern or "\\" in pattern or not pattern.endswith(".py"):
            raise CapacityCallError("invalid", "test_pattern must be a filename pattern ending in .py", {"reason": "invalid_test_pattern"})

        loop = asyncio.get_running_loop()
        bind_real_engine(port, loop)
        try:
            async with runtime.keepalive():
                execution = await asyncio.to_thread(run_tests, discovery.roots, pattern)
        finally:
            unbind_real_engine()
        associated = associated_results({item.test_id for item in discovery.associations}, execution.tests)
        waivers = [
            {"capacity_ref": item.capacity_ref, "reference": item.reference, "reason": item.reason, "source": item.source, "line": item.line}
            for item in discovery.waivers
        ]
        outcome = _outcome(coverage, associated, waivers, discovery.errors, execution.errors)
        counts: dict[str, int] = {}
        for result in associated:
            status = str(result.get("status") or "unknown")
            counts[status] = counts.get(status, 0) + 1
        return {
            "capacity_ref": capacity_ref,
            "observed_at": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
            "outcome": outcome,
            "contract": contract,
            "guarantees": [
                {**item.as_dict(), "tests": coverage.matched.get(item.id, [])}
                for item in guarantees
            ],
            "tests": associated,
            "uncovered": coverage.uncovered,
            "stale_references": coverage.stale,
            "ambiguous_references": coverage.ambiguous,
            "waivers": waivers,
            "limitations": discovery.limitations,
            "errors": [*discovery.errors, *execution.errors],
            "summary": {
                "guarantees": len(guarantees),
                "covered": len(guarantees) - len(coverage.uncovered),
                "tests": len(associated),
                "test_statuses": counts,
                "execution_output": execution.output,
                "descriptor": str(descriptor_path),
            },
        }

    # </brique:capacity>
    return capacity_validate
