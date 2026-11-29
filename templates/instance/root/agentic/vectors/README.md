# Agentic conformance corpus

The agentic capacities exist twice, in the wrappers `agentic_core_python` and `agentic_core_rust` of `/root/agentic`, with the same
behavior; a capacity runs in the one its descriptor names (`brique.wrapper`), the capacities of the subcontext `memory` too.
`agentic_conformance.json.gz` is what keeps the two identical.

What a capacity does is what it asks of the engine and what it answers. For every run of a capacity in the contract tests of the Python
implementation (`code/agentic_core_python/tests/contract`), the corpus records:

| Field | What it holds |
|---|---|
| `capacity`, `params`, `from_cap` | the capacity and its parameters |
| `live`, `env` | the process-local liveness table when the run starts, and the environment it reads (the MCP authority key) |
| `cache`, `source`, `window` | the continuities the process keeps in memory when the run starts (id → lines), how many values each fixed source had given, and the reservations of the inference windows (id → message ids) |
| `seeded` | the lines of the journal of the continuities in memory that the runs did not leave there as they are (a test built one itself, or wrote beside the runs) |
| `tunables` | the numeric constants a test changed from their value at load (`module.NAME`: a shorter delay, a lower bound) |
| `parent`, `parallel` | the run that called this one (a capacity calling another), and whether another run of the scenario was under way |
| `calls` | every call through its port (`matter_*`, `structure_*`, `call_capacity*`, `wake`, `fire_and_forget`, and the substance files of the memories: `file_read`, `file_write`), its arguments in order, and what the engine answered: `result`, or `error` |
| `outcome` | the payload (`ok`), or the typed error (`type`, `code`, `reason`, `details`, `message`) |

A call carries `by` when the capacity did not make it: `fake` for the fake engine itself (its wake is also a `fire_and_forget`, its
`call_capacity_response` also a `call_capacity`), `test` for a test that acts inside the run (another writer that interferes with a guarded
write). A wake that stayed refused carries `refused_with`, the error its handler was given. A call made by work the run started beside it (an awaited
invocation of `pilot.activate`) carries `beside`: the replay runs that work in a thread of its own and lets each call pass in the order of the
recording.

A view of the engine (`MatterView`, `LinesView`, `StructureView`) is an object tagged `_view`. Time and randomness come from
`substrate/ids.py` `SOURCE`, replaced while recording by the fixed sequences of `FixedSource` (in `record_conformance.py`): a clock that
advances one millisecond per call from 2026-01-01, a Unix time that advances one second per call, identifiers `0000000000000001`,
`0000000000000002`... and random bytes from a counter. The MCP tests sign with a fixed key; the memory tests keep their files in fixed folders (`/tmp/agentic_conformance_world`).

The Rust implementation replays each run against a port that serves the recorded answers: it must make the same calls with the same
arguments, with the same fixed sources, and give the same outcome.

A scenario whose test shortens a bound to a real time (`WAIT_TIMEOUT_S`, `LAUNCH_WAIT_TIMEOUT_S`, `INDEX_WAIT_S`) is replayed and counted
apart with the concurrent ones: how many times a capacity looked again before such a bound depends on the speed of the machine.

Every test is recorded six times. A scenario that differs between the recordings depends on timing (a wait that polls the engine at the
pace of the clock): it is listed in `unstable` and left to the unit tests of each side.

| Command (instance venv) | What it does |
|---|---|
| `python root/agentic/vectors/record_conformance.py` | records the corpus again, after a deliberate change of the Python implementation |
| `python root/agentic/vectors/record_conformance.py --check` | records and compares: 0 when the Python implementation still behaves as recorded |

After a deliberate change: change the Python implementation, record, review what changed, then make the Rust implementation agree.
