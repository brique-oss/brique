"""Hard crashes: the process of the agentic_core wrapper is killed with SIGKILL, with no chance to stop cleanly.

The engine does not restart a dead wrapper by itself: it starts a new one at the next call addressed to it. What the dead process
leaves is the durable state only (the Matters of the continuities), which is what the scenarios check.
"""
import os
import signal
import subprocess
import sys
import time
import unittest

CONTEXT = "/root/agentic"
# the agentic capacities run in agentic_core_python or agentic_core_rust, as their descriptors say: the wrapper killed is the one that runs
# pilot.activate (BRIQUE_IT_CRASH_WRAPPER to say another)
WRAPPERS = ("agentic_core_python", "agentic_core_rust")


def _crash_target() -> str:
    from .driver import wrapper_of
    return os.environ.get("BRIQUE_IT_CRASH_WRAPPER", "") or wrapper_of("pilot.activate")


WRAPPER = _crash_target()
ON_MAC = sys.platform == "darwin"
SKIP_HARD_KILL = not ON_MAC
SKIP_HARD_KILL_REASON = "finding the wrapper process by its environment uses `ps eww` (macOS)"


def wrapper_pids():
    """The processes of the agentic wrappers (BRIQUE_IT_CRASH_WRAPPER, or both): the ones whose environment names one and its context."""
    out = subprocess.run(["ps", "eww", "-ax", "-o", "pid=,command="], capture_output=True, text=True).stdout
    names = (WRAPPER,) if WRAPPER else WRAPPERS
    pids = []
    for line in out.splitlines():
        tokens = set(line.split())
        if any(f"BRIQUE_WRAPPER_NAME={name}" in tokens for name in names) and f"BRIQUE_CTX_ID={CONTEXT}" in tokens:
            pids.append(int(line.split()[0]))
    return pids


def kill_wrapper(timeout: float = 5.0) -> int:
    """SIGKILL the one running wrapper and wait until the process is gone. Returns its pid."""
    pids = wrapper_pids()
    if len(pids) != 1:
        raise unittest.SkipTest(f"expected exactly one agentic wrapper process ({WRAPPER or ' or '.join(WRAPPERS)}), found {pids}")
    os.kill(pids[0], signal.SIGKILL)
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            os.kill(pids[0], 0)
        except ProcessLookupError:
            return pids[0]
        time.sleep(0.02)
    raise AssertionError(f"the wrapper process {pids[0]} did not die")
