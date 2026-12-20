# Copyright 2026 Nicolas Cassan
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

from __future__ import annotations

import asyncio
import json
import re
from typing import Any

from .constants import (
    CAP_MATTER_READ,
    CAP_MATTER_SUBSCRIBE,
    CAP_MATTER_UNSUBSCRIBE,
    CAP_MATTER_WRITE,
    CAP_WRAPPER_STOP,
    KIND_INTENTION,
    KIND_RESPONSE,
    STATUS_ERROR,
    STATUS_OK,
    STATUS_RUNNING,
    TYPE_EXECUTION,
    TYPE_MATTER,
    TYPE_USER,
)
from . import duration
from .calls import CapacityCallError
from .execution import WrapperBindingNotFoundError, current_delegation
from .transit import TransitError
from .transport import WRAPPER_FRAME_FORMAT
from .util import new_id, utc_now_rfc3339


_OVER = object()      # the capacity was answered `timeout` at its maximum duration


class MessageRouter:
    def __init__(self, runtime: "WrapperRuntime") -> None:
        self.runtime = runtime

    async def route_incoming_raw(self, raw: str) -> None:
        decoded = self.decode_frame(raw)
        if decoded is not None:
            message, delegation = decoded
            token = current_delegation.set(delegation)
            try:
                await self.route_message(message)
            finally:
                current_delegation.reset(token)

    @staticmethod
    def decode_raw(raw: str) -> dict[str, Any] | None:
        decoded = MessageRouter.decode_frame(raw)
        return decoded[0] if decoded is not None else None

    @staticmethod
    def decode_frame(raw: str) -> tuple[dict[str, Any], str] | None:
        def object_without_duplicates(pairs):
            value = {}
            for key, item in pairs:
                if key in value:
                    raise ValueError("duplicate JSON key")
                value[key] = item
            return value

        try:
            wire = json.loads(
                raw,
                object_pairs_hook=object_without_duplicates,
                parse_constant=lambda value: (_ for _ in ()).throw(ValueError(f"invalid JSON constant {value}")),
            )
        except (json.JSONDecodeError, ValueError):
            return None
        if not isinstance(wire, dict):
            return None
        if "brique_wrapper_frame" not in wire:
            return wire, ""
        if set(wire) != {"brique_wrapper_frame", "message", "delegation"}:
            return None
        message = wire.get("message")
        delegation = wire.get("delegation")
        if (
            wire.get("brique_wrapper_frame") != WRAPPER_FRAME_FORMAT
            or not isinstance(message, dict)
            or message.get("kind") not in {KIND_INTENTION, KIND_RESPONSE}
            or not isinstance(delegation, str)
            or re.fullmatch(r"[A-Za-z0-9_-]{43}", delegation) is None
        ):
            return None
        return message, delegation

    async def route_message(self, message: dict[str, Any]) -> None:
        kind = message.get("kind")
        if kind == KIND_RESPONSE:
            await self.route_response(message)
            return
        if kind != KIND_INTENTION:
            return
        intention = message.get("intention", {})
        if not isinstance(intention, dict):
            return
        await self.route_intention(intention)

    async def reject_overloaded(self, intention: dict[str, Any]) -> None:
        # Every capacity and Matter call is answered, even one that does not ask for an answer, as in every wrapper runtime
        # (Wrapper.md §14, "Answers"): the engine correlates the answer of a call it delivered.
        if not isinstance(intention, dict):
            return
        await self.runtime.transport.send(
            self.error_response(
                intention,
                "refused",
                "wrapper pending-work queue is full",
                {"reason": "busy"},
            )
        )

    async def route_response(self, message: dict[str, Any]) -> None:
        resolved = await self.runtime.correlator.resolve(message)
        if not resolved:
            body = message.get("response", {}) if isinstance(message.get("response"), dict) else {}
            payload = body.get("payload", {}) if isinstance(body.get("payload"), dict) else {}
            self._release_payload_references(payload)
            logger = getattr(self.runtime, "log_event", None)
            if callable(logger):
                logger("orphan_response", intention_id=str(body.get("intention_id", "")))

    async def route_intention(self, intention: dict[str, Any]) -> None:
        to = intention.get("to", {})
        if not isinstance(to, dict):
            return
        msg_type = str(to.get("type", "")).strip()
        cap_name = str(to.get("cap", "")).strip()
        if msg_type == TYPE_EXECUTION:
            await self.route_control(intention, cap_name)
            return
        if msg_type == TYPE_USER:
            await self.route_capacity(intention, cap_name)
            return
        if msg_type == TYPE_MATTER:
            await self.route_matter(intention, cap_name)
            return
        await self.reject_unsupported(intention)

    async def reject_unsupported(self, intention: dict[str, Any]) -> None:
        """Every intention is answered, as in every runtime: one this wrapper does not route says so."""
        await self.runtime.transport.send(
            self.error_response(intention, "invalid", "unsupported wrapper intention", {"reason": "unsupported_type"})
        )

    async def route_control(self, intention: dict[str, Any], cap_name: str) -> None:
        if cap_name == CAP_WRAPPER_STOP:
            await self.runtime.request_stop()
            return
        await self.reject_unsupported(intention)

    async def _within_max_duration(self, intention: dict[str, Any], target_context: str, cap_name: str) -> Any:
        """Runs the capacity for at most its maximum duration (Wrapper.md §9.1). Past it the caller is answered ``timeout`` at once,
        the task is cancelled and awaited through its cleanup, and ``_OVER`` is returned: a result it still returns is dropped."""
        call = duration.CallState()
        token = duration.current_call.set(call)
        try:
            # the task copies the context now: its heartbeat sees the end of the call
            task = asyncio.ensure_future(self.runtime.capacity_executor.execute_capacity(target_context, cap_name, intention))
        finally:
            duration.current_call.reset(token)
        try:
            done, _ = await asyncio.wait({task}, timeout=duration.max_duration_s(target_context, cap_name))
        except BaseException:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
            raise
        if done:
            call.over = True
            return task.result()
        call.over = True
        await self.runtime.transport.send(
            self.error_response(intention, "timeout", "capacity exceeded its maximum duration", {"reason": "max_duration_exceeded"})
        )
        task.cancel()
        outcome = (await asyncio.gather(task, return_exceptions=True))[0]
        if not isinstance(outcome, BaseException):
            self._release_payload_references(outcome)
            log_event = getattr(self.runtime, "log_event", None)
            if callable(log_event):
                log_event("late_result_dropped", intention_id=intention.get("intention_id", ""), capacity=cap_name)
        return _OVER

    async def route_capacity(self, intention: dict[str, Any], cap_name: str) -> None:
        target_context = self.runtime.target_context(intention)
        try:
            payload = await self._within_max_duration(intention, target_context, cap_name)
            if payload is _OVER:
                return
            try:
                await self.runtime.transport.send(self.ok_response(intention, payload))
            except BaseException:
                self._release_payload_references(payload)
                raise
        except WrapperBindingNotFoundError as exc:
            await self.runtime.transport.send(
                self.error_response(intention, "not_found", str(exc), {"reason": "unknown_cap"})
            )

        except TransitError as exc:
            await self.runtime.transport.send(
                self.error_response(intention, exc.code, str(exc), {"reason": exc.reason})
            )
        except CapacityCallError as exc:
            # A call this capacity made failed: its typed error travels up unchanged.
            await self.runtime.transport.send(self.error_response(intention, exc.code, str(exc), exc.details))
        except Exception as exc:  # pragma: no cover - runtime failure path
            error_id = new_id()
            logger = getattr(self.runtime, "log_exception", None)
            if callable(logger):
                logger("capacity_failed", exc, error_id=error_id, capacity=cap_name)
            await self.runtime.transport.send(
                self.error_response(
                    intention,
                    "internal",
                    "wrapper capacity failed",
                    {"reason": "wrapper_capacity_failed", "error_id": error_id},
                )
            )

    def _release_payload_references(self, payload: dict[str, Any]) -> None:
        transit = getattr(self.runtime, "transit", None)
        release = getattr(transit, "release", None)
        if not callable(release):
            return
        for value in payload.values():
            release(value)

    async def route_matter(self, intention: dict[str, Any], cap_name: str) -> None:
        params = intention.get("params", {}) if isinstance(intention.get("params"), dict) else {}
        matter_name = str(params.get("matter_id", "")).strip()
        target_context = self.runtime.target_context(intention)
        try:
            if cap_name == CAP_MATTER_READ:
                payload = await self.runtime.matter_manager.read_matter(target_context, matter_name)
                await self.runtime.transport.send(self.ok_response(intention, payload))
                return
            if cap_name == CAP_MATTER_WRITE:
                value = self.runtime.extract_write_value(intention)
                payload = await self.runtime.matter_manager.write_matter(target_context, matter_name, value)
                await self.runtime.transport.send(self.ok_response(intention, payload))
                return
            if cap_name == CAP_MATTER_SUBSCRIBE:
                sub_id = str(params.get("sub_id", "")).strip() or f"sub_{new_id()}"
                from_addr = intention.get("from", {}) if isinstance(intention.get("from"), dict) else {}
                explicit_target = params.get("target") if isinstance(params.get("target"), dict) else None
                target = explicit_target or from_addr
                subscription = {
                    "matter_id": matter_name,
                    "context": target_context,
                    "owner": {
                        "context": str(from_addr.get("context", "")).strip(),
                        "cap": str(from_addr.get("cap", "")).strip(),
                        "type": str(from_addr.get("type", "")).strip(),
                    },
                    "target": {
                        "context": str(target.get("context", "")).strip(),
                        "cap": str(target.get("cap", "")).strip(),
                        "type": str(target.get("type", "")).strip(),
                    },
                }
                if not matter_name or not all(subscription["target"].values()):
                    await self.runtime.transport.send(
                        self.error_response(
                            intention,
                            "invalid",
                            "matter_id and a complete notification target are required",
                            {"reason": "invalid_subscription"},
                        )
                    )
                    return
                existing = self.runtime.subscriptions.get(sub_id)
                if existing is not None:
                    if existing != subscription:
                        await self.runtime.transport.send(
                            self.error_response(
                                intention,
                                "refused",
                                "subscription identifier is already in use",
                                {"reason": "duplicate_sub_id"},
                            )
                        )
                        return
                else:
                    self.runtime.subscriptions[sub_id] = subscription
                await self.runtime.transport.send(
                    self.ok_response(
                        intention,
                        {"ok": True, "matter_id": matter_name, "sub_id": sub_id},
                    )
                )
                return
            if cap_name == CAP_MATTER_UNSUBSCRIBE:
                sub_id = str(params.get("sub_id", "")).strip()
                if not matter_name or not sub_id:
                    await self.runtime.transport.send(
                        self.error_response(
                            intention,
                            "invalid",
                            "matter_id and sub_id are required",
                            {"reason": "invalid_subscription"},
                        )
                    )
                    return
                from_addr = intention.get("from", {}) if isinstance(intention.get("from"), dict) else {}
                sub = self.runtime.subscriptions.get(sub_id)
                removed = False
                if isinstance(sub, dict):
                    owner = sub.get("owner", {}) if isinstance(sub.get("owner"), dict) else {}
                    owner_key = tuple(str(owner.get(key, "")).strip() for key in ("context", "cap", "type"))
                    caller_key = tuple(str(from_addr.get(key, "")).strip() for key in ("context", "cap", "type"))
                    if owner_key != caller_key:
                        await self.runtime.transport.send(
                            self.error_response(
                                intention,
                                "refused",
                                "subscription belongs to another caller",
                                {"reason": "subscription_owner_mismatch"},
                            )
                        )
                        return
                    self.runtime.subscriptions.pop(sub_id, None)
                    removed = True
                await self.runtime.transport.send(
                    self.ok_response(
                        intention,
                        {"ok": True, "matter_id": matter_name, "sub_id": sub_id, "removed": removed},
                    )
                )
                return
            await self.runtime.transport.send(
                self.error_response(
                    intention,
                    "invalid",
                    "unsupported wrapper matter operation",
                    {"reason": "unsupported_matter_cap"},
                )
            )
        except WrapperBindingNotFoundError as exc:
            await self.runtime.transport.send(
                self.error_response(intention, "not_found", str(exc), {"reason": "unknown_matter"})
            )
        except Exception as exc:  # pragma: no cover - runtime failure path
            error_id = new_id()
            logger = getattr(self.runtime, "log_exception", None)
            if callable(logger):
                logger("matter_operation_failed", exc, error_id=error_id, matter=matter_name)
            await self.runtime.transport.send(
                self.error_response(
                    intention,
                    "internal",
                    "wrapper matter operation failed",
                    {"reason": "wrapper_matter_failed", "error_id": error_id},
                )
            )

    def ok_response(self, intention: dict[str, Any], payload: dict[str, Any]) -> dict[str, Any]:
        return {
            "kind": KIND_RESPONSE,
            "ts": utc_now_rfc3339(),
            "response": {
                "intention_id": intention.get("intention_id", ""),
                "to": intention.get("from", {}),
                "from": {
                    "context": self.runtime.response_from_context(intention),
                    "cap": intention.get("to", {}).get("cap", ""),
                    "type": intention.get("to", {}).get("type", ""),
                },
                "identity": {} if current_delegation.get() else self.runtime.wrapper_identity(),
                "status": STATUS_OK,
                "payload": payload,
            },
        }

    def running_response(self, intention: dict[str, Any]) -> dict[str, Any]:
        return {
            "kind": KIND_RESPONSE,
            "ts": utc_now_rfc3339(),
            "response": {
                "intention_id": intention.get("intention_id", ""),
                "to": intention.get("from", {}),
                "from": {
                    "context": self.runtime.response_from_context(intention),
                    "cap": intention.get("to", {}).get("cap", ""),
                    "type": intention.get("to", {}).get("type", ""),
                },
                "identity": {} if current_delegation.get() else self.runtime.wrapper_identity(),
                "status": STATUS_RUNNING,
                "payload": {},
            },
        }

    def error_response(
        self,
        intention: dict[str, Any],
        code: str,
        message: str,
        details: dict[str, Any],
    ) -> dict[str, Any]:
        return {
            "kind": KIND_RESPONSE,
            "ts": utc_now_rfc3339(),
            "response": {
                "intention_id": intention.get("intention_id", ""),
                "to": intention.get("from", {}),
                "from": {
                    "context": self.runtime.response_from_context(intention),
                    "cap": intention.get("to", {}).get("cap", ""),
                    "type": intention.get("to", {}).get("type", ""),
                },
                "identity": {} if current_delegation.get() else self.runtime.wrapper_identity(),
                "status": STATUS_ERROR,
                "error": {
                    "origin": "wrapper",
                    "code": code,
                    "message": message,
                    "details": details,
                },
            },
        }
