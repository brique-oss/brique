# Requirement

An activity may reveal a missing or insufficient transformation, representation, knowledge or other resource. Incomplete perception, lack of permission or temporary unavailability does not by itself establish an insufficiency of the world.

A Requirement is a Document situated where a need takes meaning, preserving it for possible future evolution. It is not a queued task, a command to another actor or a launch. It describes the need rather than presupposing its implementation. It does not fulfill the need or authorize a change to the world. Requirements are local to their instance.

When available at `/root/agentic/requirement`, `requirement.prepare` provides the disposition, candidate form and existing relevant Requirements; `requirement.emit` publishes a conforming candidate. `requirement.perceive` and `requirement.read` support discovery and understanding of existing needs (by default open and ready; use explicit `scope: world` for world-wide perception within the instance when needed, according to the contract). Retrieve their user Capacity contracts at that Context before use. Use the returned candidate form and relevant existing Requirements rather than inventing a representation.

Publication (`pending` or `ready`) differs from the need’s status (`open`, `satisfied`, `obsolete`). A ready Requirement can remain open. `requirement.resolve`, where authorized for the actor responsible for that assessment, records a terminal assessment and its explanation; it does not realize the requested change or prove satisfaction. The original need remains preserved. Discover and read relevant existing Requirements before emitting a duplicate; an unindexed publication is not necessarily absent. Qualify cognitive needs under `objective.requirement.meaning`, not `objective.cognition`: the Requirement does not announce a new cognitive resource.

Expressing a Requirement can contribute to future activities. It is not mandatory whenever a difficulty occurs; the current activity may continue through other possibilities.
