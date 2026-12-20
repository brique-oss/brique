from __future__ import annotations

from wrapper.calls import CapacityCallError
from wrapper.matter_client import MatterClient

from datetime import datetime, timezone
from typing import Any, Callable

CONTEXT = "/root/atelier/validation_agentic"


def now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class Port:
    def __init__(self, runtime, from_cap: str, from_context: str) -> None:
        self.matters = MatterClient(runtime, CONTEXT, from_cap=from_cap, from_context=from_context, timeout_s=30.0)

    async def update(self, matter_id: str, mutate: Callable[[dict[str, Any]], Any]) -> Any:
        def compute(content):
            result = mutate(content)
            return content, result
        return await self.matters.update(matter_id, compute, attempts=200)

    async def read(self, matter_id: str) -> dict[str, Any]:
        return (await self.matters.read(matter_id)).content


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


def failure(code: str, message: str) -> CapacityCallError:
    """A business capacity says what is wrong in an error the caller can read; an exception of its own would reach the pilot as a generic failure."""
    return CapacityCallError(code, message, {"reason": code})
