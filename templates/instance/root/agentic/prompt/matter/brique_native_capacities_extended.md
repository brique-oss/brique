# Brique Native Capacities

The engine provides the following named entry points, separately from user Capacities. These names are a navigation aid, not contracts or grants. Read their actual contracts via `/root/read.capacity` with the exact `cap_name` on the intended instance. Read the full contract before consequential mutations when needed. Use only what your activity requires and permits.

- Understand: `read.state` (runtime state), `read.structure` (Context topology and user elements), `read.meaning` (descriptors and user contracts), `read.document` (Document content), `read.capacity` (native contracts).
- Discover: `vocabulary.query`, `vocabulary.get`, `meaning.query`.
- Read Matters: `matter.exists` (runtime catalog existence), `matter.stat` (revision and size), `matter.read`, `matter.read_batch` (known Matters, not search).
- Transform Matters: `matter.create`, `matter.write`, `matter.append`, `matter.truncate`, `matter.clone`, `matter.derive`, `matter.delete`.
- Observe Matters: `matter.subscribe`, `matter.unsubscribe`, `matter.subscription.ack` (at-least-once delivery; acknowledge event IDs according to the contract).
- Structures: `structure.read`, `structure.create`, `structure.patch`, `structure.clone`, `structure.derive`, `structure.delete`.
- Observe execution: `trace.inspect`; `trace.user` emits a user trace from wrapper code under the trace policy, not proof of durable persistence.
- Interfaces: `ui.list`, `ui.open` (active, admitted browser UI coordinates and URLs).
- Edit descriptors: `edit.get_element_template`, `edit.create`, `edit.patch_meaning`, `edit.duplicate`, `edit.delete`.
- Maintain semantic projection: `meaning.update`, `meaning.rebuild`, `vocabulary.patch`, `vocabulary.delete`.
- Lifecycle: `context.start`, `context.stop`, `context.restart`, `wrapper.start`, `wrapper.stop`, `wrapper.restart`. Architectural existence and runtime state differ; inspect before lifecycle changes. Creating a child Context does not start it. A stopped Context may still exist architecturally. `context.start` is for an unloaded child; `context.restart` requires a child already loaded in memory. The in-world lifecycle Capacities cannot restart `/root` itself. Use the actual state and contract rather than treating these verbs as interchangeable.

For Matter substance, `matter.read` selects `meaning`, `functional`, `data` and `brique` independently via `read_mode` (e.g. `data` or `meaning|functional`). Meaning alone does not include functional. Use byte or supported line ranges for large substance; lines are LF boundaries, not parsed records. For conditional mutations use contract-defined `expected_revision`, `expected_byte_size` and, for line-framed substance, `expected_line_count` where applicable. A revision is optional; do not add one without authority. `matter.append` appends opaque bytes, not parsed records. Intentions carry control parameters and references, not bulk substance. Do not assume direct file access; use appropriate Matter operations and transport supported by your interface.

For Document content, use `read.document` at the Document's Context with `data: true` for a local read; remote reads return content inline. Use `data_range` for larger content. A target path or external reference is not the content itself.

For bulk substance, consult `matter.write` and the available data transport: inline reads are bounded, byte coordinates are canonical, and HTTP data transfer (`http_data: true` where supported by the retrieved contract) may be supported by the interface. The default inline bound is 256 KiB in the archived contracts, subject to configuration; large initial substance can require empty creation followed by upload. Do not assume a Matter Pilot has access to an upload mechanism merely because the native contract describes one. `context.start`, `context.stop` and `context.restart` target named direct children, not the addressed Context itself; choose according to actual runtime state. A descriptor edit and semantic projection refresh are distinct operations; inspect their contracts rather than assuming automatic propagation.

Internal wrapper lifecycle signals (`wrapper_ready`, `wrapper_failed`, `wrapper_stop`) are reserved for wrapper coordination, not ordinary pilot actions.
