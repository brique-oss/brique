"""Launch an existing configured wrapper against FakeEngine's protocol boundary."""
from __future__ import annotations

import asyncio
import base64
import copy
import hashlib
import json
import os
import struct
import tempfile
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Awaitable, Callable


def _now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


class _Peer:
    def __init__(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        self.reader, self.writer = reader, writer
        self.send_lock = asyncio.Lock()

    @classmethod
    async def accept(cls, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> "_Peer":
        request = await reader.readuntil(b"\r\n\r\n")
        headers: dict[str, str] = {}
        for line in request.decode("ascii", errors="ignore").split("\r\n")[1:]:
            if ":" in line:
                key, value = line.split(":", 1)
                headers[key.strip().lower()] = value.strip()
        key = headers.get("sec-websocket-key", "")
        if not key:
            raise RuntimeError("wrapper websocket handshake has no key")
        accept = base64.b64encode(hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode("ascii")).digest()).decode("ascii")
        writer.write(("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n").encode("ascii"))
        await writer.drain()
        return cls(reader, writer)

    async def send(self, message: dict[str, Any]) -> None:
        payload = json.dumps(message, separators=(",", ":"), ensure_ascii=True).encode("utf-8")
        header = bytearray([0x81])
        if len(payload) < 126:
            header.append(len(payload))
        elif len(payload) <= 0xFFFF:
            header.append(126)
            header.extend(struct.pack("!H", len(payload)))
        else:
            header.append(127)
            header.extend(struct.pack("!Q", len(payload)))
        async with self.send_lock:
            self.writer.write(header + payload)
            await self.writer.drain()

    async def receive(self) -> dict[str, Any]:
        while True:
            head = await self.reader.readexactly(2)
            opcode, masked, size = head[0] & 0x0F, bool(head[1] & 0x80), head[1] & 0x7F
            if size == 126:
                size = struct.unpack("!H", await self.reader.readexactly(2))[0]
            elif size == 127:
                size = struct.unpack("!Q", await self.reader.readexactly(8))[0]
            mask = await self.reader.readexactly(4) if masked else b""
            payload = await self.reader.readexactly(size)
            if masked:
                payload = bytes(byte ^ mask[index % 4] for index, byte in enumerate(payload))
            if opcode == 0x8:
                raise EOFError("wrapper websocket closed")
            if opcode == 0x9:
                continue
            if opcode == 0x1:
                value = json.loads(payload.decode("utf-8"))
                if isinstance(value, dict) and value.get("brique_wrapper_frame") == "brique.wrapper/1":
                    value = value.get("message")
                if isinstance(value, dict):
                    return value

    async def close(self) -> None:
        self.writer.close()
        await self.writer.wait_closed()


class WrapperProcess:
    """One real configured wrapper process controlled by a FakeEngine experiment."""
    def __init__(self, engine: Any, instance_root: Path, context_ref: str, wrapper_name: str) -> None:
        self.engine, self.instance_root = engine, instance_root.resolve()
        self.capacity_context_ref, self.wrapper_name = context_ref, wrapper_name
        relative = context_ref.strip("/").split("/")[1:]
        self.capacity_context_dir = self.instance_root.joinpath(*relative)
        self.context_ref, self.context_dir, self.config = self._find_owner()
        self.peer: _Peer | None = None
        self.server: asyncio.AbstractServer | None = None
        self.process: asyncio.subprocess.Process | None = None
        self.reader_task: asyncio.Task[Any] | None = None
        self.serve_tasks: set[asyncio.Task[Any]] = set()
        self.ready = asyncio.Event()
        self.pending: dict[str, asyncio.Future[dict[str, Any]]] = {}
        self._temporary = tempfile.TemporaryDirectory(prefix="brique-fake-wrapper-")
        self.work = Path(self._temporary.name)

    def _find_owner(self) -> tuple[str, Path, dict[str, Any]]:
        candidate = self.capacity_context_dir
        while candidate == self.instance_root or self.instance_root in candidate.parents:
            path = candidate / "context.json"
            if path.is_file():
                document = json.loads(path.read_text(encoding="utf-8"))
                wrappers = (((document.get("brique") or {}).get("engine_config") or {}).get("execution") or {}).get("wrappers") or []
                matches = [item for item in wrappers if isinstance(item, dict) and item.get("wrapper_name") == self.wrapper_name]
                if len(matches) == 1:
                    relative = candidate.relative_to(self.instance_root)
                    context_ref = "/" + "/".join((self.instance_root.name, *relative.parts))
                    return context_ref.rstrip("/"), candidate, matches[0]
                if len(matches) > 1:
                    raise RuntimeError(f"wrapper {self.wrapper_name!r} is configured more than once in {path}")
            if candidate == self.instance_root:
                break
            candidate = candidate.parent
        raise RuntimeError(f"wrapper {self.wrapper_name!r} has no owning configuration above {self.capacity_context_ref}")

    async def start(self) -> None:
        config = self.config

        async def connected(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
            if self.peer is not None:
                writer.close()
                return
            self.peer = await _Peer.accept(reader, writer)
            self.reader_task = asyncio.create_task(self._read_loop())

        self.server = await asyncio.start_server(connected, "127.0.0.1", 0)
        port = self.server.sockets[0].getsockname()[1]
        source = self.context_dir / "code" / self.wrapper_name
        mode = str(config.get("mode") or "interpreted")
        run = config.get("run") if isinstance(config.get("run"), dict) else {}
        command = [str(part) for part in run.get("cmd") or []]
        if not command:
            raise RuntimeError(f"wrapper {self.wrapper_name!r} has no run command")
        env_name = str(run.get("env_name") or "").strip()
        if env_name and command[0] in {"python", "python3"}:
            venv_python = self.instance_root.parent / "envs" / env_name / "venv" / "bin" / "python"
            if venv_python.is_file():
                command[0] = str(venv_python)
        if mode == "compiled":
            await self._build(config, source)
            cwd = self.context_dir / "build" / self.wrapper_name
        elif mode == "interpreted":
            cwd = source
        else:
            raise RuntimeError(f"unsupported wrapper mode {mode!r}")
        environment = dict(os.environ)
        environment.update({str(key): str(value) for key, value in (run.get("env") or {}).items()})
        environment.update({
            "BRIQUE_CTX_DIR": str(self.context_dir), "BRIQUE_CTX_ID": self.context_ref,
            "BRIQUE_WRAPPER_NAME": self.wrapper_name, "BRIQUE_WRAPPER_SRC_DIR": str(source),
            "BRIQUE_WRAPPER_BUILD_DIR": str(self.context_dir / "build" / self.wrapper_name),
            "BRIQUE_WORKDIR": str(self.work), "BRIQUE_WS_URL": f"ws://127.0.0.1:{port}",
        })
        if run.get("store") is True:
            store = self.work / "store"
            store.mkdir(parents=True, exist_ok=True)
            environment["BRIQUE_WRAPPER_STORE"] = str(store)
        self.process = await asyncio.create_subprocess_exec(*command, cwd=str(cwd), env=environment, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE)
        try:
            ready_task = asyncio.create_task(self.ready.wait())
            exit_task = asyncio.create_task(self.process.wait())
            done, pending = await asyncio.wait(
                {ready_task, exit_task},
                timeout=max(1.0, float(config.get("ready_timeout_ms", 5000)) / 1000),
                return_when=asyncio.FIRST_COMPLETED,
            )
            for task in pending:
                task.cancel()
            if ready_task not in done or not ready_task.result():
                if self.process.returncode is None:
                    self.process.terminate()
                    await self.process.wait()
                stderr = await self.process.stderr.read() if self.process.stderr is not None else b""
                raise RuntimeError(stderr.decode("utf-8", errors="replace")[-4000:] or "readiness timeout")
        except BaseException:
            await self.close()
            raise

    async def _build(self, config: dict[str, Any], source: Path) -> None:
        build = config.get("build") if isinstance(config.get("build"), dict) else {}
        command = [str(part) for part in build.get("cmd") or []]
        if not command:
            return
        target = self.context_dir / "build" / self.wrapper_name
        target.mkdir(parents=True, exist_ok=True)
        environment = dict(os.environ, BRIQUE_WRAPPER_BUILD_DIR=str(target))
        process = await asyncio.create_subprocess_exec(*command, cwd=str(source), env=environment)
        if await process.wait() != 0:
            raise RuntimeError(f"build of wrapper {self.wrapper_name!r} failed")

    async def call(
        self,
        capacity_ref: str,
        params: dict[str, Any],
        timeout_s: float = 30.0,
        *,
        caller_context: str = "/root/validation",
        caller_capacity: str = "capacity.validate",
    ) -> dict[str, Any]:
        if self.peer is None or not self.ready.is_set():
            raise RuntimeError("wrapper is not ready")
        intention_id = f"fake-{self.engine.next_revision()}"
        capacity_context, _, capacity = capacity_ref.rpartition("/")
        owner_parts = [part for part in self.context_ref.split("/") if part]
        call_parts = [part for part in capacity_context.split("/") if part]
        if call_parts[:len(owner_parts)] != owner_parts:
            raise ValueError(f"{capacity_ref} is outside wrapper owner {self.context_ref}")
        target_relative_context = "/".join(call_parts[len(owner_parts):])
        future = asyncio.get_running_loop().create_future()
        self.pending[intention_id] = future
        await self.peer.send({"kind": "intention", "ts": _now(), "intention": {
            "intention_id": intention_id, "await_response": True,
            "to": {"context": f"@wrapper_{self.wrapper_name}:/{target_relative_context}", "cap": capacity, "type": "user"},
            "from": {"context": caller_context, "cap": caller_capacity, "type": "user"},
            "identity": {"id": "validation_capacity_validation", "kind": "wrapper"},
            "params": params, "matters": [],
            "correlation": {"root_intention_id": intention_id, "parent_intention_id": ""},
        }})
        response = await asyncio.wait_for(future, timeout_s)
        if response.get("status") == "error":
            error = response.get("error") or {}
            from .fake_engine import FakeEngineError
            raise FakeEngineError(str(error.get("code") or "internal"), str(error.get("message") or "wrapper error"), error.get("details"))
        return response.get("payload") if isinstance(response.get("payload"), dict) else {}

    def serves(self, capacity_ref: str) -> bool:
        """Whether the experimental Instance assigns this Capacity to this wrapper."""
        context, _, name = capacity_ref.rpartition("/")
        if context != self.context_ref and not context.startswith(self.context_ref + "/"):
            return False
        relative = context[len(self.context_ref):].strip("/")
        path = self.context_dir / relative / "capacity" / f"{name}.json"
        try:
            metadata = json.loads(path.read_text(encoding="utf-8"))["brique"]
        except (OSError, ValueError, KeyError):
            return False
        return metadata.get("wrapper") == self.wrapper_name and metadata.get("rel_ctx", "") == relative

    async def forward_local(self, intention: dict[str, Any], timeout_s: float = 30.0) -> dict[str, Any]:
        """Route an intercepted same-wrapper call back through its owning runtime.

        Same-wrapper transit deliberately uses one-shot ``@object`` references.
        Only that runtime can resolve them, so a fake engine must preserve the
        normal local routing boundary instead of handing the opaque reference to
        a Python substitution.
        """
        if self.peer is None or not self.ready.is_set():
            raise RuntimeError("wrapper is not ready")
        forwarded = copy.deepcopy(intention)
        target = forwarded.get("to") if isinstance(forwarded.get("to"), dict) else {}
        absolute = str(target.get("context") or "")
        owner_parts = [part for part in self.context_ref.split("/") if part]
        target_parts = [part for part in absolute.split("/") if part]
        if target_parts[:len(owner_parts)] != owner_parts:
            raise ValueError(f"{absolute} is outside wrapper owner {self.context_ref}")
        relative = "/".join(target_parts[len(owner_parts):])
        target["context"] = f"@wrapper_{self.wrapper_name}:/{relative}"
        forwarded["to"] = target
        intention_id = str(forwarded.get("intention_id") or "")
        if not intention_id or intention_id in self.pending:
            raise RuntimeError("forwarded intention has no unique id")
        future = asyncio.get_running_loop().create_future()
        self.pending[intention_id] = future
        await self.peer.send({"kind": "intention", "ts": _now(), "intention": forwarded})
        try:
            response = await asyncio.wait_for(future, timeout_s)
        finally:
            self.pending.pop(intention_id, None)
        return {"kind": "response", "ts": _now(), "response": response}

    async def _read_loop(self) -> None:
        assert self.peer is not None
        try:
            while True:
                message = await self.peer.receive()
                if message.get("kind") == "response":
                    response = message.get("response") or {}
                    future = self.pending.get(str(response.get("intention_id") or ""))
                    if future is not None and response.get("status") != "running":
                        self.pending.pop(str(response.get("intention_id")), None)
                        if not future.done():
                            future.set_result(response)
                    continue
                intention = message.get("intention") if message.get("kind") == "intention" else None
                if not isinstance(intention, dict):
                    continue
                to = intention.get("to") or {}
                if to.get("type") == "execution" and to.get("cap") == "wrapper_ready":
                    self.ready.set()
                    continue
                # Keep reading while the wrapper serves a nested call to itself.
                # Awaiting it here deadlocks: the nested response arrives on this
                # same websocket and must be consumed by this loop.
                task = asyncio.create_task(self._serve_intention(intention))
                self.serve_tasks.add(task)
                # Keep completed tasks until close(): gathering them there
                # retrieves failures and prevents a late socket shutdown from
                # becoming an unobserved "Task exception was never retrieved".
        except (EOFError, asyncio.IncompleteReadError, ConnectionError):
            return

    async def _serve_intention(self, intention: dict[str, Any]) -> None:
        assert self.peer is not None
        response = await self.engine._wrapper_intention(intention, self.context_ref)
        await self.peer.send(response)

    async def close(self) -> None:
        for future in tuple(self.pending.values()):
            if not future.done():
                future.set_exception(RuntimeError(f"wrapper {self.wrapper_name} stopped before answering"))
        self.pending.clear()
        if self.process is not None and self.process.returncode is None:
            self.process.terminate()
            try:
                await asyncio.wait_for(self.process.wait(), 2.0)
            except asyncio.TimeoutError:
                self.process.kill()
                await self.process.wait()
        if self.reader_task is not None:
            self.reader_task.cancel()
            await asyncio.gather(self.reader_task, return_exceptions=True)
        for task in tuple(self.serve_tasks):
            task.cancel()
        if self.serve_tasks:
            await asyncio.gather(*tuple(self.serve_tasks), return_exceptions=True)
        self.serve_tasks.clear()
        if self.peer is not None:
            try:
                await self.peer.close()
            except (BrokenPipeError, ConnectionError):
                pass
        if self.server is not None:
            self.server.close()
            await self.server.wait_closed()
        self._temporary.cleanup()
