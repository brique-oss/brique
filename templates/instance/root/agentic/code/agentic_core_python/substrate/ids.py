from __future__ import annotations

import re
import secrets
import time
import uuid
from datetime import datetime, timezone
from typing import NamedTuple

from .errors import InvalidRequest

_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.\-]*$")

CONTEXT = "/root/agentic"
STRUCTURE_ID = "continuities"
# The Matter whose text opens every continuity: the cognitive frame of a pilot (kind framework).
FRAMEWORK_CONTEXT, FRAMEWORK_MATTER = "/root/agentic/prompt", "pilot_framework"


class MatterIds(NamedTuple):
    continuity: str     # the header
    mailbox: str
    runtime: str
    journal: str        # the durable stream of the continuity, JSON Lines


def check_continuity_id(continuity_id) -> str:
    """continuity_id is the logical key; it must be usable inside a Matter name."""
    value = str(continuity_id or "").strip()
    if not value or not _ID_RE.match(value) or ".." in value:
        raise InvalidRequest("continuity_id is missing or not a valid identifier", details={"continuity_id": continuity_id})
    return value


def matter_ids(continuity_id: str) -> MatterIds:
    cid = check_continuity_id(continuity_id)
    return MatterIds(f"continuity_{cid}", f"mailbox_{cid}", f"runtime_{cid}", f"journal_{cid}")


# The only sources of time and randomness of agentic_core, behind one replaceable object: the conformance corpus puts fixed sequences in
# their place, so that the Python and Rust implementations can be compared call for call (root/agentic/vectors).
class SystemSource:
    def utc_datetime(self) -> datetime:
        return datetime.now(timezone.utc)

    def unix_seconds(self) -> int:
        return int(time.time())

    def random_bytes(self, count: int) -> bytes:
        return secrets.token_bytes(count)

    def hex16(self) -> str:
        return uuid.uuid4().hex[:16]


SOURCE = SystemSource()


def utc_datetime() -> datetime:
    return SOURCE.utc_datetime()


def unix_seconds() -> int:
    return SOURCE.unix_seconds()


def random_bytes(count: int) -> bytes:
    return SOURCE.random_bytes(count)


def now() -> str:
    return utc_datetime().isoformat(timespec="milliseconds").replace("+00:00", "Z")


def new_run_id(owner: str = "") -> str:
    """run_<hex>, and @<wrapper> when the wrapper that holds the run is known: a wrapper that does not know the run asks its owner."""
    return f"run_{SOURCE.hex16()}" + (f"@{owner}" if owner else "")


def new_id(prefix: str) -> str:
    return f"{prefix}_{SOURCE.hex16()}"
