# Protocol vectors

`wrapper_frames.json` is the shared corpus for the frame the engine and a wrapper
runtime exchange over the local WebSocket: either a raw message (no handle) or a
frame `{"brique_wrapper_frame":"brique.wrapper/1","message":{...},"delegation":"<43 chars>"}`.

Each runtime runs the same cases in its own test suite (`cargo test` from `rust/lib` for Rust) and must agree with the
`accept` column and, for accepted cases, with `message_kind` and `delegation`:

| Runtime | Test |
|---|---|
| engine (`junction`) | `junction/wrapper_frame_vectors_test.go` |
| Go | `go/lib/wrapper/frame_vectors_test.go` |
| Python | `python/lib/tests/test_frame_vectors.py` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`run_frame_vectors`) |
| Rust | `rust/lib/src/tests/vectors.rs` (`wrapper_frames`) |

A new case is added here first, then every suite is run. A runtime that disagrees is
fixed to match this file, never the other way round without a protocol decision.

# List parameters

`transit_lists.json` is the shared corpus of the list parameters (`Wrapper.md` sections 10.1 and 17.3): how a list is emitted
(inline, one object, one file or transient Matter, or element by element), how it is received, whether a target is local, how
several Matters under one name are grouped and how a list of Matter references is sent.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_transit_list_vectors.py` |
| Go | `go/lib/wrapper/transit_list_vectors_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`listvec::run`; build with `-lcurl`) |
| Rust | `rust/lib/src/tests/transit.rs` (`list_vectors_*`) |

The inline limit is fixed at 64 KiB, so the cases use sizes far from the boundary; `transit_values.json` fixes the boundary itself. A case marked `unrepresentable_in` cannot be
written in that language. A runtime that disagrees is fixed to match this file, never the other way round without a protocol
decision.

# Busy retry

`busy_retry.json` fixes how a call refused because its callee is busy is asked again: which responses count as busy
(`details.reason` is `busy` or `loop busy`), the bounds of the pause before each new attempt (base doubled, capped, times a random
factor from 0.5 to 1.5) and how the attempt setting (`BRIQUE_BUSY_ATTEMPTS`) ignores an invalid value. A timeout is never retried.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_busy_retry.py` |
| Go | `go/lib/wrapper/busy_retry_test.go`, `raw_retry_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`busyvec::run`) |
| Rust | `rust/lib/src/tests/vectors.rs` (`busy_retry`) |

# Typed errors

`errors.json` fixes how the error object of an engine response is classified: the kind (`busy`, `revision_mismatch`,
`line_count_mismatch`, `connection_lost`, `not_found`, `other`), whether the outcome is unknown, and the defaults of a missing code or message.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_errors.py` |
| Go | `go/lib/wrapper/call_error_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`run_error_kinds`) |
| Rust | `rust/lib/src/tests/vectors.rs` (`typed_errors`) |

# Settings

`settings.json` is the single source of the numeric settings of the runtime: name, default, minimum, unit, policy (`strict` stops the
wrapper at start, `tolerant` ignores an invalid value) and what each one sets. Each runtime declares the same settings and its test compares
them to this file; the table of Wrapper.md §14.1.3 is generated from it (`python3 -m wrapper.settings table settings.json`, from `python/lib`).

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_settings.py` |
| Go | `go/lib/wrapper/settings_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`run_settings`) |
| Rust | `rust/lib/src/tests/vectors.rs` (`settings_are_the_shared_declarations`) |

# Matter client

`matter_client.json` fixes how a `matter.read` payload is understood (inline text or lease URL, malformed lease, no substance), how a revision
is read, how journal lines are parsed and written (compact JSON, one per line, LF-ended, no escaping of `<`, `>` or `&`), the inline limit of an
append (240 KiB), and the pause between two attempts of a guarded write. A case marked `unrepresentable_in` cannot be written in that language.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_matter_client.py` |
| Go | `go/lib/wrapper/matter_client_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`mattervec::run`) |
| Rust | `rust/lib/src/tests/matter_client.rs` (`matter_client_vectors`) |

# Running response

`running_response.json` fixes the message a capacity sends to say it is still working: it answers the intention being served, addressed to the
caller, from the capacity, with no payload; the identity is the wrapper's except in a delegated call. An empty identity or payload may be absent
from the wire (the Go runtime omits them): the comparison treats absent and empty as equal.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_keepalive.py` |
| Go | `go/lib/wrapper/running_test.go` |
| C++ | `cpp/lib/tests/runtime_test.cpp` (`run_running`) |
| Rust | `rust/lib/src/tests/vectors.rs` (`running_response`) |

# Parameter failures

`failures.json` fixes how a parameter that cannot be resolved fails (`Wrapper.md` section 14, "Failures", and section 17.3): an
`@object` never posted or of another wrapper, an `@file` that is not a transit file of the context tree (relative, not named as one,
outside the tree, behind a symbolic link), an unknown format, a file that does not decode, and a parameter the call does not carry.
Each failure is a typed transit error with its reason; a refused reference never deletes what it points to, neither when it is
read nor when it is released unconsumed.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_failure_vectors.py` |
| Go | `go/lib/wrapper/failure_vectors_test.go` |
| C++ | `cpp/lib/tests/failure_vectors_test.cpp` (its own binary, built as `runtime_test`) |
| Rust | `rust/lib/src/tests/failures.rs` |

# Single values at the inline limit

`transit_values.json` fixes where the 64 KiB inline limit falls for one value (`Wrapper.md` section 17.3): a text is measured by its
UTF-8 bytes, any other value by its compact UTF-8 JSON without ASCII or HTML escaping. The cases sit on both sides of the limit,
with two-byte, three-byte and HTML-sensitive characters and line breaks.

| Runtime | Test |
|---|---|
| Python | `python/lib/tests/test_transit_value_vectors.py` |
| Go | `go/lib/wrapper/transit_value_vectors_test.go` |
| C++ | `cpp/lib/tests/transit_values_test.cpp` (its own binary; each object also spaced out and with `\u` escapes) |
| Rust | `rust/lib/src/tests/transit_values.rs` |
