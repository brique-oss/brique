// Contextual help of the Launcher page. helpFor(ctx) describes the screen the person is on: what it is for, what needs
// attention now (from the real state in ctx), how to do the usual tasks, the terms it uses and where to read more.
// ctx is built by app.js; this module only reads it and never calls the Launcher.

const REPO = "https://github.com/brique-oss/brique/blob/main/";
const SEC = REPO + "engine/SECURITY.md";
const link = {
  concepts: ["Security concepts", SEC + "#2-concepts"],
  actors: ["Actors", SEC + "#34-actors"],
  encryption: ["Encryption", SEC + "#37-encryption"],
  limits: ["Rate limits", SEC + "#38-limits"],
  secrets: ["Secrets", SEC + "#39-secrets"],
  protected: ["Protected capacities", SEC + "#310-protected"],
  send: ["Calling another instance", SEC + "#311-send-a-local-principal-that-may-call-another-instance"],
  generations: ["Policy generations", SEC + "#75-policy-generations-and-activation"],
  rotation: ["Key rotation", SEC + "#76-rotation-compromise-recovery"],
  https: ["HTTPS certificate", SEC + "#77-the-https-certificate-is-not-the-identity"],
  wrapperSecrets: ["Secrets given to a wrapper", SEC + "#86-secrets-given-to-a-wrapper"],
  wrapperFiles: ["Private directory of a wrapper", SEC + "#87-the-private-directory-of-a-wrapper"],
  recipes: ["Security recipes", SEC + "#113-recipes"],
  guide: ["Brique guide", REPO + "docs/guide.md"],
  instance: ["Instance template", REPO + "templates/instance/README.md"],
  mcp: ["MCP security", REPO + "templates/instance/root/mcp/document/mcp_server_security.md"],
  modelsDev: ["models.dev catalog", "https://models.dev"],
};

const VERBS = [
  ["call", "run the user capacities of the target."],
  ["read", "read the target; a subtree target /ctx/** also allows a recursive read."],
  ["write", "modify, append to, truncate or delete matters and structures."],
  ["create", "create matters and structures; creating gives no right on the result."],
  ["define", "create, change or delete capacities, schemas, documents and contexts."],
  ["control", "start, stop and maintain whole contexts."],
];

const TERMS = {
  principal: ["Principal", "Who a request comes from: another instance, a service or a user (each with a signing key), or a local component local.<name> with no key."],
  right: ["Right", "A verb on a target path, possibly with exceptions. Rights belong to the principal, never to one of its keys. The verbs are independent: none implies another."],
  actor: ["Actor", "A label the sender signs into an intention. A declared actor narrows the principal's rights to what both allow; it never widens them."],
  limits: ["Rate limits", "A request budget per principal so one caller cannot take the instance from the others: a sustained rate and a burst (default 20 per second, burst 40, over the network), and a chain budget for the calls one request may set off (default 256 calls, 16 deep)."],
  encryption: ["Encryption", "How the messages of a network principal travel: an instance is sealed by default, a service or user in the clear; required seals whatever the kind, none never seals."],
  key: ["Public key", "An Ed25519 key (identifier bk1_…). Active keys verify; a retired key still verifies during a rotation; a revoked key never verifies again."],
  destination: ["Remote destination", "Where this instance sends to a principal of kind instance: the remote instance name, its HTTPS endpoint and the keys expected from it."],
  address: ["Intention address", "@ext_<principal>~<remote instance>:/root sends an intention to that remote instance through this principal. The name after ~ chooses the destination."],
  audience: ["Remote instance name", "The instance ID of the remote world. Signed messages name it as their audience, so a message meant for one instance is refused by any other."],
  source: ["Source and active policy", "Changes are written to the policy source first. Review changes, then Apply reviewed policy, signs exactly the reviewed source as a new policy generation; the engine adopts it when it reloads."],
  protected: ["Protected capacity", "A capacity that a caller without an explicit right cannot run, even a local one. /root/mcp/client/** is protected at creation."],
  secret: ["Secret", "A value BriqueSec keeps in the machine's protected directory (readable by your account only, outside the instance) and gives only to the wrappers authorized for it. It is never shown again."],
  wrapperFile: ["Wrapper private file", "A file installed in the private directory of one wrapper, readable only by it."],
  signing: ["Message signing key", "The Ed25519 key this instance signs its messages with. Peers register its public key; the private key never leaves the machine."],
  authority: ["Policy authority key", "The key that signs the policies of this instance. Present on this machine for a local instance; held offline for a strictly managed one."],
  generation: ["Policy generation", "A numbered, signed state of the policy (g000001, g000002…). Installed is the latest on disk; active is the one the running engine uses."],
  tls: ["HTTPS certificate", "Encrypts the connection and names the server. It is not the identity: requests are still authenticated by their signature."],
  trusted: ["Trusted peer certificate", "The self-signed certificate of a remote instance, accepted for HTTPS after its fingerprint was compared with its operator's."],
  fingerprint: ["SHA-256 fingerprint", "The digest of a certificate. Two people reading the same fingerprint on both sides know it is the same certificate."],
  level: ["Fast, Standard, Deep", "The three routes the instance asks for by need. Each maps to a model of a provider, with an optional reasoning effort."],
  effort: ["Reasoning effort", "How much a reasoning model thinks before answering, among the values the model supports. Higher costs more time and tokens."],
  connection: ["Connection", "The protocol and base URL a provider is reached at, and whether it needs an API key. A stored key is bound to this exact base URL."],
  wrappers: ["LLM wrappers", "The processes that perform inference. They read the configuration and keys when they start: restart them after saving."],
  publication: ["Web publication", "The built pages of the Web UI for this instance. When an interface changes, the publication is out of date until it is published again."],
  mcpReader: ["MCP Reader", "A restricted profile for MCP clients: read and call within the reader policy. It is not read-only: capacities it calls may change state or cost inference."],
  mcpArchitect: ["MCP Architect", "An unrestricted local profile: the connected agent gets every right on the instance. Use it only with an agent you trust."],
  supervisor: ["Supervisor", "The background process of the Launcher. It keeps the instances it started running when the window is closed; stopping it stops them."],
};

// REFERENCE explains every element a screen shows, area by area: [area, [[element, explanation], ...]].
const REFERENCE = {
  sidebar: [
    ["Left column", [
      ["Supervisor running", "The background process of the Launcher answers. Unavailable means the page cannot reach it: nothing can be started or stopped."],
      ["Create instance", "Initializes a world from the built-in template or a local checkout."],
      ["Add existing", "Registers a world that already exists on this computer, without changing it."],
      ["Browser extension", "Lets web pages in your browser use your local instances, and sign their requests to other instances with one of them."],
      ["Local", "The instances registered on this computer, with their engine state (stopped, starting, ready, failed…). External means the engine was started outside the Launcher."],
      ["Remote", "Instances deployed on other machines and administered from here."],
      ["Add remote", "Registers a remote deployment: a Brique instance installed on another machine, to administer it from here."],
    ]],
    ["Top bar", [
      ["Stop supervisor", "Stops the background process and every instance it started. Shown only while it runs."],
      ["Start supervisor", "In the desktop application, starts the background process again once it is stopped or unavailable, with the instances set to start with it."],
      ["Help", "Opens or closes this panel. Esc closes it."],
      ["Settings", "Connection diagnosis and appearance."],
    ]],
  ],
  overview: [
    ["Open instance", [
      ["Web UI", "Opens the published interface of the instance in the browser whose extension is associated with it. It starts the engine first when needed. Disabled until a browser extension is associated with the instance (Browser extension) and the Web UI is published."],
      ["Editor in VS Code", "Opens Brique Editor in the instance’s VS Code workspace and starts MCP Architect."],
      ["Editor standalone", "Opens Brique Editor in its own window and starts the instance when needed."],
    ]],
    ["Engine controls", [
      ["Start / Stop", "Starts or stops the engine of this instance only. Disabled while it changes state, while a publication runs, or when the engine was started outside the Launcher."],
      ["Restart (circular arrow)", "Stops and starts the engine again, for example after changing its configuration."],
      ["Logs", "Shows the latest lines the engine wrote, refreshed while the panel is open."],
    ]],
    ["Engine", [
      ["State", "stopped, starting, ready or failed. Under it: who started the engine, or the last error."],
      ["Start automatically", "Starts this instance whenever the Launcher starts."],
      ["Runtime update", "The instance runs from another runtime than the one this Launcher carries, usually an older build kept from an earlier Launcher. Update runtime moves it to this Launcher's runtime; a running instance is stopped and started again. Its root, configuration and publication stay."],
    ]],
    ["Web publication", [
      ["Up to date", "The published Web UI matches the interfaces of the instance."],
      ["Not published", "No Web UI was built for this instance yet: Publish."],
      ["Update available", "Interfaces changed since the last publication; the list shows which. Republish to see them."],
      ["Publication failed", "The last publication stopped with the error shown."],
      ["Publish / Republish", "Builds the pages and installs them. A running instance is stopped and restarted to do it. Disabled when the publication tools are not installed with this Launcher (the tooltip says why)."],
    ]],
    ["MCP interfaces", [
      ["Reader", "Restricted profile for MCP clients: read and call within the reader policy. Not read-only: the capacities it calls may change state or cost inference."],
      ["Architect", "Unrestricted local profile: the connected agent has every right on the instance. Enabling it asks for confirmation."],
      ["Running / Stopped / Starting / Error", "The state of the profile's server. Address unavailable means it runs but gave no address yet."],
      ["Enable / Stop", "Starts or stops the profile's server."],
      ["Copy URL", "Copies the address MCP clients connect to."],
      ["Copy config", "Copies a ready mcpServers block for clients that read a JSON configuration."],
    ]],
    ["Instance information", [
      ["Location", "Local for an instance in a folder of this computer; Prepared for an instance installed from a prepared deployment, whose files the deployment manages."],
      ["Root folder", "The root/ folder of the world: its contexts, matters and capacities."],
      ["Runtime", "The engine and tools the instance runs with."],
      ["Rename alias", "Changes the name shown in the Launcher and keeps the instance configuration."],
      ["Remove from Launcher", "Detaches the instance from the Launcher and its browser associations. Its folder and data are kept."],
    ]],
  ],
  models: [
    ["Toolbar", [
      ["Add provider", "Opens the catalog: choose a provider, or type your own identifier for an endpoint the catalog does not list."],
      ["Restart LLM wrappers", "Restarts the inference processes so they read the saved configuration and keys. Needs the engine running and no unsaved change."],
      ["Reload saved", "Shown after a conflict: drops your edits and shows the configuration saved elsewhere."],
      ["Cancel changes", "Drops every unsaved edit."],
      ["Save configuration", "Writes the configuration. Disabled while something is incomplete; the message under the toolbar says what."],
    ]],
    ["Catalog", [
      ["models.dev", "The public catalog of providers and models the Launcher reads: models, prices, limits and capabilities. The date is when it was fetched."],
      ["Refresh catalog", "Fetches the catalog again."],
    ]],
    ["Default routing", [
      ["Provider", "The provider used when a call names none."],
      ["Level", "The level used when a call names none: Fast, Standard or Deep. That level must have a model."],
      ["Inference wrapper", "The process that performs inference for this instance."],
    ]],
    ["Configured providers", [
      ["Provider list", "Each provider of the configuration; n/3 is how many of Fast, Standard and Deep have a model."],
      ["catalog models · documentation", "How many models the catalog lists for this provider, and its documentation, where its base URL can be found."],
      ["Test connection", "Makes one real, billed inference call with the first configured level. Needs the configuration saved, the wrappers restarted and the engine running."],
      ["Remove provider", "Removes it from the draft (Save to apply). Its key stays in BriqueSec. The default provider cannot be removed."],
      ["Configure connection", "Adds a connection to a provider that has none, prefilled from the catalog."],
      ["Connection summary", "Protocol and base URL; unfold it to edit them."],
      ["API protocol", "How requests are written: Anthropic Messages, OpenAI Responses, or OpenAI-compatible Chat for most other providers."],
      ["Base URL", "The API prefix, including its version path when required, for example https://api.anthropic.com/v1. A stored key is bound to this exact URL: changing it needs the key again."],
      ["Inference endpoint", "The final URL for inference, calculated by appending the protocol path to the Base URL. Compare it with the provider documentation."],
      ["Authentication", "API key, or None for a local or open endpoint."],
      ["API key status", "Connection verified (a test succeeded), Configured (stored and authorized, not tested), Stored but not authorized for every wrapper, or Not configured."],
      ["Set API key / Replace key", "Stores the key in BriqueSec (the machine's protected directory, readable by your account only) and authorizes every LLM wrapper. It is never shown again."],
      ["Remove key", "Deletes the stored key of this connection."],
      ["Apply permissions", "Shown when other security changes were pending: applies the reviewed policy that authorizes the key."],
    ]],
    ["Levels", [
      ["Fast, Standard, Deep", "The three routes. Default marks the level of the default routing."],
      ["Model card", "Click it to choose a model. It shows Context (tokens it reads), Max output (tokens it writes), prices per million tokens for input, output and cache, then its capabilities: reasoning, tools, structured output, input and output formats, knowledge date, and deprecated when the provider retires it."],
      ["Use “…”", "In the model list: a model identifier the catalog does not know."],
      ["Effort", "The reasoning effort among the values the model supports; Default lets the provider choose. Disabled when the model has none."],
    ]],
  ],
  principals: [
    ["Toolbar", [
      ["Add principal", "Declares a new principal: its name, its type and, for an external type, its public key."],
      ["Review changes", "Shows what the source changes compared with the active policy, then Apply reviewed policy signs exactly that and the engine adopts it."],
      ["Status line", "Source applied when nothing waits; otherwise what waits for review or reload."],
    ]],
    ["Principal list", [
      ["Name · type · Active / Disabled", "Each principal with its type: instance, service, user, local (an internal component) or public (anonymous web access)."],
    ]],
    ["Principal header", [
      ["Test access", "Simulates one action of this principal on one target against the source policy. Nothing is sent."],
      ["Disable / Enable", "A disabled principal is refused everything, its rights are kept."],
      ["Remove principal", "Removes it and all its rights from the source."],
      ["Public keys · Remote destinations · Rights", "How many of each this principal has."],
    ]],
    ["Identity & authentication", [
      ["Public key", "A key its requests are signed with, shortened; the full key is in its tooltip. active, valid from a date, or revoked."],
      ["Add public key", "Registers another key, for example during its owner's rotation."],
      ["Revoke", "The key never verifies again, permanently. Use it for a compromised key."],
      ["Remove", "Deletes the key from the source. Disabled while a destination expects it."],
      ["Local / public principals", "Have no key: the engine authenticates them locally, or they are anonymous."],
    ]],
    ["Access constraints", [
      ["Encryption", "How its network messages travel: sealed by default for an instance, in the clear for a service or user; required or none to force it."],
      ["Rate limits", "Its request budget: rate and burst, and the chain budget of what one of its requests may set off."],
    ]],
    ["Remote instances", [
      ["Remote instance name", "The title of each destination: the instance ID of the remote world."],
      ["Intention address", "@ext_<principal>~<destination>:/root: what an intention names to reach this remote instance."],
      ["Endpoint, keys, interface", "Its HTTPS address, the keys expected from it, and the local HTTPS interface used to send."],
      ["Copy address", "Copies the intention address."],
      ["Diagnose", "Checks the connection to the destination with the client of a real send: DNS, TCP, TLS and whether a server answers. It does not send a signed message: to check keys and rights, send a real intention and read the receiver's Refusals."],
      ["Edit / Remove", "Changes the destination, or removes it; removing the only destination removes all connectivity to the principal, its keys and rights stay."],
      ["Add remote instance", "Adds a destination. Needs at least one public key."],
    ]],
    ["Rights", [
      ["Right", "verb target(s), with its exceptions, the owner it runs as and the actor it is limited to."],
      ["Add right / Remove", "Adds one right per checked action, or removes one right, in the source."],
    ]],
  ],
  secrets: [
    ["Toolbar", [
      ["Add credential", "Stores a named value and authorizes one wrapper to receive it."],
      ["Install file", "Copies a file of this computer into the private directory of one wrapper."],
      ["Credentials · Values stored · Private files", "How many credentials are declared, how many have a value, and how many private files are installed."],
    ]],
    ["Provider credentials and secrets", [
      ["Name / API key · provider", "Each credential; model API keys are named after their provider and Managed in Models."],
      ["Value stored / Value missing", "Whether a value is stored. A missing value gives the authorized wrappers nothing."],
      ["Authorized wrappers", "The wrappers that receive the value when they start."],
      ["Store value / Rotate value", "Stores a new value, replacing the previous one, which cannot be recovered."],
      ["Authorize wrapper / Revoke wrapper", "Gives or stops giving the value to one wrapper, at its next start."],
      ["Remove value", "Deletes the stored value; the authorizations stay in the policy."],
    ]],
    ["Wrapper private files", [
      ["wrapper / file", "Each installed file and the wrapper it belongs to."],
      ["Show / Remove", "Shows its content, or removes it."],
    ]],
  ],
  keys: [
    ["Message signing key", [
      ["Public signing identity", "The key in use. Installed key · not active yet means a newer policy generation is installed but the engine still uses the previous one."],
      ["Instance", "The instance ID peers know this world by."],
      ["Key identifier / Public key", "The short identifier (bk1_…) messages name, and the public key peers register."],
      ["Algorithm", "Ed25519 signature."],
      ["Policy generation", "The latest signed policy installed, and the one the running engine uses."],
      ["Retained keys", "Previous keys kept after a rotation so older messages still verify."],
      ["Key management", "Where the policy authority key is: on this machine, or held offline."],
      ["Policy authority key", "The key that signs this instance's policies."],
      ["Copy public key / Copy registration command", "Copies the key, or the brique-sec command a peer runs to register this instance."],
      ["Prepare replacement key", "Starts a rotation: creates a new key without using it yet."],
      ["Activate / Discard replacement", "Makes the prepared key the one in use, or deletes it."],
      ["Revoke retained key", "Stops a previous key from verifying; files encrypted to it may become unreadable."],
      ["Reload security", "Makes the running engine adopt the installed policy generation."],
    ]],
    ["HTTPS certificates", [
      ["Names and addresses", "What peers may use to reach this machine over HTTPS."],
      ["Valid until / SHA-256 fingerprint", "The end of validity, and the digest peers compare before trusting it."],
      ["File to give to peers", "The public certificate file; its private key stays on this machine."],
      ["Create / Replace certificate", "Makes a self-signed certificate; replacing it means every peer must trust the new one."],
      ["Copy fingerprint", "Copies the fingerprint to send to peers."],
    ]],
    ["Trusted peer certificates", [
      ["Certificate", "Each accepted certificate: its names, subject, end of validity and fingerprint."],
      ["Import peer certificate", "Choose the file, Verify shows its identity, validity and fingerprint, then trust it once it matches its operator's."],
    ]],
  ],
  policy: [
    ["Toolbar", [
      ["Open source", "Shows the path of the policy source file on this machine."],
      ["Check source", "Compiles the source and reports its errors and warnings, without applying anything."],
      ["Show diff", "Lists what the source changes compared with the policy the engine uses."],
    ]],
    ["Source and active policy", [
      ["No pending changes / Changes pending review", "Whether the source differs from the active policy."],
      ["Reviewed digest", "The fingerprint of the reviewed source; only that exact source can be applied."],
    ]],
    ["Protected capacities", [
      ["Path", "Each protected capacity or pattern; /root/mcp/client/** is protected at creation."],
      ["Protect capacity / Remove", "Adds or removes a protection in the source."],
      ["Review changes / Apply reviewed policy", "Reviews the changes, then signs and installs exactly what was reviewed."],
    ]],
  ],
  refusals: [
    ["Refusals", [
      ["Show refusals", "Lists refused requests, filtered by principal, period, reason and number of rows."],
      ["Run diagnosis", "Checks the security files, keys and policy of this instance and reports what is wrong."],
    ]],
  ],
  create: [
    ["Create instance", [
      ["Instance · Initialization · Models", "The three stages of creation."],
      ["Source", "Use the built-in Brique template or choose a local instance folder to activate in place."],
      ["Instance name / Launcher alias", "The Launcher name. A checkout with an assigned policy identity keeps that identity."],
      ["Parent directory / Existing instance folder", "Choose where to create a template copy, or choose the checkout containing root/context.json."],
      ["Steps", "Shows the current environment or wrapper during initialization, then any setup warnings."],
      ["Create instance / Cancel", "Starts the initialization, or leaves without creating anything. A creation that fails or is cut short leaves nothing behind: the name can be used again."],
      ["Open Web UI", "Opens the newly published interface and starts the instance on demand."],
      ["Open Overview / Open Models", "Inspect the new instance or set up its model providers."],
    ]],
  ],
  add: [
    ["Add existing", [
      ["Root folder", "The root/ folder of the existing instance."],
      ["Alias", "The name the Launcher shows."],
      ["Start automatically with Launcher", "Starts it whenever the Launcher starts."],
      ["Register instance / Cancel", "Registers it, or leaves without registering."],
    ]],
  ],
  deployment: [
    ["Toolbar", [
      ["Check destination", "Connects over SSH and checks the account (UID 10001, Docker), the containerd image store, Docker Compose, the platform, and that the deployment directory is new under a writable parent. Nothing is installed."],
      ["Deploy", "Shown once the destination is checked. It copies the instance, builds its image on the server and starts it; the line at the bottom follows each step until Deployment ready."],
      ["Open remote", "Shown once deployed: opens the remote instance in the Remote list."],
    ]],
    ["Source", [
      ["Name and folder", "The local instance copied: its world, its models and its security rules. Its private keys are not copied: the server creates its own."],
    ]],
    ["Destination", [
      ["SSH host", "A host of your SSH configuration, or user@hostname. Your SSH keys and known hosts are used."],
      ["Remote instance name", "The name of the deployed instance: lower-case letters, digits, hyphens or underscores. It becomes its instance ID."],
      ["Deployment directory", "Where the instance lives on the server, as an absolute path. Empty means ~/brique/<remote instance name> of the SSH account. It must not exist yet."],
      ["Serve the Web UI at · Server IPv4", "Shown when the local Web UI is published (otherwise a note says to publish it in Overview): the HTTPS origin (port 443) and the server IPv4 that listens. With it the server instance is both a public page at / (what visitors may do is what the policy grants public.web) reachable by other instances at <origin>/brique/msg. A DNS name gets a Let's Encrypt certificate peers trust as is; an IP gets Caddy's internal CA and must be a LAN, VPN or loopback address, listened on by the same kind of address."],
      ["Build the image", "On the server (the default of the instance's deploy/images.json unless it says otherwise) compiles there. On this computer builds with this computer's Docker, then sends the image over SSH (about 200 MB): for a server without Internet access or too small to compile. Offered once the destination is checked and only when this computer's Docker answers; another architecture than the server's goes through emulation, much slower."],
    ]],
    ["Destination checks", [
      ["SSH access · Deployment directory · Docker platform · Docker Compose", "What Check destination found. Change a field and the checks must be run again."],
    ]],
    ["The deploy/ definition", [
      ["What is built", "The instance's deploy/ folder decides it: Dockerfile.builder (the tools that compile the Wrappers), Dockerfile (the runtime image) and images.json (the base images, pinned by digest). A new instance receives the template's."],
      ["When the build fails", "A Wrapper that needs another language or a system library: add it to deploy/Dockerfile.builder (and to deploy/Dockerfile if it is needed at run time), then deploy again."],
      ["Images built by a CI", "Building once, pushing to a registry and deploying by digest is done with brique-launcher deployment commands, not here."],
    ]],
  ],
  remoteAdd: [
    ["Add remote deployment", [
      ["SSH host", "The host of an instance that was deployed earlier."],
      ["Deployment directory", "The folder it was deployed to."],
      ["Add remote", "Connects over SSH, finds the deployment there and adds it to the Remote list."],
    ]],
  ],
  remote: [
    ["Header", [
      ["Name · host · state", "The remote instance, the machine it runs on and its state as last read over SSH."],
      ["Overview / Models / BriqueSec", "Run the remote instance, choose its models and API keys (its engine must run), or administer its security."],
    ]],
    ["Runtime", [
      ["Directory", "Where it is installed on the server."],
      ["Refresh", "Reads its state again over SSH."],
      ["Start / Stop / Restart", "Acts on the remote engine; Stop asks for confirmation."],
      ["View logs", "Shows its latest logs."],
      ["Back up", "Stops it, copies its world, machine state and selections cold into backups/ on the server, and starts it again. Restoring is done on the server (./admin backup restore). After a backup, an update or a pull, the server keeps the 5 newest backups, the active and the previous image and the 3 newest Web UI publications (\"retention\" in its deployment.json)."],
      ["Publish Web UI", "Shown when it serves a Web UI: sends the current Web UI publication of the local instance it was deployed from and selects it there."],
      ["Forget", "Takes it out of the Remote list. It stays installed and running on the server; Add remote registers it again."],
      ["Remove from server", "Stops and removes its containers and its Docker network, and deletes its deployment directory, with its world, keys and data and its backups, then forgets it. It offers to keep the backups, moved beside the directory on the server (<directory>-backups-<date>), and asks you to type its name. Its images stay in the server's Docker."],
      ["Update", "Moves it to this Launcher's Brique version: a new image built on the server from its deploy/ definition, this Launcher's runtime and the Wrappers of the installed image, unchanged (nothing is compiled), then a backup, a switch and a start; the previous image comes back by itself, with its scripts and proxy configuration, if the new one does not become ready. Its identity, policy, secrets and data stay."],
      ["Open Web UI", "Opens its Web UI, when it was exposed at deployment."],
    ]],
    ["Git", [
      ["Branch and repository", "A deployment of an instance that is a Git repository with an origin is versioned on its own branch, instance/<remote instance name>, of that repository."],
      ["Server checkout", "The commit the server runs and how many files changed there since."],
      ["Connect Git", "Gives the server write access once: for an HTTPS repository, the account name and a token scoped to it (written on the server, never shown again); for an SSH one, a deploy key made on the server, whose public key you add with write access to the repository. The first SSH connection shows the Git host's key fingerprints: Trust this host key records them, and a later change is refused."],
      ["Publish branch", "Creates the branch on the repository, or pushes the server's commit to it."],
      ["Pull", "Brings the server to the branch: checks the new version against the installed contracts, backs up, stops, advances and starts again; returns to the previous state if it fails. To deliver from your computer, merge into the branch and push it, then Pull."],
      ["Push", "Stops the instance, commits what changed on the server with your message, starts it again and pushes the branch. Only the instance source goes: root/ (without code, build, data, trace or secret-like files) and the access source security/access.json, which holds no key or secret; the machine keys and secrets never leave the server."],
    ]],
    ["Reach this instance", [
      ["When it is shown", "For a remote instance deployed with an HTTPS origin: it is reachable by other instances."],
      ["Instance name", "The audience other instances address: the remote instance name of a destination."],
      ["Endpoint", "<origin>/brique/msg, the HTTPS endpoint of a destination."],
      ["Public signing key / Registration command", "What another instance registers: Add principal of kind instance with this key, or the brique-sec command."],
      ["Copy", "Copies the value, to send to the operator of the other instance."],
    ]],
    ["BriqueSec", [
      ["Same screens as a local instance", "Principals, Secrets & files, Instance keys, Policy and Refusals act on the remote instance over SSH."],
      ["Also remote", "Diagnose runs from the server. Prepare replacement key, Activate replacement and Revoke retained key rotate the deployment's signing key there; activating it stops the instance, records the new key in deployment.json and in this Launcher, and starts it again."],
      ["Not available remotely", "Opening the source file in an editor, Reload security, and the Models connection named next to a secret: use the deployment's own administration on the server, or Models of the remote instance."],
    ]],
  ],
  extension: [
    ["Browser extension", [
      ["Browsers", "Chrome, Brave and Firefox, as found on this computer. Each has its own extension and its own association."],
      ["Why this extension", "A web page cannot reach your computer and holds no key. The extension relays the page's requests to your instances; the page never sees a key."],
      ["Local instances", "The instances this browser may reach. Only instances that run from a runtime package can be associated."],
      ["Signing identity", "One per extension: the instance whose key signs every request this browser sends to another instance. It must be running when a page uses the extension."],
      ["Associate / Update", "Prepares the extension folder for this browser and registers the extension with Brique. Untick every instance to stop using the extension."],
      ["Copy path", "Copies the folder to load in the browser. It is the only thing to copy: nothing has to be pasted back into the Launcher."],
      ["Open extensions page", "Opens the page of the browser where the folder is loaded (Load unpacked; in Firefox, Load Temporary Add-on)."],
    ]],
  ],
  settings: [
    ["Connection diagnosis", [
      ["Peer address", "A host and port, such as peer.example.org:8443."],
      ["Diagnose", "Checks DNS, the connection, the TLS certificate and the HTTP answer, step by step. It verifies no Brique identity, key or right."],
    ]],
    ["Appearance", [
      ["Theme", "Follow the system, Dark or Light. Kept in this browser."],
    ]],
  ],
};

const tone = (text, kind = "info") => ({ text, kind });
const term = (...names) => names.map((name) => TERMS[name]);

function overview(ctx) {
  const i = ctx.instance, now = [];
  if (!ctx.supervisorUp) now.push(tone("The supervisor is not reachable: the Launcher cannot start or stop anything until it is back.", "alert"));
  if (i.running && !i.owned) now.push(tone("The engine was started outside the Launcher. Stop it where it was started to control it from here."));
  else if (i.state === "failed") now.push(tone(`The engine failed${i.error ? `: ${i.error}` : ""}. Open Logs to see why, then Start again.`, "alert"));
  else if (!i.running && !i.busy) now.push(tone("The engine is stopped. Start it to use the Web UI, VS Code and the MCP profiles."));
  if (i.busy) now.push(tone("The engine is changing state; the controls come back when it is done."));
  if (i.publishing) now.push(tone("A publication is in progress. It stops and restarts the instance when needed."));
  else if (i.publication === "none") now.push(tone("The Web UI is not published yet: Publish builds its pages before it can be opened.", "alert"));
  else if (i.publication === "obsolete") now.push(tone("Interfaces changed since the last publication: Republish to see them in the Web UI.", "alert"));
  if (!i.extension) now.push(tone("No browser extension is associated with this instance: Web UI stays greyed out until you associate one in Browser extension.", "alert"));
  if (i.workspaceFailed) now.push(tone("Brique Editor could not be opened. The message under the controls shows which step failed.", "alert"));
  if (i.running && ctx.mcp?.some((p) => p.name === "architect" && p.state === "running")) now.push(tone("The Architect profile is running: any connected agent has every right on this instance.", "alert"));
  return {
    title: "Overview",
    summary: "Start the instance, open its Web UI or Brique Editor, and manage its MCP profiles.",
    now,
    steps: [
      ["Open the instance", ["Web UI opens the published interface in your browser and starts the engine if needed.", "Editor in VS Code opens the instance workspace with MCP Architect.", "Editor standalone opens Brique Editor in its own window."]],
      ["Control the engine", ["Start, Stop and Restart act on this instance only.", "Logs shows the latest engine output; Start automatically starts it with the Launcher."]],
      ["Connect an agent through MCP", ["Enable a profile, then Copy URL or Copy config into your MCP client.", "Prefer Reader; enable Architect only for an agent you trust."]],
    ],
    reference: REFERENCE.overview,
    terms: term("publication", "mcpReader", "mcpArchitect", "supervisor"),
    links: [link.instance, link.mcp],
  };
}

function models(ctx) {
  const m = ctx.models, now = [];
  if (!m?.loaded) now.push(tone(m?.error ? `The configuration could not be read: ${m.error}` : "Reading the model configuration…", m?.error ? "alert" : "info"));
  else {
    if (!m.providers.length) now.push(tone("No provider yet: Add provider, choose one from the catalog or type your own identifier.", "alert"));
    for (const p of m.providers) {
      if (!p.connection) now.push(tone(`${p.name}: no connection yet. Configure connection, then set its protocol and base URL (the documentation link gives it).`, "alert"));
      else if (p.keyState === "missing") now.push(tone(`${p.name}: no API key. Set API key; it is stored by BriqueSec for every LLM wrapper.`, "alert"));
      else if (p.keyState === "unauthorized") now.push(tone(`${p.name}: the key is stored but not authorized for every LLM wrapper. Set it again, or review and apply the pending security changes.`, "alert"));
      if (p.connection && !p.levels) now.push(tone(`${p.name}: no model chosen for Fast, Standard or Deep.`));
    }
    if (m.providers.length && !m.defaultOk) now.push(tone("The default provider and level have no model: choose one in Default routing, or a model for that level.", "alert"));
    if (m.conflict) now.push(tone("The configuration changed elsewhere since you opened it. Your edits are kept; Reload saved shows the stored one.", "alert"));
    else if (m.dirty) now.push(tone("You have unsaved changes: Save configuration, or Cancel changes."));
    else if (m.pending) now.push(tone("Saved but not loaded: Restart LLM wrappers so inference uses the new configuration.", "alert"));
    if (m.providers.length && !ctx.instance.running) now.push(tone("The engine is stopped: Test connection and Restart LLM wrappers need it running."));
  }
  return {
    title: "Models",
    summary: "Choose which models this instance uses for inference, and give the API keys they need.",
    now,
    steps: [
      ["Add a provider", ["Add provider, then pick it from the models.dev catalog, or type your own identifier for a private endpoint.", "Check its connection: protocol, base URL and whether it needs a key."]],
      ["Set its API key", ["Set API key stores it in BriqueSec (the machine's protected directory, readable by your account only) and authorizes every LLM wrapper.", "If other security changes are pending, review them and Apply permissions."]],
      ["Route the levels", ["Pick a model for Fast, Standard and Deep; the card shows its context, prices and capabilities.", "Choose a reasoning effort when the model supports it."]],
      ["Apply", ["Save configuration, then Restart LLM wrappers.", "Test connection makes one real, billed inference call with the first configured level."]],
    ],
    reference: REFERENCE.models,
    terms: term("level", "effort", "connection", "wrappers"),
    links: [link.modelsDev, link.wrapperSecrets],
  };
}

const EDITOR_HELP = {
  "principal-add": ["Add principal", ["Name: how rights and destinations refer to it; a local principal is named local.<wrapper>.", "Type: instance for another Brique world; service or user for any other key holder; local for an internal component (no key); public for anonymous web access (no key).", "Public signing key: required for instance, service and user; the owner reads it in their Message signing key."]],
  "key-add": ["Add public key", ["Public signing key: the key the owner gives you.", "Valid from (optional): the date the key starts to verify, for a planned rotation; empty means now."]],
  "right-add": ["Add right", ["Actions: check one or more verbs (call, read, write, create, define, control); see Verbs below. Use checks call, read, write and create; All checks every verb. One right is recorded per action, each removable on its own; if one is refused, the ones before it stay in the source.", "Target(s): one or more paths separated by commas; /ctx/** covers a whole Context and its sub-Contexts, /ctx/capacity/name one capacity. A whole Context in one go: /ctx/** with Use or All.", "Actor (optional): the right applies only to requests that name that actor.", "Exceptions (optional): paths removed from the target.", "Run as owner (optional, call only): the capacity runs with the rights of that local principal instead of the caller's. Grant it sparingly."]],
  "test-access": ["Test access", ["Action and Target: what to simulate. Actor (optional): as if the request named that actor.", "The answer is the decision of the current source policy. Nothing is sent and nothing changes."]],
  encryption: ["Encryption", ["default: messages of an instance are sealed, those of a service or user travel in the clear.", "required: sealed whatever the kind; none: in the clear, for a peer that cannot seal."]],
  limits: ["Rate limits", ["Mode default: 20 requests per second with a burst of 40 over the network, and 256 derived calls 16 deep per request.", "Mode rate: Requests/s is the sustained rate, Burst the short excess allowed above it (twice the rate when empty).", "Mode chain: Requests/s or calls is the number of calls one admitted request may set off, Chain depth how deep they may nest.", "Mode unlimited: no budget at all; use it only for a trusted peer."]],
  "credential-add": ["Add credential", ["Credential name: how wrappers declare it (run.secrets in their context.json).", "Secret value: stored in the machine's protected directory, readable by your account only, never shown again.", "Wrapper: the wrapper authorized to receive it at its start.", "Model API keys belong in Models instead."]],
  "secret-value": ["Store value", ["New value: replaces the stored one, which cannot be recovered. Authorized wrappers receive it at their next start."]],
  "secret-allow": ["Authorize wrapper", ["Wrapper: its name (wrapper_name in its context.json). It receives the value at its next start."]],
  "secret-deny": ["Revoke wrapper", ["Wrapper: it stops receiving the value at its next start."]],
  "file-install": ["Install file", ["Wrapper: the wrapper that will read it.", "Private file name: the name it has in the wrapper's private directory.", "Source path on this machine: the JSON file to copy."]],
  "protect-add": ["Protect capacity", ["Capacity target: a capacity path such as /root/x/capacity/name, or a subtree /root/x/**. It then needs an explicit right even for local callers."]],
  "tls-create": ["HTTPS certificate", ["Hosts and addresses: every name and IP peers use to reach this machine, separated by commas.", "Listening address (optional): where the HTTPS interface listens, such as 0.0.0.0:8443.", "Validity in days (optional): 365 when empty.", "Replace the existing certificate: required to overwrite one; every peer must then trust the new one."]],
  "tls-import": ["Import peer certificate", ["Public certificate: the file the remote operator sent (.pem, .crt or .cer), never one with a private key.", "Verify certificate shows its subject, names, validity and SHA-256 fingerprint; compare the fingerprint with theirs by another channel, then trust it."]],
  "destination-add": ["Add remote instance", ["Destination name: the name intentions use after ~ in @ext_<principal>~<name>.", "HTTPS endpoint: where the remote instance listens, usually ending in /brique.", "Remote instance name: its instance ID, as it appears in its Message signing key.", "Public keys: the keys of this principal expected for that destination (several can be selected).", "Local HTTPS interface (advanced): the interface of this instance that sends, outerCtx by default."]],
  "destination-edit": ["Edit remote instance", ["Same fields as Add remote instance.", "Renaming changes the address intentions use: update the intentions that name the old one.", "An unnamed destination from an older version needs a name to be addressed."]],
  refusals: ["Show refusals", ["Principal (optional): only its refusals.", "Period: the last hour, 24 hours or 7 days.", "Reason (optional): a refusal code, such as chain_budget.", "Maximum rows: how many to show.", "A refusal can be the intended result of the policy: compare with the rights before changing them."]],
};

function security(ctx) {
  const s = ctx.security || {}, tab = ctx.secTab, now = [];
  if (s.error) now.push(tone(s.error, "alert"));
  if (s.source === "pending") now.push(tone("The source has changes that are not active yet: Review changes, then Apply reviewed policy, to sign and install them.", "alert"));
  if (s.reviewed) now.push(tone("A review is ready: Apply reviewed policy installs exactly what you reviewed."));
  const editor = ctx.editor && EDITOR_HELP[ctx.editor];
  const common = { now, editor: editor ? { title: editor[0], items: editor[1] } : null };
  if (tab === "Principals") {
    const p = s.principal;
    if (p?.keyed && !p.keys) now.push(tone(`${p.id} has no public key: its requests cannot be authenticated yet.`, "alert"));
    if (p?.kind === "instance" && p.keys && !p.destinations) now.push(tone(`${p.id} has no remote destination: this instance cannot send to it yet.`));
    if (p && !p.rights) now.push(tone(`${p.id} has no right: every request from it is refused.`));
    if (p?.unnamed) now.push(tone("A destination has no name: Edit it to give the remote instance name, so intentions can address it.", "alert"));
    return { ...common, title: "Principals", summary: "Who may do what on this instance, and where it sends to other instances.",
      steps: [
        ["Connect another instance", ["Add principal of type instance with the public key its operator gives you.", "Add remote instance: its destination name, HTTPS endpoint and instance name.", "Add right for what it may do here, then Review changes and Apply reviewed policy. Do the same on the other side."]],
        ["Check a decision", ["Test access simulates one action against the source policy.", "Refusals shows what was actually refused."]],
        ["Limit a principal", ["Rate limits sets its request rate and burst, or the chain budget of what one of its requests may set off.", "A refused request over budget appears in Refusals; unlimited removes every budget."]],
      ],
      reference: REFERENCE.principals, verbs: VERBS, terms: term("principal", "right", "actor", "destination", "address", "audience", "key", "limits", "encryption"),
      links: [link.concepts, link.actors, link.limits, link.encryption, link.send, link.recipes] };
  }
  if (tab === "Secrets & files") {
    if (s.missingValues) now.push(tone(`${s.missingValues} credential(s) have no stored value: the wrappers that need them get nothing.`, "alert"));
    return { ...common, title: "Secrets & files", summary: "Values and files kept in the machine's protected directory (readable by your account only, outside the instance) and given only to the wrappers authorized for them.",
      steps: [
        ["Give a credential to a wrapper", ["Add credential with its value and the wrapper, or Store value then Authorize wrapper.", "Restart the wrapper so it receives the value."]],
        ["Install a private file", ["Install file copies it into one wrapper's private directory."]],
        ["Model API keys", ["They are set in Models and shown here as Managed in Models."]],
      ],
      reference: REFERENCE.secrets, terms: term("secret", "wrapperFile"), links: [link.secrets, link.wrapperSecrets, link.wrapperFiles] };
  }
  if (tab === "Instance keys") {
    if (s.keyWaiting) now.push(tone("A new policy generation is installed but the engine still uses the previous one: Reload security, or restart the engine.", "alert"));
    if (s.keyPrepared) now.push(tone("A replacement signing key is prepared: give its public key to your peers before you activate it."));
    if (s.tlsExpired) now.push(tone("A trusted peer certificate is outside its validity period: ask its operator for the new one.", "alert"));
    return { ...common, title: "Instance keys", summary: "The identity of this instance and the HTTPS certificates its connections use.",
      steps: [
        ["Be recognized by a peer", ["Copy registration command and send it to the peer's operator, or Copy public key."]],
        ["Rotate the signing key", ["Prepare replacement key, give its public key to peers, then Activate replacement.", "The previous key is retained to verify older messages until you revoke it.", "On a remote instance, Activate replacement stops it, activates the key, records it in deployment.json and in this Launcher, then starts it again. If that stopped before the key was recorded, Finish key activation does it. If the key was rotated from another computer, Forget the instance and add it again."]],
        ["Expose the instance over HTTPS", ["Create certificate with the names and addresses peers use; give them its file and fingerprint.", "Import peer certificate for each remote instance that uses its own certificate."]],
      ],
      reference: REFERENCE.keys, terms: term("signing", "authority", "generation", "tls", "trusted", "fingerprint"), links: [link.generations, link.rotation, link.https] };
  }
  if (tab === "Policy") {
    return { ...common, title: "Policy", summary: "The policy source you edit and the signed policy the engine applies.",
      steps: [
        ["Apply your changes", ["Show diff compares the source with the installed policy.", "Review changes shows the changes and their digest, then Apply reviewed policy installs exactly them."]],
        ["Protect a capacity", ["Protect capacity requires an explicit right to run it, even locally."]],
      ],
      reference: REFERENCE.policy, terms: term("source", "protected", "generation"), links: [link.generations, link.protected] };
  }
  return { ...common, title: "Refusals", summary: "What the policy refused, and a diagnosis of the security setup.",
    steps: [["Understand a refusal", ["Show refusals with the principal and period; the reason says which check refused.", "Run diagnosis checks the security files and keys of this instance."]]],
    reference: REFERENCE.refusals, terms: term("principal", "right", "actor"), links: [link.concepts] };
}

function home(ctx) {
  return { title: "Instances", summary: "Each instance is a Brique world on this computer. Select one to run it, configure its models and its security.",
    now: ctx.instanceCount ? [] : [tone("No instance yet: Create instance initializes a new world, Add existing registers one you already have.")],
    steps: [["Start", ["Create instance initializes a world from the Brique template or an existing folder you want to activate.", "Add existing connects the Launcher to an instance whose setup is already complete."]]],
    reference: REFERENCE.sidebar, terms: term("supervisor"), links: [link.guide, link.instance] };
}

function create(ctx) {
  const c = ctx.creation || {}, now = [];
  if (c.unavailable) now.push(tone(`Creation is unavailable: ${c.unavailable}`, "alert"));
  if (c.phase === 2) now.push(c.warnings
    ? tone("The instance is registered. Check the setup warnings for the affected wrappers and environments.", "alert")
    : tone("The instance is ready. Open Models to add a provider and its key before using inference."));
  return { title: "Create instance", summary: "Initialize a world from the Brique template or activate an existing local checkout.", now,
    steps: [
      ["Setup", ["Copies the built-in template when selected. The Existing folder source uses the files already present.", "Initializes local security, prepares declared environments, builds compiled wrappers and publishes the local Web UI when the instance provides one.", "Registers the instance and reports any setup errors. Use Publish in the overview to retry a Web publication."]],
      ["What it does not do", ["No model provider or API key is set: add them in Models.", "No HTTPS certificate: create one in BriqueSec when the world is exposed."]],
    ],
    reference: REFERENCE.create, terms: term("signing", "protected"), links: [link.instance] };
}

function add() {
  return { title: "Add existing", summary: "Register a world that already exists on this computer, without copying or changing it.", now: [],
    steps: [["Register", ["Root folder: the instance's root/ folder.", "Alias: the name shown in the Launcher.", "Its keys, models and security stay as they are."]]],
    reference: REFERENCE.add, terms: [], links: [link.instance] };
}

function settings() {
  return { title: "Settings", summary: "Connection diagnosis and the appearance of the Launcher.", now: [],
    steps: [
      ["Diagnose a peer", ["Diagnose checks DNS, the connection, the TLS certificate and the HTTP answer. It verifies no Brique identity, key or right."]],
    ],
    reference: REFERENCE.settings, terms: [], links: [link.guide] };
}

function extension() {
  return { title: "Browser extension", summary: "Use your Brique instances from web pages, yours or other people's.", now: [],
    steps: [
      ["Associate", ["Choose the browser, tick the local instances it may reach, choose the signing identity, then Associate."]],
      ["Install once", ["Copy path, open the extensions page, turn on Developer mode, Load unpacked and choose the copied folder.", "In Firefox: about:debugging, This Firefox, Load Temporary Add-on, then the folder's manifest.json; load it again after each restart of Firefox."]],
      ["Keep it current", ["After an Update here, reload the extension in the browser.", "Untick every instance to stop using it, then remove it from the browser."]],
    ],
    reference: REFERENCE.extension, terms: [], links: [link.guide] };
}

function deployment(ctx) {
  const d = ctx.deployment || {}, now = [];
  if (d.error) now.push(tone(d.error, "alert"));
  if (d.running) now.push(tone(`Deploying · ${d.step}. Keep the Launcher open until Deployment ready; the first build takes a few minutes.`));
  else if (d.remote) now.push(tone("Deployed. Open remote to run it, then set its model keys and peers in its BriqueSec."));
  else if (!d.checked) now.push(tone("Enter the SSH host and the remote instance name, then Check destination."));
  else now.push(tone("Destination checked: Deploy."));
  return { title: "Deployment", summary: "Install a copy of this instance on your own server over SSH. Everything it builds comes from the instance's deploy/ definition; the form only names the destination.", now,
    steps: [
      ["Deploy", ["Enter the SSH host and the remote instance name, then Check destination.", "Deploy copies the instance, builds its image on the server from deploy/ and starts it."]],
      ["After deployment", ["Open remote, check it runs, then add its model keys and peers in its BriqueSec.", "The remote instance has its own signing key: peers register it, not the local one."]],
      ["Change what is built", ["Edit the instance's deploy/ folder: images.json for the base images, Dockerfile.builder for the build tools, Dockerfile for the runtime image.", "Deploy again. The server reuses its build image while deploy/ does not change; the Wrappers are compiled again."]],
    ],
    reference: REFERENCE.deployment, terms: [], links: [["Deploy from Brique Launcher", REPO + "engine/README.md#deploy-from-brique-launcher"]] };
}

function remoteAdd() {
  return { title: "Add remote", summary: "Administer from here an instance that was deployed on another machine.", now: [],
    steps: [["Register", ["Enter the SSH host and the deployment directory, then Add remote.", "Your SSH configuration and keys are used."]]],
    reference: REFERENCE.remoteAdd, terms: [], links: [["Deployment qualification", REPO + "deploy/qualification.md"]] };
}

function remote(ctx) {
  const r = ctx.remote || {}, now = [];
  if (r.error) now.push(tone(r.error, "alert"));
  if (ctx.tab !== "BriqueSec") {
    if (!r.state) now.push(tone("The state is read over SSH: Refresh to read it."));
    else if (r.state === "stopped") now.push(tone("The remote engine is stopped: Start it."));
  }
  if (ctx.tab === "Models") {
    const help = models(ctx);
    help.summary = "The models of the remote instance, set over SSH through the launcher in its container; its engine must run. " + help.summary;
    help.now.unshift(...now);
    return help;
  }
  if (ctx.tab === "BriqueSec") {
    const help = security(ctx);
    help.summary = "The security of the remote instance, administered over SSH. " + help.summary;
    help.reference = [...(help.reference || []), ...REFERENCE.remote.slice(2)];
    help.now.unshift(...now);
    return help;
  }
  return { title: "Remote instance", summary: "An instance deployed on another machine, run and administered over SSH.", now,
    steps: [["Run it", ["Refresh reads its state; Start, Stop and Restart act on it.", "View logs shows what it wrote."]], ["Secure it", ["BriqueSec sets its principals, secrets and keys like a local instance, over SSH."]],
      ["Connect it to other instances", ["Send what Reach this instance shows to the operator of another instance, who adds it as a principal of kind instance with a remote destination.", "Register that instance here too, in this instance's BriqueSec, so messages go both ways."]]],
    reference: REFERENCE.remote, terms: term("supervisor"), links: [link.recipes] };
}

export function helpFor(ctx) {
  if (ctx.view === "remote") return remote(ctx);
  if (ctx.view === "remoteAdd") return remoteAdd(ctx);
  if (ctx.view === "instance" && ctx.instance) {
    if (ctx.tab === "Models") return models(ctx);
    if (ctx.tab === "BriqueSec") return security(ctx);
    if (ctx.tab === "Deployment") return deployment(ctx);
    return overview(ctx);
  }
  return ({ create, add, settings, extension, remote, remoteAdd }[ctx.view] || home)(ctx);
}

const escape = (value) => String(value ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

export function renderHelp(help) {
  const list = (items) => `<ul>${items.map((item) => `<li>${escape(item)}</li>`).join("")}</ul>`;
  return `<p class="help-summary">${escape(help.summary)}</p>` +
    (help.now.length ? `<section class="help-now" aria-label="Now"><h3>Now</h3>${help.now.map((n) => `<p class="help-note ${n.kind}">${escape(n.text)}</p>`).join("")}</section>` : "") +
    (help.editor ? `<section><h3>${escape(help.editor.title)}</h3>${list(help.editor.items)}</section>` : "") +
    `<section><h3>How to</h3>${help.steps.map(([title, items]) => `<details><summary>${escape(title)}</summary>${list(items)}</details>`).join("")}</section>` +
    (help.reference ? `<section><h3>On this screen</h3>${help.reference.map(([area, items]) => `<details><summary>${escape(area)}</summary><dl class="help-terms">${items.map(([name, text]) => `<dt>${escape(name)}</dt><dd>${escape(text)}</dd>`).join("")}</dl></details>`).join("")}</section>` : "") +
    (help.verbs ? `<section><h3>Verbs</h3><dl class="help-terms">${help.verbs.map(([verb, text]) => `<dt><code>${escape(verb)}</code></dt><dd>${escape(text)}</dd>`).join("")}</dl></section>` : "") +
    (help.terms.length ? `<section><h3>Terms</h3><dl class="help-terms">${help.terms.map(([name, text]) => `<dt>${escape(name)}</dt><dd>${escape(text)}</dd>`).join("")}</dl></section>` : "") +
    (help.links.length ? `<section><h3>Learn more</h3><ul class="help-links">${help.links.map(([text, url]) => `<li><a href="${escape(url)}" target="_blank" rel="noopener">${escape(text)}</a></li>`).join("")}</ul></section>` : "");
}
