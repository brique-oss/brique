<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/landing/hero-dark.svg">
    <img src="docs/assets/landing/hero.svg" alt="Brique — An executable architecture for a shared world" width="900">
  </picture>
</p>

# Brique

Brique is an open-source framework for executable architecture. It lets humans, software and language models understand, operate and change a shared world of situated responsibilities, persistent state and possible transformations.

> **Status: experimental.** Brique is under active development; its interfaces and formats may still change.

## An executable world

Imagine a music production world with separate **Mastering** and **Publication** Contexts nested under the same responsibility. The Mastering Context holds an audio mix as a **Matter** and offers a **Capacity** to normalize it. The Capacity's contract says what it accepts, returns and may change.

An **Intention** to prepare a master can mobilize normalization in Mastering, then a format check in Publication. The flow brings the two responsibilities together while each Capacity stays in its own Context.

**Documents** preserve understanding and decisions, **Schemas** describe representations, and **Structures** organize existing Matters. Elements can be qualified by meaning, so an actor can discover a resource without knowing its name or where it lives.

The Go engine routes Intentions and executes compositions. Wrappers connect Capacity contracts to code, with libraries for Python, Go, C++ and Rust.

## Work with a Brique instance

**BriqueEditor**, supplied as a VS Code extension or standalone app, lets you navigate Contexts, search by meaning, inspect elements and contracts, follow Capacity compositions, and operate a running instance. External clients can discover resources and address Capacities through MCP. The **Launcher** creates and supervises instances, and authorized instances can exchange Intentions over signed HTTPS.

## Situated and distributed cognition

Brique’s bundled agentic environment is built with the same architecture. A **Pilot** defines a cognitive disposition or a composed plan. A **Continuity** lets the activity persist across model inferences, wait for a response or human input, and delegate work to another activity with its own history.

A Matter Pilot can assemble reusable **Prompt Matters** in order, combining shared knowledge of Brique with guidance for its activity. The activity's intention gives that disposition a concrete direction. Through semantic discovery, a Pilot can find relevant knowledge, experience, deterministic transformations or formal reasoning resources, including resources on declared instances where access is granted.

Brique lets you hold a model fixed and vary the world it can work in, including its prompt composition, vocabulary, memory and available Capacities. Continuity journals and recorded Traces provide observations for comparing outcomes, costs and limits.

## Context cost, by design

Brique gives a model a described world rather than a short list of functions, and that costs context. The framework an MCP client receives (`templates/instance/root/mcp/matter/brique_framework.md`) is about 18 k tokens. The engine templates (`engine/template/`), which are the authoritative contracts for Contexts, Capacities, Intentions and the other elements, add roughly 25 k to 40 k more when all of them are read. A client normally reads a template only when it needs it, and a provider cache makes the repeated part cheaper. These figures are estimates from the size of the files.

This places Brique in the medium-to-high range, and it is a deliberate choice. The framework and the templates state what an actor must know to act correctly: addressing, contracts, rights and conventions. Removing that knowledge does not remove its cost. The cost moves into discovery calls, malformed contracts and retries, and those are paid again with every error.

The cost can be optimized, for instance by splitting the framework into parts read on demand or by trimming the largest templates. For now the choice is to keep the current level and to measure it: the agentic Metrics panel and Continuity journals show the tokens each composition actually uses.

## Documentation

[Complete guide](https://brique-oss.github.io/brique/) · [First interaction](https://brique-oss.github.io/brique/#enter-and-interact)

[Engine README](engine/README.md) · [Instance template README](templates/instance/README.md) · [Security](engine/SECURITY.md)

## Quick start

Requires Git, Node.js with npm and Go 1.26; Rust 1.88 or newer with Cargo for Rust-backed Capacities; Python 3.10 or newer for Python-backed Capacities (on macOS, the `python3` of the system is 3.9: install a newer one, for example with `brew install python`; the Launcher takes the newest `python3.1x` it finds). macOS, Linux and Windows are supported. On Windows, Python is found through the `py` launcher, and building a deployment image on your own computer uses the `sh` that comes with Git for Windows. Brique handles long paths itself, but Git, pip and cargo need Windows long paths enabled (`LongPathsEnabled`, and `git config --global core.longpaths true`) for a deep instance.

```bash
git clone https://github.com/brique-oss/brique.git
cd brique
npm run setup
```

`npm run setup` builds Brique, prepares a runtime package and opens the Launcher. It also builds the VS Code extension and attempts to install it. Use `npm run setup -- --dry-run` to preview the operations and `npm run launcher` to reopen the Launcher later.

In the Launcher, select **Create an instance** to create a world from the supplied template, then start it. In VS Code, run **Brique: Open Context** and select the instance's `root/context.json`.

[Apache 2.0](LICENSE)
