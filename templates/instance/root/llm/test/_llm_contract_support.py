from __future__ import annotations

import asyncio
import hashlib
import json
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[2]
CONFIGURATION = {
    "default_provider": "anthropic",
    "default_level": "fast",
    "providers": {
        "anthropic": {
            "levels": {
                "fast": {"model": "claude-haiku-test", "effort": "low"},
                "deep": {"model": "claude-deep-test", "effort": "high"},
            }
        }
    },
}


class LlmContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    MATTERS = {"model_configuration": CONFIGURATION}
