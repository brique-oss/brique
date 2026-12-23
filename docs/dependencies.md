# Dependencies

Brique depends on four ecosystems: npm (the Launcher UI, the Editor, the VS Code extension, the build scripts), Go
(the engine, the Launcher, the MCP servers and the Go Wrappers of the template), Rust (the Rust Wrappers and cores of
the template) and Python (the Python Wrappers and their environments). This page says how to review them. The last
review is in [dependencies-status.md](dependencies-status.md); its Git history is the trace of the earlier ones.

## When

- Once a month.
- Before a release.
- When a security advisory names a package Brique uses.

## How

1. Generate the status:

   ```bash
   npm run deps:status -- --write
   ```

   It writes `docs/dependencies-status.md` and changes nothing else. For each manifest, it lists:

   - the packages behind, split into compatible updates and new major versions;
   - the known vulnerabilities: `npm audit`, `govulncheck`, and [osv.dev](https://osv.dev) for the `Cargo.lock` files
     and the pinned Python packages.
     A `Cargo.lock` also lists optional dependencies whose feature is off: a finding on a crate that `cargo tree`
     does not show is reported apart, as "only in Cargo.lock, not compiled".

   Only package names and versions are sent to the registries and to osv.dev. `--no-network` keeps it local.

2. Fix in this order, running `npm run ci` after each step:

   1. **Known vulnerabilities** that a compatible update fixes.
   2. **Compatible updates**:
      - `npm update` at the root and in `pulse/adapters/react`; `npm update --package-lock-only` in `templates/instance`;
      - `go get -u ./... && go mod tidy` for each Go module, within the Go constraint below;
      - `cargo update` for each Rust crate;
      - for Python, nothing to do while the ranges already allow the new versions.
   3. **New major versions**, one at a time. Read the changelog, adapt the code, run the suites, then go to the next.

3. Generate the status again with `--write`, and commit it with the updates.

## Constraints to keep

- **Go version of the template**: the deployment builder image compiles the Go Wrappers and MCP servers with Go 1.25
  (`templates/instance/deploy/images.json`). The template Go modules therefore stay at `go 1.25`, and an update that
  needs Go 1.26 waits until that image moves to `golang:1.26` and has been qualified on a server.

  To take the newest versions that still build with Go 1.25, run in each module, with `GOTOOLCHAIN=local` set to a
  Go 1.25 toolchain, `go get <module>@<version>` from the newest version down to the first one that succeeds.

  The engine and the Launcher (repository root) require Go 1.26.
- **The four Wrapper languages behave the same**: an update that changes behaviour in one Wrapper library (Python, Go,
  Rust, C++) is matched in the others in the same change.
- **Lockfiles carry every platform**: `package-lock.json` keeps the optional binaries of Windows, macOS and Linux.
  Check that an update did not drop them: search for `win32` and `linux`.
- **Python 3.10 minimum** (since December 2026; the maintained `litellm` needs it). The Launcher makes each venv
  with `python3` if it is 3.10+, else the newest `python3.1x`, and refuses a venv made with an older one; the CI
  skips older Pythons.
- **Rust 1.88 minimum** for the template crates (`sha2` 0.11 needs it; `ureq` 3 and `ed25519-dalek` 3 need 1.85).
  The deployment builder image (`rust:1-trixie`, pinned) has Rust 1.100. Before taking a crate that needs a newer
  Rust, check the `RUST_VERSION` of that image.
- **Python ranges**: an upper bound can be raised past a version that needs a newer Python (websockets 16 needs 3.10,
  17 needs 3.11); pip picks, for each environment, the newest version its Python accepts. `npm run ci` runs the
  Wrapper Python tests once more in a temporary venv with the declared websockets range installed, so the new version
  is tested, not only the standard-library fallback.
- **`@types/node`** follows the Node that runs the code (the local Node and the one bundled by Electron), not the
  newest Node.
- **HTTP clients of the Wrappers and cores**: a Matter lease never goes through a proxy, an error never repeats a URL
  (it may carry a token or a key), and the certificates come from the system. Check these again after any update of
  `ureq`, `websockets`, `httpx` or `libcurl`.
- **Electron and the VS Code engine** move with the extension and the desktop application: check them together.
