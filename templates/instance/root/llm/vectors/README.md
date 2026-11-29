# LLM adapter vectors

`llm_adapters.json` is the shared corpus of the two implementations of the LLM capacities: `code/llm_core_python` and
`code/llm_core_rust`. For every case each implementation must give exactly the recorded answer, the key order of an object
included (it is the JSON text a provider receives):

| Section | What it fixes |
|---|---|
| `adapt` | the body sent to each provider for a canonical request (the requests `pilot.activate` really builds, native tools, the pairing rule of tool calls, every refusal) |
| `normalize` | the canonical response built from each provider's answer (text, JSON, tool calls, truncation, usage) |
| `token_count_body` | the body of the Anthropic token count |
| `uses_native_tools` | when a request uses native tools |
| `retry_delay`, `retry`, `retriable_status` | the retry of a transient provider failure |

An error is part of the behavior. A typed error is recorded with its code, message and details, as the caller receives it; any other
error is a generic failure for the caller (`wrapper_capacity_failed`), recorded with its message, or null when the text is Python's own.

| Implementation | Test |
|---|---|
| Python | `python -m unittest discover -s code/llm_core_python/tests` (instance venv) |
| Rust | `cargo test` in `code/llm_core_rust` |

The expectations are what the Python implementation produces: after a deliberate change of the Python adapters, run
`record_vectors.py` with the instance venv, review the diff, then make the Rust implementation agree. A new case is added to the inputs
of the file first, then recorded, then both suites are run.
