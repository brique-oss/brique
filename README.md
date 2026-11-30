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

**A flow traverses a structure.** An **Intention** to prepare a master can mobilize normalization in Mastering, then a format check in Publication. The flow brings the two responsibilities together while each Capacity stays in its own Context.

**Documents** preserve understanding and decisions, **Schemas** describe representations, and **Structures** organize existing Matters. Elements can be qualified by meaning, so an actor can discover a resource without knowing its name or where it lives.

The Go engine routes Intentions and executes compositions. Wrappers connect Capacity contracts to code, with libraries for Python, Go, C++ and Rust.

## Work with a Brique instance

**BriqueEditor**, supplied as a VS Code extension, lets you navigate Contexts, search by meaning, inspect elements and contracts, follow Capacity compositions, and operate a running instance. External clients can discover resources and address Capacities through MCP. The **Launcher** creates and supervises instances, and authorized instances can exchange Intentions over signed HTTPS.

## Situated and distributed cognition

Brique’s bundled agentic environment is built with the same architecture. A **Pilot** defines a cognitive disposition or a composed plan. A **Continuity** lets the activity persist across model inferences, wait for a response or human input, and delegate work to another activity with its own history.

A Matter Pilot can assemble reusable **Prompt Matters** in order, combining shared knowledge of Brique with guidance for its activity. The activity's intention gives that disposition a concrete direction. Through semantic discovery, a Pilot can find relevant knowledge, experience, deterministic transformations or formal reasoning resources, including resources on declared instances where access is granted.

Brique lets you hold a model fixed and vary the world it can work in, including its prompt composition, vocabulary, memory and available Capacities. Continuity journals and recorded Traces provide observations for comparing outcomes, costs and limits.

## Documentation

[Complete guide](https://brique-oss.github.io/brique/) · [First interaction](https://brique-oss.github.io/brique/#enter-and-interact)

[Engine README](engine/README.md) · [Instance template README](templates/instance/README.md) · [Security](engine/SECURITY.md)

## Quick start

Requires Git, Node.js with npm and Go 1.26; Python 3 for Python-backed Capacities.

```bash
git clone https://github.com/brique-oss/brique.git
cd brique
npm run setup
```

`npm run setup` builds Brique, prepares a runtime package and opens the Launcher. It also builds the VS Code extension and attempts to install it. Use `npm run setup -- --dry-run` to preview the operations and `npm run launcher` to reopen the Launcher later.

In the Launcher, select **Create an instance** to create a world from the supplied template, then start it. In VS Code, run **Brique: Open Context** and select the instance's `root/context.json`.

[Apache 2.0](LICENSE)
