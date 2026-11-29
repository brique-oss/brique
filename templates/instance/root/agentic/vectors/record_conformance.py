"""Records the conformance corpus of the agentic capacities from their Python implementation.

The agentic capacities exist twice: agentic_core_python and agentic_core_rust, the same capacities with the same behavior. What a
capacity does is what it asks of the engine and what it answers, so the corpus records, for every run of a capacity in the contract tests
of the Python implementation:

  * the capacity, its parameters, and the process-local liveness table when it starts;
  * every call it makes through its port (the engine seen by agentic_core: matter.*, structure.*, capacity calls, wakes), with its
    arguments in order and what the engine answered (a value or an error);
  * its outcome: the payload, or the typed error (code, reason, details, message).

The Rust implementation replays each run against a port that serves the recorded answers and must make the same calls with the same
arguments and give the same outcome. Time and randomness come from substrate/ids.py SOURCE, replaced here by fixed sequences that the
Rust tests reproduce (FixedSource below).

Run with the instance venv, from anywhere:

    <instance venv>/bin/python root/agentic/vectors/record_conformance.py

then review the summary it prints; the corpus is agentic_conformance.json.gz next to this file.
"""
from __future__ import annotations

import asyncio
import contextvars
import copy
import gzip
import importlib
import inspect
import json
import os
import shutil
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional

HERE = os.path.dirname(os.path.abspath(__file__))
AGENTIC = os.path.dirname(HERE)
CODE = os.path.join(AGENTIC, "code", "agentic_core_python")
MEMORY_CODE = os.path.join(AGENTIC, "memory", "code", "agentic_core_python")
REQUIREMENT_CODE = os.path.join(AGENTIC, "requirement", "code", "agentic_core_python")
WRAPPER_LIB = os.path.normpath(os.path.join(AGENTIC, "..", "..", "wrapper", "python", "lib"))
CORPUS = os.path.join(HERE, "agentic_conformance.json.gz")
for path in (WRAPPER_LIB, MEMORY_CODE, REQUIREMENT_CODE, os.path.join(CODE, "tests"), CODE):
    if path not in sys.path:
        sys.path.insert(0, path)

from substrate import ids, inference_window, liveness  # noqa: E402
from substrate.errors import AgenticError  # noqa: E402

# The capacities of agentic_core: module -> capacity name.
CAPACITY_MODULES = ("continuity_create", "continuity_delete", "continuity_project", "continuity_stranded", "continuity_succeed",
                    "input_answer", "input_request", "mailbox_ack", "mailbox_read", "mailbox_release", "mailbox_send",
                    "memory_memorize", "memory_perceive", "memory_prepare", "memory_read",
                    "pilot_activate", "pilot_infer", "pilot_launch", "reading_mark",
                    "requirement_emit", "requirement_perceive", "requirement_prepare", "requirement_read", "requirement_resolve")

# The port methods a capacity calls (substrate/port.py BriquePort, and the fake engine's FakePort in the tests).
PORT_METHODS = ("matter_read", "matter_read_text", "matter_read_many", "matter_stat", "matter_create_empty", "matter_read_lines",
                "matter_append_lines", "matter_objective", "matter_exists", "matter_create", "matter_create_raw", "matter_write",
                "matter_delete", "structure_read", "structure_patch", "call_capacity", "call_capacity_response", "wake", "fire_and_forget")

EPOCH = datetime(2026, 1, 1, tzinfo=timezone.utc)
# The environment a run reads (the MCP authority key of the gateway envelopes).
ENVIRONMENT = ("MCP_AUTHORITY_KEY",)
RECORDINGS = 6      # every test is recorded this many times; a scenario that differs between them depends on timing and is set apart


class FixedSource:
    """Time and randomness as fixed sequences: each source counts its own calls. The Rust tests reproduce exactly this."""

    def __init__(self) -> None:
        self.clock = self.seconds = self.random = self.hex = 0

    def utc_datetime(self) -> datetime:
        self.clock += 1
        return EPOCH + timedelta(milliseconds=self.clock)

    def unix_seconds(self) -> int:
        self.seconds += 1
        return int(EPOCH.timestamp()) + self.seconds

    def random_bytes(self, count: int) -> bytes:
        self.random += 1
        return bytes((self.random + i) % 256 for i in range(count))

    def hex16(self) -> str:
        self.hex += 1
        return f"{self.hex:016x}"


current_run: contextvars.ContextVar[Optional[Dict[str, Any]]] = contextvars.ContextVar("current_run", default=None)
# Set while a port call_capacity* awaits its callee: a run started under it runs inline, inside that call of its caller.
inline_call: contextvars.ContextVar[Optional[int]] = contextvars.ContextVar("inline_call", default=None)
INLINE_METHODS = ("call_capacity", "call_capacity_response")


class Recording:
    def __init__(self) -> None:
        self.runs: List[Dict[str, Any]] = []
        self.running: List[Dict[str, Any]] = []
        self.cache: Dict[str, int] = {}
        self.outside: set = set()          # continuities a test wrote in outside any run, since the last run started


RECORDING = Recording()


def plain(value: Any) -> Any:
    """A JSON form of what a port answers: the views of substrate.port as objects tagged with their type."""
    if hasattr(value, "_asdict") and hasattr(value, "_fields"):
        return {"_view": type(value).__name__, **{k: plain(v) for k, v in value._asdict().items()}}
    if isinstance(value, dict):
        return {str(k): plain(v) for k, v in value.items()}
    if isinstance(value, (list, tuple)):
        return [plain(v) for v in value]
    if isinstance(value, (str, int, float, bool)) or value is None:
        return value
    if isinstance(value, bytes):
        return {"_bytes": value.hex()}
    return {"_repr": repr(value)}


def failure(exc: BaseException) -> Dict[str, Any]:
    if isinstance(exc, AgenticError):
        return {"type": type(exc).__name__, "code": exc.code, "reason": exc.reason, "details": plain(exc.details), "message": exc.message}
    code = getattr(exc, "code", None)
    details = getattr(exc, "details", None)
    if code is not None:              # a typed call error of the wrapper library (CapacityCallError and its kinds)
        return {"type": type(exc).__name__, "code": code, "details": plain(details), "message": str(exc)}
    return {"type": type(exc).__name__, "message": str(exc)}


def caller_of(frame: Any) -> Optional[str]:
    """Who made a call recorded in a run: None for the capacity; "fake" for the fake engine itself (its wake is a fire_and_forget, its
    call_capacity_response a call_capacity: one call of the capacity recorded twice); "test" for a test that acts inside the run (another
    writer that interferes with a guarded write, a plan a scenario plays). The Rust replay makes only the calls of the capacity."""
    path = os.path.abspath(frame.f_code.co_filename) if frame is not None else ""
    if path.endswith(os.sep + "fake_engine.py"):
        return "fake"
    name = os.path.basename(path)
    if os.sep + "tests" + os.sep in path and (name.startswith("test_") or name.endswith("_scenarios.py")):     # a test, or a mixin of scenarios
        return "test"
    return None


def beside_task() -> bool:
    """Is the current task work a run started beside it: an awaited invocation of pilot.activate, or a wake of the port? (The task that
    builds an in-memory continuity is awaited by the run that asked for it: its calls are the run's.)"""
    try:
        task = asyncio.current_task()
    except RuntimeError:
        return False
    import pilot_activate
    from substrate import port as port_module
    return task is not None and (task in pilot_activate._background or task in port_module._WAKES)


def record_port_method(cls: type, name: str) -> None:
    original = getattr(cls, name)
    signature = inspect.signature(original)

    async def recorded(self, *args, **kwargs):
        run = current_run.get()
        if run is None:
            return await original(self, *args, **kwargs)
        bound = signature.bind(self, *args, **kwargs)
        bound.apply_defaults()            # an argument left to its default and the same value given are the same call
        arguments = {k: ("<callable>" if callable(v) else plain(copy.deepcopy(v))) for k, v in list(bound.arguments.items())[1:]}
        call: Dict[str, Any] = {"method": name, "args": arguments}
        by = caller_of(sys._getframe(1))
        if by:
            call["by"] = by
        if beside_task():
            call["beside"] = True              # made by work the run started beside it (an awaited invocation, a wake), not by the run itself
        on_refused = bound.arguments.get("on_refused")
        if callable(on_refused):
            async def told(error, _told=on_refused):
                call["refused_with"] = plain(copy.deepcopy(error))      # the answer of a wake that stayed refused: its handler runs now
                return await _told(error)
            bound.arguments["on_refused"] = told
        run["calls"].append(call)
        token = inline_call.set(len(run["calls"]) - 1) if name in INLINE_METHODS else None
        try:
            result = await original(*bound.args, **bound.kwargs)
        except BaseException as exc:
            call["error"] = failure(exc)
            raise
        finally:
            if token is not None:
                inline_call.reset(token)
        call["result"] = plain(copy.deepcopy(result))
        return result

    recorded.__wrapped__ = original
    setattr(cls, name, recorded)


def seeded_of(port: Any, cache: Dict[str, int]) -> Dict[str, List[Dict[str, Any]]]:
    """The lines of the journal of the continuities in memory that the runs did not leave there as they are (a test built one itself, or
    wrote in a journal beside the runs): the replay builds the same objects from them."""
    engine = getattr(port, "engine", None)
    out = {}
    for cid, count in cache.items():
        if engine is not None and (RECORDING.cache.get(cid) != count or cid in RECORDING.outside):
            journal = engine.matters.get(f"journal_{cid}") or {}
            out[cid] = copy.deepcopy((journal.get("lines") or [])[:count])
    return out


def cache_of(port: Any) -> Dict[str, int]:
    """The continuities this process keeps in memory when a run starts: id -> lines of the journal the object reflects."""
    home = getattr(getattr(port, "owner", None), "_agentic_continuities", None) or {}
    return {cid: obj.line_count for cid, obj in (home.get("objects") or {}).items()}


def source_state() -> Dict[str, int]:
    source = ids.SOURCE
    return {k: getattr(source, k) for k in ("clock", "seconds", "random", "hex")} if isinstance(source, FixedSource) else {}


# The modules whose numeric constants (limits, delays) a test may change: name of the module -> module, set by install().
TUNABLE_MODULES: Dict[str, Any] = {}
BASELINE: Dict[str, Any] = {}


def numeric_constants() -> Dict[str, Any]:
    out = {}
    for module_name, module in TUNABLE_MODULES.items():
        for name, value in vars(module).items():
            if name.isupper() and isinstance(value, (int, float)) and not isinstance(value, bool):
                out[f"{module_name}.{name}"] = value
    return out


def tunables() -> Dict[str, Any]:
    """The constants a test changed from their value at load (a shorter delay, a lower bound): module.NAME -> value."""
    return {k: v for k, v in numeric_constants().items() if BASELINE.get(k) != v}


def window_state() -> Dict[str, List[str]]:
    return {cid: sorted(ids_) for cid in list(inference_window._windows) if (ids_ := inference_window.reserved_ids(cid))}


def record_capacity(module: Any) -> None:
    original = module.run
    capacity = getattr(module, "CAP", module.__name__)

    async def run(port, params):
        parent = current_run.get()
        ancestors = []
        while parent is not None:
            ancestors.append(id(parent))
            parent = parent.get("_parent")
        parent = current_run.get()
        entry: Dict[str, Any] = {"capacity": capacity, "params": plain(copy.deepcopy(params)), "live": dict(liveness._live),
                                 "parent": RECORDING.runs.index(parent) if parent is not None else None,
                                 # another run of the scenario is under way and is not one of the callers of this one
                                 "parallel": any(id(r) not in ancestors for r in RECORDING.running),
                                 "from_cap": getattr(port, "from_cap", None), "calls": [], "_parent": parent,
                                 "env": {k: os.environ[k] for k in ENVIRONMENT if os.environ.get(k)},
                                 # inline: started by the call_capacity* (index) of its caller, which awaited it; else started on its own
                                 "inline_in_call": inline_call.get() if parent is not None else None,
                                 "cache": cache_of(port),
                                 "seeded": seeded_of(port, cache_of(port)),
                                 # the calls each fixed source answered so far: the test itself may take time or identifiers between runs
                                 "source": source_state(),
                                 # the reservations of the inference windows: what pilot.activate absorbs (a test may change them itself)
                                 "window": window_state(),
                                 "tunables": tunables()}
        RECORDING.outside.clear()
        RECORDING.runs.append(entry)
        RECORDING.running.append(entry)
        token = current_run.set(entry)
        inline_token = inline_call.set(None)       # the calls of this run are its own
        try:
            payload = await original(port, params)
        except BaseException as exc:
            entry["outcome"] = {"error": failure(exc)}
            raise
        else:
            entry["outcome"] = {"ok": plain(copy.deepcopy(payload))}
            return payload
        finally:
            RECORDING.cache = cache_of(port)       # what the runs left in memory
            inline_call.reset(inline_token)
            current_run.reset(token)
            RECORDING.running.remove(entry)

    run.__wrapped__ = original
    module.run = run


def record_file_function(module: Any, name: str, method: str, arguments) -> None:
    """A substance file read or written by a memory capacity: recorded like a call of its port (the Rust implementation makes it through
    its port)."""
    original = getattr(module, name)

    def recorded(*args):
        run = current_run.get()
        if run is None:
            return original(*args)
        call: Dict[str, Any] = {"method": method, "args": arguments(*args)}
        run["calls"].append(call)
        try:
            result = original(*args)
        except BaseException as exc:
            call["error"] = failure(exc)
            raise
        call["result"] = plain(result)
        return result

    setattr(module, name, recorded)


WORLD = "/tmp/agentic_conformance_world"      # a fixed path: the corpus is the same on every machine
WORLDS = [0]


def fixed_world_dir(prefix: str = "", **_: Any) -> str:
    """The folders of the memory tests at fixed paths: the paths they give back are the same from one recording to the next."""
    WORLDS[0] += 1
    path = os.path.join(WORLD, f"{prefix}{WORLDS[0]}")
    shutil.rmtree(path, ignore_errors=True)
    os.makedirs(path)
    return path


def install() -> None:
    import fake_engine
    from substrate import memory
    # the memory tests import their world as tests.memory_world: both module objects carry the recorded port
    worlds = [importlib.import_module(name) for name in ("memory_world", "tests.memory_world")]
    from substrate.port import BriquePort
    for name in PORT_METHODS:
        if hasattr(fake_engine.FakePort, name):
            record_port_method(fake_engine.FakePort, name)
        for world in worlds:
            if hasattr(world.WorldPort, name):
                record_port_method(world.WorldPort, name)
    record_file_function(memory, "read_file", "file_read", lambda path: {"path": path})
    # a test that writes in a journal outside any run (the pilot of a launched continuity, played by the test): noted for the next run
    from substrate import continuity_store
    append = continuity_store.append

    async def noted(port, cid, entries):
        if current_run.get() is None:
            RECORDING.outside.add(cid)
        return await append(port, cid, entries)
    continuity_store.append = noted
    record_file_function(memory, "write_atomically", "file_write", lambda path, value: {"path": path, "value": plain(copy.deepcopy(value))})
    tempfile.mkdtemp = fixed_world_dir        # the worlds call tempfile.mkdtemp
    # the tests of a refused wake put the wake of the real port on the fake one: it is recorded the same
    record_port_method(BriquePort, "wake")
    for name in CAPACITY_MODULES:
        record_capacity(importlib.import_module(name))
        TUNABLE_MODULES[name] = importlib.import_module(name)
    import substrate
    for name in ("continuity_store", "inference_window", "port", "mcp", "ledger", "pilot_ref", "pressure", "evocation", "jsonschema"):
        TUNABLE_MODULES[name] = importlib.import_module(f"substrate.{name}")
    BASELINE.update(numeric_constants())


def tests_of(suite: unittest.TestSuite):
    for item in suite:
        if isinstance(item, unittest.TestSuite):
            yield from tests_of(item)
        else:
            yield item


def record_once(test: unittest.TestCase) -> Optional[List[Dict[str, Any]]]:
    """The runs of one test, or None when it failed or was skipped."""
    RECORDING.runs, RECORDING.running, RECORDING.cache, RECORDING.outside = [], [], {}, set()
    WORLDS[0] = 0
    ids.SOURCE = FixedSource()
    result = unittest.TestResult()
    test.run(result)
    ids.SOURCE = ids.SystemSource()
    if result.errors or result.failures or result.skipped:
        return None
    for run in RECORDING.runs:
        run.pop("_parent", None)
    return RECORDING.runs


def record() -> Dict[str, Any]:
    install()
    loader = unittest.TestLoader()
    scenarios, unstable, failed = [], [], []
    for test in tests_of(loader.discover(os.path.join(CODE, "tests", "contract"), top_level_dir=CODE)):
        recordings = [record_once(test) for _ in range(RECORDINGS)]
        if any(r is None for r in recordings):
            failed.append(test.id())
            continue
        if not recordings[0]:
            continue
        texts = {json.dumps(r, sort_keys=True) for r in recordings}
        if len(texts) > 1:
            unstable.append(test.id())          # its calls depend on timing (a wait that polls): checked by the unit tests of each side
            continue
        # concurrent: runs of the scenario overlapped (asyncio interleaving decides the order of their calls); replayed loosely
        scenarios.append({"test": test.id(), "concurrent": any(r["parallel"] for r in recordings[0]), "runs": recordings[0]})
    return {"_comment": "Recorded from agentic_core_python by record_conformance.py: see its docstring.", "scenarios": scenarios,
            "unstable": unstable, "failed_while_recording": failed}


def check() -> int:
    """Records again and compares with the stored corpus: 0 when the Python implementation still behaves as recorded."""
    with gzip.open(CORPUS, "rt", encoding="utf-8") as handle:
        stored = json.load(handle)
    fresh = record()
    before = {s["test"]: json.dumps(s, sort_keys=True) for s in stored["scenarios"]}
    after = {s["test"]: json.dumps(s, sort_keys=True) for s in fresh["scenarios"]}
    timing = set(fresh["unstable"]) | set(stored["unstable"])      # found to depend on timing: not a change of behavior
    changed = sorted(t for t in before.keys() | after.keys() if before.get(t) != after.get(t) and t not in timing)
    for test in changed:
        print("changed:", test)
    print(f"{len(after)} scenarios, {len(changed)} changed")
    return 1 if changed else 0


if __name__ == "__main__":
    if "--check" in sys.argv:
        sys.exit(check())
    corpus = record()
    with gzip.open(CORPUS, "wt", encoding="utf-8") as handle:
        json.dump(corpus, handle, ensure_ascii=False, sort_keys=False)
    runs = [r for s in corpus["scenarios"] for r in s["runs"]]
    by_capacity: Dict[str, int] = {}
    for r in runs:
        by_capacity[r["capacity"]] = by_capacity.get(r["capacity"], 0) + 1
    print(f"{len(corpus['scenarios'])} scenarios, {len(runs)} runs, {sum(len(r['calls']) for r in runs)} port calls, "
          f"{sum(1 for r in runs if r['parent'] is not None)} nested, {sum(1 for r in runs if r['parallel'])} parallel; "
          f"failed while recording: {len(corpus['failed_while_recording'])}")
    for capacity, count in sorted(by_capacity.items()):
        print(f"  {capacity}: {count}")
    for test in corpus["unstable"]:
        print("  unstable (timing):", test)
    for test in corpus["failed_while_recording"]:
        print("  failed:", test)
