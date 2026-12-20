# Brique instance

```text
root/        the root Context and the Contexts below it (what the engine is given)
wrapper/     the runtime libraries of the wrappers (Python, Go, C++, Rust)
security/    who may do what: the access source, signed by `brique-sec apply`
envs/        named environments, declared in envs/<name>/environment.json
deploy/      how to deploy this instance to a server: the images that build its wrappers and run it (keep it in step with them)
ui_block/    the guide to writing a UI block
```

The Contexts that come with it: `agentic` (conversations with pilots), `llm` (the provider adapters), `mcp` (MCP servers for agents: an
architect, a reader and a remote profile; and, in `mcp/client`, the gateway through which pilots call external MCP servers), `validation`
(contractual validation of Capacities), `web` (the home page of the published interfaces), and the engine's own `projection/`.

New instances bind the Agentic and LLM capacities to `agentic_core_rust` and `llm_core_rust`. Cargo builds these wrappers on first use.
The access source supplies the local principals and protects the outbound MCP client. When the Launcher creates an instance, `brique-sec init --solo` generates its message-signing and policy-authority keys and installs the signed policy.

## Contractual validation of Capacities

`/root/validation/capacity.validate` validates a designated Capacity against its exposed `transformation_contract`. Contractual tests are
language-agnostic Python tests owned by the Context that declares the Capacity; they target the Capacity reference and declare the
guarantees they exercise with `@covers`, pairing each generated guarantee id with its complete contract description. This is distinct
from unit tests of one implementation: those remain beside that implementation and may use its language-specific tools.

Each Capacity has its own `test_<capacity_name>_contract.py` in its Context's contractual test directory (dots become underscores). Common fixtures can be shared through support modules; Validation selects the Capacity's file by default.

The contract test itself chooses its experimental world. It can construct controlled preconditions in `FakeEngine`, use the nominal
Instance through `RealEngine`, or explicitly launch a real configured wrapper behind FakeEngine and substitute selected dependencies.
The test owns setup, observations and cleanup; validation never silently falls back from the fake world to the real one and never grants
extra authority. A positive report means complete declared contract coverage and successful observations in the chosen experimental
conditions, not universal proof or persistent certification. Before implementing or validating a Capacity, read
`root/validation/document/capacity_validation.md`; wrapper-backed Capacities also follow `wrapper/Wrapper_LLM.md`.

For an LLM, validation is part of the Capacity's full movement: recover the current contract, follow the descriptor to its realization,
construct or inspect the associated experiments, and reconcile all three whenever the Capacity or an existing wrapper is taken up again.

## Provider API keys

The `llm` Context calls the model providers you configure in **Models** (next section): a provider is a connection (an API
protocol, `anthropic`, `openai-responses` or `openai-chat`; a base URL; and an API key or none, for a local server) and the models
of its levels. The template configures none. A key is never a file of the instance: it is a secret of Brique Sec, stored in the
security folder of this machine, outside the instance, readable by your account only and never shown again.

In Brique Launcher, **Models → API key** does everything for a connection: it stores the value, names it `llm-` followed by 48
hexadecimal digits (the start of the SHA-256 of the provider identifier, the protocol and the base URL, one per line), grants it to
every inference wrapper of `root/llm/context.json` (`llm_core_rust` and `llm_core_python`, so moving a capacity from one to the
other never leaves it without its key) and applies the policy. The wrappers declare `run.secret_prefix: "llm-"`: at launch each
receives the `llm-` secrets granted to it (`engine/SECURITY.md` §8.6), and finds the key of a connection by that same name. The
BriqueSec page lists these keys as "Managed in Models". A key changed or withdrawn takes effect at the next launch of the wrapper:
**Restart LLM wrapper** in Models, or `wrapper.restart`.

By hand, the same steps for a provider `anthropic` reached with the `anthropic` protocol at `https://api.anthropic.com/v1`:

```bash
NAME="llm-$(printf '%s\n%s\n%s' anthropic anthropic https://api.anthropic.com/v1 | shasum -a 256 | cut -c1-48)"
brique-sec --root <this-instance>/root secret add "$NAME"        # the value is read from the standard input, never an argument
brique-sec --root <this-instance>/root secret allow "$NAME" llm_core_rust
brique-sec --root <this-instance>/root secret allow "$NAME" llm_core_python
brique-sec --root <this-instance>/root apply --reload
```

`brique-sec secret list` shows which secrets are stored, and `brique-sec diff` shows a right that is not applied yet. A connection
whose key is missing answers its calls with an error that says so.

## Model configuration

Open **Models** for the selected instance in Brique Launcher to add a provider connection, its models for the levels `fast`,
`standard` and `deep`, and the default provider and level. The template ships an empty configuration: an instance has no model until
you configure one, and the Guide uses the default you choose. The configuration is stored in `root/llm/matter/model_configuration.json`.
The Base URL includes any required API path prefix, such as `https://api.anthropic.com/v1`. Models displays the final inference URL by appending the selected protocol's path (`/messages`, `/responses` or `/chat/completions`).
After saving changes on a running instance, **Restart LLM wrapper** restarts the wrapper bound to `infer.resolve`.

## Python or Rust for provider adapters

The provider adapters and token counter exist twice, with the same answers and the same errors: `root/llm/code/llm_core_python` and
`root/llm/code/llm_core_rust`. The template runs them all in `llm_core_rust`. A capacity runs in the wrapper its descriptor names. To use the Python implementation, set
`"wrapper": "llm_core_python"`, `"kind": "interpreted"` and `"lang": "python"` in its descriptor under `root/llm/capacity/`. `local.llm_core_python` already has the rights of `local.llm_core_rust` (read `model_configuration`, call `/root/llm/**`), so the capacity keeps the same doors; its provider keys already reach it, as every key goes to both inference wrappers. An instance made before this rule gets it by `brique-sec principal add local.llm_core_python --kind local`, `grant add local.llm_core_python read /root/llm/matter/model_configuration` and `grant add local.llm_core_python call '/root/llm/**'`, then `apply`. Keep `infer.resolve` and `infer.configured` together so they share the same model configuration. Both wrappers are exercised by the shared Capacity contract tests in `root/llm/test`.

## Python or Rust for the agentic capacities

The agentic capacities exist twice too, served by the wrappers `root/agentic/code/agentic_core_python` and `root/agentic/code/agentic_core_rust`.
Each responsibility has its own Context (`continuity`, `mailbox`, `input`, `runtime`, `cognition`, `prompt`, `decision`, `memory`, `requirement`),
its Capacity descriptors in `root/agentic/<context>/capacity/`, implementations in `root/agentic/<context>/code/` and contractual tests in
`root/agentic/<context>/test/`. The wrapper selected by each descriptor executes the same language-independent contract suite through
`/root/validation/capacity.validate`.

The scenario tools, scripted inference and test pilots live in `root/atelier/validation_agentic/scenarios`. The `validation_agentic` Context is absent from Atelier's `children_list` and declares `brique.projection.enable: false`. Its subtree stays out of the ordinary semantic projection. To execute real-engine Agentic scenarios, set `brique.projection.enable` to `true` in `root/atelier/validation_agentic/context.json` **of an isolated test instance**. The driver checks this explicit setting and confirms the Context is projected, starts it on demand, and stops it when its experiment ends if it started it. Shared contractual test fixtures live in `root/agentic/test/`.

The entry point for launching a pilot is `/root/agentic/runtime/pilot.launch`. The Agentic interface at `/root/agentic` launches the shipped `guide_brique` Matter from `/root/agentic/pilot`. Its composed disposition is provided by Prompt Matters in `/root/agentic/prompt`.

Many Continuities can run concurrently in one wrapper process. Each active run owns its Continuity through a revision-guarded runtime
Matter and a `run_id` that includes the wrapper identity (`run_<hex>@<wrapper_name>`). Rust and Python wrappers can coexist in one
instance, and the engine routes each Capacity to the wrapper declared in its descriptor. An activation or recovery checks the owning
wrapper through `liveness.agentic_core_python` or `liveness.agentic_core_rust` before taking over a run. The mixed-wrapper engine
integration test exercises this configuration; the real-model suite includes eight Continuities in parallel.

Each process maintains its own locks, journal caches, inference windows and wake notifications. Guarded appends protect the durable
journal across processes, while another process's cached view may lag. Cross-process waits fall back to polling. Keep conversational
execution and journal writers of a Continuity, including `mailbox.send`, `pilot.activate` and `pilot.infer`, in one wrapper to preserve
its inference window. Additional uniquely named wrappers can share the implementation, with explicit liveness bindings and ownership-aware
routing required before distributing active Continuities between them. The current template does not dynamically distribute activations
among replicas. See the [concurrency model](root/agentic/document/agentic_core_concurrency_model.md) for the guarantees and their scope.

## Requirements and the cognitive vocabulary

A pilot that meets a missing resource may record it as a Requirement (`root/agentic/requirement`, see
`document/agentic_requirement.md`): a Document in the Context responsible for the need, found by an architect through
`requirement.perceive` and closed by `requirement.resolve`. A pilot learns how from the prompt Matter `requirement_guide` of
`root/agentic/prompt`, which its definition or plan assembles into its prompt, and lists `requirement.prepare` and `requirement.emit`
among its known capacities. Each activation of a pilot also gives it, once, the cognitive vocabulary of the world: the paths and values
under `objective.cognition` (`root/agentic/runtime/document/cognitive_vocabulary.md`). Qualify a resource there to make it discoverable as a
cognitive possibility; a Requirement's own meanings stay under `objective.requirement.meaning`.

## Formal reasoning

`root/reasoning` holds the formal reasoning resources of the world, each in its own Context with its own wrapper and Python environment:
`prolog` (formal deduction: the Schema `logical_deduction`, `logic.validate`, `logic.solve` with SWI-Prolog, and the Capacity pilot
`logic.prepare`) and `z3` (constraint resolution: `constraint_problem`, `constraint.validate`, `constraint.solve` with Z3, and
`constraint.prepare`). A pilot finds them by meaning, under `objective.cognition`, launches the preparation with `pilot.launch`, and
passes the formalization it gets back unchanged to the solving capacity; the specifications are `document/reasoning_prolog.md` and
`document/reasoning_z3.md` of each Context.

## Environments and initialization

When the Launcher creates a local instance or activates a checkout, it prepares the environments declared in
`envs/<name>/environment.json` before building the compiled wrappers. Each immediate subdirectory of `envs/` containing this descriptor
is prepared once per initialization. The Launcher shows progress and reports preparation failures. The first setup of the supplied template
requires Cargo, Go and Python. Prolog also requires a system installation of SWI-Prolog.

For a Python environment, the descriptor declares the portable virtual environment procedure and its dependency file:

```json
{
  "prepare": {
    "type": "python-venv",
    "requirements": "requirements.txt"
  }
}
```

The Launcher creates `venv/` in that directory if necessary and installs the listed dependencies. The supplied `env1`, `prolog` and `z3`
environments use this procedure. The wrapper's `run.env_name` in `context.json` names the environment. The engine resolves Python commands
using its prepared interpreter.

Other environments can declare an ordered sequence of executable commands, for example a Node.js project with a lockfile:

```json
{
  "prepare": {
    "type": "commands",
    "commands": [["npm", "ci"]]
  }
}
```

Each command is an argument array, executed in the environment directory without implicit shell interpretation. Preparation stops on the
first failed command and the Launcher reports the failure. Commands should be repeatable and configure whatever the wrapper's run command
will use. The engine's automatic interpreter selection currently concerns Python. Container deployment reads the Python preparation descriptor
and packages its declared requirements into the Linux wrapper artifacts; arbitrary command environments are prepared locally.

The canonical descriptor example is `engine/template/environment.json` in the Brique repository.

The Launcher also builds and associates the first local Web publication. **Open Web UI** starts the instance and opens its
published interface. If the publication fails, the instance remains available and **Publish** in its overview can retry the build.

The Web home page presents Agentic. To add an application to the home page, declare it in `root/web/ui/applications.ts`
and republish. The application appears when its interface is published and available to the visitor.

When preparing an environment by hand, follow its `environment.json`. For the example Python descriptor above, run
`python3 -m venv venv` followed by `venv/bin/python -m pip install -r requirements.txt` from its environment directory (on Windows,
use the interpreter in `venv/Scripts/`).

## MCP

The `mcp` Context serves Brique to MCP clients on the loopback interface (`mcp_server_go`, the architect, and `mcp_reader`, read and
call only); `mcp_remote` is the profile for remote clients, with bearer tokens. In the other direction, `mcp/client` holds the gateway
(`client_mcp_gateway`) through which a pilot calls external MCP servers as native tools. Its capacities are protected
(`security/access.json`, `protected`): only the agentic core (`agentic_core_python`, `agentic_core_rust`) and registered plans reach them; a reader, the UI and remote clients are
refused. The engine repository checks the template policy through `go test ./engine/security/secadmin -run TestInstanceTemplateMCPPolicy`. For an installed instance, `brique-sec --root ROOT simulate` can check the effective source for an individual principal, verb and target.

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
