"""Language-neutral access from validation tests to the connected Brique engine."""
from __future__ import annotations

from typing import Any


class RuntimePort:
    def __init__(self, runtime: Any, from_capacity: str = "capacity.validate") -> None:
        self.runtime, self.from_capacity = runtime, from_capacity

    @staticmethod
    def _split(ref: str) -> tuple[str, str]:
        context, separator, capacity = str(ref).rpartition("/")
        if not separator or not context.startswith("/") or not capacity:
            raise ValueError(f"Capacity reference must be absolute: {ref!r}")
        return context, capacity

    async def call_capacity_response(self, ref: str, params: dict[str, Any], *, to_type: str = "user", timeout_s: float | None = None, **retry: Any) -> dict[str, Any]:
        from wrapper.errors import CapacityCallError

        try:
            return {
                "status": "ok",
                "payload": await self.call_capacity(ref, params, to_type=to_type, timeout_s=timeout_s, **retry),
            }
        except CapacityCallError as exc:
            return {
                "status": "error",
                "error": {"code": exc.code, "message": str(exc), "details": exc.details},
            }

    async def call_capacity(self, ref: str, params: dict[str, Any], *, to_type: str = "user", timeout_s: float | None = None, **retry: Any) -> dict[str, Any]:
        context, capacity = self._split(ref)
        result = await self.runtime.calls.call(
            to={"context": context, "cap": capacity, "type": to_type},
            params=params,
            timeout_s=timeout_s,
            busy_attempts=retry.get("busy_attempts"),
        )
        if result is None:
            return {}
        payload: dict[str, Any] = {}
        for name in result:
            payload[name] = await result.value(name)
        return payload

    def _matters(self, context: str | None = None):
        from wrapper.matter_client import MatterClient
        return MatterClient(self.runtime, context or self.runtime.ctx_id, from_cap=self.from_capacity, from_context="")

    async def matter_read(self, matter_id: str, context: str | None = None) -> Any:
        return await self._matters(context).read(matter_id)

    async def matter_write(
        self, matter_id: str, *, content: dict[str, Any], expected_revision: int | None = None,
        context: str | None = None,
    ) -> int:
        return await self._matters(context).write(matter_id, content, expected_revision=expected_revision)

    async def matter_create(
        self, matter_id: str, descriptor: dict[str, Any], content: dict[str, Any], context: str | None = None,
    ) -> int:
        return await self._matters(context).create(matter_id, descriptor, content)

    async def matter_delete(self, matter_id: str, context: str | None = None) -> None:
        await self._matters(context).delete(matter_id)
