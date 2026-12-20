"""A controlled contractual simulation of common Brique transformations."""
from __future__ import annotations

import asyncio
import copy
import inspect
import json
import re
from datetime import datetime, timezone
from pathlib import Path
from dataclasses import dataclass
from typing import Any, Awaitable, Callable


class FakeEngineError(RuntimeError):
    def __init__(self, code: str, message: str, details: dict[str, Any] | None = None) -> None:
        super().__init__(message)
        self.code, self.details = code, details or {}


@dataclass(frozen=True)
class MatterView:
    matter_id: str
    content: Any
    descriptor: dict[str, Any]
    brique: dict[str, Any]
    revision: int


@dataclass(frozen=True)
class StructureView:
    structure_id: str
    functional: dict[str, Any]
    brique: dict[str, Any]
    revision: int


Capacity = Callable[["FakePort", dict[str, Any]], Awaitable[dict[str, Any]]]
Transition = Callable[["FakeEngine", dict[str, Any]], Any]


class FakeEngine:
    """Experimental state, substitutions, observations and deterministic faults.

    Architectural descriptors are optional read-only input. Experimental Matter
    state is always explicit and never copied implicitly from the real Instance.
    Unknown dependencies fail; there is no fallback to the real world.
    """
    kind = "fake"

    def __init__(self, descriptors: dict[str, Any] | None = None) -> None:
        self.descriptors = copy.deepcopy(descriptors or {})
        self.matters: dict[tuple[str, str], dict[str, Any]] = {}
        self.structures: dict[tuple[str, str], dict[str, Any]] = {}
        self.capacities: dict[str, Capacity] = {}
        self.observations: list[dict[str, Any]] = []
        self.tasks: set[asyncio.Task[Any]] = set()
        self._revision = 0
        self._faults: dict[tuple[str, str], list[BaseException]] = {}
        self._transitions: dict[tuple[str, str], list[Transition]] = {}
        self._closed = False
        self._wrappers: list[Any] = []
        self._lease_server: asyncio.AbstractServer | None = None
        self._lease_serial = 0
        self._append_leases: dict[str, tuple[str, str, int]] = {}

    def port(self, from_capacity: str = "test", context: str = "") -> "FakePort":
        return FakePort(self, from_capacity, context)

    def substitute(self, capacity_ref: str, implementation: Capacity) -> None:
        external = re.fullmatch(r"@ext_[\w.-]+(?:~[\w.-]+)?:/root/.+", capacity_ref)
        if not (capacity_ref.startswith("/") or external) or not callable(implementation):
            raise ValueError("a substitution needs an absolute Capacity reference and an async callable")
        self.capacities[capacity_ref] = implementation

    async def launch_wrapper(self, instance_root: str | Path, capacity_ref: str, *, prepare: Any = None) -> Any:
        """Launch the descriptor-selected wrapper after an optional state precondition."""
        root = Path(instance_root).resolve()
        parts = [part for part in capacity_ref.split("/") if part]
        if len(parts) < 3 or parts[0] != root.name:
            raise ValueError("capacity_ref does not belong to instance_root")
        context_ref = "/" + "/".join(parts[:-1])
        context_dir = root.joinpath(*parts[1:-1])
        descriptor = json.loads((context_dir / "capacity" / f"{parts[-1]}.json").read_text(encoding="utf-8"))
        wrapper_name = str((descriptor.get("brique") or {}).get("wrapper") or "")
        if not wrapper_name:
            raise FakeEngineError("unsupported", f"{capacity_ref} is not wrapper-backed")
        from .wrapper_process import WrapperProcess
        process = WrapperProcess(self, root, context_ref, wrapper_name)
        if prepare is not None:
            prepared = prepare(process)
            if inspect.isawaitable(prepared):
                await prepared
        await process.start()
        self._wrappers.append(process)

        async def invoke(source: FakePort, params: dict[str, Any]) -> dict[str, Any]:
            return await process.call(
                capacity_ref,
                params,
                caller_context=source.caller_context,
                caller_capacity=source.caller_capacity,
            )

        self.substitute(capacity_ref, invoke)
        self.observations.append({"kind": "wrapper_started", "wrapper": wrapper_name, "capacity_ref": capacity_ref})
        return process

    async def stop_wrapper(self, wrapper: Any) -> None:
        """Stop one wrapper launched by this experiment, preserving simulated state."""
        if wrapper not in self._wrappers:
            raise ValueError("wrapper does not belong to this FakeEngine experiment")
        self._wrappers.remove(wrapper)
        await wrapper.close()
        self.observations.append({"kind": "wrapper_stopped", "wrapper": wrapper.wrapper_name})

    def inject(self, operation: str, target: str, error: BaseException, *, times: int = 1) -> None:
        if times < 1:
            raise ValueError("times must be positive")
        self._faults.setdefault((operation, target), []).extend([error] * times)

    def transition(self, operation: str, target: str, change: Transition, *, times: int = 1) -> None:
        """Apply a controlled state transition immediately after a successful operation."""
        if times < 1 or not callable(change):
            raise ValueError("a transition needs a callable and a positive occurrence count")
        self._transitions.setdefault((operation, target), []).extend([change] * times)

    async def _transition(self, operation: str, target: str, observation: dict[str, Any]) -> None:
        transitions = self._transitions.get((operation, target), [])
        if not transitions:
            return
        change = transitions.pop(0)
        result = change(self, copy.deepcopy(observation))
        if inspect.isawaitable(result):
            await result
        self.observations.append({"kind": "state_transition", "operation": operation, "target": target})

    def _fail(self, operation: str, target: str) -> None:
        faults = self._faults.get((operation, target), [])
        if faults:
            error = faults.pop(0)
            self.observations.append({"kind": "injected_error", "operation": operation, "target": target, "error": str(error)})
            raise error

    def next_revision(self) -> int:
        self._revision += 1
        return self._revision

    def snapshot(self) -> str:
        state = {
            "matters": {f"{context}/{name}": value for (context, name), value in self.matters.items()},
            "structures": {f"{context}/{name}": value for (context, name), value in self.structures.items()},
        }
        return json.dumps(state, sort_keys=True, ensure_ascii=True, default=str)

    async def drain(self) -> None:
        while self.tasks:
            pending = tuple(self.tasks)
            await asyncio.gather(*pending, return_exceptions=True)
            # A finished task leaves self.tasks through its done callback, which the loop runs later. Since Python 3.12,
            # gathering tasks that are all done returns without yielding: give the loop a turn so those callbacks run,
            # or this loop would spin for ever.
            await asyncio.sleep(0)

    async def close(self) -> None:
        self._closed = True
        for task in tuple(self.tasks):
            if not task.done():
                task.cancel()
        if self.tasks:
            await asyncio.gather(*tuple(self.tasks), return_exceptions=True)
        self.tasks.clear()
        for wrapper in reversed(self._wrappers):
            await wrapper.close()
        self._wrappers.clear()
        if self._lease_server is not None:
            self._lease_server.close()
            await self._lease_server.wait_closed()
            self._lease_server = None

    def _commit_append(self, context: str, matter_id: str, expected: int, raw: str) -> dict[str, Any]:
        target = f"{context}/{matter_id}"
        self._fail("matter.append", target)
        value = self.matters.get((context, matter_id))
        if value is None:
            raise FakeEngineError("not_found", "matter not found", {"reason": "not_found"})
        lines = value.setdefault("lines", [])
        if expected != len(lines):
            raise FakeEngineError(
                "refused", "line count mismatch",
                {"reason": "line_count_mismatch", "expected": expected, "actual": len(lines)},
            )
        for line in raw.splitlines():
            if line.strip():
                lines.append(json.loads(line))
        revision = self.next_revision()
        value.update(revision=revision, brique={**value["brique"], "revision": revision})
        observation = {
            "kind": "matter_append", "target": target,
            "expected_line_count": expected, "total_lines": len(lines),
        }
        self.observations.append(observation)
        return {"total_lines": len(lines), "revision": revision, "observation": observation}

    async def _ensure_lease_server(self) -> tuple[str, int]:
        if self._lease_server is None:
            self._lease_server = await asyncio.start_server(self._serve_lease, "127.0.0.1", 0)
        host, port = self._lease_server.sockets[0].getsockname()[:2]
        return str(host), int(port)

    async def _open_append_lease(self, context: str, matter_id: str, expected: int) -> dict[str, Any]:
        host, port = await self._ensure_lease_server()
        self._lease_serial += 1
        token = f"append-{self._lease_serial}"
        self._append_leases[token] = (context, matter_id, expected)
        self.observations.append({"kind": "append_lease_opened", "target": f"{context}/{matter_id}", "token": token})
        return {
            "kind": "http", "method": "PUT", "base_url": f"http://{host}:{port}",
            "path": f"/matter-append/{token}", "tok": token,
        }

    async def _serve_lease(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        status, response = 500, {"error": "lease failure"}
        try:
            request = await reader.readuntil(b"\r\n\r\n")
            lines = request.decode("ascii", errors="replace").split("\r\n")
            method, target, _ = lines[0].split(" ", 2)
            headers = {}
            for line in lines[1:]:
                if ":" in line:
                    key, value = line.split(":", 1)
                    headers[key.strip().lower()] = value.strip()
            length = int(headers.get("content-length", "0"))
            body = await reader.readexactly(length)
            path, _, query = target.partition("?")
            token = path.rsplit("/", 1)[-1]
            authorized = query == f"tok={token}"
            lease = self._append_leases.pop(token, None) if method == "PUT" and authorized else None
            if lease is None:
                status, response = 404, {"error": "unknown or spent lease"}
            else:
                context, matter_id, expected = lease
                committed = self._commit_append(context, matter_id, expected, body.decode("utf-8"))
                await self._transition("matter.append", f"{context}/{matter_id}", committed["observation"])
                self.observations.append({"kind": "append_lease_committed", "target": f"{context}/{matter_id}", "token": token, "bytes": len(body)})
                status, response = 200, {"total_lines": committed["total_lines"], "revision": committed["revision"]}
        except FakeEngineError as exc:
            status = 409 if exc.details.get("reason") == "line_count_mismatch" else 400
            response = {"error": {"code": exc.code, "message": str(exc), "details": exc.details}}
        except Exception as exc:
            status, response = 400, {"error": str(exc)}
        payload = json.dumps(response, separators=(",", ":")).encode("utf-8")
        reason = {200: "OK", 400: "Bad Request", 404: "Not Found", 409: "Conflict"}.get(status, "Error")
        writer.write(
            f"HTTP/1.1 {status} {reason}\r\nContent-Type: application/json\r\nContent-Length: {len(payload)}\r\nConnection: close\r\n\r\n".encode("ascii")
            + payload
        )
        await writer.drain()
        writer.close()
        await writer.wait_closed()

    @staticmethod
    def _response(intention: dict[str, Any], *, payload: dict[str, Any] | None = None, error: FakeEngineError | None = None) -> dict[str, Any]:
        to = intention.get("from") if isinstance(intention.get("from"), dict) else {}
        source = intention.get("to") if isinstance(intention.get("to"), dict) else {}
        body: dict[str, Any] = {
            "intention_id": intention.get("intention_id", ""), "to": to, "from": source,
            "identity": {"id": "fake_engine"}, "status": "error" if error else "ok",
        }
        if error:
            body["error"] = {"origin": "engine", "code": error.code, "message": str(error), "details": error.details}
        else:
            body["payload"] = payload or {}
        return {"kind": "response", "ts": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"), "response": body}

    async def _wrapper_intention(self, intention: dict[str, Any], wrapper_context: str | None = None) -> dict[str, Any]:
        """Serve ordinary wrapper outbound Intentions through FakePort behaviors."""
        intention = copy.deepcopy(intention)
        origin = intention.get("from") or {}
        relative = str(origin.get("context") or "")
        # A real wrapper provides its boundary; direct protocol fixtures may
        # already supply an instance-space origin.
        origin["context"] = relative if wrapper_context is None else wrapper_context + (f"/{relative}" if relative else "")
        intention["from"] = origin
        to = intention.get("to") if isinstance(intention.get("to"), dict) else {}
        params = intention.get("params") if isinstance(intention.get("params"), dict) else {}
        context, capacity, kind = str(to.get("context") or ""), str(to.get("cap") or ""), str(to.get("type") or "")
        try:
            def contains_local_object(value: Any, wrapper_name: str) -> bool:
                if isinstance(value, dict):
                    if set(value) == {"@object", "wrapper", "type"} and value.get("wrapper") == wrapper_name:
                        return True
                    return any(contains_local_object(child, wrapper_name) for child in value.values())
                if isinstance(value, list):
                    return any(contains_local_object(child, wrapper_name) for child in value)
                return False

            if kind in {"user", "reflexive"}:
                capacity_ref = f"{context.rstrip('/')}/{capacity}"
                for wrapper in self._wrappers:
                    if context == wrapper.context_ref or context.startswith(wrapper.context_ref + "/"):
                        local_object = contains_local_object(params, wrapper.wrapper_name)
                        if local_object or (kind == "user" and capacity_ref not in self.capacities and wrapper.serves(capacity_ref)):
                            self._fail("capacity.call", capacity_ref)
                            self.observations.append({
                                "kind": "wrapper_local_forward", "capacity_ref": capacity_ref,
                                "wrapper": wrapper.wrapper_name,
                            })
                            return await wrapper.forward_local(intention)
            port = FakePort(self, str(origin.get("cap") or "wrapper"), context,
                            caller_context=origin["context"], caller_capacity=str(origin.get("cap") or "wrapper"))
            if kind in {"user", "reflexive"}:
                payload = await port.call_capacity(f"{context.rstrip('/')}/{capacity}", params)
            elif kind == "matter" and capacity == "matter.read":
                matter_id = str(params.get("matter_id") or "")
                self._fail("matter.read", f"{context}/{matter_id}")
                key = (context, matter_id)
                value = self.matters.get(key)
                if value is None:
                    raise FakeEngineError("not_found", f"Matter not found: {context}/{matter_id}", {"reason": "not_found"})
                read_mode = str(params.get("read_mode") or "")
                if read_mode == "meaning":
                    payload = {"meaning": {"objective": copy.deepcopy(value.get("objective") or {})}}
                else:
                    data_range = params.get("data_range") if isinstance(params.get("data_range"), dict) else None
                    if data_range and data_range.get("unit") == "lines":
                        offset, length = int(data_range.get("offset") or 0), int(data_range.get("length") or 0)
                        lines = value.get("lines") or []
                        selected = lines[offset:offset + length]
                        text = "".join(json.dumps(line, ensure_ascii=False, separators=(",", ":")) + "\n" for line in selected)
                        data = {"bytes": text, "total_lines": len(lines)}
                    elif "lines" in value:
                        data = {"bytes": "".join(json.dumps(line, ensure_ascii=False, separators=(",", ":")) + "\n" for line in value["lines"])}
                    else:
                        content = value.get("content")
                        data = {"bytes": content if read_mode == "data" and isinstance(content, str) else json.dumps(content, ensure_ascii=False)}
                    payload = {"data": data, "functional": copy.deepcopy(value.get("descriptor") or {}), "brique": copy.deepcopy(value.get("brique") or {})}
                self.observations.append({"kind": "matter_read", "target": f"{context}/{matter_id}"})
            elif kind == "matter" and capacity == "matter.read_batch":
                result = []
                for matter_id in params.get("matter_ids") or []:
                    key = (context, str(matter_id))
                    value = self.matters.get(key)
                    if value is None:
                        result.append({"ok": False, "error": {"code": "not_found", "message": "matter not found", "details": {"reason": "not_found"}}})
                        continue
                    result.append({
                        "ok": True,
                        "data": {"bytes": json.dumps(value.get("content"), ensure_ascii=False)},
                        "functional": copy.deepcopy(value.get("descriptor") or {}),
                        "brique": copy.deepcopy(value.get("brique") or {}),
                    })
                payload = {"result": result}
            elif kind == "matter" and capacity == "matter.exists":
                payload = {"exist": (context, str(params.get("matter_id") or "")) in self.matters}
            elif kind == "matter" and capacity == "matter.create":
                descriptor = params.get("matter") if isinstance(params.get("matter"), dict) else {}
                raw = params.get("payload")
                content = json.loads(raw) if isinstance(raw, str) and raw.strip() else None
                revision = await port.matter_create(str(params.get("matter_id") or ""), descriptor, content, context=context)
                payload = {"revision": revision}
            elif kind == "matter" and capacity == "matter.write":
                raw = params.get("data")
                content = json.loads(raw) if isinstance(raw, str) else raw
                expected = params.get("expected_revision")
                revision = await port.matter_write(str(params.get("matter_id") or ""), content=content, expected_revision=int(expected) if expected is not None else None, context=context)
                payload = {"revision": revision}
            elif kind == "matter" and capacity == "matter.delete":
                await port.matter_delete(str(params.get("matter_id") or ""), context=context)
                payload = {}
            elif kind == "matter" and capacity == "matter.stat":
                value = self.matters.get((context, str(params.get("matter_id") or "")))
                if value is None:
                    raise FakeEngineError("not_found", "matter not found", {"reason": "not_found"})
                payload = {"revision": value["revision"], "total_lines": len(value.get("lines") or [])}
            elif kind == "matter" and capacity == "matter.append":
                matter_id = str(params.get("matter_id") or "")
                target = f"{context}/{matter_id}"
                expected = int(params.get("expected_line_count") or 0)
                if params.get("http_data") is True:
                    payload = {"http_data": await self._open_append_lease(context, matter_id, expected)}
                else:
                    committed = self._commit_append(context, matter_id, expected, str(params.get("data") or ""))
                    await self._transition("matter.append", target, committed["observation"])
                    payload = {"total_lines": committed["total_lines"], "revision": committed["revision"]}
            elif kind == "matter" and capacity == "structure.read":
                view = await port.structure_read(str(params.get("structure_id") or ""), context=context)
                payload = {"functional": view.functional, "brique": view.brique}
            elif kind == "matter" and capacity == "structure.patch":
                revision = await port.structure_patch(
                    str(params.get("structure_id") or ""),
                    params.get("semantic_patch") if isinstance(params.get("semantic_patch"), dict) else {},
                    int(params.get("expected_revision") or 0), context=context,
                )
                payload = {"revision": revision}
            else:
                raise FakeEngineError("unsupported", f"FakeEngine does not simulate outbound {kind} {capacity}", {"context": context})
            return self._response(intention, payload=payload)
        except FakeEngineError as exc:
            return self._response(intention, error=exc)
        except Exception as exc:
            return self._response(intention, error=FakeEngineError("internal", str(exc)))


class FakePort:
    def __init__(
        self,
        engine: FakeEngine,
        from_capacity: str,
        context: str = "",
        *,
        caller_context: str | None = None,
        caller_capacity: str | None = None,
    ) -> None:
        self.engine, self.from_capacity, self.context = engine, from_capacity, context
        self.caller_context = context if caller_context is None else caller_context
        self.caller_capacity = from_capacity if caller_capacity is None else caller_capacity

    async def _tick(self) -> None:
        if self.engine._closed:
            raise RuntimeError("FakeEngine is closed")
        await asyncio.sleep(0)

    def _key(self, name: str, context: str | None = None) -> tuple[str, str]:
        return context or self.context, name

    async def call_capacity(self, ref: str, params: dict[str, Any], **_kwargs: Any) -> dict[str, Any]:
        await self._tick()
        self.engine._fail("capacity.call", ref)
        implementation = self.engine.capacities.get(ref)
        self.engine.observations.append({"kind": "capacity_call", "capacity_ref": ref, "params": copy.deepcopy(params), "from": self.from_capacity})
        if implementation is None:
            raise FakeEngineError("unsupported", f"FakeEngine has no native behavior or explicit substitution for {ref}", {"capacity_ref": ref})
        context, _, name = ref.rpartition("/")
        result = await implementation(
            FakePort(
                self.engine,
                name,
                context,
                caller_context=self.context,
                caller_capacity=self.from_capacity,
            ),
            copy.deepcopy(params),
        )
        self.engine.observations.append({"kind": "capacity_response", "capacity_ref": ref, "payload": copy.deepcopy(result)})
        return result

    async def call_capacity_response(self, ref: str, params: dict[str, Any], **kwargs: Any) -> dict[str, Any]:
        try:
            return {"status": "ok", "payload": await self.call_capacity(ref, params, **kwargs)}
        except FakeEngineError as exc:
            return {"status": "error", "error": {"code": exc.code, "message": str(exc), "details": exc.details}}
        except Exception as exc:
            return {"status": "error", "error": {"code": "internal", "message": str(exc)}}

    async def fire_and_forget(self, ref: str, params: dict[str, Any]) -> None:
        task = asyncio.create_task(self.call_capacity(ref, params))
        self.engine.tasks.add(task)
        task.add_done_callback(self.engine.tasks.discard)

    async def matter_read(self, matter_id: str, context: str | None = None) -> MatterView:
        await self._tick()
        key = self._key(matter_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("matter.read", target)
        value = self.engine.matters.get(key)
        if value is None:
            raise FakeEngineError("not_found", f"Matter not found: {target}")
        self.engine.observations.append({"kind": "matter_read", "target": target})
        return MatterView(matter_id, copy.deepcopy(value["content"]), copy.deepcopy(value["descriptor"]), copy.deepcopy(value["brique"]), value["revision"])

    async def matter_exists(self, matter_id: str, context: str | None = None) -> bool:
        await self._tick()
        return self._key(matter_id, context) in self.engine.matters

    async def matter_create(self, matter_id: str, descriptor: dict[str, Any], content: Any, context: str | None = None) -> int:
        await self._tick()
        key = self._key(matter_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("matter.create", target)
        if key in self.engine.matters:
            raise FakeEngineError("already_exists", f"Matter already exists: {target}")
        revision = self.engine.next_revision()
        brique = {**copy.deepcopy(descriptor.get("brique") or {}), "revision": revision}
        value = {
            "content": copy.deepcopy(content),
            "descriptor": copy.deepcopy(descriptor.get("functional") or {}),
            "objective": copy.deepcopy(descriptor.get("objective") or {}),
            "brique": brique,
            "revision": revision,
        }
        if content is None:
            value.pop("content")
            value["lines"] = []
        self.engine.matters[key] = value
        self.engine.observations.append({"kind": "matter_create", "target": target, "revision": revision})
        return revision

    async def matter_write(self, matter_id: str, *, content: Any, expected_revision: int | None = None, context: str | None = None) -> int:
        await self._tick()
        key = self._key(matter_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("matter.write", target)
        value = self.engine.matters.get(key)
        if value is None:
            raise FakeEngineError("not_found", f"Matter not found: {target}")
        if expected_revision is not None and int(expected_revision) != value["revision"]:
            raise FakeEngineError("refused", f"revision mismatch for {target}", {"reason": "revision_mismatch", "expected": expected_revision, "actual": value["revision"]})
        revision = self.engine.next_revision()
        value.update(content=copy.deepcopy(content), revision=revision, brique={**value["brique"], "revision": revision})
        self.engine.observations.append({"kind": "matter_write", "target": target, "expected_revision": expected_revision, "revision": revision})
        return revision

    async def matter_append(
        self, matter_id: str, lines: list[dict[str, Any]], *, expected_line_count: int,
        context: str | None = None,
    ) -> tuple[int, int]:
        """Append complete JSON lines through the same guarded fake Matter commit."""
        await self._tick()
        key = self._key(matter_id, context)
        raw = "".join(json.dumps(line, ensure_ascii=False, separators=(",", ":")) + "\n" for line in lines)
        committed = self.engine._commit_append(key[0], key[1], int(expected_line_count), raw)
        await self.engine._transition("matter.append", f"{key[0]}/{key[1]}", committed["observation"])
        return int(committed["total_lines"]), int(committed["revision"])

    async def matter_delete(self, matter_id: str, context: str | None = None) -> None:
        await self._tick()
        key = self._key(matter_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("matter.delete", target)
        if key not in self.engine.matters:
            raise FakeEngineError("not_found", f"Matter not found: {target}")
        del self.engine.matters[key]
        self.engine.observations.append({"kind": "matter_delete", "target": target})

    async def structure_read(self, structure_id: str, context: str | None = None) -> StructureView:
        await self._tick()
        key = self._key(structure_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("structure.read", target)
        value = self.engine.structures.get(key)
        if value is None:
            raise FakeEngineError("not_found", f"Structure not found: {key[0]}/{key[1]}")
        self.engine.observations.append({"kind": "structure_read", "target": target, "revision": value["revision"]})
        return StructureView(structure_id, copy.deepcopy(value["functional"]), copy.deepcopy(value["brique"]), value["revision"])

    async def structure_patch(self, structure_id: str, semantic_patch: dict[str, Any], expected_revision: int, context: str | None = None) -> int:
        await self._tick()
        key = self._key(structure_id, context)
        target = f"{key[0]}/{key[1]}"
        self.engine._fail("structure.patch", target)
        value = self.engine.structures.get(key)
        if value is None:
            raise FakeEngineError("not_found", f"Structure not found: {key[0]}/{key[1]}")
        if int(expected_revision) != value["revision"]:
            raise FakeEngineError("revision_mismatch", "structure revision mismatch")
        functional = copy.deepcopy(value["functional"])
        for operation in semantic_patch.get("operations", []):
            path = list(operation.get("path") or [])
            if not path or path[0] != "functional":
                raise FakeEngineError("unsupported", "FakeEngine structure patches must address functional")
            node: Any = {"functional": functional}
            for part in path[:-1]:
                node = node[part]
            if operation.get("op") == "set":
                node[path[-1]] = copy.deepcopy(operation.get("value"))
            elif operation.get("op") == "add":
                target_list = node.get(path[-1])
                if not isinstance(target_list, list):
                    raise FakeEngineError("unsupported", "FakeEngine structure add must address a list")
                target_list.append(copy.deepcopy(operation.get("value")))
            elif operation.get("op") == "remove":
                target_list = node.get(path[-1])
                if not isinstance(target_list, list):
                    raise FakeEngineError("unsupported", "FakeEngine structure remove must address a list")
                value_to_remove = operation.get("value")
                if value_to_remove in target_list:
                    target_list.remove(value_to_remove)
            elif operation.get("op") == "delete":
                node.pop(path[-1], None)
            else:
                raise FakeEngineError("unsupported", f"unsupported semantic patch operation: {operation.get('op')}")
        revision = self.engine.next_revision()
        value.update(functional=functional, revision=revision, brique={**value["brique"], "revision": revision})
        self.engine.observations.append({"kind": "structure_patch", "target": target, "expected_revision": expected_revision, "revision": revision})
        return revision
