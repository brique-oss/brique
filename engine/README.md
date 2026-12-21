# Brique engine

The Go engine of Brique: it runs a tree of contexts, routes messages between them,
executes capacities (DSL, compiled and interpreted wrappers), stores matters, and, when
configured, talks to other instances over signed HTTPS.

Security and permissions have one document: **[SECURITY.md](SECURITY.md)**. Everything
about who may do what, the signed protocol, keys and policy generations, running
`brique-sec`, and what has been proven is there.

## Layout

One Go module (`brique_engine`) at the repository root. Paths are relative to the repository root. The
dependency rule is enforced by `engine/architecture_test.go`: `contracts` import only the standard library;
`platform` imports `contracts` and `golang.org/x/sys` only; no component imports another component's internals.

| Directory | What it holds |
|---|---|
| `cmd/brique/` | the engine's process entry: flags, security start-up, signals, shutdown |
| `cmd/brique-sec/` | offline administration of the instance's security |
| `cmd/brique-launcher/`, `cmd/brique-web/`, `cmd/brique-browser-host/` | the launcher, the public web host and the browser native host (composition only) |
| `contracts/` | formats shared by several components, standard library only: `directoryobject`, `buildinfo`, `publication`, `webprofile`, `instanceselection`, `connectiondiagnosis`, `securityadmin` (what BriqueSec reports as JSON) |
| `contracts/deployment/` | deployment and prepared Wrapper inventory formats and validation |
| `platform/` | operating-system primitives: `filesystem` (atomic files), `protectedfile`, `locking`, `storage` (free disk), `listener` (accept back-off) |
| `engine/context/` | the context tree and its loops |
| `engine/communication/` | routing, interfaces (ws, http, https), signed ingress and egress |
| `engine/junction/` | `Delivery` and the authority it carries, wrapper secrets and delegation, trace emission |
| `engine/execution/`, `engine/matter/`, `engine/reflexive/`, `engine/trace/` | the families, each with its own door |
| `engine/security/` | the security subsystem (package map in SECURITY.md, appendix B) |
| `engine/transport/` | `networkpolicy`, `signedtransport`, `browsertransport`, `browserclient`: the signed engine-to-engine transport; `diagnostic`: the connection diagnosis of a declared peer |
| `engine/circulation/`, `engine/configuration/` | the message and trace wire types and the configuration keys and values used by the families |
| `engine/shared/` | instance files, element names, control plane and the engine's own concepts |
| `engine/enginebuild/` | the engine's build provenance |
| `engine/localruntime/`, `engine/browserbridge/` | local engine descriptor, discovery and `brique.local-control`; the browser bridge protocol and its IPC |
| `engine/template/`, `engine/sandbox/` | the canonical `context.json` and capacity templates; fixtures used by the integration tests |
| `launcher/` | instance registry, supervisor, runtime package, launcher control, the `InstanceResolver` |
| `spark/hosts/web/` | the web host: static server and WebSocket proxy (Go) next to the TypeScript publisher |
| `spark/hosts/browser/` | the browser host: native-messaging host (`host/`, Go), the extension (`extension/`) and the page bridge (TypeScript) |
| `integration/` | tests that cross components or executables |

## Build and run

```sh
go build ./...                      # engine, brique-sec, launcher, web host and browser host
go build -o brique-engine ./cmd/brique       # from the repository root
go build -o brique-sec ./cmd/brique-sec

./brique-engine -root_path <instance>/root     # an instance runs locally with no further setup
```

`<instance>` is the directory that holds `root/` next to `wrapper/` and the rest. Flags: `-root_path`,
`-security_dir` (see below), `-security_generation` (first activation only), `-runtime_dir` (private
local discovery/control override), `-websocket_addr` (loopback launch override such as
`127.0.0.1:0`), `-audit_max_file_mib`
(default 64), `-audit_retention_days` (default 14).

`brique-engine -build_info_json` prints the versioned `brique.build-info/1` contract and exits without
opening an instance. It reports engine/toolchain/platform and VCS provenance when embedded by Go or
injected by the packager; a development build with no revision leaves those optional fields absent.

At startup the engine resolves the physical root and takes an exclusive kernel lock on the root
directory object and, when configured, on the machine security directory before it opens security
state or Contexts. A second engine using either object is refused. The lock does not create a file in
the root, so a read-only root can run. `engine.pid` remains a second mandatory compatibility lock for
security-enabled instances and for `brique-sec apply --reload`.

Every running engine also publishes `brique.engine-runtime/2` in its private runtime directory (readers retain `/1` compatibility) and
serves `brique.local-control/1` over an owner-only Unix socket or Windows named pipe. The fixed
operations are `status`, `version`, `root`, `generation` and ordered `stop`, plus `security_status` and
`security_activate` (the active security generation, its policy hash and key; activate the requested one, which is
what `brique-sec apply` asks of a deployed instance) and `diagnose_connection` (probe one declared peer endpoint, named by
`peer` and optional `endpoint`, never by address; no message can start it). Every request must name the
current random generation. A refused request answers `ok: false` with an `error_code`: `invalid_request`,
`stale_generation`, `unknown_operation`, `unsupported_operation` (no connection diagnosis in this engine),
`security_control_unavailable` (the engine is not ready or has no security runtime) or
`security_activation_refused`. The default Unix directory is `/tmp/brique-runtime-<uid>` so the socket path
stays portable; `-runtime_dir` selects another absolute protected directory.
The effective WebSocket address, including its allocated port when `:0` is used, is published in the
runtime descriptor without rewriting the instance's `context.json`.

The separate public contract `brique.instance-descriptor/1` now has a strict builder/verifier in
`security/instancedescriptor`. It is self-signed through the active signer and expires after at most
five minutes. `security/runtime.AuthenticateInstanceDescriptor` is the required identified-mode gate:
it also checks the current Brique Sec key, principal, audience, browser origin and key-to-machine
binding. Advertised endpoints remain proposals and must pass network policy before dialing. The
configured HTTPS interface publishes this contract and the browser adapter consumes it.

`security/browserhello` implements the matching `brique.browser-wss/1` three-message handshake.
`security/runtime` constructs client/server state only through the current signer and trust snapshot,
and rechecks the initiator before establishment. The handshake is memory-only and produces a
transcript-bound `bwg1_…` connection generation. `browsertransport` now runs this handshake over a
real WebSocket: dedicated subprotocol, no browser Origin, bounded concurrency/deadlines and outbound
dial pinned to the checked IP set. Its post-hello binary framing carries byte-identical
`security/wire` envelopes in order and acknowledges only after remote ingress accepts them; it is
bounded and never retries. `signedtransport` now supplies the bounded, transport-neutral route hub:
Comm verifies socket pair/key and the reserved `brique.ui` actor, selects an active route only for UI
traffic, and returns responses on the exact admitted `bwg1_`. `browsertransport.RunHubRoute` derives
the remote pair from the signed transcript and owns registration for the exact socket lifetime. A
root `outerCtx` HTTPS interface can enable `browser_wss`: the engine then publishes the fresh signed
descriptor at `<path>/descriptor`, serves the engine-to-engine socket at `<path>/ui`, requires TLS 1.3
and ties all sessions to interface shutdown. External WSS URL and exact UI origins are declared in
configuration, never inferred from listener or request data. `browserclient` now implements the
initiating composition from bridge-attested descriptor/origin through current Brique Sec, pinned
network resolution, signed hello and route registration. The remote bridge Sink calls that connector,
binds one channel to the authenticated peer/machine, forces actor `brique.ui`, feeds Comm and sends
deliveries back only through that channel. The configured root mounts its private engine IPC and
publishes the endpoint in local discovery. `brique-browser-host` resolves only the launcher-selected
running instance, binds its generation, runs the K2 Session on Chrome native framing and never reads a
Brique key. The launcher now installs the native manifest for one exact Chromium extension ID from the
selected instance's verified packaged runtime. The packaged MV3 extension relays opaque payloads,
derives origin/document/frame from Chrome; the instance checks that origin against the descriptor's signed `ui_origins`.

The connector is exercised end to end with two mutually configured Brique Sec runtimes, a verified
TLS 1.3 server certificate, an IP-pinned WSS dial, the signed three-message hello and duplex hub
traffic. It also rechecks the atomically published Brique Sec runtime after the network handshake and
before route registration: a reload during the dial closes the socket and requires an explicit new
open instead of publishing authority derived from the superseded snapshot.

The remote Browser Sink is also exercised through the complete Comm round trip. It discards the
page's source and identity, keeps only the semantic user type, and root ingress manufactures the
registered `@ui_<channel>` origin before signing with actor `brique.ui`. A second Brique Sec runtime
verifies the intention over the real pinned TLS route; its signed final response is then verified and
delivered only to the originating browser channel. Root and child UI ingress therefore apply the same
engine-owned source rule.

A Chrome for Testing 157 campaign on macOS now exercises that remote path outside the Go harness:
same-origin descriptor fetch, trusted click, real native-host launch, instance A signature, pinned
TLS 1.3 to instance B, `read.state`, and the final response back to the page. B authorizes the
intersection of the instance principal and `brique.ui`; page-forged source and identity do not cross
the bridge. The campaign also found a descriptor-renewal edge: the HTTP request context has no
deadline, while Brique Sec correctly requires one for signing. The handler now supplies a bounded
five-second signing context, covered by a forced-expiry regression test.

`networkpolicy` and `security/runtime.ResolveBrowserRoute` implement the outbound destination gate.
The descriptor key selects one configured peer machine, the advertised WSS path must remain under that
machine's signed HTTPS target, every DNS answer must be allowed, and the resulting dial function uses
the checked IP literals without a second lookup. Private/LAN ranges require explicit prefixes;
cleartext WS is limited to explicitly enabled loopback. `security/instancedescriptor.Publisher` keeps
the current short-lived descriptor atomic in memory and refreshes it for time, key or configuration
changes without any durable generation counter.

### Stopping

Each level stops within a budget shorter than the one above it, so an orderly stop always ends on its own:

| Level | Budget | Then |
|---|---|---|
| Launcher | 15 s per instance; the instances stop in parallel, the web host with its engine | kills the engine |
| Engine | 10 s in all | exits by itself with code 1 |
| Context | its families in a fixed order: Execution first, then Matter, Reflexive, Trace, Communication last | |
| Wrapper | `stop_timeout_ms` after `wrapper_stop`, 3 s when absent and never more | the engine kills it |

The engine takes its signals from its first instant: a `SIGHUP` (`brique-sec apply --reload`) or a stop received
during its start is handled once it is ready. Its exit code is 0 for a stop that was asked for (a signal, the local
control `stop`) and 1 for a stop a failure forced: a security generation it cannot publish, a lost Launcher, a
security shutdown that failed, or a stop past its budget. The Launcher then shows the instance as failed rather than
interrupted, and a container restart policy `on-failure` restarts it. A wrapper library frees the calls that wait for
a response before it waits for its handlers, and exits when the engine's connection closes (Wrapper.md §14, "Stop
order").

### WebSocket connection log

The engine writes one line per event of its WebSocket routes (UI, Launcher, wrappers) to its error stream, prefixed
`brique ws:`, and to the file named by `BRIQUE_CONNECTION_LOG` (default `brique_ws_connections.log` in the temporary
directory). The events are `open`, `replace` (a new connection takes the route), `close`, `high_fill` and
`ingress_wait` (the ingress queue is nearly full or makes a reader wait). It is a diagnostic: it decides nothing.

- `reason=closed: …` is a close the peer asked for: code 1000 (normal), 1001 (going away), or 1005 (a close frame
  without a code, as a browser tab sends). `reason=read_error: …` is a connection lost or broken, such as 1006 (no
  close frame) or a read deadline. Other reasons name what the engine refused (`ingress_full`, a write error).
- A connection that opens and closes normally within 2 seconds leaves no line. The Launcher, for instance, opens one
  connection per status call on the `launcher` route. The `open` line of a connection is therefore written 2 seconds
  late, with the time it opened, unless the connection ended otherwise before.
- When the engine stops, its wrappers' processes end without a close frame: their `read_error … 1006` lines are
  expected then.

### Durability of writes

Every Matter write is atomic: it is staged under a temporary name and renamed over its final name, and a
multi-file commit is journaled, then rolled forward at the next start. A write that answered ok therefore survives
the process stopping, even killed. By default the engine does not flush Matter writes to the disk: a power cut or a
kernel crash can lose the last writes, or bring a Matter back to its previous content. Set `durable_writes: true`
in the `matter` block of the root `context.json` when a power cut must not lose acknowledged data: every staged file
is then flushed before its rename and its folder after, at the price of a few disk flushes per write.

The Launcher edits a small JSON Matter while the engine is stopped (the Models list of `/root/llm`) with
`matter.OfflineJSON`, which follows `matter.write`: the same inline limit (256 KiB), the same journaled commit, and
the same durable event marker under `matter/.events/`, so a durable subscriber receives the `matter_written` event at
the next start (review X7-04). A replayed durable event carries the exact revision of the live event.

Security states are always flushed, through one durable write (`platform/filesystem.WriteFileAtomic`, or its
no-follow variant for the protected machine directory): the activation state and its clock floor (written at start,
every hour and at stop), the generations `brique-sec apply` installs, and the replay journal after a compaction. A
compaction whose folder cannot be flushed stops the replay journal: the engine refuses signed requests until it
restarts, rather than risk admitting one twice. `npm run setup` flushes the runtime pointer (`runtime/CURRENT`).

## Launcher registry

`brique-launcher` maintains a private, versioned machine registry. Registering an instance resolves
the filesystem identity of its root and asks the selected engine binary for `brique.build-info/1`;
the launcher does not parse Brique security policy and does not hold an instance key.

```sh
brique-launcher instance add --alias demo --root /path/to/instance/root --engine /path/to/brique-engine
brique-launcher instance add --alias packaged --root /path/to/other/root --runtime /path/to/brique-runtime \
  --publication /path/to/immutable-root-publication
brique-launcher instance list --json
brique-launcher instance show demo
brique-launcher browser associate chrome demo packaged --identity packaged
brique-launcher browser list --json
brique-launcher browser dissociate chrome
brique-launcher instance remove demo
```

Use `--data-dir` before `instance` to select a different private launcher directory. Supervision is
declared as `managed` (default) or `external`; external instances cannot request launcher autostart.
Removing a registry entry never removes the root, security directory, runtime or logs. Creating a new
instance from the template is the one case where the Launcher removes folders: a failed creation removes the
instance folder and the BriqueSec directory it reserved, and a creation cut short (the Launcher killed or stopped
mid-way) leaves a mark in `<data-dir>/creations/` that the next Launcher start uses to remove them, except anything
a registered instance uses. Activating an existing checkout never removes it. Process
supervision runs as a persistent foreground service and is controlled through an owner-only local
socket (or an ACL-protected named pipe on Windows):

```sh
brique-launcher serve
brique-launcher instance start demo
brique-launcher instance status demo --json
brique-launcher instance restart demo
brique-launcher instance stop demo
brique-launcher instance update-engine demo --engine /path/to/another/brique-engine
brique-launcher instance update-runtime packaged --runtime /path/to/another/brique-runtime
brique-launcher instance update-publication packaged --publication /path/to/another-publication
brique-launcher instance update-publication packaged --clear
brique-launcher shutdown
```

The browser associations are a separate protected, revisioned machine setting
(`brique.browser-associations/1`, `<data-dir>/browser/associations.json`). Each browser loads its own copy of the
extension, so each has its own extension identifier and its own association: the instances that extension vouches
for (a page served by one of them is admitted as `local.ui`) and the one instance that carries the person's identity
and signs for pages of instances that are not local (the first named when `--identity` is omitted). A web page cannot
provide an alias, and removing an associated instance makes it unavailable rather than silently selecting another
instance. A running native host keeps the association and revision captured at startup; changing an association
affects only later hosts and cannot move an active channel. The selected
root object, control PID/generation and IPC hello generation must all agree, so a reachable endpoint
from another generation is refused before Sink access. The strict Go/TypeScript session schema is
`brique.browser.bridge/1`: the native host owns session/channel identifiers, binds an activated
document/frame to one canonical origin and closes every channel when the native port disappears.
Its remote engine Sink is implemented: it opens the authenticated WSS route, forces the exact
peer/machine and `brique.ui` actor, and returns Comm deliveries to the originating channel. The
owner-only `brique.browser-engine/1` IPC client/listener and runtime-descriptor endpoint are also
implemented, with generation binding, strict sequences and EOF teardown. Engine startup mounts and
publishes it only when the root explicitly enables `communication.browser_bridge`; the network profile
is fail-closed and separate from remote signatures. The packaged native host consumes that IPC and
implements `brique.browser.bridge/1`; the runtime advertises both contracts. The launcher installs a
native-host manifest naming exactly the extension of each associated browser: for Chrome, Chromium or Brave
the ID that browser derives from the extension folder the Launcher prepared, for Firefox the fixed Gecko ID. The
runtime carries separate unpacked Chromium-family and Firefox MV3 packages. These four browsers are the complete
extension support perimeter. Native-host registration deliberately requires the default launcher data directory:
Chrome cannot pass a custom `--data-dir` back to the host it starts. The manifest names the native host of the
identity instance's current runtime: a runtime update rewrites it and prepares the extension folder again from
that runtime (left untouched when its files are the same), and so does the Launcher when it starts (a Launcher
update replaces its support directory), so a manifest never keeps naming a removed runtime.

`browser associate` prepares the extension folder of that browser from the identity instance's runtime, registers
the native host and prints the folder to load; only the browser can then load the extension (the Launcher page,
Settings › Browser extension, does the same):

```sh
brique-launcher browser associate brave demo
brique-launcher browser associate chrome demo packaged --identity packaged
brique-launcher browser associate firefox packaged
brique-launcher browser list
brique-launcher browser dissociate brave
```

Dissociating removes the association and its native-host registration; the extension stays in the browser but
reaches no instance.

HTTPS pages must provide a signed descriptor through the same-origin
`/.well-known/brique/instance-descriptor` link emitted by Spark. The extension never accepts a remote
HTTPS open without it. A descriptor-free local open is accepted only when its extension-attested
origin exactly matches the launcher-supervised `brique-web` URL of an instance associated with that
extension; another loopback origin is refused. The engine then re-admits `local.ui` for every message and binds replies
to the exact channel/UI. Chrome for Testing 157 campaigns on macOS cover real injection, native
host launch, hello, trusted activation, the pre-adapter refusal, then a complete local `matter.read`
whose `ok` response reached the exact `@local_ui` channel with page-forged identity removed. They also
found and fixed strict normalization of the launcher root URL with its trailing slash. Iframes,
navigation and MV3/native-host losses are covered by the lifecycle campaign below. A composed remote
test crosses the K2 Session, real private IPC socket, BrowserSink, Comm, mutually configured Brique
Sec runtimes and pinned TLS 1.3 in both directions. A fourth real-browser campaign covers the same
remote path from Chrome injection and activation through native-host launch to the returned
`read.state` response. Windows-native ACLs and other browser/platform combinations remain to qualify.

The content relay defers `connectNative()` until the page asks for an actual open; no click is asked
(SECURITY.md D52). The extension is injected over plain HTTP only on the loopback, where the Launcher
serves the page of a local instance, and on HTTPS pages, so an ordinary HTTP site sees nothing of it, and
installing the extension does not spawn a Brique process on pages that never ask to open. A second
real-browser lifecycle campaign verified zero host before an open, fresh PID and channel after navigation,
iframe denial, fail-closed native-host loss, forced service-worker loss and re-admission only from a new
document.

The supervisor revalidates root/security object identities and engine provenance before launch, waits
for authenticated local-control readiness, serializes commands per alias and performs bounded ordered
stops. It observes `external` instances but never starts, adopts or stops them. Engine logs are private,
checked every 250 ms and reset above 4 MiB; each alias keeps at most 10 files, 14 days and 32 MiB.
Recognizable private-key blocks, JSON secret/token/password/authorization fields and Bearer values are
redacted atomically after exit. Arbitrary unlabelled secrets cannot be inferred from free-form text.
Managed engines receive an inherited lifetime pipe: a hard launcher exit produces EOF and follows the
engine's ordered shutdown path instead of leaving an orphan.

`restart` holds the same per-instance command lock across stop and start. Registry format
`brique.launcher-registry/3` stores a package path with its `brt1_…` ID and, optionally, an immutable
web publication path with its `spub1_…` ID. Formats `/1` and `/2` are migrated atomically while holding
the registry lock. A managed start revalidates the complete package and publication before
executing its engine. `update-runtime` is explicit and requires a stopped instance. `update-engine` is explicit,
requires the instance to be stopped, validates the new binary's build-info and platform, and only then
updates the registry revision, clearing any package association; it is refused for an instance a browser is
associated with, since the browser bridge comes with the runtime package. A publication requires a runtime
declaring both Spark web contracts and a `web-host` component. The supervisor starts that host only
after engine readiness, reports its loopback URL, stops it before the engine, and retains an explicit
failed state if it exits unexpectedly. Neither command builds, downloads,
checks out or automatically starts code;
those distribution concerns belong to the runtime builder lot.

## Runtime package

From the repository root, a complete local runtime can be built into a new directory:

```sh
npm run build:runtime -- --output /path/to/runtimes/brique-darwin-arm64
/path/to/runtimes/brique-darwin-arm64/bin/brique-launcher runtime inspect \
  /path/to/runtimes/brique-darwin-arm64 --json
```

The builder stages the package beside its destination, builds `brique`, `brique-sec`,
`brique-launcher`, the separate Go host `brique-web` and the keyless `brique-browser-host`, copies the compiled Spark/Pulse, editor UI and browser-extension assets, creates
`brique.runtime/1`, then asks the packaged launcher to validate it before an atomic rename.
An existing destination is never overwritten. The manifest records source provenance, exact
toolchains, platform, engine build information, local contracts and every packaged file's size and
SHA-256. Its `brt1_…` identifier is recomputed by the launcher from that inventory; changing the ID,
adding/removing a file, altering bytes or introducing a symlink is refused.

Spark/Pulse remain versioned browser/build assets. `brique-web` only serves an already prepared,
immutable publication; it does not run Spark, resolve Intentions or hold Brique keys. Before listening,
it verifies legacy `brique.spark-publication/1` snapshots and the current strict
`brique.spark-publication/2` inventory, `brique.spark-ui-catalog/1`, every routed
`brique.spark-web-bootstrap/1` payload and their logical identity relationships. It currently
binds explicit loopback addresses only. Its managed launcher lifecycle and proxy to the dedicated
engine-owned `public.web` ingress are implemented; remote TLS remains a separate server contract.
Source worktrees, `node_modules` development trees, instances, keys, Matters and logs
are not runtime content.

When a launcher-managed instance has a publication, the launcher supplies the same immutable directory
to the engine with `-web_publication`. The engine revalidates it, then Reflexive `ui.list` and `ui.open`
return only the intersection of published UIs, active Context routes and current read admission. The
static catalog is not served over HTTP and grants no authority.

From the repository root, build a new publication and serve it:

```sh
npm run publish:web -- --context /path/to/instance/root/context.json --output /path/to/new-publication
brique-web -publication /path/to/new-publication -addr 127.0.0.1:0
```

The browser can render that snapshot immediately. Under the launcher it sends only the Intentions
authorized to `public.web` through a same-origin proxy; `brique-web` owns neither admission nor keys.
An extension bridge may replace that authority after trusted activation. A standalone host without
`-public_web_backend` remains static-only. The publication never embeds the historical engine WebSocket.

To associate a publication with a launcher-managed instance instead of starting the host by hand, pass
`--publication` to `instance add` (see [Launcher registry](#launcher-registry)): the host then starts after
engine readiness and stops before the engine.

For a server without Docker, `deploy/Caddyfile.example` gives the same-origin split between the private
web host and the private Matter data plane; keep both upstreams on loopback and expose only the proxy.
After obtaining real read/write lease handles through Brique Intentions, qualify the proxy from a second
host:

```sh
npm run qualify:matter-proxy -- --read-handle ... --read-expected ... --write-handle ... --write-input ...
```

The probe verifies TLS, range resume, ETag binding, Bearer placement and the upload digest without
printing either bearer token. `npm run test:deployment` tests the probe contract locally.

## Docker deployment contract

### Deploy from Brique Launcher

The definition of a deployment belongs to the instance, like its Wrappers: the `deploy/`
directory next to `root/`. It holds `Dockerfile.builder` (the toolchains that compile and
prepare the Wrappers), `Dockerfile` (the runtime image) and `images.json` (format
`brique.deployment.images`, version `"1"`), which pins by digest the base and toolchain images
the recipes start from. The Compose files and the `brique-admin` entry point stay with the
Launcher: they are the contract through which it starts and administers every deployment. A new instance receives the definition of the
template, which fits the template's Wrappers. The person maintains it as the world evolves:
a Wrapper in another language, a system library, a newer base image. The Launcher applies the
instance's definition as a fixed sequence of steps and asks nothing about images, registries,
runtimes or Wrappers; an instance without `deploy/` uses the template definition of the
Launcher's version. When the definition no longer fits, Deploy stops at the build step with
Docker's message, and the fix belongs in the instance's `deploy/`.

#### Prepare the server and the SSH access

The Launcher runs the system `ssh` without a terminal (`BatchMode=yes`, `StrictHostKeyChecking=yes`):
it never asks for a password, a passphrase or a new host key. Prepare once:

1. **The account on the server.** A dedicated account whose UID is 10001 (the user of the Brique
   containers, checked before installing), in the `docker` group (which amounts to root on that
   server: keep this account for Brique), without sudo or password. The
   server needs Docker with the containerd image store (the default since Docker 29), `docker
   buildx`, Compose v2 (`docker compose`), `flock` and `tar`. On Ubuntu, for example:

   ```sh
   sudo apt install docker.io docker-buildx docker-compose-v2
   sudo useradd --create-home --uid 10001 --user-group --groups docker --shell /bin/bash brique
   sudo install -d -m 700 -o brique -g brique ~brique/.ssh
   sudo install -m 600 -o brique -g brique ~/.ssh/authorized_keys ~brique/.ssh/authorized_keys
   ```

   The last line gives the account the keys of the administration account; install only the public
   key of this computer if that list holds more.
2. **A key and a host in the SSH configuration of this computer**, `~/.ssh/config`:

   ```
   Host my-server
       HostName 192.0.2.10
       User brique
       IdentityFile ~/.ssh/id_ed25519_my_server
       IdentitiesOnly yes
   ```

   A key protected by a passphrase must be loaded in an SSH agent (on macOS, add `UseKeychain yes`
   and `AddKeysToAgent yes`, then `ssh-add --apple-use-keychain` once).
3. **The host key.** Connect once by hand (`ssh my-server`) and accept the fingerprint after checking
   it against the one the hosting provider shows. Then check what the Launcher will do:
   `ssh -o BatchMode=yes my-server true` must return without a question.

Open **Deployment** on a local instance. The form asks for the destination:

* **SSH host**: a `Host` of your SSH configuration (`my-server`), or `user@host` to take another
  account than the one the configuration names (`brique@my-server`);
* **Remote instance name**: prefilled with the local name; it becomes the instance ID;
* **Deployment directory**: empty for the default, below;

then, for an instance whose Web UI is published locally (otherwise the form says to publish it
first in **Overview**), how the server serves it:

* **Serve the Web UI at (HTTPS origin)**: with a DNS name (`https://brique.example.com`), the
  `server` profile, with a certificate obtained from Let's Encrypt by TLS-ALPN-01 on port 443 alone;
  the name must point to the server. Without a domain, a name of a wildcard DNS service such as
  sslip.io (`https://192-0-2-10.sslip.io`) works. With an IP address (`https://192.0.2.10`), the
  `private` profile and a certificate of the deployment's own authority, refused on a public
  address: it listens only on a LAN, VPN (100.64.0.0/10) or loopback address.
* **Server IPv4**: the server address that listens on port 443. Open 443 in the server firewall;
  port 80 is not needed.

and last **Build the image**, where the image is built (below).

The deployment directory defaults to `~/brique/<remote instance name>` in that account, and
can be changed in the form; it must not exist yet. It holds what the instance
accumulates and must survive the container: `instance/` (the world), `machine/` (identity,
policy, secrets, replay and audit), `launcher/`, `publication/` and `deployment.json`. The
image holds only the program and is replaced at each upgrade.

**Deploy** then runs the sequence:

1. Check the destination: SSH, the account, Docker and Compose, a new directory under a
   writable parent, and the platform (`linux/amd64` or `linux/arm64`).
2. Take the Linux runtime package of that platform the Launcher carries: packaging the
   Launcher (`npm run setup`) cross-compiles the runtime for both platforms next to the native
   one, into `runtime/linux-amd64` and `runtime/linux-arm64` of the repository and of the
   application alike (`node scripts/build-runtime.mjs --output <dir> --target linux/<arch>`), so the
   installed Launcher needs no source and no toolchain. A cross package carries no native UI
   compiler, and its build information is read from its binaries; the image checks it by running them.
3. Copy the instance, its `deploy/` definition included (pausing it if it runs and the
   Launcher started it), and send it with the runtime over SSH.
4. Build the image on the destination: a builder image compiles and prepares the Wrappers of
   the instance (the declared commands of compiled Wrappers, the `requirements.txt` of the named
   Python environments), seals `wrappers.json`, and `deploy/Dockerfile` assembles the runtime
   image, both from the instance's `deploy/`. Each Wrapper is built against the whole copied
   instance, as on this computer, and a Python Wrapper runs in the image with the whole instance
   around its code (its own Context, sub-Contexts, descriptors and schemas): a Wrapper that reads
   more than its `code/` finds it in place. The image is never pushed; the deployment names it by its local image ID
   (`sha256:…`) in `runtime.image_digest`. The same inputs reuse the image already built there.
   The Deployment page follows the build as it runs: its phase (builder image, Wrappers, sealing,
   runtime image), the Wrapper being prepared with its rank (`Wrapper 3/12 · /root/llm/llm_core_rust
   (compile)`), and the time spent on the current step.
5. Verify the image against the copied Contexts, create a fresh BriqueSec identity on the
   server and copy the local security rules and secret authorizations.
6. Write `deployment.json`, start the instance and add it to **Remote**.

**Where the image is built.** On the destination by default, as above. It can instead be built
**on this computer**, with its Docker and the same steps, then sent over SSH (`docker save` piped
to `docker load` on the destination, about 200 MB): for a server without Internet access or too
small to compile the Wrappers. The image keeps its digest, so everything after step 4 is the same.
The instance's `images.json` sets the default with `"build": "destination"` or `"local"`;
**Build the image** in the Deployment form changes it for one deployment, and offers this computer
once the destination is checked, only when its Docker answers (on macOS that Docker itself runs in a virtual machine, such as colima or
Docker Desktop). A server of another architecture than this computer's Docker is built through
emulation, which works but is much slower.

Configure secret values, model keys and external principals afterwards in the remote
instance's BriqueSec.

#### Administering a deployed instance

The Launcher administers a deployed instance over SSH through its `./admin`, with the screens of a
local one: **Overview** (start, stop, restart, logs, update, how to reach it), **Models** and
**BriqueSec**. The engine of a deployment is reachable only inside its container, so Models goes
through the launcher there: `./admin models read|write|restart|probe` takes a JSON request on its
standard input and answers in JSON, with the code the local Models uses; the remote engine must run.
An API key set in a remote Models is stored by the remote BriqueSec for the LLM wrappers the
deployed `llm/context.json` declares, like a local one.

#### Versioning a deployed instance with Git

When the local instance directory is a Git repository with an `origin` remote, the deployment is
versioned with it, on a branch of its own, `instance/<remote instance name>`. The origin is checked
before anything is sent: an HTTPS URL without credentials, or SSH with an explicit user. The form Git
hosts offer, `git@github.com:me/repo.git`, is recorded as `ssh://git@github.com/me/repo.git`; on a
server where an SSH path is relative to the account's home, set the full `ssh://` URL as origin.

1. The deployed copy carries the repository (`instance/.git`). On the server, the branch is created
   from the local `HEAD`, and what the deployment changes or adds (the deployed `security/access.json`
   and root `context.json`, uncommitted local changes) is committed on it, so the server's checkout is
   clean. `deployment.json` records the remote, its URL, the branch and the `admin-only-fast-forward`
   policy; `git-stage/` and `git-credential/` are created.
2. The Git administration image is built on the server from `deploy/Dockerfile.git-admin`, with the
   instance definition's `builder` image as its base (it has Git and OpenSSH) and the deployment's
   maintenance launcher; `./admin` uses it (`BRIQUE_GIT_IMAGE`).
3. **Connect Git**, in the remote Overview, gives the server write access to the repository once: for
   an HTTPS URL, an account name and a token scoped to that repository, written to `git-credential/`
   and never shown again; for an SSH URL, a deploy key generated on the server, whose public key is
   shown to add to the Git host. The first SSH connection shows the SHA-256 fingerprints of the Git
   host's key: it is recorded only once you confirm them (**Trust this host key**), then kept; a host
   that offers another key is refused until `git-credential/known_hosts` is removed on the server.
   **Publish branch** then creates the branch on the repository.
4. **Pull** fast-forwards the server to the branch after checking the candidate against the installed
   contracts, with a backup and a return to the previous state on failure. It brings the world
   (descriptors, capacities, documents, schemas) and refuses a commit that touches what the image
   owns: `code/`, `wrapper/`, `envs/`, `build/`, requirements and dependency manifests (`go.mod`,
   `Cargo.toml`, `pyproject.toml`, `package.json` and their lock files), as well as matters and
   secrets. Nothing is compiled on the server; **Push** stops the
   instance, commits what changed on the server with a message, starts it again and pushes the branch.
   Both ask for confirmation. To deliver from the local instance, merge into `instance/<name>` and push
   it, then Pull.

A local instance without a repository is deployed as before, without Git.

#### Rotating the signing key of a deployed instance

A deployment pins its signing key: `deployment.json` records its identifier as
`expected_public_key_fingerprint`, and the engine refuses to start with another key. Rotating it
is therefore a procedure, which the remote **Instance keys** runs:

1. **Prepare replacement key** creates the new key next to the active one, which stays active and
   pinned (`brique-sec key prepare`, allowed in a deployment). Give its public key to the peers.
2. **Activate replacement** runs `./admin identity activate <key id>`: it stops the instance,
   activates the key offline (the only way a deployment accepts `key activate`), records the new
   identifier in `deployment.json` (`brique-launcher deployment set-fingerprint`), and starts it again
   if it was running. At that start the engine is still on the generation signed by the previous
   key, with the rotated generation requested: it checks the pin on the requested generation, which
   it adopts before readiness, never on the one it leaves. Under the previous pin it refuses it.
   The Launcher then records the new key for this remote instance: it checks every later
   `./admin` call against the key it registered, so a key rotated from another computer makes
   it refuse them until the instance is forgotten and added again.
   A procedure stopped after the key was installed, before its pin was recorded, is finished by
   running it again: `key activate` refuses a key already installed, but when the latest
   generation signs with `<key id>` the procedure records the pin and starts the instance. The
   remote **Instance keys** then offers **Finish key activation**.
3. The previous key is retained so older messages still verify; **Revoke retained key** ends it.

**Discard replacement** removes a prepared key that was never activated.

#### Updating a deployed instance

A deployed instance keeps running its image until it is updated. **Update** in the remote
instance's Overview moves it to the Brique version of this Launcher, without reinstalling it:

1. The deployed copy carries its definition in `instance/deploy/` (written at deployment from the
   local instance's `deploy/`, or the template's). The update builds the new image on the
   destination from that definition's `Dockerfile`, the Linux runtime this Launcher carries and the
   **Wrappers of the installed image** with their sealed inventory, taken out of it unchanged: a
   runtime switch changes Brique, never the Wrappers, and nothing is compiled. A change of the
   Wrappers (their code, a new Wrapper, a new Python environment or its requirements) comes only
   with a new deployment: a Git pull refuses it.
2. It copies the tooling in place (`deploy/`, `proxy/Caddyfile`, `host/brique-launcher`) to
   `.tooling-previous`, then installs that runtime's Linux launcher at `host/brique-launcher` of the
   deployment, which `./admin` uses for maintenance (`BRIQUE_HOST_LAUNCHER`), the administration
   scripts and recipes of this version in `deploy/` and the proxy configuration, and writes the
   candidate `deployment.json`: the current one with the new commit, image digest and Wrapper
   manifest digest. An update is refused while a runtime transition is pending.
3. `./admin runtime switch <image> <candidate>` checks the candidate, stops the instance, takes a
   backup, selects the new image and starts it; if the new image does not become ready, it selects
   the previous one again. Nothing else of the deployment changes: identity, policy, secrets, data.
4. The previous tooling comes back with the previous image: `runtime recover` boots it with its own
   recipes and proxy configuration and puts the previous maintenance launcher back once the
   transition is finished, and the Launcher puts it all back when the update stops before a
   transition was staged. A successful switch forgets the copy. A copy left by an update cut
   before its switch is restored by the next update before it starts.

When the Launcher's version is the one already installed, Update says so and does nothing.

#### A reachable server instance

A server instance is always on at a stable address, so other instances can reach it at any time. When the local Web UI is published, the Deployment form offers to serve the instance over
HTTPS: an origin (`https://brique.example.org`, or an IP for a private network) and the server
IPv4 that listens on port 443. The web server image comes from the instance's `images.json`.
With an origin, the deployment makes the instance both a public page and reachable by other instances:

1. Caddy serves, on port 443 only, the published Web UI at `/` (what an anonymous visitor may
   do there is what the policy grants `public.web`, §3.3.1 of SECURITY.md) and the signed ingress
   `/brique/msg`, through which other instances send intentions. A DNS name gets a Let's Encrypt
   certificate, which peers trust without importing anything; an IP gets Caddy's internal CA.
   Caddy accepts TLS 1.3 only, as does the engine everywhere (D55 in SECURITY.md); so does its
   relay to `outerCtx`.
2. In the deployed copy, the root signed HTTPS interface (`outerCtx`, added if the instance has
   none) listens on `127.0.0.1:18443` with its path `/brique`, behind Caddy, with a certificate
   made on the server for `127.0.0.1` that Caddy trusts (`proxy/trust/signed-upstream.pem`). The
   local instance keeps its own `outerCtx` unchanged.
3. Once deployed, the remote Overview shows **Reach this instance**, each value to copy: the
   instance name (the audience peers address), the endpoint `https://<origin host>/brique/msg`,
   its public signing key and the registration command a peer runs. A peer adds it in BriqueSec
   as a principal of kind instance with a remote destination of that endpoint, and addresses it
   as `@ext_<principal>~<instance name>:/root`.

Every deployed instance can send, with or without an origin: its deployed copy always gets the
root `outerCtx` on `127.0.0.1:18443` and a certificate made on the server, which outgoing messages
use; only the ingress at `<origin>/brique/msg` needs an origin. A remote instance's BriqueSec runs
**Diagnose** on a destination from the server itself (`./admin diagnose <principal> <destination>`,
relayed to the launcher in the container): configuration, network policy, DNS, TCP, TLS and HTTP
against that peer, with the client and roots of a real signed send. The identity and signature steps
wait for a dedicated signed probe (SECURITY.md, D54).

Building and pushing images by hand, for a registry or an isolated server, stays available on
the command line ("Assemble a prepared Linux image" below), not in the Launcher.

Open **Remote** in the Launcher to start, stop, restart, read logs or manage BriqueSec
over SSH. A restart uses the installed image. BriqueSec remains available with the engine
stopped. **Add remote** reads a previously installed `deployment.json` and uses the
deployment’s executable `./admin` entry point, which supplies the environment to
`brique-admin`.

The Launcher can validate the two documents of a proposed Docker deployment on any build host.

```sh
brique-launcher deployment validate deployment.json wrappers.json --json
```

`deployment.json` declares format `brique.deployment`, version `"1"`, the installation alias,
the expected public signing key fingerprint, the source commit, the image SHA-256 digest (the
local image ID of an image built on the destination, or the registry digest of an image assembled by
hand) and the target platform. The contract accepts `linux/amd64` and `linux/arm64`. It also declares the
instance and machine directory paths and, when used, the publication, the web profile and the
retention of its backups, images and publications (see "Retention on the server").
`runtime.wrapper_manifest_digest` is the SHA-256 digest of the exact bytes of `wrappers.json`.
The command checks this binding and the platform agreement. The current validation is
document-only. Checking the actual image, mount objects, binary contents and instance identity
requires the builder and deployment preflight.

`wrappers.json` declares format `brique.deployment.wrappers`, version `"1"`, and the same platform.
Its sorted inventory lists paths, byte sizes and SHA-256 digests relative to
`/opt/brique/wrappers`. Each situated Wrapper declares its mode, argument-vector command,
definition digest, bindings, resolved dependencies and the names of any secrets requested
at launch. Bindings may refer to a Context other than the Wrapper's owner. The first command
argument names an executable in the immutable inventory. For an interpreted Wrapper the second
argument names its inventoried script, followed by any script arguments. The definition digest
binds the complete Wrapper object in its Context descriptor using Go's JSON encoding of the
decoded object. Reformatting and object key order leave it unchanged.

The contract separates image contents from the paths that a running instance needs. The
following inventory records the current filesystem responsibilities for the Docker builder and
Launcher.

| Source or state | Current location and treatment |
|---|---|
| Context and Capacity definitions | `context.json` and the Context's `capacity/` directory. The instance can change contracts and DSL that use delivered bindings. A Context reload may be required to adopt a file edit. |
| Wrapper execution inputs | `code/<wrapper>/`, shared instance `wrapper/` libraries and `venv/` or `envs/<name>/venv/`. The builder prepares their production equivalents in the image. Today the development execution loop can also compile into `build/<wrapper>/`. |
| Business data | `matter/`, including transfer staging, the durable event store under `matter/.events/` and Continuity Matters. Documents and other mutable elements stay with the instance. |
| Observations and derived data | Context-local `trace/` segments are kept until removed: retention is off unless the Context sets `trace.max_total_bytes` (bytes, preferred) or `trace.max_segments`; see the guide (“Choose what a Trace records”) and `engine/template/context.json`. The semantic index under `projection/` and generated UI builds can be rebuilt from their sources. The web host uses a separately selected immutable publication. |
| Machine state | The protected security directory holds identity, activation and replay state, secrets, audit and `wrappers/<name>/` private state. The Launcher registry stores the installed runtime and publication selection. |
| Temporary execution state | Context-local `tmp/wrapper_<name>/`, local control sockets and discovery files. The deployed layout must provide the writable paths required by these components. |

### Assemble a prepared Linux image

Prepare a Linux runtime package for the target platform with `npm run build:runtime`. Separately
compile the selected Wrappers or prepare their interpreters and dependencies for that same
platform. Stage their executables, scripts, imported modules and environments under one
artifact directory. Its deployment path is `/opt/brique/wrappers`. Preserve the layout that
the packaged scripts use to locate their libraries, and use regular files for the inventory.
Use a digest-pinned base image containing the required system libraries and programs.

The preparation plan has the `wrappers.json` shape without `files` or `definition_digest`.
Write the resolved commands as argument arrays using the deployed paths. The seal command
reads the actual Wrapper definitions from the instance and hashes the staged files.

```sh
brique-launcher deployment seal-wrappers /path/to/instance/root wrapper-plan.json \
  /path/to/wrapper-artifacts > /path/to/manifest-directory/wrappers.json
WRAPPER_DIGEST="sha256:$(sha256sum /path/to/manifest-directory/wrappers.json | cut -d ' ' -f 1)"

docker buildx build --platform linux/arm64 --load -t brique-prepared:test \
  --build-arg BASE_IMAGE="$BASE_IMAGE" \
  --build-arg WRAPPER_MANIFEST_DIGEST="$WRAPPER_DIGEST" \
  --build-context runtime-package=/path/to/linux-runtime \
  --build-context wrapper-artifacts=/path/to/wrapper-artifacts \
  --build-context wrapper-manifest=/path/to/manifest-directory deploy
```

The Dockerfile verifies the runtime package and inventory during assembly. Compile Wrappers and
install language dependencies before this assembly step. The three build contexts should hold
only the corresponding deployment artifacts. Identity, secrets and data are provisioned
separately. The image uses UID/GID 10001, and the instance and machine mounts must grant
the corresponding access. The engine entry point uses the image inventory for every Wrapper
launch. The instance mount and private machine mount stay distinct from that inventory.

To check the image against the deployed descriptors before running it:

```sh
docker run --rm --read-only \
  --mount type=bind,src=/path/to/instance,dst=/var/lib/brique/instance,readonly \
  brique-prepared:test check
```

### Run the installed image with Compose

On the Linux host, install the image under its digest reference and provision
`deployment.json`, `instance/root/`, `machine/` and `launcher/` under one deployment directory.
The deployment manifest records the image and Wrapper inventory digests, the Brique commit,
the platform and the absolute host paths for `instance/` and `machine/`. The machine directory
contains the provisioned Brique Sec identity and active policy. Give UID 10001 access to the
instance, and own the private directories `machine/` and `launcher/` with that UID.

```sh
export BRIQUE_PROJECT=my-instance
export BRIQUE_DEPLOY_DIR=/srv/brique/my-instance
export BRIQUE_IMAGE='registry.example/brique@sha256:<image-digest>'
docker image inspect "$BRIQUE_IMAGE" >/dev/null
deploy/brique-admin start
deploy/brique-admin status
deploy/brique-admin restart
deploy/brique-admin logs
```

For a local web application, declare the prebuilt publication and its generation in the
manifest, then export `BRIQUE_PUBLICATION_DIR` with the same absolute path. The publication
is mounted read-only and Brique Web binds to container loopback. [Compose web overlay](../deploy/compose.web.yaml)

The Launcher bootstraps its registry once and supervises the engine and optional web host.
The health check verifies authenticated engine readiness and the web health endpoint when
enabled. `brique-admin restart` waits for the selected runtime to start again. It uses the
same image, mounts and identity and runs with the local Docker image cache. `brique-admin stop`
persists the stop in `launcher/`. After a host restart or container replacement, the supervisor
starts the instance again if it was running, and leaves a stopped one stopped until
`brique-admin start`. An engine that exits with a failure nobody asked for (a crash, a kill) is
started again by its supervisor after 2, 10 then 30 seconds, at most three times within ten
minutes; after that it stays `failed`, its status says why, and `brique-admin start` starts it.
`brique-admin logs` shows the latest combined engine and web log. Use
`brique-admin logs --component launcher` for bootstrap and supervisor output.

### Administer deployment security over SSH

Run `brique-admin security` on the Docker host with the same deployment environment. Use an
SSH account authorized to administer that host's Docker daemon. The command serializes
security changes with `start`, `stop` and `restart` using the host's `flock` command.

```sh
deploy/brique-admin security doctor
deploy/brique-admin security status
deploy/brique-admin security diff
deploy/brique-admin security apply
```

For an existing identity, provision its private machine directory through a protected
transfer and record its public signing-key fingerprint in `deployment.json`. To create a
new identity on the host, run `deploy/brique-admin security init --instance my-instance`
against an empty protected `machine/` before creating `deployment.json`. Use the reported
signing-key fingerprint as `expected_public_key_fingerprint`. During startup the engine
checks the actual signing key, including its protected file permissions.

With the engine ready, `apply` installs the signed generation and confirms activation through
the engine's owner-only local control socket. With the engine stopped, `apply` saves the
requested generation for the next start. The engine verifies the requested generation and
its signed policy hash before readiness. `security status` reports the latest installed
generation, the requested generation and the live or last active generation.

If the service cannot start, use `deploy/brique-admin security --offline doctor`. The
maintenance container uses the installed image digest and the instance and machine mounts.
It runs without network access. The `--offline` option also lets an operator install a
correction before starting the same image. Feed a secret value over standard input, for
example `deploy/brique-admin security secret add provider_key < /secure/provider_key`. The
signed policy grants the wrapper access to the named secret. Restart the affected wrapper
after a rotation or revocation to discard the value held by its old process.

### Publish a prepared UI and expose it over TLS

Build each UI snapshot with the installed runtime's publisher. Mount a parent publication
directory and place each verified snapshot in a subdirectory named by its `spub1_…` ID.
Set `BRIQUE_PUBLICATION_DIR` and `paths.publication` to that parent. The manifest's
`publication.generation` selects the first snapshot. To activate a subsequent snapshot,
place the complete generation in the mounted directory and run the following command.

```sh
deploy/brique-admin publish spub1_...
deploy/brique-admin status
```

The Launcher verifies the snapshot and restarts the running instance on the same image.
It saves the selection once the engine and web host are ready, and restores the previous
snapshot if startup fails. On a stopped instance the selection takes effect at the next
start. Keep the snapshots you intend to select again. A directly mounted snapshot remains
available for fixed installations.

Choose `web.profile` in `deployment.json`. With `local`, the web host stays on loopback.
With `private` or `server`, set `web.trusted_proxy` to `caddy` and
`web.public_origin` to the exact HTTPS origin on port 443. Export `BRIQUE_BIND_IP` as the
host IPv4 address and `BRIQUE_PROXY_IMAGE` as an installed Caddy image pinned by digest.
Create `proxy/trust/` and a private, UID 10001-owned `proxy/data/` under the deployment
directory. Generate the proxy configuration with the Launcher from the same runtime.

```sh
brique-launcher deployment caddyfile "$BRIQUE_DEPLOY_DIR/deployment.json" > "$BRIQUE_DEPLOY_DIR/proxy/Caddyfile"
deploy/brique-admin start
deploy/brique-admin logs --component proxy
```

The private profile binds to a LAN, VPN or loopback address. Distribute Caddy's public
local CA certificate from `proxy/data/caddy/pki/authorities/local/root.crt` to the clients
that should trust it. The server profile uses a public DNS name and ACME TLS-ALPN-01 on
TCP 443. The proxy and the Brique service share the network namespace of a third service,
`network`, which only holds it and publishes port 443 (it runs `sleep` from the pinned Caddy
image). Docker can restart the Brique container on its own, after a crash of its supervisor, and
Caddy stays attached: the Web UI comes back with it. A runtime switch or recovery to recipes from
before this service removes it, so that their Brique service publishes port 443 again.
[TLS Compose overlay](../deploy/compose.tls.yaml)

The proxy serves the published UI, its public WebSockets and Matter bearer transfers.
Their admission stays in the engine. While the instance is stopped, starting or restarting,
the proxy answers 503 "Brique instance unavailable" with `Retry-After: 10` instead of a 502.
A deployment gets this configuration when its `proxy/Caddyfile` is next written (installation,
runtime update). Optional routes are selected independently:

- `remote_mcp` opens `/mcp` to the prepared `mcp_remote` Wrapper at
  `127.0.0.1:18220`. Its bearer-token policy applies.
- `signed_ingress` opens `/brique/msg`. Configure the root signed HTTPS adapter with
  `deploy/brique-admin security tls init --addr 127.0.0.1:18443 --host 127.0.0.1`.
  Put a copy of the public certificate or its issuing CA at `proxy/trust/signed-upstream.pem`.
- `identified_browser` opens the signed discovery descriptor and `/brique/ui`. Use the
  same upstream TLS configuration and set the root adapter's `browser_wss` endpoint
  to `wss://<public-host>/brique/ui` with that exact HTTPS UI origin.

### Back up, restore and switch runtime versions

Run maintenance on the host as the account that owns `machine/` and `launcher/` and can
operate Compose. Put a compatible native `brique-launcher` on its path or set
`BRIQUE_HOST_LAUNCHER` to that binary. Prepare both runtime images in the local image cache
before switching. The installed digest is recorded when a switch completes.

```sh
deploy/brique-admin backup create
deploy/brique-admin runtime switch 'registry.example/brique@sha256:<digest>' /path/to/candidate-deployment.json
deploy/brique-admin runtime status
```

The cold backup stops traffic and the engine, locks the root and machine directories, and
writes a protected archive under `backups/` with its SHA-256 digest. It includes the complete
checkout, data, private machine state, runtime manifest, selected publication and configured
proxy state. It preserves POSIX modes and numeric owners. Git worktrees and object stores
that depend on paths outside the checkout need a self-contained checkout before backup.
Backups contain private keys and secret values. Encrypt the archive before exporting it.
If the engine was running, the command starts it again after the snapshot is written.

Restore into a new directory with the `./admin` of a deployment of the same instance and image.
The restored directory receives that deployment's `./admin`, `deploy/` and
`host/brique-launcher`: it is then administered from its own directory, like an installed
deployment. Restore verifies the archive, exact runtime, signing identity, active policy and
replay. If the source checkpoint has advanced, use a fresh cold backup taken after fencing the
source. The restored deployment stays stopped until explicitly started; after that start it
starts with the host again.

Fence the source so it cannot start again with that identity, then capture the authoritative
checkpoint on the stopped source after its last activity. Transfer the checkpoint through the
same protected channel as the archive. Reconcile any external effects since the snapshot.

On the same host, the restored deployment shares the source's Compose project and bind address.
Remove the source's containers before starting it: `./admin` refuses to act through containers
that serve another deployment directory.

```sh
# In the source deployment directory
./admin stop
./admin backup create
./admin backup checkpoint > ../source-checkpoint.json
BRIQUE_DEPLOY_DIR=/home/brique/brique/restored ./admin backup restore \
    backups/<id> ../source-checkpoint.json --source-stopped
docker ps -aq --filter "label=com.docker.compose.project=$(sed -n "s/^export BRIQUE_PROJECT='\(.*\)'$/\1/p" admin)" | xargs -r docker rm -f
# In the restored deployment directory
./admin start
```

On a fresh host, prepare an account with UID 10001 that may use Docker. Bring over the archive,
the checkpoint, the image and the administration of the source deployment (`admin`, `deploy/`,
`host/brique-launcher`) in a directory of their own. If the host's IPv4 address differs, set
`BRIQUE_BIND_IP` in that `admin`. The Web origin stays that of `deployment.json`: point its
DNS name to the new host.

```sh
# On the source host
docker save brique-local/<alias>@sha256:<digest> | ssh <destination> docker load
# On the destination, in the directory holding admin, deploy/ and host/
BRIQUE_DEPLOY_DIR=/srv/restored ./admin backup restore /secure/backup/<id> /secure/source-checkpoint.json --source-stopped
cd /srv/restored && ./admin start
```

Runtime switches require both images to declare read and write support for deployment
state format 1 and use the same prepared Wrapper inventory. The compatibility check runs
before shutdown. Each switch saves a cold backup and writes its pending selection to
`launcher/runtime-transition.json`. If startup fails, the Launcher can return to the
previous image using the current durable state. After an interrupted operation,
`deploy/brique-admin runtime recover` selects the previous image. The administrative log
is in `launcher/administration.jsonl`.

#### Retention on the server

After a successful backup, runtime switch or Git pull, `./admin` runs
`brique-launcher deployment retention <deployment-directory> <backup-directory>`, which removes
what the deployment no longer needs:

- the oldest cold backups of `backups/` beyond the 5 newest (names `<UTC time>-<id>`; a backup
  being written, `.creating-*`, and any other file are left alone);
- the oldest tags of the `brique-local/<alias>` images of this deployment beyond 2 images. The
  Launcher labels each image it builds with `brique.deployment=<Compose project>` (`BRIQUE_PROJECT`,
  `<alias>-<digest of the directory>`), and retention lists only the images with that label: another
  deployment of the same alias on the server, and an image built before the label, are never
  removed. The active image
  (`launcher/image-reference`, or before any switch `brique-local/<alias>@<runtime.image_digest>` of
  `deployment.json`) and the previous one, which a completed switch records in
  `launcher/previous-image-reference`, are always kept. When the active image is not in Docker under that
  name (an image made by hand), no image is removed. Tags are removed without force, so Docker
  keeps an image a container still uses;
- the oldest publication generations of the publication store beyond the 3 newest. The generation
  of `deployment.json` and the one the launcher registry selects are always kept. A store holding a
  single publication at its root is left alone.

Nothing is removed while `launcher/runtime-transition.json` or `launcher/git-transition.json` is
pending: their recovery needs the backup, the image and the publication they recorded. A removal
the system refuses is reported and does not fail the operation. The counts are set in
`deployment.json`, each from 1 to 1000 (images from 2):

```json
"retention": { "backups": 10, "images": 3, "publications": 5 }
```

**Remove from server** in the Launcher removes the deployment's containers and Docker network and
deletes the deployment directory with its backups, unless you keep them: they are then moved beside
it, to `<directory>-backups-<UTC time>`, and still hold the world, the keys and the data of the
instance. Its images stay in the server's Docker.

### Synchronize instance sources with Git

Build the Git administration image for the deployment platform from the matching
runtime package and a digest-pinned base containing Git,
OpenSSH and CA certificates. Install that image and set `BRIQUE_GIT_IMAGE` to its digest
reference. Use a self-contained checkout of the instance branch in `instance/`.
Set the declared remote to the exact URL recorded in `deployment.json`.
[Git administration Dockerfile](../deploy/Dockerfile.git-admin)

```json
{
  "remote": "origin",
  "url": "ssh://git@git.example/my-instance.git",
  "branch": "instance/my-instance",
  "policy": "admin-only-fast-forward"
}
```

Place this object in the manifest's `git` field. Create `git-stage/` and
`git-credential/` under the deployment directory as UID 10001 with mode `0700`.
Use files with mode `0600` in `git-credential/`. For SSH, put the deploy key in
`deploy_key` and the verified server key in `known_hosts`. For HTTPS, put the account
name and repository-scoped token in `username` and `token`. Set
`require_signed_commits` in the Git configuration to require SSH commit signatures,
with trusted signers in `allowed_signers` and the push signing key in `signing_key`.

```sh
deploy/brique-admin git status
deploy/brique-admin git pull
deploy/brique-admin git pull --publication spub1_...
deploy/brique-admin git push "Describe the instance source changes"
deploy/brique-admin git recover
```

Pull checks a clean, fast-forward candidate against the installed Context and Wrapper
contracts before stopping the instance. It takes a cold backup, advances the checkout
in place and restores the previous operating state. For changed UI sources in a web
deployment, build a compatible generation from the incoming revision and deliver it to
the mounted publication store before the pull. A change to `security/access.json`
remains a policy draft until explicitly authorized with Brique Sec. If the operation is
interrupted during apply or restart, `git recover` returns to the previous selection.

Push commits eligible instance sources while the engine is stopped. Matters, trace and
runtime data, private files and image-owned Wrapper sources stay outside Git synchronization.
The push report gives the local commit and the observed remote commit separately.
When the remote has diverged, the local commit is retained and a previously running
instance is restarted.

### Qualify a deployment

The operator recipe includes a repeatable instance, a two-Wrapper composition, a
native baseline, and the Linux Compose acceptance matrix. [Qualification recipe](../deploy/qualification.md)

The deployment bench repeats part of it without a server: `launcher/deployment_bench_test.go`
deploys the instance template with a Web UI and Git to a throwaway Linux server (Docker-in-Docker
with sshd) and a throwaway Git origin, on a private Docker network, through the Launcher's web API.
It checks the Git connection (confirmed host key, deploy key, branch publication), pull (unchanged,
delivered, refused on a modified checkout), a push refused on a diverged branch that keeps the
server's commit, and the retention of the Web publications. On the same deployment it then checks
the lifecycle (engine killed, supervisor killed, SIGTERM then start, host restart with a running
and a stopped instance, a second Compose project refused) and security (a signing key readable by
others, a wrong key fingerprint, a policy applied online, a secret added and removed without its
value shown). Last, a cold backup of the stopped source is restored to a new directory and started
in its place; an altered archive, a backup older than the source checkpoint and a backup recording
another checkpoint than its content are refused; the image's `check` refuses a changed `run.cmd`,
a binding absent from the inventory and changed prepared files (an interpreted source, a compiled
Wrapper). It needs Docker, Node, git, ssh and the local runtime package (`npm run setup`), and runs
on request:
`BRIQUE_DEPLOY_BENCH=1 go test -count=1 -timeout 60m -run '^TestDeploymentBench$' ./launcher`.
The server's Docker data stays in the volume `brique-deploy-bench-docker`, so a later run reuses
its images (about 3 minutes then).

## Engine capacity contract

The engine's own capacities are described in `engine/<family>/capacity/*.json` (communication, execution, matter,
reflexive, trace). Each descriptor states what is specific to it in `transformation_contract`: `invariants`, `success`
and `failure`, where a failure names its `code` and its `details.reason` with their exact values. What every engine
capacity shares is stated once here. `engine/capacity_coverage.json` names the tests that prove each clause, and
`TestEngineCapacityContractsAreCovered` keeps it true.

**Common guarantees**

* **EC-1 · One final answer.** An admitted Intention that awaits a response gets exactly one final response:
  `status: "ok"` with its payload, or `status: "error"` with `error { origin, code, message, details }`. `origin` is
  the answering family. A long operation may send `running` before it (`wrapper.start`, `wrapper.restart`).
  `intention.export` and `intention.import` are the exception: they are called with `await_response: false` and
  report through one `intention.file.result` Intention to the calling UI block.
* **EC-2 · Closed codes.** `code` is one of `refused`, `invalid`, `not_found`, `unauthorized`, `conflict`, `timeout`,
  `unavailable`, `internal`, `configuration`, `read_fail`. `details.reason` says what happened and is what callers
  react to, with the code as a fallback (`templates/instance/wrapper/Wrapper.md` §14.1.2). `details.outcome` is
  `not_run` when nothing was done and `unknown` when it cannot be known.
* **EC-3 · Admission comes first.** Rights are decided at the door, before the family runs (`engine/SECURITY.md` §4).
  A capacity that is not granted is answered `unauthorized` / `capability_denied`. For a caller of another instance,
  an element it may not touch and an absent element get the same answer, `not_found` / `"not found"` (D06); the
  precise rule goes to the denial journal, never to the response.
* **EC-4 · A full family refuses, it does not queue.** When the job slots of the matter or reflexive family, or of
  the execution family for user capacities, are all taken (Context resource profile), the call is answered
  `unavailable`, reason `busy`, outcome `not_run`, nothing is done, and the trace records `FamilySaturated`. The
  other engine capacities have their own bound: `wrapper.*` and `context.*` run apart from the job slots,
  `trace.user` answers `busy` when its ingestion ring is full, and the file actions answer `file_action_queue_full`.
* **EC-5 · A malformed call is refused before the capacity runs.** A missing `intention_id` is answered `invalid` /
  `missing_intention_id`, a missing capacity name `invalid` / `missing_cap_name`, and an unknown capacity of the
  matter, reflexive, trace or execution family `not_found` / `unknown_cap` (an unknown `context.*` control is
  `invalid` / `unknown_cap`). The matter family also answers `invalid` / `invalid_identifier` (with `details.param`)
  when an identifier parameter is not a single name.
* **EC-6 · A crash is an answer.** A panic in a capacity is answered `internal` / `handler_panic`; the family and the
  engine go on. The panic gives no guarantee beyond the capacity's own atomicity invariants.
* **EC-7 · Every job is traced.** The trace records `FamilyEnter` and `FamilyExit` around every job of the matter
  and reflexive families and every user job of the execution family, when the trace level admits them.
* **EC-8 · Stopping.** An Intention that reaches a family after it began to stop is not answered: the caller sees its
  connection end and the outcome is unknown.

**Matter write guards.** Every mutating Matter capacity (`matter.create`, `write`, `append`, `truncate`, `clone`,
`derive`, `delete`, and the commit of a lease upload) checks, before it changes anything:

* **MG-1 · Quarantine.** A Matter whose transaction journal could not be recovered at start is answered
  `unavailable` / `matter_quarantined`, for every Matter capacity, until it is repaired and its Context restarted.
* **MG-2 · Pending recovery.** A Matter with a recovery-pending transaction is answered `internal` /
  `recovery_pending`; a restart rolls it forward.
* **MG-3 · Budgets.** The Matter budgets of `engine/SECURITY.md` §4 refuse with `disk_space_low` (free disk below
  `min_free_disk_mib`, for every caller), `byte_budget_exceeded` and `rate_limited` (external callers only), all with
  code `refused`. Opening a lease beyond the lease quota is refused with `quota_reached`.

## Security in short

An instance talks to other instances over signed HTTPS only once it has been given a name and keys:

```sh
brique-sec --root <instance>/root init --instance <name>                 # once
brique-sec --root <instance>/root key show                                # what to give a peer
brique-sec --root <instance>/root tls init --host <name or address> --addr 0.0.0.0:8443   # HTTPS certificate + interface
brique-sec --root <instance>/root tls inspect <peer's certificate.pem>   # check its fingerprint with the peer
brique-sec --root <instance>/root tls trust <peer's certificate.pem> --fingerprint <sha256>
brique-sec --root <instance>/root principal add <peer> --kind instance --key <its public key>
brique-sec --root <instance>/root grant add <peer> call '/root/tools/capacity/*'
brique-sec --root <instance>/root peer add <peer> --audience <its name> --interface outerCtx --target https://host:8443/brique
brique-sec --root <instance>/root apply --reload                          # nothing is active before this
```

- **What is where.** `<instance>/security/access.json` — who may do what, with the peers — is part of the
  instance and is versioned with it; edit it with the commands or by hand, then `apply`. The private keys,
  the signed policy and the durable state are in `~/.brique/<name>` on the machine and never versioned. The
  engine finds both from `-root_path` alone (`-security_dir` or `BRIQUE_SECURITY_DIR` name another
  machine directory).
- **A lost machine** is replaced by checking the instance out and running `init` again: new keys, the same
  principals, grants and peers. Peers must register the new public key.
- **Secrets of the wrappers.** A provider key is kept on the machine with `brique-sec secret add <name>`
  (the value is read on the standard input, never an argument), granted to a wrapper in `access.json`
  (`"secrets"`) and declared by that wrapper (`run.secrets` in its `context.json`). The engine puts it in the
  environment of that wrapper at launch and of no other. See [SECURITY.md](SECURITY.md) §8.6 and §11.3.
- **More:** the step-by-step recipes (connecting two instances, editing by hand, replacing a machine) are
  in [SECURITY.md](SECURITY.md) §11.3, the layout in §11.1, the model and what has been proven in the rest.

Platforms: linux, darwin and windows. The windows code is cross-compiled and vetted
(`GOOS=windows go vet ./...`); it has not yet been run on a windows machine.

## Context resources

Each loaded Context keeps its own five family loops and its direct address. Contexts declared by the parent start recursively. The root owns the semantic projection and the Matter maintenance scheduler. Each Context declares its participation through `brique.projection.enable` (default `true`). A `false` excludes that Context and its entire subtree from meaning rebuilds, synchronization, targeted updates and edit-triggered indexing. The runtime lifecycle and direct descriptor reads are independent. Changing participation followed by `meaning.update {sync:true}` retracts or restores the subtree; a regular synchronization also detects the change, including in-place descriptor edits.

The retained vocabulary uses the shared `vocab_nodes` tree in the projection SQLite database. `vocab_sources` assigns a numeric identifier to each contributing Context, explicit enrichment, or unattributed legacy vocabulary. `vocab_source_nodes` associates only terminal paths or values with their sources; ancestor path segments are shared. Incremental indexing commits new associations with meaning rows. Disabling a Context removes its subtree's associations and prunes only nodes that have no remaining source or descendant, preserving shared terms and explicit enrichment. Ordinary descriptor deletion retains its learned vocabulary. Explicit vocabulary removal removes the affected terms from every source. Each new database generation carries forward the retained associations, including meaning-only rebuilds. `vocabulary.json` and `vocabulary.llm.txt` are derived exports; a pending marker permits repair after interrupted export finalization. A previous `vocabulary.sources.json` is imported, checked and removed after the SQLite transaction succeeds. Older merged vocabularies without attribution are migrated using their indexed elements, with the remaining unattributable legacy terms retained. If the SQLite database itself is lost, its surviving vocabulary JSON can restore terms but cannot recover their historical Context associations.

Use `edit.get_element_template` with `{"item_type":"context"}` to discover the resource profiles. Pass `resource_profile` to preview one, or set it on the Context item in `edit.create` to select it in the resulting descriptor. BriqueEditor offers the same choice at creation. The template defaults to `light`. A supplied descriptor keeps its limits unless the call explicitly selects a profile. Only the six numeric settings below are written by profile selection. Existing Contexts retain their stored settings.

| Family and key | Light | Standard | Intensive |
|---|---:|---:|---:|
| Communication `ingress_buffer` | 16 | 256 | 4096 |
| Communication `egress_buffer` per interface | 16 | 16 | 16 |
| Execution `max_concurrent_jobs` | 16 | 128 | 1024 |
| Matter `max_handlers` | 32 | 128 | 512 |
| Reflexive `max_handlers` | 8 | 32 | 64 |
| Reflexive `inbox_capacity` | 8 | 16 | 16 |

The profiles are examples, not tiers: they fill these six settings in the Context's `context.json`, and you tune each
number by hand afterwards for a finer configuration; that is the main mechanism, and a profile is only a starting point.
In the template, `/root/agentic` has `max_concurrent_jobs: 128` and its responsibility subcontexts each have 16 execution jobs.
Their Capacities can use the configured Agentic wrappers, independently of the Context that declares the Capacity. The nominal template
selects `agentic_core_rust`; `agentic_core_python` can coexist with it. Each wrapper has its own execution slots and queue limits, and
several Continuities can run concurrently within it. A saturated Context returns `busy`, which the wrapper libraries can retry
(`BRIQUE_BUSY_*`). Tune the affected Context's `max_concurrent_jobs` and the selected wrapper's runtime settings for the intended load.
The [Agentic concurrency model](../templates/instance/root/agentic/document/agentic_core_concurrency_model.md) explains run ownership,
process-local inference windows and the conditions for additional execution identities.

- The signed HTTPS interface sends through one writer per peer: each peer endpoint has its own queue of 16 signed messages and keeps their order, so a peer that does not answer delays only the messages to itself; an intention to a peer whose queue is full is refused at once with `signed_external_queue_full`, and its caller is answered `unavailable`. A response to a peer's request is not refused that way, since its caller on the peer would learn nothing and wait for the expiry of its request (5 minutes): it was never sent, so it is offered again after a pause growing from 25 ms to 1 s, for at most 30 s, then dropped and traced (`CommReject`, `signed_external_queue_full`). A send whose outcome is unknown is never repeated.
- A routing loop waits at most one second for a place in the inbox of a Context. Past it the message is refused as `unavailable`, reason `busy`, `details.outcome: "not_run"`: the refusal is traced, and a caller that awaits an answer gets it at once. Two Contexts, or one Context calling itself in a burst, therefore cannot freeze each other. A saturated family (Matter, Reflexive, Execution, Trace) sends its `busy` answer (formerly `loop busy`) apart from its dispatch loop, which goes on reading its inbox. An intention for a family that does not exist, or for a Context whose families are gone, is answered at once (`invalid`, or `unavailable` / `context_stopped`) instead of being dropped.
- Waits are short by default and longer only where declared (wrapper/Wrapper.md §9.1). A caller gives up after 10 s of silence: a DSL step (`default_invoke_timeout_ms`) and an outbound call of a wrapper (`BRIQUE_CALL_SILENCE_MS`). A working capacity says `running` every 3 s (`BRIQUE_HEARTBEAT_MS`), and so does the engine for a DSL capacity, for a wrapper it builds or starts before a call, and for `meaning.update` and `meaning.rebuild`. A capacity runs for at most 2 min unless its descriptor declares `brique.max_duration_s` (up to 48 h). The capacity enforces this bound itself: the wrapper library or, for DSL, the engine answers `timeout` (`max_duration_exceeded`) and drops any later result. The engine passes the declared bounds to each wrapper in `BRIQUE_CAPACITY_MAX_DURATION_MS`.
- Communication keeps its family and inter-Context inboxes. WebSocket, unsigned HTTP ingress and browser bridges acquire the external inbox when they need it. Signed ingress uses its own authenticated path. Physical transport outcomes need queues only where their producers are present.
- Matter and Reflexive share immutable dispatch tables and resource extractors. The recipient still runs its own handler and applies the authority carried by the Delivery.
- The family inboxes, the inter-Context inbox, the interface ingress queue and the Trace answer queue reserve their places at startup, but a place costs 8 or 16 bytes, whatever the message weighs: they carry `junction.Delivery` values, which hold their message by pointer, or plain pointers. The per-interface egress queues (16 places by default) still hold whole messages. A larger `ingress_buffer` therefore costs little at rest (4,096 places take 32 KiB). With so small a live heap, the engine raises the Go collector target to `GOGC=400` so a burst does not trigger a collection every few hundred messages. A large live heap may then grow to five times its size between collections. Set `GOGC` or `GOMEMLIMIT` in the engine's environment to choose otherwise; an explicit `GOGC` always wins.
- Trace recording is off in the default template. Disabled Trace still validates and answers `trace.user` with `accepted: false` for a valid request. It keeps a small Capacity inbox and lacks the recording ring, batch pool, writer and flush ticker. With recording enabled, zero or omitted tuning values select the positive defaults. Payload persistence remains a separate setting. Change the descriptor and restart the Context to apply recording settings. Stopping waits for the bounded final flush and releases the recording buffers.
- Matter registers durable work after restoring the outbox or attempting publication of a persistent event marker. A shared five-second tick schedules at most four concurrent passes, with one active pass per MatterLoop. Outbox-only retries avoid scanning marker files. A clean pass removes an idle Loop from the registry. Recovery, authorization and durable files stay in the Context.

### Measuring Contexts

Build the benchmark binary once and run each population in its own process. For example, on macOS:

```sh
go test -c -o /tmp/brique-context.test ./engine/context
GOMAXPROCS=6 BRIQUE_BENCH_CONTEXTS=1000 BRIQUE_BENCH_IDLE=12s BRIQUE_BENCH_REQUESTS=800 \
  /usr/bin/time -l /tmp/brique-context.test -test.run '^$' -test.bench '^BenchmarkContextWorld$' \
  -test.benchtime=1x -test.benchmem
```

`BRIQUE_BENCH_FANOUT` controls the tree shape. `BRIQUE_BENCH_SCENARIO` accepts `minimal`, `documents`, `dsl`, `interfaces`, `trace` or `matter`. The interface scenario exercises WebSocket requests and includes declared wrappers at rest. `BRIQUE_BENCH_PROFILE` loads the selected numeric limits from the same embedded template used by `edit.create`. Set `BRIQUE_BENCH_ROOT_PROJECTION=off` to isolate the Matter scheduler in a benchmark. `BRIQUE_BENCH_PROFILE_DIR` writes heap and goroutine profiles outside the measured idle interval. On Linux, use `/usr/bin/time -v` for process-level statistics. The benchmark reports live Go heap after GC separately from peak RSS, CPU used during the idle interval, physical block I/O counters, goroutines and file descriptors where available. With requests enabled, it reports throughput and p50/p95 latency for up to eight concurrent callers.

The minimal-world measurements below use Apple M4, Go 1.26.10 and `GOMAXPROCS=6`. The fixture keeps root projection synchronization enabled.

| Minimal Contexts | Live heap after GC | Startup | Goroutines |
|---:|---:|---:|---:|
| 100 | 1.6 MiB | 2.5 ms | 903 |
| 500 | 7.8 MiB | 8.1 ms | 4,503 |
| 1,000 | 15.6 MiB | 17.1 ms | 9,003 |
| 5,000 | 77.8 MiB | 90 ms | 45,003 |
| 10,000 | 155.6 MiB | 211 ms | 90,003 |

About 16 KiB per Context. The 10,000-Context run peaked at 517 MiB of process RSS. In a separate 1,000-Context run with root projection suspended, the process used 1.75 ms of CPU over 12 seconds at idle. On Ubuntu ARM64, `strace -f -ttt -e trace=openat,getdents64` observed zero opens of Matter event directories during the same idle workload. `BRIQUE_BENCH_IDLE_MARKERS=1` marks the measurement interval. The benchmark runs under the same collector target as the engine.

All three profiles completed 1,600 real WebSocket exchanges on a 32-Context fixture with eight clients. Live heap per Context with an interface was 52 KiB for light, 55 KiB for standard and 84 KiB for intensive. The median p95s over three runs were 285, 255 and 254 µs, at 44,000 to 48,000 exchanges per second. This workload checks transport and allocation. It leaves sustained saturation of each profile to deployment-specific qualification.

## Test

```sh
go test ./...                       # everything; the integration tests start real engines
go test -race ./...
GOOS=windows go vet ./...           # type-checks the windows code and its tests
```

Some tests need `python3`, a C++ compiler (`c++`, with libcurl) or `cargo` (the Rust wrapper) and skip if they are absent. The
end-to-end tests under `context/engine_real_*` build the engine and `brique-sec`, start separate engines
as processes and drive them for real; the second one uses Spark and Pulse as the user interface and needs
`node` and the repository's `npm install` (`go test ./engine/context -run TestRealProcesses`).

* **Fuzz targets** (run each for a while, not only the seed corpus):
  `go test ./engine/security/wire -run xxx -fuzz FuzzVerifyClear`, and likewise `FuzzBootstrapDocument`,
  `FuzzActivationStateLoad`, `FuzzJournalRecovery`, `FuzzIdentifiers`, `FuzzProtectedRelativePath`,
  `FuzzSignedIngressHandler`, `FuzzParseTarget`, `FuzzStrictJSONAndCanonicalization`.
* **Crash campaigns** kill a child process at random instants and check what is left:
  `go test ./engine/security/activation ./engine/security/replay ./engine/security/secadmin -run CrashCampaign`.
* **Benchmarks**: `go test ./engine/security/... ./engine/junction -run xxx -bench .`
* **Wrapper protocol vectors** are shared with the wrapper libraries:
  `templates/instance/wrapper/vectors/`.

## Keeping SECURITY.md true

The capacity matrix in SECURITY.md is generated from the code. If a class or an extractor
changes, `go test ./engine` fails; regenerate with

```sh
go test ./engine -run SecurityDocCapacityMatrix -update-security-doc
```

and read the diff: it is the change in what the engine allows.
