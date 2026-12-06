from __future__ import annotations

import asyncio
import os
import sys
from pathlib import Path


def _wrapper_lib() -> Path:
    override = os.environ.get("BRIQUE_WRAPPER_LIB", "").strip()
    if override:
        return Path(override).resolve()
    here = Path(__file__).resolve().parent
    for ancestor in (here, *here.parents):
        candidate = ancestor / "wrapper" / "python" / "lib"
        if (candidate / "wrapper" / "__init__.py").is_file():
            return candidate
    raise RuntimeError("wrapper/python/lib not found")


sys.path.insert(0, str(_wrapper_lib()))

from wrapper.runtime import WrapperRuntime  # noqa: E402


async def _amain() -> int:
    return await WrapperRuntime().run()


if __name__ == "__main__":
    try:
        raise SystemExit(asyncio.run(_amain()))
    except KeyboardInterrupt:
        raise SystemExit(0)
