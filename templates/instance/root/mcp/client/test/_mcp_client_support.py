from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import socket
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ClientGatewayContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT


class LocalMCPGatewayContract(ClientGatewayContract):
    async def configure_experiment(self):
        self.key_dir = tempfile.TemporaryDirectory(prefix="brique-mcp-contract-key-")
        self.addCleanup(self.key_dir.cleanup)
        self.private_key = Path(self.key_dir.name) / "authority.pem"
        generated = await asyncio.create_subprocess_exec(
            "openssl", "genpkey", "-algorithm", "ED25519", "-out", str(self.private_key),
            stdout=asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.PIPE,
        )
        _, error = await generated.communicate()
        if generated.returncode != 0:
            raise RuntimeError(error.decode("utf-8", errors="replace"))
        exported = await asyncio.create_subprocess_exec(
            "openssl", "pkey", "-in", str(self.private_key), "-pubout", "-outform", "DER",
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        public_der, error = await exported.communicate()
        if exported.returncode != 0 or len(public_der) < 32:
            raise RuntimeError(error.decode("utf-8", errors="replace") or "invalid Ed25519 public key")
        self.authority_public_key = base64.urlsafe_b64encode(public_der[-32:]).rstrip(b"=").decode("ascii")

        sock = socket.socket()
        sock.bind(("127.0.0.1", 0))
        self.server_port = sock.getsockname()[1]
        sock.close()
        source = INSTANCE_ROOT / "mcp" / "client" / "code" / "client_mcp_gateway"
        command = ["go", "run", "./testserver", "-addr", f"127.0.0.1:{self.server_port}"]
        if self._testMethodName == "test_projection_stops_at_its_global_tool_bound":
            command.extend(["-many-tools", "45"])
        self.mcp_server = await asyncio.create_subprocess_exec(
            *command,
            cwd=str(source),
            stdout=asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
        )
        self.addAsyncCleanup(self._stop_mcp_server)
        for _ in range(200):
            try:
                reader, writer = await asyncio.open_connection("127.0.0.1", self.server_port)
                writer.close()
                await writer.wait_closed()
                return
            except OSError:
                if self.mcp_server.returncode is not None:
                    raise RuntimeError("the local MCP contract server stopped during startup")
                await asyncio.sleep(0.05)
        raise RuntimeError("the local MCP contract server did not start")

    async def _stop_mcp_server(self):
        if self.mcp_server.returncode is None:
            self.mcp_server.terminate()
            try:
                await asyncio.wait_for(self.mcp_server.wait(), 2)
            except asyncio.TimeoutError:
                self.mcp_server.kill()
                await self.mcp_server.wait()

    async def prepare_wrapper(self, wrapper):
        if self._testMethodName == "test_panic_after_transmitting_is_committed_conservatively":
            build = wrapper.config["build"]["cmd"]
            build[2:2] = ["-tags", "brique_contract_test"]
            wrapper.config["run"]["env"]["BRIQUE_CONTRACT_FAULT"] = "panic_after_transmitting"
        store = wrapper.work / "store"
        store.mkdir(parents=True, exist_ok=True)
        registry = {
            "format": "brique-mcp-registry",
            "version": 7,
            "authority_public_key": self.authority_public_key,
            "plans": ["/root/mcp/client/capacity/contract"],
            "servers": {
                "crm": {
                    "transport": "streamable_http",
                    "endpoint": f"http://127.0.0.1:{self.server_port}/mcp",
                    "allow_private_network": True,
                    "auth": {"mode": "none"},
                    "limits": {"call_deadline_s": 1, "result_inline_bytes": 1024},
                    "catalog": (
                        {"mode": "all"}
                        if self.CAPACITY_REF.endswith("/call") or self._testMethodName == "test_projection_stops_at_its_global_tool_bound"
                        else {"mode": "explicit", "tools": ["customer_read"]}
                    ),
                    "tools": {"customer_read": {"arguments": {"deny": ["password"]}}},
                },
                "disabled": {
                    "enabled": False,
                    "transport": "streamable_http",
                    "endpoint": f"http://127.0.0.1:{self.server_port}/mcp",
                    "allow_private_network": True,
                    "auth": {"mode": "none"},
                    "catalog": {"mode": "all"},
                },
                "broken": {
                    "transport": "streamable_http",
                    "endpoint": "http://127.0.0.1:1/mcp",
                    "allow_private_network": True,
                    "auth": {"mode": "none"},
                    "limits": {"call_deadline_s": 1},
                    "catalog": {"mode": "all"},
                },
            },
        }
        (store / "registry.json").write_text(json.dumps(registry), encoding="utf-8")

    async def signed_envelope(self, call_id, projection_id, tool, arguments_json):
        claims = {
            "call_id": call_id,
            "projection_id": projection_id,
            "tool": tool,
            "args_sha256": hashlib.sha256(arguments_json.encode("utf-8")).hexdigest(),
            "pilot": "/root/test/pilot",
            "continuity": "contract",
            "exp": int(time.time()) + 300,
            "nonce": call_id + "-nonce",
        }
        raw = json.dumps(claims, separators=(",", ":")).encode("utf-8")
        claims_part = base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")
        message_path = Path(self.key_dir.name) / f"{call_id}.message"
        message_path.write_bytes(("BRIQUE-MCP-AUTHORITY-V1\n" + claims_part).encode("ascii"))
        signer = await asyncio.create_subprocess_exec(
            "openssl", "pkeyutl", "-sign", "-rawin", "-inkey", str(self.private_key), "-in", str(message_path),
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        signature, error = await signer.communicate()
        if signer.returncode != 0:
            raise RuntimeError(error.decode("utf-8", errors="replace"))
        return claims_part + "." + base64.urlsafe_b64encode(signature).rstrip(b"=").decode("ascii")
