# Brique instance

```text
root/        the root Context and the Contexts below it (what the engine is given)
wrapper/     the runtime libraries of the wrappers (Python, Go, C++, Rust)
security/    who may do what: the access source, signed by `brique-sec apply`
envs/        the Python environments of the wrappers (envs/<name>/requirements.txt, and a venv/ built from it)
deploy/      how to deploy this instance to a server: the images that build its wrappers and run it (keep it in step with them)
ui_block/    the guide to writing a UI block
```

The Contexts that come with it: `agentic` (conversations with pilots), `llm` (the provider adapters), `mcp` (MCP servers for agents: an
architect, a reader and a remote profile; and, in `mcp/client`, the gateway through which pilots call external MCP servers), `web` (the home page of the published interfaces), and the engine's own `projection/`.

New instances bind the Agentic and LLM capacities to `agentic_core_rust` and `llm_core_rust`. Cargo builds these wrappers on first use.
The access source supplies the local principals and protects the outbound MCP client. When the Launcher creates an instance, `brique-sec init --solo` generates its message-signing and policy-authority keys and installs the signed policy.

## Provider API keys

The `llm` Context can call four model providers: Anthropic, OpenAI, Mistral and Scaleway. Each needs an API key, and **you only set up the
providers you use**: the others are simply not available. A key is never a file of the instance. It is a secret of Brique Sec, and for each
provider you use there are two things to do (this instance already declares the third). In Brique Launcher, **Models → API key** does both
for you, for every inference wrapper; the commands below are the same steps by hand:

1. **The value** goes to the security folder of this machine, outside the instance. It is read from the standard input, never from an
   argument, and is never printed:

   ```bash
   brique-sec --root <this-instance>/root secret add anthropic
   ```

2. **The right** for the inference wrappers to receive it is part of the signed policy. A provider key goes to both of them, so moving a
   capacity from one to the other never leaves it without its key:

   ```bash
   brique-sec --root <this-instance>/root secret allow anthropic llm_core_rust
   brique-sec --root <this-instance>/root secret allow anthropic llm_core_python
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

`brique-sec secret list` shows which secrets are stored, and `brique-sec diff` shows a right that is not applied yet. A provider you did not set up
answers its calls with an error that says its key is missing. A wrapper restarts to pick up a new secret: `wrapper.restart` on `llm_core_python` or `llm_core_rust`.

## Model configuration

Open **Models** for the selected instance in Brique Launcher to choose the default provider and level. The template associates `fast` with the Anthropic Haiku model used by the Guide. Configure additional models per provider as needed. The configuration is stored in `root/llm/matter/model_configuration.json`. After saving changes on a running instance, **Restart LLM wrapper** restarts the wrapper bound to `infer.resolve`.

## Python or Rust for provider adapters

The provider adapters and token counter exist twice, with the same answers and the same errors: `root/llm/code/llm_core_python` and
`root/llm/code/llm_core_rust`. The template runs them all in `llm_core_rust`, and only that wrapper holds access rights. A capacity runs in the wrapper its descriptor names. To use the Python implementation, set
`"wrapper": "llm_core_python"`, `"kind": "interpreted"` and `"lang": "python"` in its descriptor under `root/llm/capacity/`. Then give `local.llm_core_python` the rights of `local.llm_core_rust` (`brique-sec principal add local.llm_core_python --kind local`, `grant add local.llm_core_python read /root/llm/matter/model_configuration`, `grant add local.llm_core_python call '/root/llm/**'`) — its provider keys already reach it, as every key goes to both inference wrappers. Keep `infer.resolve` and `infer.configured` together so they share the same model configuration. The shared corpus `root/llm/vectors/llm_adapters.json` checks the provider adapters in both languages.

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

When the Launcher creates a local instance, it builds the Rust and Go wrappers and creates a virtual environment for each
`envs/<name>/requirements.txt`. The Launcher shows the wrapper or environment it is preparing and reports any setup failures.
The first setup can take several minutes and requires Cargo, Go and Python. Prolog also requires a system installation of SWI-Prolog.

The Launcher also builds and associates the first local Web publication. **Open Web UI** starts the instance and opens its
published interface. If the publication fails, the instance remains available and **Publish** in its overview can retry the build.

The Web home page presents Agentic. To add an application to the home page, declare it in `root/web/ui/applications.ts`
and republish. The application appears when its interface is published and available to the visitor.

When creating an instance by hand, install each Python environment from the instance directory with
`python3 -m venv envs/<name>/venv` followed by `envs/<name>/venv/bin/python -m pip install -r envs/<name>/requirements.txt`.

## MCP

The `mcp` Context serves Brique to MCP clients on the loopback interface (`mcp_server_go`, the architect, and `mcp_reader`, read and
call only); `mcp_remote` is the profile for remote clients, with bearer tokens. In the other direction, `mcp/client` holds the gateway
(`client_mcp_gateway`) through which a pilot calls external MCP servers as native tools. Its capacities are protected
(`security/access.json`, `protected`): only the agentic core (`agentic_core_python`, `agentic_core_rust`) and registered plans reach them; a reader, the UI and remote clients are
refused (`sh security/check_mcp_policy.sh` checks it).

Nothing external is called until you set it up:

1. **The authority key of Agentic**, which signs each call it sends to the gateway: a secret `mcp_authority_key` (an Ed25519 seed),
   allowed to the wrappers that declare it (`agentic_core_python`, `agentic_core_rust`). Brique Launcher creates it with the instance
   and writes its public key into `security/mcp_registry.json`; for an older instance, or to rotate it, follow
   `root/mcp/document/mcp_operations.md` §4. Without it no pilot is offered a tool.
2. **The registry** of the external servers, their tools, credentials and limits, with the public key of that authority, installed in
   the private store of the gateway: `brique-sec --root <this-instance>/root wrapper-file install client_mcp_gateway registry.json <file>`.
   The Launcher installs the first one, with no server. Add your servers to `security/mcp_registry.json`, raise its `version` and
   install it again. Without a server every call is refused.
3. **A pilot** names the servers it may use in its definition (`mcp.servers`).

A server with a static token or OAuth needs its own secrets or a login (`client_mcp_gateway login <server>`). The steps, the registry
format, the tokens of the remote profile and how to read the journal of the gateway are in `root/mcp/document/mcp_operations.md`.
