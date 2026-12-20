"""Reusable unittest base for exercising descriptor-selected wrappers."""
from __future__ import annotations

import unittest
from pathlib import Path
from typing import Any

from .environment import Experiment
from .fake_engine import FakeEngine


JSON_MATTER = {"functional": {"format": "json"}, "brique": {}}


class ConfiguredWrapperContract(unittest.IsolatedAsyncioTestCase):
    """Launch the wrapper selected by CAPACITY_REF behind a fresh FakeEngine."""

    CAPACITY_REF = ""
    INSTANCE_ROOT: Path | None = None
    MATTERS: dict[str, Any] = {}
    MATTER_CONTEXT = ""

    async def asyncSetUp(self) -> None:
        if not self.CAPACITY_REF.startswith("/") or self.INSTANCE_ROOT is None:
            raise RuntimeError("ConfiguredWrapperContract requires CAPACITY_REF and INSTANCE_ROOT")
        self.experiment = Experiment(FakeEngine())
        self.engine = await self.experiment.__aenter__()
        self.context, _, _ = self.CAPACITY_REF.rpartition("/")
        self.matter_context = self.MATTER_CONTEXT or self.context
        self.port = self.engine.port("contract", self.context)
        for name, content in self.MATTERS.items():
            await self.port.matter_create(name, JSON_MATTER, content, context=self.matter_context)
        await self.configure_experiment()
        self.wrapper = await self.engine.launch_wrapper(
            self.INSTANCE_ROOT,
            self.CAPACITY_REF,
            prepare=self.prepare_wrapper,
        )

    async def configure_experiment(self) -> None:
        """Override to install substitutions or construct additional preconditions."""

    async def prepare_wrapper(self, wrapper: Any) -> None:
        """Override to prepare the wrapper work/store before its process starts."""

    async def asyncTearDown(self) -> None:
        await self.experiment.__aexit__(None, None, None)

    async def call(self, params: dict[str, Any]) -> dict[str, Any]:
        return await self.port.call_capacity(self.CAPACITY_REF, params)

    async def response(self, params: dict[str, Any]) -> dict[str, Any]:
        return await self.port.call_capacity_response(self.CAPACITY_REF, params)

    async def matter(self, name: str) -> Any:
        return (await self.port.matter_read(name, self.matter_context)).content
