# Brique instance

```text
root/        the root Context and the Contexts below it (what the engine is given)
wrapper/     the runtime libraries of the wrappers (Python, Go, C++, Rust)
security/    who may do what: the access source, signed by `brique-sec apply`
envs/        the Python environments of the wrappers (envs/<name>/requirements.txt, and a venv/ built from it)
ui_block/    the guide to writing a UI block
```

The Contexts that come with it: `agentic` (conversations with pilots), `llm` (the provider adapters), `mcp` (MCP servers for agents: an
architect, a reader and a remote profile; and, in `mcp/client`, the gateway through which pilots call external MCP servers), `web` (the home page of the published interfaces), and the engine's own `projection/`.

## Provider API keys

The `llm` Context can call four model providers: Anthropic, OpenAI, Mistral and Scaleway. Each needs an API key, and **you only set up the
providers you use**: the others are simply not available. A key is never a file of the instance. It is a secret of Brique Sec, and for each
provider you use there are two things to do (this instance already declares the third):

1. **The value** goes to the security folder of this machine, outside the instance. It is read from the standard input, never from an
   argument, and is never printed:

   ```bash
   brique-sec --root <this-instance>/root secret add anthropic
   ```

2. **The right** for the wrappers `llm_core_python` and `llm_core_rust` (the same capacities in Python and in Rust) to receive it is part of
   the signed policy:

   ```bash
   brique-sec --root <this-instance>/root secret allow anthropic llm_core_python
   brique-sec --root <this-instance>/root secret allow anthropic llm_core_rust
   brique-sec --root <this-instance>/root apply --reload
   ```

3. **The need** is already declared: `root/llm/context.json` lists the four providers under `run.secrets`, each `"optional": true`:

   | Provider | Secret name | Variable |
   |---|---|---|
   | Anthropic | `anthropic` | `ANTHROPIC_API_KEY` |
   | OpenAI | `openai` | `OPENAI_API_KEY` |
   | Mistral | `mistral` | `MISTRAL_API_KEY` |
   | Scaleway | `scaleway` | `SCW_SECRET_KEY` |

   Optional means the wrapper starts with whichever of them have both a right and a value, and without the others. For a provider you
   set up, use its secret name in steps 1 and 2.

`brique-sec secret list` shows the values stored, and `brique-sec diff` shows a right that is not applied yet. A provider you did not set up
answers its calls with an error that says its key is missing. A wrapper restarts to pick up a new secret: `wrapper.restart` on `llm_core_python` or `llm_core_rust`.

## Python or Rust for the LLM capacities

The LLM capacities exist twice, with the same answers and the same errors: `root/llm/code/llm_core_python` and
`root/llm/code/llm_core_rust`, two wrappers of the context `llm`. A capacity runs in the one its descriptor names: set
`"wrapper": "llm_core_rust"` (and, for the record, `"kind": "compiled"`, `"lang": "rust"`) in `root/llm/capacity/<name>.json` to move it
to Rust, `"llm_core_python"` to move it back. Each capacity is moved on its own. The two implementations are kept identical by the shared
corpus `root/llm/vectors/llm_adapters.json` (see its README). The Rust wrapper is built by the engine on its first call (Cargo
needed); both wrappers need the provider secrets (step 2 above).

## Python or Rust for the agentic capacities

The agentic capacities exist twice too: `root/agentic/code/agentic_core_python` and `root/agentic/code/agentic_core_rust`, two wrappers
of the context `agentic`; they also serve the capacities of its subcontexts `memory` and `requirement` (their code is in
`root/agentic/memory/code/` and `root/agentic/requirement/code/`). A capacity runs in the one its descriptor names
(`root/agentic/capacity/<name>.json`, `root/agentic/memory/capacity/<name>.json`, `root/agentic/requirement/capacity/<name>.json`), each
on its own. The two are kept identical by the corpus `root/agentic/vectors/agentic_conformance.json.gz` (see its README): every run of the
contract tests of the Python implementation, replayed by `cargo test` in the Rust crate.

What each process keeps in memory stays its own: a run of `pilot.activate` is known to the wrapper that holds it, and the other one asks
it (`liveness.agentic_core_python`, `liveness.agentic_core_rust`) before taking a continuity over; the in-memory continuities of the two
are kept true by the guarded appends of the journal. The inference window of a continuity and the wake-ups of a waiting request are
local to a process: across the two wrappers a waiting capacity finds what it waits for at its next look (`INPUT_POLL_S`, `POLL_S`), and
the window only orders the writers of the same process. Keeping `mailbox.send`, `pilot.activate` and `pilot.infer` in the same wrapper
keeps the window whole.

## Requirements and the cognitive vocabulary

A pilot that meets a missing resource may record it as a Requirement (`root/agentic/requirement`, see
`document/agentic_requirement.md`): a Document in the Context responsible for the need, found by an architect through
`requirement.perceive` and closed by `requirement.resolve`. A pilot learns how from the prompt Matter `requirement_guide` of
`root/agentic/prompt`, which its definition or plan assembles into its prompt, and lists `requirement.prepare` and `requirement.emit`
among its known capacities. Each activation of a pilot also gives it, once, the cognitive vocabulary of the world: the paths and values
under `objective.cognition` (`root/agentic/document/cognitive_vocabulary.md`). Qualify a resource there to make it discoverable as a
cognitive possibility; a Requirement's own meanings stay under `objective.requirement.meaning`.

## Formal reasoning

`root/reasoning` holds the formal reasoning resources of the world, each in its own Context with its own wrapper and Python environment:
`prolog` (formal deduction: the Schema `logical_deduction`, `logic.validate`, `logic.solve` with SWI-Prolog, and the Capacity pilot
`logic.prepare`) and `z3` (constraint resolution: `constraint_problem`, `constraint.validate`, `constraint.solve` with Z3, and
`constraint.prepare`). A pilot finds them by meaning, under `objective.cognition`, launches the preparation with `pilot.launch`, and
passes the formalization it gets back unchanged to the solving capacity; the specifications are `document/reasoning_prolog.md` and
`document/reasoning_z3.md` of each Context.

Their environments are built by hand: `brew install swi-prolog`, then for each of `envs/prolog` and `envs/z3`,
`python3 -m venv envs/<name>/venv && envs/<name>/venv/bin/pip install -r envs/<name>/requirements.txt` (Python 3.10 or later).

## MCP

The `mcp` Context serves Brique to MCP clients on the loopback interface (`mcp_server_go`, the architect, and `mcp_reader`, read and
call only); `mcp_remote` is the profile for remote clients, with bearer tokens. In the other direction, `mcp/client` holds the gateway
(`client_mcp_gateway`) through which a pilot calls external MCP servers as native tools. Its capacities are protected
(`security/access.json`, `protected`): only the agentic core (`agentic_core_python`, `agentic_core_rust`) and registered plans reach them; a reader, the UI and remote clients are
refused (`sh security/check_mcp_policy.sh` checks it).

Nothing external is called until you set it up:

1. **The authority key of Agentic**, which signs each call it sends to the gateway: a secret `mcp_authority_key` (an Ed25519 seed),
   allowed to `agentic_core_python` and `agentic_core_rust`. Without it no pilot is offered a tool.
2. **The registry** of the external servers, their tools, credentials and limits, with the public key of that authority, installed in
   the private store of the gateway: `brique-sec --root <this-instance>/root wrapper-file install client_mcp_gateway registry.json <file>`.
   Without it every call is refused.
3. **A pilot** names the servers it may use in its definition (`mcp.servers`).

A server with a static token or OAuth needs its own secrets or a login (`client_mcp_gateway login <server>`). The steps, the registry
format, the tokens of the remote profile and how to read the journal of the gateway are in `root/mcp/document/mcp_operations.md`.
