from __future__ import annotations

import asyncio
import json
import random
from datetime import datetime, timezone
from typing import Any, Callable

CONTEXT = "/root/atelier/validation_agentic"


def now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class Port:
    def __init__(self, runtime, from_cap: str, from_context: str) -> None:
        self.runtime = runtime
        self.from_cap = from_cap
        self.from_context = from_context

    async def call(self, cap: str, params: dict[str, Any]) -> dict[str, Any]:
        message = await self.runtime.outbound.emit_and_wait(
            to_context=CONTEXT,
            to_cap=cap,
            to_type="matter",
            from_context=self.from_context,
            from_cap=self.from_cap,
            params=params,
            timeout_s=30.0,
        )
        response = message.get("response", {})
        if response.get("status") == "error":
            raise RuntimeError(str((response.get("error") or {}).get("message", "matter operation failed")))
        return response.get("payload") or {}

    async def update(self, matter_id: str, mutate: Callable[[dict[str, Any]], Any]) -> Any:
        for attempt in range(200):
            read = await self.call("matter.read", {"matter_id": matter_id, "read_mode": "data|brique"})
            raw = (read.get("data") or {}).get("bytes")
            content = json.loads(raw) if isinstance(raw, str) and raw.strip() else {}
            result = mutate(content)
            revision = (read.get("brique") or {}).get("revision")
            write = {
                "matter_id": matter_id,
                "data": json.dumps(content, ensure_ascii=False, indent=2),
            }
            if revision is not None:
                write["expected_revision"] = str(revision)
            try:
                await self.call("matter.write", write)
                return result
            except RuntimeError as exc:
                if "revision" not in str(exc).lower():
                    raise
                await asyncio.sleep(random.uniform(0.005, 0.01 * min(attempt + 1, 10)))   # jitter: concurrent writers must not retry in lockstep
        raise RuntimeError("too many audit matter revision conflicts")

    async def read(self, matter_id: str) -> dict[str, Any]:
        payload = await self.call("matter.read", {"matter_id": matter_id, "read_mode": "data"})
        raw = (payload.get("data") or {}).get("bytes")
        return json.loads(raw) if isinstance(raw, str) and raw.strip() else {}


async def param(params: Any, name: str, default: Any = None) -> Any:
    value_method = getattr(params, "value", None)
    if callable(value_method):
        try:
            return await value_method(name)
        except Exception:
            return default
    return params.get(name, default)


async def audit(runtime, tool: str, params: dict[str, Any], outcome: str) -> int:
    def mutate(content: dict[str, Any]) -> int:
        calls = content.setdefault("calls", [])
        rank = 1 + sum(1 for call in calls if call.get("tool") == tool)
        calls.append({"tool": tool, "params": params, "outcome": outcome, "call_index": rank, "at": now()})
        return rank

    rel_ctx = {
        "commandes.rechercher": "commerce",
        "expedition.suivre": "logistique",
        "stock.verifier": "logistique",
        "reclamation.preparer": "support",
        "remboursement.evaluer": "finance",
        "remboursement.executer": "finance/reglement",
    }[tool]
    return await Port(runtime, tool, rel_ctx).update("appels_outils", mutate)
