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
operations are `status`, `version`, `root`, `generation` and ordered `stop`; every request must name the
current random generation. The default Unix directory is `/tmp/brique-runtime-<uid>` so the socket path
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
brique-launcher browser gateway set demo
brique-launcher browser gateway show --json
brique-launcher browser gateway clear
brique-launcher instance remove demo
```

Use `--data-dir` before `instance` to select a different private launcher directory. Supervision is
declared as `managed` (default) or `external`; external instances cannot request launcher autostart.
Removing a registry entry never removes the root, security directory, runtime or logs. Process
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

The browser gateway choice is a separate protected, revisioned machine setting. A web page cannot
provide the alias, and removing the selected instance makes the choice unavailable rather than
silently selecting another instance. A running native host keeps the alias and revision captured at
startup; changing the choice affects only later hosts and cannot move an active channel. The selected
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
native-host manifest naming exactly the requested extension ID for Chrome, Chromium or Brave, or the
fixed Gecko ID for Firefox. The runtime carries separate unpacked Chromium-family and Firefox MV3
packages. These four browsers are the complete extension support perimeter. Native-host
installation deliberately requires the default launcher data directory: Chrome cannot pass a custom
`--data-dir` back to the host it starts.

Load the runtime's `lib/browser-extension` in a Chromium-family browser, or `lib/browser-extension-firefox` in Firefox, and copy the
32-character ID shown by the Chromium-family browser before installing the native host:

```sh
brique-launcher browser gateway set packaged
brique-launcher browser host install --browser brave --extension-id <32-character-id>
brique-launcher browser host install --browser chrome --extension-id <32-character-id>
brique-launcher browser host install --browser chromium --extension-id <32-character-id>
brique-launcher browser host install --browser firefox --extension-id brique-browser-bridge@brique.dev
```

HTTPS pages must provide a signed descriptor through the same-origin
`/.well-known/brique/instance-descriptor` link emitted by Spark. The extension never accepts a remote
HTTPS open without it. A descriptor-free local open is accepted only when its extension-attested
origin exactly matches the launcher-supervised `brique-web` URL of the selected gateway; another
loopback origin is refused. The engine then re-admits `local.ui` for every message and binds replies
to the exact channel/UI. Chrome for Testing 157 campaigns on macOS cover real injection, native
host launch, hello, trusted activation, the pre-adapter refusal, then a complete local `matter.read`
whose `ok` response reached the exact `@local_ui` channel with page-forged identity removed. They also
found and fixed strict normalization of the launcher root URL with its trailing slash. Iframes,
navigation and MV3/native-host losses are covered by the lifecycle campaign below. A composed remote
test crosses the K2 Session, real private IPC socket, BrowserSink, Comm, mutually configured Brique
Sec runtimes and pinned TLS 1.3 in both directions. A fourth real-browser campaign covers the same
remote path from Chrome injection and activation through native-host launch to the returned
`read.state` response. Windows-native ACLs and other browser/platform combinations remain to qualify.

The content relay now defers `connectNative()` itself until a trusted active user event releases an
actual open request. Installing the extension therefore does not spawn a Brique process on ordinary
pages. A second real-browser lifecycle campaign verifies zero host before activation, fresh PID and
channel after navigation, iframe denial, fail-closed native-host loss, forced service-worker loss and
successful re-admission only from a new document with another trusted click.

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
updates the registry revision, clearing any package association. A publication requires a runtime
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

Open **Deployment** on a local instance. The form asks only for the destination:

* **SSH host**: a host of your SSH configuration, with a known host key, whose account runs as
  UID 10001 and may use Docker;
* **Remote instance name**: prefilled with the local name; it becomes the instance ID.

The deployment directory defaults to `~/brique/<remote instance name>` in that account, and
can be changed under **Advanced**; it must not exist yet. It holds what the instance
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
   image, both from the instance's `deploy/`. The image is never pushed; the deployment names it by its local image ID
   (`sha256:…`) in `runtime.image_digest`. The same inputs reuse the image already built there.
5. Verify the image against the copied Contexts, create a fresh BriqueSec identity on the
   server and copy the local security rules and secret authorizations.
6. Write `deployment.json`, start the instance and add it to **Remote**.

**Where the image is built.** On the destination by default, as above. It can instead be built
**on this computer**, with its Docker and the same steps, then sent over SSH (`docker save` piped
to `docker load` on the destination, about 200 MB): for a server without Internet access or too
small to compile the Wrappers. The image keeps its digest, so everything after step 4 is the same.
The instance's `images.json` sets the default with `"build": "destination"` or `"local"`;
**Advanced** in the Deployment form changes it for one deployment, and offers this computer only
when its Docker answers (on macOS that Docker itself runs in a virtual machine, such as colima or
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
versioned with it, on a branch of its own, `instance/<remote instance name>`:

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
   shown to add to the Git host, and the host key recorded on first connection. It then pushes the
   branch.
4. **Pull** fast-forwards the server to the branch after checking the candidate against the installed
   contracts, with a backup and a return to the previous state on failure; **Push** commits what changed
   on the server, with a message, and pushes the branch. To deliver from the local instance, merge into
   `instance/<name>` and push it, then Pull.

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
   Wrappers comes with a new deployment or a Git pull, which check it against the contracts.
2. It installs that runtime's Linux launcher at `host/brique-launcher` of the deployment, which
   `./admin` uses for maintenance (`BRIQUE_HOST_LAUNCHER`), and writes the candidate
   `deployment.json`: the current one with the new commit, image digest and Wrapper manifest digest.
3. `./admin runtime switch <image> <candidate>` checks the candidate, stops the instance, takes a
   backup, selects the new image and starts it; if the new image does not become ready, it selects
   the previous one again. Nothing else of the deployment changes: identity, policy, secrets, data.

When the Launcher's version is the one already installed, Update says so and does nothing.

#### A reachable server instance

A server instance is always on at a stable address, so other instances can reach it at any time. When the local Web UI is published, **Advanced** offers to serve the instance over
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
instance and machine directory paths and, when used, the publication and the web profile.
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
| Observations and derived data | Context-local `trace/` segments follow the configured retention policy. The semantic index under `projection/` and generated UI builds can be rebuilt from their sources. The web host uses a separately selected immutable publication. |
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
remains available for `brique-admin start` and the instance reports `stopped` until started.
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
TCP 443. The proxy shares the service's network namespace. If replacing the Brique
container, recreate both services together so Caddy attaches to the replacement.
[TLS Compose overlay](../deploy/compose.tls.yaml)

The proxy serves the published UI, its public WebSockets and Matter bearer transfers.
Their admission stays in the engine. Optional routes are selected independently:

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

To restore to a fresh host, fence the source so it cannot start again with that identity.
Capture the authoritative checkpoint on the stopped source after its last activity.
Transfer the checkpoint through the same protected channel as the archive. Reconcile any
external effects since the snapshot. On the destination, set `BRIQUE_DEPLOY_DIR` to a
directory that does not exist and `BRIQUE_IMAGE` to the archived digest.

```sh
# On the fenced source
deploy/brique-admin backup checkpoint > source-checkpoint.json
# On the destination
deploy/brique-admin backup restore /secure/backup/<id> /secure/source-checkpoint.json --source-stopped
```

Restore verifies the archive, exact runtime, signing identity, active policy and replay.
If the source checkpoint has advanced, use a fresh cold backup taken after fencing the
source. The restored deployment stays stopped until explicitly started. For a web
deployment, update the host mount variables to the restored paths before starting it.

Runtime switches require both images to declare read and write support for deployment
state format 1 and use the same prepared Wrapper inventory. The compatibility check runs
before shutdown. Each switch saves a cold backup and writes its pending selection to
`launcher/runtime-transition.json`. If startup fails, the Launcher can return to the
previous image using the current durable state. After an interrupted operation,
`deploy/brique-admin runtime recover` selects the previous image. The administrative log
is in `launcher/administration.jsonl`.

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
