// Brique Launcher page. The interface reproduces design/visual launcher/index.html: a persistent list of
// instances, an instance with Overview, Models, BriqueSec and Deployment tabs, Settings, creation and
// registration. Every operation is a real call to the Launcher; nothing is simulated.

import { BUSY, STATE_LABELS, api, instancePath } from "./core.js";
import { followsDeployment, stepElapsed } from "./deployment_job.js";
import { remoteOperationKind } from "./remote_operation.js";
import { remoteActivity } from "./remote_activity.js";
import { askText } from "./ask_text.js";
import { GRANT_PRESETS, VERBS, addRights, chosenVerbs } from "./grant_verbs.js";
import { helpFor, renderHelp } from "./help.js";

// ---- State

const state = { view: "home", selected: null, tab: "Overview", stopped: false, starting: false };
let listing = { instances: [], remotes: [], create: {}, supervisor_up: false, publish_tools: {} };
const ui = new Map();            // alias -> per-instance view state (feedback, logs, models, security, deployment)
const per = (alias) => { if (!ui.has(alias)) ui.set(alias, {}); return ui.get(alias); };
const current = () => listing.instances.find((item) => item.alias === state.selected);
// The instance whose Models or BriqueSec the page shows: a local one, or the remote one selected under Remote.
const viewed = () => current() || (state.view === "remote" ? remoteSecurityInstance() : undefined);
const remotePath = (id, operation) => `/api/remotes/${encodeURIComponent(id)}/${operation}`;
const remoteItem = (id = state.selected) => listing.remotes.find((item) => item.id === id);
const securityPathFor = (id, operation) => remoteItem(id) ? remotePath(id, "security/" + operation) : instancePath(id, "security/" + operation);
// Models of a local instance, or of a remote one through its container's launcher (engine/README.md).
const modelsPathFor = (id, operation = "") => remoteItem(id) ? remotePath(id, "models" + (operation ? "/" + operation : "")) : instancePath(id, "models" + (operation ? "/" + operation : ""));

const icon = (name, size = 18) => `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><use href="#${name}"/></svg>`;
const esc = (value) => String(value ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const action = (text, id, glyph, disabled = false, primary = false, extra = "") => `<button class="btn ${primary ? "primary" : ""}" data-operation="${esc(id)}" ${disabled ? "disabled" : ""} ${extra}>${glyph ? icon(glyph) : ""}${esc(text)}</button>`;
const opts = (items, value) => items.map(([id, text]) => `<option value="${esc(id)}" ${id === value ? "selected" : ""}>${esc(text)}</option>`).join("");
const label = (instance) => STATE_LABELS[instance.state] || instance.state;
const running = (instance) => instance.state === "ready";

async function copy(text, alias) {
  try { await navigator.clipboard.writeText(text); feedback(alias, "Copied."); }
  catch { feedback(alias, "Copy failed. Select and copy the text manually.", true); }
}
function feedback(alias, text, error = false) {
  if (alias) Object.assign(per(alias), { feedback: text, feedbackError: error });
  render();
}

// ---- Navigation column

function instanceRow(item) {
  const selected = state.view === "instance" && state.selected === item.alias;
  return `<button class="instance-row ${selected ? "selected" : ""}" data-instance="${esc(item.alias)}" aria-current="${selected}"><span class="instance-info"><span class="instance-name">${esc(item.alias)}</span><span class="instance-status"><span class="dot ${running(item) ? "running" : ""}"></span>${esc(label(item))}${running(item) && !item.owned ? " · external" : ""}${item.runtime_update ? " · runtime update" : ""}</span></span><span class="chevron">${icon("chevron", 16)}</span></button>`;
}

function renderNavigation() {
  const local = listing.instances;
  const html = `<section class="instance-group"><div class="group-header">Local<span class="count">${local.length}</span></div>${local.map(instanceRow).join("")}</section>` +
    `<section class="instance-group"><div class="group-header">Remote<span class="count">${listing.remotes.length}</span></div>
      ${listing.remotes.map(remoteRow).join("")}
      <button class="btn" data-action="remoteAdd">${icon("plus", 16)}Add remote</button></section>`;
  const list = document.getElementById("instance-list");
  if (list.dataset.html !== html) { list.innerHTML = html; list.dataset.html = html; }
  const status = document.getElementById("supervisor-status");
  const up = listing.supervisor_up && !state.stopped;
  status.classList.toggle("stopped", !up);
  status.innerHTML = `<span class="dot ${up ? "running" : ""}"></span>Supervisor ${state.stopped ? "shutting down" : up ? "running" : "unavailable"}`;
  // The page cannot start a stopped supervisor: only the desktop application can, so it offers Start there.
  const toggle = document.getElementById("supervisor-toggle");
  const start = !up && !!window.briqueDesktop;
  toggle.hidden = !up && !start;
  toggle.disabled = state.starting;
  const label = start ? (state.starting ? "Starting supervisor…" : "Start supervisor") : "Stop supervisor";
  if (toggle.dataset.label !== label) {
    toggle.dataset.label = label;
    toggle.innerHTML = `<svg width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.7"><use href="#${start ? "play" : "stop"}"/></svg>${label}`;
  }
}

// ---- Overview (A4, D1, D2)

const PUBLISH_STEPS = { preparation: "preparation", build: "building the pages", stop: "stopping the instance", runtime: "runtime package", associate: "association", start: "restart" };
const MCP_NAMES = { reader: "Reader", architect: "Architect" };
const mcp = new Map();           // alias -> { states, at, error }

function facts(i) {
  const up = listing.supervisor_up, ready = running(i), workspace = i.workspace || {};
  const opening = workspace.state === "running", publishing = i.publishing?.state === "running";
  const busy = BUSY.has(i.state), foreign = ready && !i.owned;
  return { up, ready, workspace, opening, publishing, busy, foreign, blocked: !up || busy || foreign || opening || publishing };
}

function publication(i) {
  const job = i.publishing || {};
  if (job.state === "running") return { text: "Publishing · " + (PUBLISH_STEPS[job.step] || job.step) + "…", kind: "busy" };
  if (job.state === "failed") return { text: "Publication failed", kind: "alert", detail: job.message };
  if (i.publication === "none") return { text: "Not published", kind: "alert", detail: "To do: publish the Web UI to open this world in a browser." };
  if (i.publication === "obsolete") return { text: "Update available", kind: "alert", detail: "To do: interfaces changed since the last publication; republish to apply them." };
  return { text: "Up to date", kind: "on" };
}

function instanceAliasControls(i, f, s) {
  if (i.prepared) return "";
  const reason = !f.up ? "The Launcher supervisor is unavailable."
    : f.opening || f.publishing || f.busy ? "Wait for the current operation to finish."
      : i.owned && f.ready ? "Stop the instance to change its alias or remove it." : "";
  const disabled = s.aliasBusy || Boolean(reason);
  return s.aliasEditing
    ? `<form id="instance-alias-form" class="instance-alias-controls"><label for="instance-alias">New alias</label><input id="instance-alias" name="alias" maxlength="64" required value="${esc(s.aliasDraft)}" ${s.aliasBusy ? "disabled" : ""}><div class="action-row"><button type="submit" class="btn primary" ${disabled ? "disabled" : ""}>Rename</button>${action("Cancel", "alias-cancel", "", s.aliasBusy, false, 'type="button"')}</div></form>`
    : `<div class="instance-alias-controls action-row">${action("Rename alias", "alias-edit", "", disabled)}${action("Remove from Launcher", "alias-remove", "", disabled)}</div>${reason ? `<p class="note">${esc(reason)}</p>` : ""}`;
}

function localOverview(i) {
  const f = facts(i), s = per(i.alias), published = i.publication !== "none", pub = publication(i);
  const heading = (title, sub, accent = "blue") => `<div class="ov-heading heading-accent ${accent}"><div><h2>${title}</h2><p>${sub}</p></div></div>`;
  const chip = (text, kind) => `<span class="ov-status ${kind === "on" ? "on" : kind === "alert" ? "alert status-alert" : ""}"><span class="dot ${kind === "on" ? "running" : kind === "alert" ? "alert" : ""}"></span>${esc(text)}</span>`;
  const known = mcp.get(i.alias);
  const profiles = (known?.states || []).filter((p) => p.state !== "absent");
  const mcpBody = !f.ready || f.opening || f.publishing
    ? `<p class="note">${f.ready ? "Wait for the current operation to finish." : "MCP profiles are available while the instance runs."}</p>`
    : known?.error ? `<p class="note">${esc(known.error)}</p>`
      : !known?.states ? `<p class="note">Checking the profiles…</p>`
        : profiles.map((p) => {
          const on = p.state === "running", name = MCP_NAMES[p.name] || p.name, unverified = on && !p.url;
          return `<article class="ov-profile"><div class="ov-profile-head"><div><h3>${esc(name)}</h3>${chip(unverified ? "Address unavailable" : p.state === "starting" ? "Starting…" : on ? "Running" : p.state === "error" ? "Error" : "Stopped", on && !unverified ? "on" : p.state === "error" || unverified ? "alert" : "")}</div><div class="ov-profile-toggle">${action(on ? "Stop" : "Enable", "mcp:" + p.name, on ? "stop" : "play", p.state === "starting")}</div></div>${p.error ? `<p class="note">${esc(p.error)}</p>` : ""}<div class="ov-profile-actions">${action("Copy URL", "url:" + p.name, "link", !(on && p.url))}${action("Copy config", "config:" + p.name, "copy", !(on && p.url))}</div></article>`;
        }).join("") || `<p class="note">This instance has no MCP profile.</p>`;
  const workspaceEditor = f.workspace.host === "electron" ? "the standalone editor" : "the editor in VS Code";
  const workspaceLine = f.opening
    ? `<p class="feedback" role="status">${esc({ engine: "Waiting for the engine…", mcp: "Preparing MCP Architect…", editor: `Opening ${workspaceEditor}…` }[f.workspace.step] || `Preparing ${workspaceEditor}…`)}</p>`
    : f.workspace.state === "failed" ? `<p class="feedback status-alert" role="alert">Could not open ${workspaceEditor} · ${esc(f.workspace.error)}</p>` : "";
  const editorDisabled = !f.up || f.opening || f.publishing || i.state === "stopping" || i.state === "unknown";
  const electron = listing.electron_editor || {};
  const preferred = editorPreference() === "electron" && electron.available ? "electron" : "vscode";
  const editorButtons = i.prepared ? "" : [
    action("Editor in VS Code", "editor-vscode", "code", editorDisabled, preferred === "vscode"),
    action("Editor standalone", "editor-electron", "external", editorDisabled || electron.available === false, preferred === "electron",
      electron.available === false ? `title="${esc(electron.reason || "The standalone editor is unavailable")}"` : ""),
  ].join("");
  // The Web UI opens in a browser whose extension is associated with this instance (Browser extension).
  const noExtension = !i.browser;
  const webDisabled = noExtension || !published || !f.up || f.busy || f.foreign || f.opening || f.publishing;
  const tools = listing.publish_tools || {};
  return `<div class="overview"><div class="ov-command"><div class="ov-tools ov-access-tools"><span class="ov-tool-label">Open instance</span><div class="ov-launch">${action("Web UI", "web", "globe", webDisabled, false, noExtension ? 'title="No browser extension is associated with this instance"' : !published ? 'title="Publish the Web UI first"' : "")}${editorButtons}</div></div><div class="ov-tools ov-runtime-tools"><span class="ov-tool-label">Engine controls</span><div class="ov-transport">${action(f.ready ? "Stop" : "Start", f.ready ? "stop" : "start", f.ready ? "stop" : "play", f.blocked)}<button class="btn ov-icon-action" data-operation="restart" title="Restart engine" aria-label="Restart engine" ${f.blocked || !f.ready ? "disabled" : ""}>${icon("refresh", 17)}</button></div><button class="btn ov-log-action" data-operation="logs" title="${s.logsOpen ? "Hide logs" : "Show logs"}" aria-label="${s.logsOpen ? "Hide logs" : "Show logs"}" aria-pressed="${!!s.logsOpen}">${icon("file", 16)} Logs</button></div>${noExtension ? `<p class="ov-web-note">No browser extension is associated with this instance, so its Web UI cannot be opened. <button class="link-button" data-action="extension">Associate one in Browser extension</button></p>` : ""}</div>
 ${workspaceLine}
 <div class="ov-grid"><section class="ov-panel ov-engine">${heading("Engine", "Local execution", "green")}<div class="ov-metric">${chip(label(i), f.ready ? "on" : i.state === "failed" ? "alert" : "")}<span class="ov-caption">${f.foreign ? "Started outside the Launcher" : f.ready ? "Launcher managed" : esc(i.error || "")}</span></div>${i.runtime_update ? `<div class="ov-alert">${i.runtime_path ? "This instance runs from another runtime than the one this Launcher carries, usually an older build." : "This instance runs from a bare engine, without the runtime this Launcher carries."} Update it to run this Launcher's engine.</div>` : ""}<div class="ov-bottom"><label class="inline-check"><input type="checkbox" data-autostart ${i.autostart ? "checked" : ""}>Start automatically</label>${i.runtime_update ? action("Update runtime", "use-runtime", "refresh", !f.up || f.busy || f.foreign || f.opening || f.publishing, true, 'style="margin-left:auto"') : ""}</div></section>
 <section class="ov-panel ov-web">${heading("Web publication", "Browser access", "blue")}<div class="ov-metric">${chip(pub.text, pub.kind)}</div>${pub.detail ? `<div class="ov-alert">${esc(pub.detail)}${i.publication === "obsolete" && (i.changed_interfaces || []).length ? `<ul>${i.changed_interfaces.map((x) => `<li>${esc(x)}</li>`).join("")}</ul>` : ""}</div>` : ""}<div class="ov-bottom">${action(published ? "Republish" : "Publish", "publish", "refresh", !f.up || f.publishing || f.opening || !tools.available, pub.kind === "alert", tools.available ? "" : `title="${esc(tools.reason || "")}"`)}</div></section>
 <section class="ov-mcp"><div class="ov-group-title heading-accent yellow"><div><h2>MCP interfaces</h2><p>Reader and Architect access</p></div></div><div class="ov-profiles">${mcpBody}</div></section>
 <section class="ov-info">${heading("Instance information", "Local configuration", "orange")}<dl class="ov-facts"><div><dt>Location</dt><dd>${i.prepared ? "Prepared" : "Local"}</dd></div><div><dt>Root folder</dt><dd>${esc(i.root_path)}</dd></div><div><dt>Runtime</dt><dd>${esc(i.runtime_path || i.engine_path || "Default runtime")}</dd></div></dl>${instanceAliasControls(i, f, s)}</section>
 </div>${s.logsOpen ? `<pre class="log-output" tabindex="0">${esc(s.logs ?? "Loading…")}</pre>` : ""}<p class="feedback ${s.feedbackError ? "status-alert" : ""}" role="status">${esc(s.feedback || "")}</p></div>`;
}

async function refreshMcp(alias) {
  const i = listing.instances.find((x) => x.alias === alias);
  if (!i || !running(i)) { mcp.delete(alias); return; }
  const known = mcp.get(alias);
  if (known?.pending || (known?.states && !known.stale && Date.now() - known.at < 10000 && !known.states.some((p) => p.state === "starting"))) return;
  mcp.set(alias, { ...known, pending: true });
  try { mcp.set(alias, { states: await api(instancePath(alias, "mcp")), at: Date.now() }); }
  catch (error) { mcp.set(alias, error.code === "in_progress" && known?.states ? { ...known, stale: true, pending: false } : { error: error.message, at: Date.now() }); }
  render(false);
}

async function refreshLogs(alias) {
  try { const data = await api(instancePath(alias, "logs")); per(alias).logs = data.lines.length ? data.lines.join("\n") : "(no log)"; }
  catch (error) { per(alias).logs = error.message; }
  render(false);
}

// A normal browser requires window.open during the click itself; otherwise its popup blocker may reject it after
// the engine has finished starting. Electron sends the final URL to the system browser itself.
async function startAndOpenWebUI(i) {
  const electron = /Electron\//i.test(navigator.userAgent);
  const tab = i.browser || electron ? null : window.open("about:blank", "_blank");
  if (!i.browser && !electron && !tab) throw new Error("Allow pop-ups to open the Web UI.");
  if (tab) { tab.opener = null; try { tab.document.title = "Starting Brique…"; tab.document.body.textContent = "Starting the Brique instance…"; } catch { /* still usable */ } }
  try {
    const status = await api(instancePath(i.alias, "start"), "POST", {});
    if (!status.web_url) throw new Error("The instance has no running Web UI.");
    const target = new URL(status.web_url);
    if (!["http:", "https:"].includes(target.protocol)) throw new Error("The instance returned an invalid Web UI address.");
    if (i.browser) await api("/api/browser/open", "POST", { browser: i.browser, target: "instance", alias: i.alias });
    else if (electron) window.open(target.href, "_blank");
    else if (!tab.closed) tab.location.replace(target.href);
  } catch (error) { if (tab && !tab.closed) tab.close(); throw error; }
}

async function operate(op) {
  const i = current();
  if (!i) return;
  if (op.startsWith("model-")) return operateModel(op, i);
  if (op.startsWith("sec-")) return secOperate(op.slice(4), i);
  if (op === "deploy-check") return checkDeployment(i);
  if (op === "deploy-start") return startDeployment(i);
  if (op === "deploy-open") return navigate("remote", per(i.alias).deployment.job.remote.id);
  const s = per(i.alias), path = (verb) => instancePath(i.alias, verb);
  if (op === "alias-edit") {
    Object.assign(s, { aliasEditing: true, aliasDraft: i.alias, feedback: "" });
    render();
    const input = document.getElementById("instance-alias");
    input.focus();
    input.select();
    return;
  }
  if (op === "alias-cancel") { s.aliasEditing = false; return feedback(i.alias, ""); }
  if (op === "alias-remove") {
    if (confirm(`Remove “${i.alias}” from Launcher? The instance folder and data are kept.`)) await changeInstanceAlias(i);
    return;
  }
  try {
    if (op === "logs") { s.logsOpen = !s.logsOpen; if (s.logsOpen) void refreshLogs(i.alias); render(); return; }
    if (op.startsWith("url:") || op.startsWith("config:")) {
      const name = op.split(":")[1], p = (mcp.get(i.alias)?.states || []).find((x) => x.name === name);
      if (!p?.url) return;
      return copy(op.startsWith("url:") ? p.url : JSON.stringify({ mcpServers: { [`brique-${i.alias}`]: { type: name === "architect" ? "http" : "sse", url: p.url } } }, null, 2), i.alias);
    }
    if (op.startsWith("mcp:")) {
      const name = op.slice(4), p = (mcp.get(i.alias)?.states || []).find((x) => x.name === name);
      const start = p?.state !== "running";
      if (start && p?.needs_confirmation && !confirm("The architect profile gives the connected agent every right on the instance. Continue?")) return;
      feedback(i.alias, (start ? "Enabling " : "Stopping ") + (MCP_NAMES[name] || name) + "…");
      await api(path("mcp"), "POST", { profile: name, action: start ? "start" : "stop", confirmed: true });
      const known = mcp.get(i.alias); if (known) known.stale = true;
      void refreshMcp(i.alias);
      return feedback(i.alias, (MCP_NAMES[name] || name) + (start ? " enabled." : " stopped."));
    }
    if (op === "publish") {
      const unchanged = i.publication === "current";
      if (unchanged && !confirm("No interface changed since the last publication. Republish anyway?")) return;
      if (running(i) && !confirm("The instance will be stopped and restarted to publish. Continue?")) return;
      await api(path("publish"), "POST", { force: unchanged });
      return feedback(i.alias, "Publication started.");
    }
    if (op === "use-runtime") {
      if (running(i) && !confirm("The instance will be stopped and restarted to update its runtime. Continue?")) return;
      feedback(i.alias, "Updating the runtime…");
      await api(path("use-runtime"), "POST", {});
      return feedback(i.alias, "Runtime updated.");
    }
    if (op === "web") {
      if (i.web_url && !i.browser) { window.open(i.web_url, "_blank", "noopener"); return; }
      feedback(i.alias, "Starting the instance and opening its Web UI…");
      await startAndOpenWebUI(i);
      return feedback(i.alias, "Web UI opened.");
    }
    if (op === "editor-vscode" || op === "editor-electron") {
      const host = op.slice("editor-".length);
      i.workspace = await api(path("open-workspace"), "POST", { host });
      saveEditorPreference(host);
      return render();
    }
    if (["start", "stop", "restart"].includes(op)) {
      feedback(i.alias, { start: "Starting…", stop: "Stopping…", restart: "Restarting…" }[op]);
      await api(path(op), "POST", {});
      return feedback(i.alias, { start: "Engine started.", stop: "Engine stopped.", restart: "Engine restarted." }[op]);
    }
  } catch (error) { feedback(i.alias, error.message, true); }
  finally { void refresh(); }
}

async function changeInstanceAlias(instance, newAlias) {
  if (!instance) return;
  const { alias } = instance, s = per(alias);
  if (s.aliasBusy) return;
  if (newAlias !== undefined) {
    s.aliasDraft = newAlias;
    if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(newAlias)) {
      return feedback(alias, "Start with a lowercase letter or digit. Use up to 64 lowercase letters, digits, dots, underscores or hyphens.", true);
    }
    if (newAlias === alias) { s.aliasEditing = false; return feedback(alias, ""); }
  }
  s.aliasBusy = true;
  feedback(alias, newAlias ? "Renaming…" : "Removing from Launcher…");
  try {
    if (newAlias) await api(instancePath(alias, "rename"), "POST", { alias: newAlias });
    else await api(`/api/instances/${encodeURIComponent(alias)}`, "DELETE");
    await refreshTask;
    listing.instances = listing.instances.filter((item) => item.alias !== alias && item.alias !== newAlias);
    if (newAlias) {
      listing.instances.push({ ...instance, alias: newAlias });
      listing.instances.sort((a, b) => a.alias < b.alias ? -1 : a.alias > b.alias ? 1 : 0);
      per(newAlias).feedback = "Alias renamed.";
    }
    ui.delete(alias);
    mcp.delete(alias);
    if (state.view === "instance" && state.selected === alias) {
      state.selected = newAlias || null;
      if (!newAlias) state.view = "home";
    }
  } catch (error) {
    s.feedback = error.message;
    s.feedbackError = true;
  } finally {
    s.aliasBusy = false;
    render();
    void refresh();
  }
}

// ---- Models (real configuration, catalog and keys)

const LEVELS = ["fast", "standard", "deep"];
const LEVEL_NAMES = { fast: "Fast", standard: "Standard", deep: "Deep" };
const PROTOCOLS = [
  ["anthropic", "Anthropic Messages", "/messages"],
  ["openai-responses", "OpenAI Responses", "/responses"],
  ["openai-chat", "OpenAI-compatible Chat", "/chat/completions"],
];

// Both LLM wrappers append the protocol path to the configured base URL.
function inferenceEndpoint(protocol, baseURL) {
  const suffix = PROTOCOLS.find(([id]) => id === protocol)?.[2];
  const base = baseURL.trim();
  if (!suffix || !base) return "Enter a Base URL and select a protocol";
  try {
    const url = new URL(base);
    if (!/^https?:\/\//.test(base) || /[?#\\\s]/.test(base) || !url.hostname || url.username || url.password) {
      return "Enter a valid Base URL";
    }
  } catch { return "Enter a valid Base URL"; }
  return base.replace(/\/+$/, "") + suffix;
}

function refreshInferenceEndpoint(root) {
  const output = root.querySelector("[data-model-inference-endpoint]");
  if (!output) return;
  const protocol = root.querySelector('[data-model-connection="protocol"]').value;
  const base = root.querySelector('[data-model-connection="base_url"]').value;
  output.textContent = inferenceEndpoint(protocol, base);
}
let catalog = [], catalogStatus = "idle", catalogText = "";
const catalogModels = new Map();  // provider -> Promise<models> | models
let popup = null;

const providerEntry = (id) => catalog.find((p) => p.id === id);
const providerName = (id) => providerEntry(id)?.name || id;
const connectionDraft = (id) => {
  const entry = providerEntry(id);
  return { protocol: entry?.protocol || "", base_url: entry?.api || "", authentication: "api_key" };
};
const hasEndpoint = (connection) => !!(connection?.protocol && connection?.base_url);
const modelsOf = (id) => (Array.isArray(catalogModels.get(id)) ? catalogModels.get(id) : []);
const modelInfo = (id, model) => modelsOf(id).find((m) => m.id === model);

async function loadCatalog(method = "GET") {
  if (catalogStatus === "loading") return;
  catalogStatus = "loading"; render();
  try {
    const result = await api("/api/models/catalog", method, method === "POST" ? {} : undefined);
    catalog = result.providers; catalogStatus = "live";
    catalogText = result.warning || `${catalog.length} providers · updated ${new Date(result.fetched_at).toLocaleDateString()}`;
    if (method === "POST") catalogModels.clear();
  } catch (error) { catalogStatus = "error"; catalogText = error.message; }
  render();
}

function loadModels(id) {
  if (!catalogModels.has(id)) {
    catalogModels.set(id, api("/api/models/catalog?provider=" + encodeURIComponent(id)).then((result) => {
      const models = result.models.sort((a, b) => (a.status === "deprecated") - (b.status === "deprecated") || String(b.release_date || "").localeCompare(String(a.release_date || "")) || a.id.localeCompare(b.id));
      catalogModels.set(id, models); render(); return models;
    }, () => { catalogModels.set(id, []); return []; }));
  }
  return catalogModels.get(id);
}

function modelState(i) {
  const s = per(i.alias);
  if (!s.models) { s.models = { saved: "", draft: null, revision: "", running: false, wrapper: "", selected: "", keyEdit: false, busy: false, pending: false, conflict: false, feedback: "", feedbackError: false, credentials: {}, verified: new Set(), review: null }; void loadModelsConfig(i.alias); }
  return s.models;
}
const modelDirty = (m) => !!m.draft && JSON.stringify(m.draft) !== m.saved;
function modelError(m) {
  if (!m.draft) return "";
  if (!Object.keys(m.draft.providers).length) return "Add a provider to configure inference.";
  const incomplete = Object.entries(m.draft.providers).find(([, entry]) => !hasEndpoint(entry.connection));
  if (incomplete) return `Set the API protocol and base URL for ${providerName(incomplete[0])}.`;
  return m.draft.providers[m.draft.default_provider]?.levels?.[m.draft.default_level]?.model ? "" : "Configure the selected default provider and level.";
}

async function loadModelsConfig(alias) {
  const m = per(alias).models;
  m.busy = true; m.loadError = "";
  try {
    const response = await api(modelsPathFor(alias));
    m.draft = response.configuration; m.saved = JSON.stringify(m.draft); m.revision = response.revision;
    m.running = response.running; m.wrapper = response.wrapper || ""; m.conflict = false;
    for (const id of Object.keys(m.draft.providers)) void loadModels(id);
    void loadCredentials(alias);
  } catch (error) { m.loadError = error.message; }
  m.busy = false; render();
}

async function loadCredentials(alias) {
  const m = per(alias).models;
  if (!m?.draft) return;
  const providers = Object.fromEntries(Object.entries(m.draft.providers).map(([id, entry]) =>
    [id, hasEndpoint(entry.connection) ? entry.connection : null]));
  try { m.credentials = await api(securityPathFor(alias, "model-credentials"), "POST", { providers }); } catch { m.credentials = {}; }
  render();
}

function keyStatus(m, id) {
  if (m.verified.has(id)) return ["● Connection verified", "ready"];
  return { stored: ["● Configured · BriqueSec · not tested", "ready"], unauthorized: ["Stored · not authorized for every inference wrapper", ""], missing: ["Not configured", ""] }[m.credentials[id]?.state] || ["Key status unknown", ""];
}

const tokens = (n) => (typeof n === "number" ? (n >= 1e6 ? `${+(n / 1e6).toFixed(2)}M` : n >= 1e3 ? `${+(n / 1e3).toFixed(2)}K` : String(n)) : "—");
const price = (n) => (typeof n === "number" ? "$" + n.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 6 }) : "—");
function effortOptions(x) { return (x?.reasoning_options || []).find((o) => o?.type === "effort" && Array.isArray(o.values))?.values || []; }
function modelMeta(x) {
  if (!x) return '<span class="model-meta">Catalog metadata unavailable</span>';
  const metric = (title, value, cls = "") => `<span class="metric ${cls}"><small>${title}</small><b>${value}</b></span>`;
  const efforts = effortOptions(x);
  return `<span class="model-meta">${metric("Context", tokens(x.limit?.context), "context")}${metric("Max output", tokens(x.limit?.output))}${metric("Input / 1M", price(x.cost?.input), "price")}${metric("Output / 1M", price(x.cost?.output), "price")}${x.cost?.cache_read != null ? metric("Cache read", price(x.cost.cache_read), "price") : ""}${x.cost?.cache_write != null ? metric("Cache write", price(x.cost.cache_write), "price") : ""}</span><span class="model-features">${esc([x.reasoning ? "Reasoning" + (efforts.length ? " (" + efforts.join(", ") + ")" : "") : "", x.tool_call ? "Tools" : "", x.structured_output ? "Structured output" : "", x.modalities?.input?.length ? "In: " + x.modalities.input.join(", ") : "", x.modalities?.output?.length ? "Out: " + x.modalities.output.join(", ") : "", x.knowledge ? "Knowledge " + x.knowledge : "", x.status || ""].filter(Boolean).join(" · "))}</span>`;
}

function catalogSource() {
  return `<div class="model-source"><span>${catalogStatus === "live" ? `<a href="https://models.dev" target="_blank" rel="noopener">models.dev</a> · ${esc(catalogText)}` : catalogStatus === "loading" ? "Loading the models.dev catalog…" : catalogStatus === "error" ? "Catalog unavailable · " + esc(catalogText) : "Catalog not loaded"}</span><div class="action-row">${action("Refresh catalog", "model-catalog", "refresh", catalogStatus === "loading")}</div></div>`;
}

function providerHeader(i, m) {
  const id = m.selected, connection = m.draft.providers[id].connection;
  const configured = hasEndpoint(connection), needs = configured && connection.authentication === "api_key";
  const [text, cls] = keyStatus(m, id);
  const stored = ["stored", "unauthorized"].includes(m.credentials[id]?.state);
  const connectionBody = connection
    ? `<details class="model-connection-details" ${!connection.protocol || !connection.base_url ? "open" : ""}><summary class="note">Connection · ${esc(PROTOCOLS.find(([p]) => p === connection.protocol)?.[1] || "protocol to choose")} · ${esc(connection.base_url || "base URL to enter")}</summary><div class="model-connection"><label class="field">API protocol<select data-model-connection="protocol">${opts([["", "Select protocol"], ...PROTOCOLS], connection.protocol)}</select></label><label class="field">Base URL<input id="model-base-url-${esc(i.alias)}-${esc(id)}" data-model-connection="base_url" value="${esc(connection.base_url)}" placeholder="https://api.example.com/v1" autocomplete="off"></label><label class="field">Authentication<select data-model-connection="authentication">${opts([["api_key", "API key"], ["none", "None (local or open endpoint)"]], connection.authentication)}</select></label></div><p class="note">${connection.base_url ? "" : `Base URL not in the catalog: find it in the provider's documentation${providerEntry(id)?.doc ? " (link above)" : ""}. `}Include the API version or path prefix (such as /v1). A stored key is bound to this exact base URL.</p></details><p class="note model-inference-endpoint">Inference endpoint <code data-model-inference-endpoint>${esc(inferenceEndpoint(connection.protocol, connection.base_url))}</code></p>`
    : action("Configure connection", "model-connect", null, m.busy);
  const keyBar = needs
    ? `<div class="model-keybar"><div class="model-keylabel"><span>API key</span><span class="key-status ${cls}">${esc(text)}</span></div><div class="key-controls">${m.keyEdit ? `<input id="provider-key" type="password" placeholder="API key" autocomplete="off">${action("Save key", "model-key-save", "check", m.busy)}${action("Cancel", "model-key-cancel", null)}` : action(stored ? "Replace key" : "Set API key", "model-key-edit", "key") + (stored ? action("Remove key", "model-key-remove", null, m.busy) : "")}</div></div>${m.review?.provider === id ? `<div class="model-keybar"><p class="note">The key is stored. Other BriqueSec changes are pending, so its permission is not applied automatically.</p><details><summary class="note">Review security changes</summary><pre class="sec-output">${esc(m.review.output)}</pre></details>${action("Apply permissions", "model-key-apply", "check", m.busy, true)}</div>` : ""}`
    : configured ? '<p class="note">This connection needs no API key.</p>' : "";
  const doc = providerEntry(id)?.doc;
  return `<div class="provider-head"><div class="ov-heading heading-accent blue"><div><h3>${esc(providerName(id))}</h3><p>${modelsOf(id).length} catalog models${doc?.startsWith("https://") ? ` · <a href="${esc(doc)}" target="_blank" rel="noopener">documentation</a>` : ""}</p></div></div><div class="key-controls">${action("Test connection", "model-test", "play", m.busy || !configured || (needs && m.credentials[id]?.state !== "stored"))}${action("Remove provider", "model-remove", null, m.busy || m.draft.default_provider === id)}</div></div>${connectionBody}${keyBar}`;
}

function modelView(i) {
  const m = modelState(i);
  if (!m.draft) return `<div class="models"><p class="feedback ${m.loadError ? "status-alert" : ""}">${esc(m.loadError || "Loading the model configuration…")}</p>${m.loadError ? action("Retry", "model-reload", "refresh") : ""}</div>`;
  const d = m.draft, ids = Object.keys(d.providers);
  if (!ids.includes(m.selected)) m.selected = ids[0] || "";
  const routes = d.providers[m.selected]?.levels || {};
  const err = modelError(m), dirty = modelDirty(m);
  const status = m.feedback || (m.conflict ? "The configuration changed elsewhere. Your changes are kept: reload to see the saved one." : err || (dirty ? "Unsaved changes" : m.pending && m.running ? "Saved · Restart LLM wrappers to load the changes." : "No pending changes"));
  return `<div class="models"><div class="model-toolbar"><div class="model-command"><div class="ov-launch">${action("Add provider", "model-add", "plus", m.busy)}${action("Restart LLM wrappers", "model-restart", "refresh", !running(i) || m.busy || dirty)}</div>${m.conflict ? action("Reload saved", "model-reload", "refresh", m.busy) : ""}${action("Cancel changes", "model-cancel", null, !dirty || m.busy)}${action("Save configuration", "model-apply", "check", !dirty || !!err || m.busy, true)}</div><p class="feedback ${err || m.conflict || m.feedbackError ? "model-error" : ""}" id="model-feedback" role="status">${esc(status)}</p></div><div class="model-scroll">${catalogSource()}<section class="ov-panel model-routing"><div class="ov-heading heading-accent green"><div><h2>Default routing</h2><p>Default provider and level · inference wrapper ${esc(m.wrapper.replace("llm_core_", "LLM ") || "unknown")}</p></div></div><div class="model-defaults"><label class="field">Provider<select data-model-default="default_provider">${opts([["", "Select provider"], ...ids.map((id) => [id, providerName(id)])], d.default_provider)}</select></label><label class="field">Level<select data-model-default="default_level">${opts(LEVELS.map((l) => [l, LEVEL_NAMES[l]]), d.default_level)}</select></label></div></section><div class="model-providers-title"><h2>Configured providers</h2><span class="count">${ids.length}</span></div>${ids.length ? `<div class="model-provider-layout"><nav class="provider-tabs" aria-label="Configured providers">${ids.map((id) => `<button class="${id === m.selected ? "chosen" : ""}" data-model-provider="${esc(id)}" aria-pressed="${id === m.selected}"><span>${esc(providerName(id))}</span><small>${LEVELS.filter((l) => d.providers[id].levels?.[l]?.model).length}/3</small></button>`).join("")}</nav><section class="model-provider-detail">${providerHeader(i, m)}<div class="model-routes">${LEVELS.map((l, n) => {
    const r = routes[l] || {}, x = modelInfo(m.selected, r.model), eff = effortOptions(x);
    return `<div class="model-route"><div class="route-level route-level-${n}">${LEVEL_NAMES[l]}${m.selected === d.default_provider && l === d.default_level ? "<small>Default</small>" : ""}</div><button class="model-trigger" data-model-picker="${l}" aria-expanded="false"><span><strong>${esc(x?.name || r.model || "Select model")}</strong>${r.model ? (x ? modelMeta(x) : `<span class="model-meta">${esc(r.model)} · not in the catalog</span>`) : ""}</span>${icon("chevron", 16)}</button><label class="model-effort">Effort<select aria-label="${LEVEL_NAMES[l]} effort" data-model-effort="${l}" ${(!eff.length && !r.effort) || !r.model ? "disabled" : ""}>${opts([["", eff.length ? "Default" : "Not specified"], ...Array.from(new Set([...eff, ...(r.effort ? [r.effort] : [])])).map((v) => [v, v])], r.effort || "")}</select></label></div>`;
  }).join("")}</div></section></div>` : `<div class="model-empty"><strong>No configured providers</strong><span>Choose Add provider to begin.</span></div>`}</div></div>`;
}

function closePicker() { if (popup) { popup.anchor.setAttribute("aria-expanded", "false"); popup.el.remove(); popup = null; } }
function openPicker(anchor, type, level) {
  closePicker();
  const m = modelState(viewed()), el = document.createElement("div");
  el.className = "catalog-pop models";
  el.style.width = "min(540px, calc(100vw - 20px))";
  el.innerHTML = `<input aria-label="Search ${type === "provider" ? "providers" : "models"}" placeholder="Search ${type === "provider" ? "providers or type your own identifier" : "models or type an identifier"}…"><p class="catalog-note">${type === "provider" ? "Provider catalog" : "USD / 1M tokens · " + esc(providerName(m.selected))}</p><div class="catalog-list"></div>`;
  document.body.append(el);
  popup = { el, anchor, type, level };
  anchor.setAttribute("aria-expanded", "true");
  const rect = anchor.getBoundingClientRect(), width = Math.min(540, innerWidth - 20);
  el.style.left = Math.max(10, Math.min(rect.left, innerWidth - width - 10)) + "px";
  const below = innerHeight - rect.bottom - 12, above = rect.top - 12;
  if (below < 240 && above > below) { el.style.bottom = (innerHeight - rect.top + 4) + "px"; el.style.maxHeight = Math.min(420, above) + "px"; }
  else { el.style.top = (rect.bottom + 4) + "px"; el.style.maxHeight = Math.max(100, Math.min(420, below)) + "px"; }
  const search = el.querySelector("input");
  search.addEventListener("input", () => fillPicker(search.value));
  if (type === "model") Promise.resolve(loadModels(m.selected)).then(() => fillPicker(search.value));
  fillPicker("");
  search.focus();
}
function fillPicker(query) {
  if (!popup) return;
  const m = modelState(viewed()), { type, level, el } = popup, filter = query.trim().toLowerCase();
  let entries;
  if (type === "provider") entries = catalog.filter((p) => !m.draft.providers[p.id] && (p.id + " " + p.name).toLowerCase().includes(filter)).sort((a, b) => !!b.protocol - !!a.protocol || a.name.localeCompare(b.name)).map((p) => [p.id, p.name, `${p.id}${p.protocol ? " · " + PROTOCOLS.find(([x]) => x === p.protocol)[1] : " · protocol to choose"}${p.api ? " · " + p.api : ""}`, null]);
  else entries = modelsOf(m.selected).filter((x) => (x.id + " " + (x.name || "") + " " + (x.family || "")).toLowerCase().includes(filter)).map((x) => [x.id, x.name || x.id, x.id, x]);
  const custom = filter && !entries.some(([id]) => id.toLowerCase() === filter) && (type === "model" || /^[a-z0-9][a-z0-9_.-]{0,63}$/.test(filter))
    ? `<button class="catalog-option catalog-custom" data-catalog-choice="${esc(query.trim())}"><strong>Use “${esc(query.trim())}”</strong><div class="catalog-note">${type === "provider" ? "Your own provider: choose its protocol and base URL afterwards" : "A model identifier not in the catalog"}</div></button>` : "";
  el.querySelector(".catalog-list").innerHTML = (entries.slice(0, 200).map(([id, name, note, x]) => `<button class="catalog-option ${type === "model" && m.draft.providers[m.selected].levels?.[level]?.model === id ? "chosen" : ""}" data-catalog-choice="${esc(id)}"><strong>${esc(name)}</strong><div class="catalog-note">${esc(note)}</div>${x ? modelMeta(x) : ""}</button>`).join("") + custom) || (type === "model" && catalogModels.get(m.selected) instanceof Promise ? '<p class="note">Loading…</p>' : '<p class="note">No matching results.</p>');
}
function chooseCatalog(id) {
  if (!popup) return;
  const i = viewed(), m = modelState(i), { type, level } = popup;
  if (type === "provider") {
    m.draft.providers[id] = { levels: {}, connection: connectionDraft(id) };
    m.selected = id;
    if (!m.draft.default_provider) m.draft.default_provider = id;
    void loadModels(id); void loadCredentials(i.alias);
  } else {
    m.draft.providers[m.selected].levels ??= {};
    m.draft.providers[m.selected].levels[level] = { model: id };
  }
  m.feedback = "";
  closePicker();
  render();
}

async function operateModel(op, i) {
  const m = modelState(i), id = m.selected, alias = i.alias;
  const securityPath = (verb) => securityPathFor(alias, verb);
  const body = () => (m.draft.providers[id]?.connection ? { name: id, connection: m.draft.providers[id].connection } : { name: id });
  const done = (text, error = false) => { m.feedback = text; m.feedbackError = error; m.busy = false; render(); };
  if (op === "model-add") { openPicker(document.querySelector('[data-operation="model-add"]'), "provider"); return; }
  if (op === "model-catalog") { void loadCatalog("POST"); return; }
  if (op === "model-reload") { if (modelDirty(m) && !confirm("Reload the saved configuration and drop your changes?")) return; m.draft = null; void loadModelsConfig(alias); render(); return; }
  if (op === "model-cancel") { m.draft = JSON.parse(m.saved); m.keyEdit = false; return done("Changes discarded."); }
  if (op === "model-connect") { m.draft.providers[id].connection = connectionDraft(id); void loadCredentials(alias); render(); return; }
  if (op === "model-key-edit") { m.keyEdit = true; render(); document.getElementById("provider-key")?.focus(); return; }
  if (op === "model-key-cancel") { m.keyEdit = false; render(); return; }
  // The key is read before the render below: it rebuilds the page, and with it an empty key field.
  let typedKey = "";
  if (op === "model-key-save") {
    const field = document.getElementById("provider-key");
    typedKey = field?.value || "";
    if (field) field.value = "";
    if (!typedKey.trim()) { document.getElementById("provider-key")?.focus(); return done("Enter the API key.", true); }
  }
  m.busy = true; m.feedbackError = false; render();
  try {
    if (op === "model-apply") {
      if (modelError(m) || !modelDirty(m)) return done("");
      const response = await api(modelsPathFor(alias), "PUT", { configuration: m.draft, revision: m.revision });
      m.draft = response.configuration; m.saved = JSON.stringify(m.draft); m.revision = response.revision; m.running = response.running;
      m.pending = response.running; m.conflict = false; m.verified.clear(); void loadCredentials(alias);
      return done(response.running ? "Saved · Restart LLM wrappers to load the new configuration." : "Saved · The next start loads it.");
    }
    if (op === "model-restart") {
      const result = await api(modelsPathFor(alias, "restart"), "POST", {});
      m.pending = false; m.verified.clear();
      return done("Restarted · " + result.wrappers.map((w) => w.replace("llm_core_", "LLM ")).join(", "));
    }
    if (op === "model-remove") {
      if (!confirm(`Remove ${providerName(id)} from the configuration? Save to apply. Its stored key stays in BriqueSec.`)) return done("");
      delete m.draft.providers[id];
      m.selected = Object.keys(m.draft.providers)[0] || "";
      return done("Provider removed from the draft. Save to apply.");
    }
    if (op === "model-test") {
      if (modelDirty(m) || m.pending || !running(i)) return done(modelDirty(m) || m.pending ? "Save the configuration and restart the LLM wrappers before testing." : "Start the instance before testing.", true);
      const level = LEVELS.find((l) => m.draft.providers[id].levels?.[l]?.model);
      if (!level) return done("Choose a model to test this connection.", true);
      const model = m.draft.providers[id].levels[level].model;
      m.feedback = "Testing " + model + "…"; render();
      try { await api(modelsPathFor(alias, "probe"), "POST", { provider: id, model, revision: m.revision }); m.verified.add(id); return done("Connection verified for " + model + "."); }
      catch (error) { m.verified.delete(id); return done(error.message, true); }
    }
    if (op === "model-key-save") {
      const value = typedKey.trim(); typedKey = "";
      const result = await api(securityPath("model-credential"), "POST", { ...body(), value });
      m.keyEdit = false; m.verified.delete(id);
      if (result.applied) { m.review = null; m.pending = running(i); void loadCredentials(alias); return done(running(i) ? "Key stored and authorized · restart the LLM wrappers to use it." : "Key stored and authorized for the next start."); }
      m.review = { provider: id, output: result.output, digest: result.digest }; void loadCredentials(alias);
      return done("Key stored · review the pending security changes to authorize it.");
    }
    if (op === "model-key-apply") {
      await api(securityPath("apply"), "POST", { digest: m.review.digest });
      m.review = null; m.pending = running(i); void loadCredentials(alias);
      return done("Key authorized · restart the LLM wrappers to use it.");
    }
    if (op === "model-key-remove") {
      if (!confirm("Remove the API key of this provider?")) return done("");
      await api(securityPath("model-credential-remove"), "POST", body());
      m.verified.delete(id); m.pending = running(i); void loadCredentials(alias);
      return done(running(i) ? "Key removed · restart the LLM wrappers to stop using it." : "Key removed.");
    }
    done("");
  } catch (error) {
    if (op === "model-apply") m.conflict = error.code === "conflict";
    done(error.message, true);
  }
}

// ---- BriqueSec (real inventory and operations)

const secTabs = ["Principals", "Secrets & files", "Instance keys", "Policy", "Refusals"];
const shortKey = (key) => (key.length > 34 ? `${key.slice(0, 18)}…${key.slice(-10)}` : key);

function secState(i) {
  const s = per(i.alias);
  if (!s.security) { s.security = { tab: "Principals", selected: "", editor: null, feedback: "", error: false, output: "", review: null, inventory: null, modelKeys: new Map(), keys: null, keysError: "", source: "unknown", busy: false }; void loadInventory(i.alias); }
  return s.security;
}

async function loadInventory(alias) {
  const m = per(alias).security, call = (verb, values = {}) => api(securityPathFor(alias, verb), "POST", values);
  try {
    const loaded = await call("inventory");
    m.inventory = { ...loaded, principals: loaded.principals || [], secrets: loaded.secrets || [], wrapper_files: loaded.wrapper_files || [], protected: loaded.protected || [] };
    if (!m.inventory.principals.some((p) => p.id === m.selected)) m.selected = m.inventory.principals[0]?.id || "";
    if (!remoteItem(alias)) {
      try {
        const { configuration } = await api(modelsPathFor(alias));
        const providers = Object.fromEntries(Object.entries(configuration.providers).map(([id, entry]) => [id, entry.connection || null]));
        const statuses = await call("model-credentials", { providers });
        m.modelKeys = new Map(Object.entries(statuses).filter(([, x]) => x.secret).map(([provider, x]) => [x.secret, provider]));
      } catch { m.modelKeys = new Map(); }
    }
    try { m.source = /(^|\n)No difference\./.test((await call("diff")).output || "") ? "in-sync" : "pending"; } catch { m.source = "unknown"; }
  } catch (error) { m.feedback = error.message; m.error = true; }
  render();
}

async function loadKeys(alias) {
  const m = per(alias).security;
  m.keysLoading = true;
  const call = (verb) => api(securityPathFor(alias, verb), "POST", {});
  // The key status stays readable when the rest is refused: a deployment whose key activation stopped before its pin
  // was recorded shows how to finish it (review A1-02).
  const [keys, identity, tls] = await Promise.allSettled([call("key-status"), call("identity-info"), call("tls-state")]);
  m.keys = keys.status === "fulfilled" ? keys.value : null;
  const refused = [keys, identity, tls].find((r) => r.status === "rejected");
  if (refused) { m.identity = m.tls = null; m.keysError = refused.reason.message; }
  else { m.identity = identity.value; m.tls = tls.value; m.keysError = ""; }
  m.keysLoading = false;
  render();
}

// run performs one BriqueSec operation, shows its exact output and refreshes what it may have changed.
async function run(i, verb, values = {}, { confirmText = "", refresh = true, done = "" } = {}) {
  const m = secState(i);
  if (m.busy || (confirmText && !confirm(confirmText))) return null;
  m.busy = true; m.feedback = "Running BriqueSec…"; m.error = false; render();
  try {
    const result = await api(securityPathFor(i.alias, verb), "POST", values);
    m.output = verb === "peer-diagnose" ? (result.steps || []).map((s) => `${s.name} · ${s.status}${s.message ? " · " + s.message : ""}`).join("\n") : result.output || "";
    m.feedback = done || (verb === "peer-diagnose" ? (result.ok ? "Connection checked against the active policy." : "Connection check failed.") : "Done.");
    if (verb.startsWith("key-") || (verb.startsWith("tls-") && verb !== "tls-inspect")) await loadKeys(i.alias);
    else if (refresh) await loadInventory(i.alias);
    return result;
  } catch (error) { m.feedback = error.message; m.error = true; return null; }
  finally { m.busy = false; render(); }
}

const secButton = (text, id, disabled = false, primary = false) => {
  const k = id.split(":")[0];
  const glyph = /remove|revoke|discard/.test(k) ? "trash" : /add|install|prepare|create/.test(k) ? "plus" : /review|check|activate|apply/.test(k) ? "check" : /copy|identity/.test(k) ? "copy" : /open/.test(k) ? "folder" : /test|doctor|diagnose/.test(k) ? "play" : /key|secret|credential/.test(k) ? "key" : /limit|encryption/.test(k) ? "settings" : /diff/.test(k) ? "code" : /import/.test(k) ? "external" : /toggle/.test(k) ? "bolt" : "file";
  return action(text, "sec-" + id, glyph, disabled, primary);
};
const secCommandGroup = (...buttons) => `<div class="sec-command-group">${buttons.join("")}</div>`;
const secRow = (...buttons) => `<div class="action-row sec-action-group">${buttons.join("")}</div>`;
const secHeading = (title, desc, color = "") => `<div class="ov-heading heading-accent ${color}"><div><h2>${title}</h2>${desc ? `<p>${desc}</p>` : ""}</div></div>`;
const secCard = (title, desc, body, commands = "", wide = false, color = "") => `<section class="sec-card ${wide ? "sec-wide" : ""}"><div class="sec-card-head">${secHeading(title, desc, color)}${commands}</div>${body}</section>`;
const secEmpty = (message) => `<div class="sec-empty">${esc(message)}</div>`;
const secMetric = (title, value) => `<div class="sec-metric"><small>${title}</small><strong>${value}</strong></div>`;

const secFields = {
  "principal-add": ["Add principal", "principal", [["Name", "principal"], ["Type", "kind", ["instance", "service", "user", "local", "public"]], ["Public signing key (external types)", "key"]]],
  "key-add": ["Add public key", "principal-key-add", [["Public signing key", "key"], ["Valid from (optional)", "not_before"]]],
  "right-add": ["Add right", "grant", [["Actions", "verb", "verbs"], ["Target(s), comma-separated · /ctx/** for a whole Context", "target"], ["Actor (optional)", "actor"], ["Exceptions (optional)", "except"], ["Run as owner (optional)", "owner"]]],
  "test-access": ["Test access", "simulate", [["Action", "verb", VERBS], ["Target", "target"], ["Actor (optional)", "actor"]]],
  encryption: ["Encryption", "principal-encryption", [["Mode", "mode", ["default", "required", "none"]]]],
  limits: ["Rate limits", "principal-limits", [["Mode", "mode", ["default", "unlimited", "rate", "chain"]], ["Requests/s or calls", "rate"], ["Burst", "burst"], ["Chain depth", "depth"]]],
  "credential-add": ["Add credential", "provider-add", [["Credential name", "name"], ["Secret value", "value", "password"], ["Wrapper", "wrapper"]]],
  "secret-value": ["Store value", "secret-add", [["New value", "value", "password"]]],
  "secret-allow": ["Authorize wrapper", "secret-allow", [["Wrapper", "wrapper"]]],
  "secret-deny": ["Revoke wrapper", "secret-deny", [["Wrapper", "wrapper"]]],
  "file-install": ["Install file", "wrapper-file-install", [["Wrapper", "wrapper"], ["Private file name", "name"], ["Source path on this machine", "path"]]],
  "protect-add": ["Protect capacity", "protect-add", [["Capacity target", "target"]]],
  "tls-create": ["Create / replace certificate", "tls-init", [["Hosts and addresses, comma-separated", "hosts"], ["Listening address (optional)", "address"], ["Validity in days (optional)", "days"], ["Replace the existing certificate", "force", "checkbox"]]],
  refusals: ["Show refusals", "denials", [["Principal (optional)", "principal"], ["Period", "since", ["24h", "1h", "7d"]], ["Reason (optional)", "reason"], ["Maximum rows", "limit"]]],
};

// The actions of a new right: checkboxes, with shortcuts that check a usual set. One right is recorded per action.
const grantVerbsField = (text, name) => `<fieldset class="grant-verbs"><legend>${esc(text)}${Object.keys(GRANT_PRESETS).map((preset) => ` <button type="button" class="btn" data-grant-preset="${preset}">${preset}</button>`).join("")}</legend>${VERBS.map((verb) => `<label><input type="checkbox" name="${name}" value="${verb}">${verb}</label>`).join("")}</fieldset>`;

function secEditor(i, m) {
  if (!m.editor) return "";
  const p = m.inventory?.principals.find((x) => x.id === m.selected);
  if (m.editor.op === "tls-import") {
    const certs = m.editor.certificates;
    if (!certs) return `<form class="sec-editor" id="sec-editor" data-op="tls-import"><strong>Import peer certificate</strong><label>Public certificate<input type="file" name="certificate" accept=".pem,.crt,.cer" required></label><p class="note">Ask the remote operator for the public certificate. Verify shows its identity, validity and SHA-256 fingerprint before anything is trusted.</p><div class="action-row"><button class="btn primary" type="submit" ${m.busy ? "disabled" : ""}>Verify certificate</button><button type="button" class="btn" data-operation="sec-cancel">Cancel</button></div></form>`;
    const one = certs.length === 1 ? certs[0] : null, day = (t) => new Date(t).toLocaleDateString();
    const details = certs.map((c) => `<dl class="deployment-checks cert-details"><div><dt>Subject</dt><dd>${esc(c.subject || "—")}</dd></div><div><dt>Names and addresses</dt><dd>${esc(c.hosts.join(", ") || "—")}</dd></div><div><dt>Valid</dt><dd>${esc(day(c.not_before))} – ${esc(day(c.not_after))}</dd></div><div><dt>SHA-256 fingerprint</dt><dd><code>${esc(c.fingerprint.match(/../g).join(":"))}</code></dd></div>${c.problem ? `<div><dt>Cannot be trusted</dt><dd class="status-alert">${esc(c.problem)}</dd></div>` : ""}</dl>`).join("");
    const blocked = !one ? "The file holds several certificates: import the remote instance's own certificate only." : one.problem ? "This certificate cannot be trusted." : "";
    return `<form class="sec-editor" id="sec-editor" data-op="tls-trust"><strong>Verify peer certificate · ${esc(m.editor.file)}</strong>${details}<p class="note">${blocked ? `<span class="status-alert">${esc(blocked)}</span>` : "Compare this fingerprint with the one the remote operator reads on their side (BriqueSec › HTTPS certificates, or brique-sec tls show), by another channel than the file. Trust covers the transport only; it grants no Brique right."}</p><div class="action-row"><button class="btn primary" type="submit" ${blocked || m.busy ? "disabled" : ""}>Fingerprint matches · trust certificate</button><button type="button" class="btn" data-operation="sec-tls-import">Choose another file</button><button type="button" class="btn" data-operation="sec-cancel">Cancel</button></div></form>`;
  }
  if (["destination-add", "destination-edit"].includes(m.editor.op)) {
    const peer = p.peer, editing = m.editor.op === "destination-edit";
    const endpoint = editing ? (m.editor.name ? peer.endpoints.find((e) => e.name === m.editor.name) : { name: "", target: peer.target, key_ids: [] }) : {};
    const keys = p.keys.filter((k) => !peer?.endpoints?.some((e) => e.name !== (endpoint.name || "") && e.key_ids.includes(k.key_id)));
    const selected = endpoint.key_ids?.length ? endpoint.key_ids : keys.length === 1 ? [keys[0].key_id] : [];
    return `<form class="sec-editor" id="sec-editor" data-op="${m.editor.op}"><strong>${editing ? "Edit" : "Add"} remote instance</strong>${editing && !endpoint.name ? '<p class="note">This destination has no name yet. Give it the name of the remote instance so intentions can address it.</p>' : ""}<label>Destination name<input name="name" value="${esc(endpoint.name || "")}" required pattern="[A-Za-z0-9_.-]+" autocomplete="off"></label><p class="note">Brique address: @ext_${esc(p.id)}~&lt;name&gt;</p><label>HTTPS endpoint<input name="url" type="url" value="${esc(endpoint.target || "")}" required></label><label>Public keys<select name="key" multiple required>${keys.map((k) => `<option value="${esc(k.key_id)}" ${selected.includes(k.key_id) ? "selected" : ""}>${esc(k.description ? k.description + " · " : "")}${esc(shortKey(k.public_key))}</option>`).join("")}</select></label><label>Remote instance name<input name="audience" value="${esc(endpoint.audience_instance_id || peer?.audience_instance_id || "")}" ${!peer ? "required" : ""} placeholder="its instance ID, shown in its Message signing key" autocomplete="off"></label><details ${!peer ? "open" : ""}><summary>Advanced connection settings</summary><label>Local HTTPS interface<input name="interface" value="${esc(endpoint.interface || peer?.interface || "outerCtx")}" ${!peer ? "required" : ""}></label></details><p class="note">Named destinations share the remote instance name and interface of the peer unless set here.</p><div class="action-row"><button type="submit" class="btn primary">Confirm</button><button type="button" class="btn" data-operation="sec-cancel">Cancel</button></div></form>`;
  }
  const [title, , fields] = secFields[m.editor.op];
  return `<form class="sec-editor" id="sec-editor" data-op="${esc(m.editor.op)}"><strong>${esc(title)}</strong>${fields.map(([text, name, type]) => (type === "verbs" ? grantVerbsField(text, name) : type === "checkbox" ? `<label style="display:flex;align-items:center;gap:8px"><input style="width:auto" type="checkbox" name="${name}">${esc(text)}</label>` : `<label>${esc(text)}${Array.isArray(type) ? `<select name="${name}">${opts(type.map((x) => [x, x]), "")}</select>` : `<input name="${name}" type="${type || "text"}" autocomplete="off" ${name === "limit" ? 'value="50"' : ""}>`}</label>`)).join("")}<div class="action-row"><button type="submit" class="btn primary">Confirm</button><button type="button" class="btn" data-operation="sec-cancel">Cancel</button></div></form>`;
}

function securityView(i) {
  const m = secState(i), inv = m.inventory, b = secButton;
  if (!inv) return `<div class="sec-shell"><p class="sec-feedback ${m.error ? "status-alert" : ""}" role="status">${esc(m.feedback || "Loading BriqueSec…")}</p></div>`;
  const p = inv.principals.find((x) => x.id === m.selected);
  const reviewButton = b(m.review ? "Apply reviewed policy" : "Review changes", m.review ? "policy-apply" : "policy-review", m.busy, true);
  let commands = "", body = "";
  if (m.tab === "Principals") {
    commands = secCommandGroup(b("Add principal", "principal-add"));
    const list = `<nav class="sec-choices" aria-label="Principals">${inv.principals.map((x) => `<button class="btn ${x.id === m.selected ? "active" : ""}" data-sec-principal="${esc(x.id)}"><span>${esc(x.id)}<small>${esc(x.kind)} · ${x.disabled ? "Disabled" : "Active"}</small></span></button>`).join("")}</nav>`;
    let detail = secEmpty("Select a principal");
    if (p) {
      const keyed = !["local", "public"].includes(p.kind), peer = p.peer;
      const destinations = peer ? (peer.endpoints?.length ? peer.endpoints : peer.target ? [{ name: "", target: peer.target, key_ids: [] }] : []) : [];
      const grants = [...p.grants.map((g) => [g, ""]), ...(p.actors || []).flatMap((a) => a.grants.map((g) => [g, a.id]))];
      const keysBody = keyed ? (p.keys.map((k) => { const bound = peer?.endpoints?.some((e) => e.key_ids.includes(k.key_id)); return `<div class="sec-object"><div><code title="${esc(k.public_key)}">${esc(k.description ? k.description + " · " : "")}${esc(shortKey(k.public_key))}</code><p class="note">${esc(k.state === "revoked" ? "revoked" : k.not_before ? "valid from " + k.not_before : "active")}</p></div>${secRow(k.state !== "revoked" ? b("Revoke", "key-revoke:" + k.key_id, m.busy) : "", b("Remove", "key-remove:" + k.key_id, m.busy || bound))}</div>`; }).join("") || secEmpty("No public key")) : `<p class="note">${p.kind === "local" ? "Authenticated locally by the engine; keyless principal." : "Public web access; keyless principal."}</p>`;
      const destinationsBody = destinations.map((d) => `<div class="sec-object"><div><h3>${esc(d.audience_instance_id || peer.audience_instance_id || "Remote instance not named")}</h3><div class="sec-address">${d.name ? esc(`@ext_${p.id}~${d.name}:/root`) : "Unnamed destination · edit it to give it a name"}</div><p class="note">${esc(d.target || "File exchange only")}</p><p class="note key-reference">${esc(d.key_ids?.length ? d.key_ids.map((id) => { const k = p.keys.find((x) => x.key_id === id); return k?.description || shortKey(k?.public_key || id); }).join(", ") : "All registered keys")}</p><p class="note">Local HTTPS interface: ${esc(d.interface || peer.interface || "—")}</p></div>${secRow(d.name ? b("Copy address", "copy-address:" + d.name) : "", b("Diagnose", "destination-diagnose:" + d.name, m.busy || !d.target), b("Edit", "destination-edit:" + d.name), b("Remove", "destination-remove:" + d.name, m.busy))}</div>`).join("") || secEmpty("No remote destination");
      const rightsBody = grants.map(([g, actor]) => `<div class="sec-object"><code>${esc(`${g.verb} ${g.targets.join(", ")}`)}${g.except?.length ? esc(" · except " + g.except.join(", ")) : ""}${g.as_owner ? esc(" · as " + g.as_owner) : ""}${actor ? esc(" · actor " + actor) : ""}</code>${b("Remove", `right-remove:${g.rank}:${actor}`, m.busy)}</div>`).join("") || secEmpty("No rights configured");
      detail = `<div class="sec-titlebar"><div class="ov-heading heading-accent green"><div><h3>${esc(p.id)}</h3><span class="ov-status ${p.disabled ? "" : "on"}">${p.disabled ? "○ Disabled" : "● Active"} · ${esc(p.kind)}</span></div></div>${secRow(b("Test access", "test-access"), b(p.disabled ? "Enable" : "Disable", "principal-toggle", m.busy), b("Remove principal", "principal-remove", m.busy))}</div>
      <div class="sec-metrics">${secMetric("Public keys", p.keys.length)}${secMetric("Remote destinations", destinations.length)}${secMetric("Rights", grants.length)}</div><div class="sec-grid">
      ${secCard("Identity & authentication", "Incoming authentication", keysBody, keyed ? b("Add public key", "key-add") : "", false, "yellow")}
      ${secCard("Access constraints", "Principal-wide settings", `<p class="note">Encryption ${esc(p.encryption || "default")}</p>` + secRow(b("Encryption", "encryption"), b("Rate limits", "limits")), "", false, "green")}
      ${keyed ? secCard("Remote instances", "Outgoing destinations", destinationsBody + '<p class="note">Outgoing destinations are distinct from incoming authentication.</p>', b("Add remote instance", "destination-add", !p.keys.length || (peer && !peer.endpoints?.length && !!peer.target)), true) : ""}
      ${secCard("Rights", "Permissions attached to this principal", rightsBody + '<p class="note">Rights belong to the principal, not to individual keys.</p>', b("Add right", "right-add"), true, "green")}</div>`;
    }
    body = `<div class="sec-layout">${list}<div class="sec-detail">${detail}</div></div>`;
  }
  if (m.tab === "Secrets & files") {
    commands = secCommandGroup(b("Add credential", "credential-add"), b("Install file", "file-install"));
    const files = inv.wrapper_files.flatMap((g) => g.files.map((name) => ({ wrapper: g.wrapper, name })));
    const secrets = inv.secrets.map((x) => {
      const model = i.remote ? "" : m.modelKeys.get(x.name) || (x.name.startsWith("llm-") ? "connection no longer configured" : "");
      return `<div class="sec-object"><div><h3>${esc(model ? "API key · " + model : x.name)}</h3><span class="ov-status ${x.stored ? "on" : ""}">${x.stored ? "● Value stored" : "○ Value missing"}</span><p class="note">Authorized wrappers: ${esc(x.wrappers.join(", ") || "None")}</p>${model ? '<p class="note">Managed in Models.</p>' : ""}</div>${model ? "" : secRow(b(x.stored ? "Rotate value" : "Store value", "secret-value:" + x.name), b("Authorize wrapper", "secret-allow:" + x.name), b("Revoke wrapper", "secret-deny:" + x.name, !x.wrappers.length), b("Remove value", "secret-remove:" + x.name, !x.stored || m.busy))}</div>`;
    }).join("") || secEmpty("No credentials");
    body = `<div class="sec-metrics">${secMetric("Credentials", inv.secrets.length)}${secMetric("Values stored", inv.secrets.filter((x) => x.stored).length)}${secMetric("Private files", files.length)}</div><div class="sec-grid">${secCard("Provider credentials and secrets", "Secure values and wrapper access", secrets, "", true, "yellow")}${secCard("Wrapper private files", "Instance-managed files", files.length ? files.map((x) => `<div class="sec-object"><code>${esc(x.wrapper + " / " + x.name)}</code>${secRow(b("Show", `file-show:${x.wrapper}:${x.name}`, m.busy), b("Remove", `file-remove:${x.wrapper}:${x.name}`, m.busy))}</div>`).join("") : secEmpty("No private files"), "", true)}</div>`;
  }
  if (m.tab === "Instance keys") {
    if (!m.keys && !m.keysError && !m.keysLoading) void loadKeys(i.alias);
    const k = m.keys, id = m.identity, tls = m.tls, waiting = k && k.active_generation && k.installed_generation !== k.active_generation;
    const fact = (term, value) => `<div><dt>${term}</dt><dd>${value}</dd></div>`;
    const colons = (hex) => esc(hex.match(/../g).join(":"));
    const day = (t) => esc(new Date(t).toLocaleDateString());
    // A remote deployment whose latest generation signs with a key other than the one this Launcher registered, with no
    // replacement prepared: its activation stopped before the pin was recorded; activating it again finishes it.
    const unfinished = i.remote && k && i.fingerprint && k.installed_key.id !== i.fingerprint && !k.prepared;
    const finish = unfinished ? `<div class="sec-object"><div><strong>Key activation not finished</strong><p class="note">The server signs with <code>${esc(k.installed_key.id)}</code>, but its deployment still pins <code>${esc(i.fingerprint)}</code>. Finishing records the new key, then starts the instance again if it was running.</p></div>${secRow(b("Finish key activation", "key-finish", m.busy))}</div>` : "";
    const signing = m.keysError ? `<p class="note status-alert">${esc(m.keysError)}</p>${finish}` : !k || !id ? '<p class="note">Loading…</p>'
      : `<div class="signing-identity"><span class="ov-status ${waiting ? "alert status-alert" : "on"}">● ${waiting ? "Installed key · not active in the engine yet" : "Public signing identity"}</span></div><dl class="deployment-checks key-facts">${fact("Instance", `<strong>${esc(id.instance_id)}</strong>`)}${fact("Key identifier", `<code>${esc(k.installed_key.id)}</code>`)}${fact("Public key", `<code>${esc(k.installed_key.public_key)}</code>`)}${fact("Algorithm", "Ed25519 signature")}${fact("Policy generation", `${esc(k.installed_generation)} installed · ${k.active_generation ? esc(k.active_generation) + " active in the engine" : "engine not running"}`)}${fact("Retained keys", k.retained?.length ? `${k.retained.length} · still verify messages signed before a rotation` : "None")}${fact("Key management", k.managed ? "This machine (policy authority key present)" : "Its deployment or offline policy authority")}${fact("Policy authority key", `<code>${esc(id.authority_key_id)}</code>`)}</dl><p class="note">A peer registers this instance with its public key: <code>principal add ${esc(id.instance_id)} --kind instance --key ${esc(k.installed_key.public_key)}</code>. No private key is displayed.</p>${secRow(b("Copy public key", "copy-signing-key"), b("Copy registration command", "copy-registration"), k.managed && !k.prepared ? b("Prepare replacement key", "key-prepare", m.busy) : "", !i.remote && waiting && k.managed ? b("Reload security", "key-reload", m.busy) : "")}` +
        (k.prepared ? `<div class="sec-object"><div><strong>Prepared replacement</strong><code>${esc(shortKey(k.prepared.public_key))}</code></div>${secRow(b("Copy public key", "key-copy"), b("Activate replacement", "key-activate", m.busy || waiting), b("Discard replacement", "key-discard", m.busy))}</div>` : "") +
        (k.retained || []).map((r) => `<div class="sec-object"><div><strong>Retained key</strong><code>${esc(r.id)}</code></div>${k.managed ? secRow(b("Revoke retained key", "key-revoke-retained:" + r.id, m.busy || waiting)) : ""}</div>`).join("");
    const own = tls?.certificate;
    const https = m.keysError ? "" : !tls ? '<p class="note">Loading…</p>'
      : own ? `<div class="signing-identity"><span class="ov-status on">● HTTPS certificate of this machine</span></div><dl class="deployment-checks key-facts">${fact("Names and addresses", esc(own.hosts.join(", ")))}${fact("Valid until", day(own.not_after))}${fact("SHA-256 fingerprint", `<code>${colons(own.fingerprint)}</code>`)}${fact("File to give to peers", `<code>${esc(own.cert_path)}</code>`)}</dl><p class="note">The private key stays on this machine.</p>` + secRow(b("Copy fingerprint", "copy-tls-fingerprint"), b("Replace certificate", "tls-create"))
        : `<div class="signing-identity"><span class="ov-status">○ No HTTPS certificate</span><span class="note">HTTPS is optional for local instances; it is configured when the world is exposed.</span></div>` + secRow(b("Create certificate", "tls-create"));
    const trusted = !tls ? "" : (tls.trusted.map((c) => `<div class="sec-object"><div><strong>${esc(c.hosts.join(", ") || c.subject)}</strong><p class="note">${esc(c.subject)} · valid until ${day(c.not_after)}${c.problem ? ` · <span class="status-alert">${esc(c.problem)}</span>` : ""}</p><code>${colons(c.fingerprint)}</code></div></div>`).join("") || secEmpty("No peer certificate accepted"));
    body = `<div class="sec-grid">${secCard("Message signing key", "Instance identity", signing, "", true, "yellow")}${secCard("HTTPS certificates", "Transport security", https, "", false, "green")}${secCard("Trusted peer certificates", "Instance-managed trust store", trusted + '<p class="note">Import verifies the public certificate and shows its identity, validity and fingerprint before you confirm. The engine uses an accepted certificate without restart.</p>', secRow(b("Import peer certificate", "tls-import")), false)}</div>`;
  }
  if (m.tab === "Policy") {
    commands = secCommandGroup(i.remote ? "" : b("Open source", "policy-open", m.busy), b("Check source", "policy-check", m.busy), b("Show diff", "policy-diff", m.busy));
    body = `<div class="sec-grid">${secCard("Source policy", "Draft security rules", `<span class="ov-status ${m.source === "in-sync" ? "on" : "alert status-alert"}">${m.source === "in-sync" ? "● No pending changes" : m.source === "pending" ? "Changes pending review" : "Source state unknown"}</span>${m.review ? `<p class="note">Reviewed digest <code>${esc(m.review.digest)}</code></p>` : ""}`)}${secCard("Active policy", "Runtime policy", '<p class="note">Applying installs the reviewed source; the engine adopts it when it reloads.</p>', "", false, "green")}${secCard("Protected capacities", "Explicit authorization requirements", (inv.protected.map((x) => `<div class="sec-object"><code>${esc(x)}</code>${b("Remove", "protect-remove:" + x, m.busy)}</div>`).join("") || secEmpty("No explicitly protected capacity")) + '<p class="note">Protected capacities require an authorized principal, including for local calls.</p>', secRow(b("Protect capacity", "protect-add"), reviewButton), true, "green")}</div>`;
  }
  if (m.tab === "Refusals") {
    commands = secCommandGroup(b("Show refusals", "refusals"), b("Run diagnosis", "doctor", m.busy));
    body = secCard("Access refusals", "Diagnostics and access events", m.output ? "" : secEmpty("Use Show refusals to choose the filters. A refusal may be the intended result of the policy."), " ", true, "orange");
  }
  return `<div class="sec-shell"><nav class="sec-tabs" aria-label="BriqueSec sections">${secTabs.map((t) => `<button class="btn ${m.tab === t ? "active" : ""}" data-sec-tab="${esc(t)}">${esc(t)}</button>`).join("")}</nav><div class="sec-toolbar">${secHeading(esc(m.tab), "")}<div class="action-row">${commands}${!["Policy", "Refusals", "Instance keys"].includes(m.tab) ? reviewButton : ""}</div></div><p class="sec-feedback ${m.error ? "status-alert" : ""}" role="status">${esc(m.feedback || (m.source === "pending" ? "Security changes are waiting: Review changes, then Apply reviewed policy." : m.source === "in-sync" ? "BriqueSec · source applied" : "BriqueSec"))}</p><div class="sec-scroll">${secEditor(i, m)}${m.output ? `<pre class="sec-output" tabindex="0">${esc(m.output)}</pre>` : ""}${body}</div></div>`;
}

async function secOperate(op, i) {
  const m = secState(i), [name, ...rest] = op.split(":"), arg = rest.join(":"), p = m.inventory?.principals.find((x) => x.id === m.selected);
  if (name === "cancel") { m.editor = null; render(); return; }
  if (secFields[name] || ["destination-add", "destination-edit", "tls-import"].includes(name)) { m.editor = { op: name, name: arg }; m.output = ""; render(); document.querySelector("#sec-editor input, #sec-editor select")?.focus(); return; }
  const principal = p?.id;
  switch (name) {
    case "principal-toggle": return run(i, p.disabled ? "principal-enable" : "principal-disable", { principal });
    case "principal-remove": return run(i, "principal-remove", { principal }, { confirmText: `Remove ${principal} and all of its rights? Recorded in the source; applied after review.` });
    case "key-remove": { const k = p.keys.find((x) => x.key_id === arg); return run(i, "principal-key-remove", { principal, key: k.public_key }, { confirmText: "Remove this public key from the source?" }); }
    case "key-revoke": { const k = p.keys.find((x) => x.key_id === arg); return run(i, "principal-key-revoke", { principal, key: k.public_key }, { confirmText: "Revoke this public key? Review changes, then Apply reviewed policy, to make the revocation effective." }); }
    case "copy-address": return copy(`@ext_${principal}~${arg}:/root`, i.alias).then(() => { m.feedback = "Address copied."; render(); });
    case "destination-diagnose": return run(i, "peer-diagnose", { principal, endpoint: arg }, { refresh: false });
    case "destination-remove": { const many = (p.peer?.endpoints?.length || 0) > 1; return run(i, many ? "peer-endpoint-remove" : "peer-remove", { principal, name: arg }, { confirmText: many ? `Remove the destination ${arg}?` : "Remove all connectivity to this principal? Its keys and rights stay." }); }
    case "right-remove": { const [rank, actor] = arg.split(":"); return run(i, "grant-remove", { principal, rank, actor: actor || "" }, { confirmText: "Remove this right?" }); }
    case "secret-remove": return run(i, "secret-remove", { name: arg }, { confirmText: "Remove the stored value? Authorizations remain in policy." });
    case "file-show": { const [wrapper, file] = arg.split(":"); return run(i, "wrapper-file-show", { wrapper, name: file }, { refresh: false }); }
    case "file-remove": { const [wrapper, file] = arg.split(":"); return run(i, "wrapper-file-remove", { wrapper, name: file }, { confirmText: `Remove ${file}?` }); }
    case "copy-signing-key": return copy(m.keys.installed_key.public_key, i.alias).then(() => { m.feedback = "Public key copied."; render(); });
    case "copy-registration": return copy(`brique-sec principal add ${m.identity.instance_id} --kind instance --key ${m.keys.installed_key.public_key}`, i.alias).then(() => { m.feedback = "Registration command copied."; render(); });
    case "copy-tls-fingerprint": return copy(m.tls.certificate.fingerprint.match(/../g).join(":"), i.alias).then(() => { m.feedback = "Fingerprint copied."; render(); });
    case "key-prepare": return run(i, "key-prepare");
    case "key-copy": return copy(m.keys.prepared.public_key, i.alias);
    case "key-finish": return run(i, "key-activate", { key: m.keys.installed_key.id }, { confirmText: "Finish the activation of this key? The instance stops, the key is recorded as its pin, and it starts again if it was running." });
    case "key-activate": return run(i, "key-activate", { key: m.keys.prepared.id }, { confirmText: "Activate this key? Other instances must register its public key to keep exchanging messages." });
    case "key-discard": return run(i, "key-discard", { key: m.keys.prepared.id }, { confirmText: "Discard this prepared replacement and its private key?" });
    case "key-revoke-retained": return run(i, "key-revoke", { key: arg }, { confirmText: "Revoke the retained key here? Files encrypted to it may become unreadable." });
    case "key-reload": return run(i, "key-reload", { name: m.keys.installed_generation });
    case "policy-open": return run(i, "open", {}, { refresh: false });
    case "policy-check": return run(i, "check", {}, { refresh: false });
    case "policy-diff": return run(i, "diff", {}, { refresh: false });
    case "policy-review": { const result = await run(i, "review", {}, { refresh: false, done: "Reviewed. Check the changes, then Apply reviewed policy." }); if (result?.digest) m.review = { digest: result.digest }; render(); return; }
    case "policy-apply": { const digest = m.review?.digest; m.review = null; return run(i, "apply", { digest }, { done: "Policy applied." }); }
    case "protect-remove": return run(i, "protect-remove", { target: arg }, { confirmText: `Remove protection for ${arg}?` });
    case "doctor": return run(i, "doctor", {}, { refresh: false });
  }
}

async function submitSecEditor(form) {
  const i = current() || remoteSecurityInstance(), m = secState(i), op = form.dataset.op, data = new FormData(form), values = Object.fromEntries(data);
  const principal = m.selected;
  if (op === "tls-import") {
    const file = form.elements.certificate.files[0];
    const fail = (text) => { m.feedback = text; m.error = true; render(); };
    if (!file) return fail("Choose the remote instance's public certificate file.");
    if (file.size > 1 << 20) return fail("This file is too large for a certificate.");
    const pem = await file.text();
    const result = await run(i, "tls-inspect", { value: pem }, { refresh: false, done: "Check the certificate before trusting it." });
    if (result) Object.assign(m.editor, { pem, file: file.name, certificates: result.certificates || [] });
    return render();
  }
  if (op === "tls-trust") {
    const fingerprint = m.editor.certificates?.[0]?.fingerprint;
    if (await run(i, "tls-trust", { value: m.editor.pem, fingerprint }, { refresh: false, done: "Certificate trusted. The engine uses it without restart." })) m.editor = null;
    return render();
  }
  if (op === "destination-add" || op === "destination-edit") {
    const base = { principal, name: values.name, url: values.url, key: data.getAll("key").join(","), audience: values.audience || "", interface: values.interface || "" };
    const result = op === "destination-add" ? await run(i, "peer-endpoint-add", base) : await run(i, "peer-update", { ...base, endpoint: m.editor.name || "" });
    if (result) m.editor = null;
    return render();
  }
  if (op === "right-add") {
    const verbs = chosenVerbs(data.getAll("verb"));
    if (!verbs.length) { m.feedback = "Select at least one action."; m.error = true; return render(); }
    const right = { target: values.target, actor: values.actor, except: values.except, owner: values.owner, principal };
    const { added, failed } = await addRights(verbs, async (verb, last) => Boolean(await run(i, "grant", { ...right, verb }, { refresh: last })));
    if (!failed) m.editor = null;
    else { if (added.length) await loadInventory(i.alias); m.feedback = `${added.length ? `Added: ${added.join(", ")}. ` : ""}Refused for ${failed}: ${m.feedback}`; m.error = true; }
    if (!failed) m.feedback = `${added.length} right${added.length > 1 ? "s" : ""} added (${added.join(", ")}). Review changes, then Apply reviewed policy.`;
    return render();
  }
  const [, verb, fields] = secFields[op];
  for (const [, field, type] of fields) if (type === "checkbox") values[field] = form.elements[field].checked;
  const scoped = ["key-add", "right-add", "test-access", "encryption", "limits"].includes(op) ? { principal } : {};
  const secret = ["secret-value", "secret-allow", "secret-deny"].includes(op) ? { name: m.editor.name } : {};
  const result = await run(i, verb, { ...values, ...scoped, ...secret }, { refresh: !["test-access", "refusals"].includes(op) });
  for (const input of form.querySelectorAll('input[type="password"]')) input.value = "";
  if (result) {
    if (op === "principal-add") m.selected = values.principal;
    if (!["test-access", "refusals"].includes(op)) m.editor = null;
  }
  render();
}

// ---- Deployment and remote administration

function deployInput(d, id, label, placeholder = "", required = false) {
  return `<label>${label}<input data-deploy-field="${id}" value="${esc(d[id])}" placeholder="${esc(placeholder)}" autocomplete="off" ${required ? "required" : ""}></label>`;
}

// The form asks only for the destination: everything else comes from the instance's deploy/ definition, applied on
// the server (engine/README.md, "Deploy from Brique Launcher"). Images built and pushed by hand go through commands.
function deploymentView(i) {
  const d = per(i.alias).deployment ??= { host: "", directory: "", alias: i.alias.toLowerCase().replace(/[^a-z0-9_-]/g, "-").slice(0, 48), result: null };
  const working = d.busy || d.job?.running;
  const checks = d.result ? [["SSH access", "Verified"], ["Deployment directory", d.result.directory], ["Docker platform", d.result.platform], ["Docker Compose", d.result.compose]] : [];
  const controls = d.job?.remote
    ? action("Open remote", "deploy-open", "external")
    : action(d.busy ? "Checking…" : "Check destination", "deploy-check", "check", working, !d.result)
      + (d.result ? action("Deploy", "deploy-start", "play", working, true) : "");
  const published = i.publication && i.publication !== "none";
  return `<div class="deployment-shell"><div class="deployment-toolbar"><h2>Deploy a copy</h2><div class="action-row">${controls}</div></div>
    <p class="deployment-feedback ${d.error || d.job?.error ? "error" : ""}" role="status">${esc(d.job?.error || [d.job?.step, stepElapsed(d.job)].filter(Boolean).join(" · ") || d.feedback)}</p>
    <p class="note">The server generates its own instance key. Set model keys, secrets and peers afterwards in the remote instance's BriqueSec.</p>
    <div class="deployment-scroll"><div class="deployment-source"><strong>${esc(i.alias)}</strong><code>${esc(i.root_path)}</code></div>
    <div class="deployment-grid"><section class="ov-panel"><h2>Destination</h2>
      <form id="deployment-form" class="creation-fields deployment-fields"><fieldset ${working ? "disabled" : ""}>
      ${deployInput(d, "host", "SSH host", "my-server or user@hostname", true)}
      ${deployInput(d, "alias", "Remote instance name", i.alias, true)}
      ${deployInput(d, "directory", "Deployment directory", "~/brique/" + (d.alias || i.alias))}
      ${published ? `${deployInput(d, "web_origin", "Serve the Web UI at (HTTPS origin)", "https://brique.example.com")}
      ${deployInput(d, "bind_ip", "Server IPv4", "192.0.2.10")}`
        : '<p class="note">Web UI not published: publish it in Overview to serve it from the server.</p>'}
      <label>Build the image<select data-deploy-field="build_on">${opts([["destination", "On the server"], ...(d.result?.local_docker ? [["local", `On this computer, then send it (Docker ${d.result.local_docker})`]] : [])], d.build_on || d.result?.build_default || "destination")}</select></label>
      ${d.result ? (d.result.local_docker && d.result.local_docker !== d.result.platform && (d.build_on || d.result.build_default) === "local" ? '<p class="note">This computer\'s Docker is not the server\'s platform: the build goes through emulation and is much slower.</p>' : "")
        : '<p class="note">Building on this computer is offered after the check, when its Docker answers.</p>'}
      </fieldset></form>
      <p class="deployment-note">The SSH account must run as UID 10001 and may use Docker. The image is built on the server from this instance's deploy/ definition.</p>
    </section><section class="ov-panel"><h2>Destination checks</h2>
      ${checks.length ? `<dl class="deployment-checks">${checks.map(([k, v]) => `<div><dt>${k}</dt><dd>${esc(v)}</dd></div>`).join("")}</dl>` : '<p class="note">Check the destination to continue.</p>'}
    </section></div>
    </div></div>`;
}

async function checkDeployment(i) {
  const d = per(i.alias).deployment;
  if (d.busy || d.job?.running) return;
  d.busy = true; d.result = null; d.job = null; d.feedback = "Checking SSH and Docker…"; d.error = false; render();
  try {
    d.result = await api(instancePath(i.alias, "deploy-target"), "POST", { host: d.host.trim(), directory: d.directory.trim(), alias: d.alias.trim() });
    d.feedback = "";
  } catch (error) { d.feedback = error.message; d.error = true; }
  finally { d.busy = false; render(); }
}

async function startDeployment(i) {
  const d = per(i.alias).deployment;
  if (!d.result || d.busy || d.job?.running || d.job?.remote) return;
  // The local instance is paused for the copy when it runs and this Launcher started it; nothing is asked about images.
  const input = {
    host: d.result.host, directory: d.result.directory, platform: d.result.platform, alias: d.alias.trim(), pause_source: true,
    build_on: d.build_on || d.result.build_default || "destination",
    web_origin: (d.web_origin || "").trim(), bind_ip: (d.bind_ip || "").trim(),
  };
  if (!confirm(`Deploy ${input.alias} on ${input.host} at ${input.directory}? The image is built on the server; the first time takes a few minutes.`)) return;
  d.busy = true; d.job = null; d.error = false; d.feedback = ""; render();
  try { d.job = await api(instancePath(i.alias, "deployment"), "POST", input); }
  catch (error) { d.error = true; d.feedback = error.message; }
  finally { d.busy = false; render(); }
}

function remoteSecurityInstance() {
  const entry = remoteItem();
  return entry && { ...entry, alias: entry.id, remote: true, state: per(entry.id).remote?.status?.state || "unknown" };
}

function remoteRow(entry) {
  const selected = state.view === "remote" && state.selected === entry.id;
  const status = per(entry.id).remote?.status;
  return `<button class="instance-row ${selected ? "selected" : ""}" data-remote="${esc(entry.id)}" aria-current="${selected}"><span class="instance-info">
    <span class="instance-name">${esc(entry.alias)}</span><span class="instance-status">${esc(entry.host)}${status ? " · " + esc(label(status)) : ""}</span>
    </span>${icon("chevron", 16)}</button>`;
}

function remoteView() {
  const entry = remoteItem();
  if (!entry) return views.home();
  const remote = per(entry.id).remote ??= {};
  const status = remote.status;
  const tab = state.tab;
  const operate = (text, op, glyph, disabled = false, primary = false) => action(text, "", glyph, remote.busy || disabled, primary, `data-remote-operation="${op}"`);
  return `<header class="view-heading"><div><h1>${esc(entry.alias)}</h1><span class="instance-status">${esc(entry.host)} · ${esc(status ? label(status) : "SSH")}</span></div></header>
    <nav class="view-tabs" aria-label="Remote instance sections">${["Overview", "Models", "BriqueSec"].map(t =>
      `<button data-remote-tab="${t}" class="${tab === t ? "active" : ""}" aria-current="${tab === t ? "page" : "false"}">${t}</button>`).join("")}</nav>
    ${(() => { const running = remoteActivity({ remote, security: per(entry.id).security, models: per(entry.id).models }); return running ? `<p class="remote-activity" role="status">${esc(running)}</p>` : ""; })()}
    ${tab === "BriqueSec" ? securityView(remoteSecurityInstance()) : tab === "Models" ? modelView(remoteSecurityInstance()) : `<div class="overview"><section class="ov-panel">
      <h2>Runtime</h2><code>${esc(entry.directory)}</code>
      <div class="action-row">${operate("Refresh", "status", "check")}${operate("Start", "start", "play", status?.state === "ready", true)}
      ${operate("Stop", "stop", "stop", status?.state === "stopped")}${operate("Restart", "restart", "refresh", status?.state === "stopped")}
      ${operate("View logs", "logs", "file")}${operate(remote.updating ? "Updating…" : "Update", "update", "refresh", !!remote.updating)}
      ${operate(remote.jobRunning === "backup" ? "Backing up…" : "Back up", "backup", "folder", !!remote.jobRunning)}${entry.web_url ? operate(remote.jobRunning === "publish" ? "Publishing…" : "Publish Web UI", "publish", "globe", !!remote.jobRunning) : ""}
      ${operate("Forget", "forget", "back")}${operate("Remove from server", "remove", "trash")}
      ${entry.web_url ? `<a class="btn" href="${esc(entry.web_url)}" target="_blank" rel="noopener">Open Web UI</a>` : ""}</div>
      <p class="${remote.error ? "status-alert" : "note"}" role="status">${esc(remote.feedback || status?.error)}</p>
      ${remote.logs ? `<pre class="sec-output" tabindex="0">${esc(remote.logs)}</pre>` : ""}
    </section>${backupPanel(entry, remote)}${gitPanel(entry, remote)}${reachPanel(entry, remote)}</div>`}`;
}

// The backups a deployment holds, newest first. Restoring one is done on the server (./admin backup restore).
function backupPanel(entry, remote) {
  if (!remote.backups && !remote.backupsLoading && !remote.backupsError) {
    remote.backupsLoading = true;
    api(remotePath(entry.id, "backup"))
      .then((result) => { remote.backups = result; }, (error) => { remote.backupsError = error.message; })
      .finally(() => { remote.backupsLoading = false; render(); });
  }
  const list = remote.backups?.backups || [];
  return `<section class="ov-panel"><h2>Backups</h2>${remote.backupsError ? `<p class="note status-alert">${esc(remote.backupsError)}</p>`
    : list.length ? `<ul class="help-links">${list.slice(0, 8).map((name) => `<li><code>${esc(name)}</code></li>`).join("")}</ul><p class="note">In ${esc(remote.backups.directory)}. Restoring is done on the server: ./admin backup restore.</p>`
      : '<p class="note">No backup yet. Back up stops the instance, copies it cold and starts it again.</p>'}</section>`;
}

// A long operation of a remote instance followed until it ends: backup or Web UI publication.
async function runRemoteJob(entry, operation, body = {}) {
  const remote = per(entry.id).remote ??= {};
  if (remote.jobRunning) return;
  if (operation === "backup" && !confirm(`Back up ${entry.alias}? It is stopped for the copy and started again.`)) return;
  if (operation === "publish" && !confirm(`Publish the Web UI of ${entry.source || "a local instance"} on ${entry.alias}?`)) return;
  remote.jobRunning = operation; remote.error = false; remote.feedback = "…"; render();
  const poll = operation === "backup" ? "backup?job=1" : operation;
  try {
    let job = await api(remotePath(entry.id, operation), "POST", body);
    while (job?.running) {
      remote.feedback = job.step; render();
      await new Promise((resolve) => setTimeout(resolve, 3000));
      job = await api(remotePath(entry.id, poll));
    }
    remote.error = !!job?.error; remote.feedback = job?.error || job?.step || "";
  } catch (error) { remote.error = true; remote.feedback = error.message; }
  remote.jobRunning = ""; remote.backups = null; render();
}

// The Git of a remote instance versioned on its branch instance/<name> (engine/README.md).
function gitPanel(entry, remote) {
  if (!remote.git && !remote.gitLoading && !remote.gitError) {
    remote.gitLoading = true;
    api(remotePath(entry.id, "git"))
      .then((git) => { remote.git = git; }, (error) => { remote.gitError = error.message; })
      .finally(() => { remote.gitLoading = false; render(); });
  }
  const git = remote.git;
  if (!git) return remote.gitError ? `<section class="ov-panel"><h2>Git</h2><p class="note status-alert">${esc(remote.gitError)}</p></section>` : "";
  if (!git.enabled) return `<section class="ov-panel"><h2>Git</h2><p class="note">Not versioned: the local instance was not a Git repository with an origin when it was deployed.</p></section>`;
  const busy = !!remote.gitBusy, status = git.status || {};
  const button = (text, op, glyph, disabled = false, primary = false) => `<button class="btn ${primary ? "primary" : ""}" data-remote-git="${op}" ${busy || disabled ? "disabled" : ""}>${icon(glyph, 16)}${esc(text)}</button>`;
  const connect = git.connected ? "" : git.transport === "https"
    ? `<form id="remote-git-connect" class="creation-fields"><label>Account name<input name="username" autocomplete="off" required></label><label>Token scoped to this repository<input name="token" type="password" autocomplete="off" required></label><button class="btn primary" type="submit" ${busy ? "disabled" : ""}>${icon("key", 16)}Connect Git</button></form><p class="note">The token is written on the server for this deployment only and never shown again.</p>`
    : git.host_keys?.length
      ? `<p class="note status-alert">First connection to this Git host: check that its SSH host key is the one the host publishes (for GitHub, GitLab or Codeberg, in their documentation) before trusting it. It is then recorded, and a later change is refused.</p><p>${git.host_keys.map((k) => `<code>${esc(k)}</code>`).join("<br>")}</p>${button("Trust this host key", "trust-host", "check", false, true)}`
      : `${git.public_key ? `<p class="note">Add this deploy key, with write access, to the repository on its Git host, then Publish the branch.</p><p><code>${esc(git.public_key)}</code> <button class="btn" data-copy-text="${esc(git.public_key)}">${icon("copy", 14)}Copy</button></p>` : ""}${button(git.public_key ? "Connect again" : "Connect Git", "connect", "key", false, !git.public_key)}`;
  const changes = (status.changes || []).length;
  return `<section class="ov-panel"><h2>Git</h2>
    <dl class="deployment-checks key-facts"><div><dt>Branch</dt><dd><code>${esc(git.branch)}</code></dd></div><div><dt>Repository</dt><dd><code>${esc(git.url)}</code></dd></div>
    <div><dt>Server checkout</dt><dd>${status.head ? `${esc(status.head.slice(0, 12))} · ${changes ? changes + " changed file(s)" : "clean"}` : esc(git.status_error || "unknown")}</dd></div></dl>
    ${connect}
    ${git.connected || git.public_key ? `<div class="action-row">${button("Publish branch", "publish", "external")}${button("Pull", "pull", "refresh", false, true)}${button("Push", "push", "check", !changes)}${button("Refresh", "refresh", "check")}</div>` : ""}
    <p class="${remote.gitJobError ? "status-alert" : "note"}" role="status">${esc(remote.gitFeedback || "")}</p></section>`;
}

async function runRemoteGit(entry, operation, body = {}) {
  const remote = per(entry.id).remote ??= {};
  if (operation === "refresh") { remote.git = null; remote.gitError = ""; render(); return; }
  // The host key the person checked is sent back: the server records it only if it is still the one offered.
  if (operation === "trust-host") { body = { host_keys: (remote.git?.host_keys || []).join(",") }; operation = "connect"; }
  if (operation === "push") {
    if (!confirm(`Push the changes made on ${entry.alias}? It is stopped while they are committed, started again, then the branch is pushed.`)) return;
    const message = await askText("Commit message for the changes made on the server:", { confirmLabel: "Commit and push" });
    if (!message || !message.trim()) return;
    body = { message: message.trim() };
  }
  if (operation === "pull" && !confirm(`Pull ${remote.git?.branch} on ${entry.alias}? It is checked, backed up, stopped, advanced and started again; it returns to the previous state if it fails.`)) return;
  remote.gitBusy = true; remote.gitJobError = false; remote.gitFeedback = "…"; render();
  try {
    if (operation === "connect") {
      remote.git = await api(remotePath(entry.id, "git/connect"), "POST", body);
      remote.gitFeedback = remote.git.connected && remote.git.transport === "https" ? "Connected. Publish the branch to create it on the repository." : "";
    } else {
      let job = await api(remotePath(entry.id, "git/" + operation), "POST", body);
      while (job?.running) {
        remote.gitFeedback = job.step; render();
        await new Promise((resolve) => setTimeout(resolve, 3000));
        job = await api(remotePath(entry.id, "git/" + operation));
      }
      remote.gitJobError = !!job?.error; remote.gitFeedback = job?.error || job?.step || "";
      remote.git = null;
    }
  } catch (error) { remote.gitJobError = true; remote.gitFeedback = error.message; }
  remote.gitBusy = false; render();
}

// What another instance needs to reach a remote instance served at an origin
// (engine/README.md, "A reachable server instance").
function reachPanel(entry, remote) {
  if (!entry.web_url) return "";
  if (!remote.identity && !remote.identityLoading && !remote.identityError) {
    remote.identityLoading = true;
    api(remotePath(entry.id, "security/identity-info"), "POST", {})
      .then((identity) => { remote.identity = identity; }, (error) => { remote.identityError = error.message; })
      .finally(() => { remote.identityLoading = false; render(); });
  }
  const id = remote.identity, endpoint = entry.web_url.replace(/\/$/, "") + "/brique/msg";
  const register = id && `brique-sec principal add ${id.instance_id} --kind instance --key ${id.message_public_key}`;
  const row = (term, value) => `<div><dt>${term}</dt><dd><code>${esc(value)}</code> <button class="btn" data-copy-text="${esc(value)}">${icon("copy", 14)}Copy</button></dd></div>`;
  return `<section class="ov-panel"><h2>Reach this instance</h2><p class="note">What another instance needs to reach this one. On that instance, add a principal of kind instance with this key, then a remote destination with this endpoint and instance name.</p>
    ${id ? `<dl class="deployment-checks key-facts">${row("Instance name", id.instance_id)}${row("Endpoint", endpoint)}${row("Public signing key", id.message_public_key)}${row("Registration command", register)}</dl>`
      : `<p class="note">${esc(remote.identityError || "Reading its identity over SSH…")}</p>`}</section>`;
}

// Update moves the remote instance to this Launcher's Brique version: image built on the server from the instance as
// it is there, then a runtime switch with backup and automatic return to the previous image (engine/README.md).
async function updateRemote(entry) {
  const remote = per(entry.id).remote ??= {};
  if (remote.updating || !confirm(`Update ${entry.alias} on ${entry.host} to this Launcher's Brique version? It is backed up, stopped, switched and started; the previous image comes back if the new one fails.`)) return;
  remote.updating = true; remote.error = false; remote.feedback = "Starting the update…"; render();
  try {
    let job = await api(remotePath(entry.id, "update"), "POST", {});
    while (job?.running) {
      remote.feedback = job.step; render();
      await new Promise((resolve) => setTimeout(resolve, 4000));
      job = await api(remotePath(entry.id, "update"));
    }
    remote.error = !!job?.error; remote.feedback = job?.error || job?.step || "";
  } catch (error) { remote.error = true; remote.feedback = error.message; }
  remote.updating = false; render();
}

// Forget takes it out of the Remote list only; Remove from server also stops its containers and deletes its directory.
async function removeRemote(entry, fromServer) {
  const question = fromServer
    ? `Remove ${entry.alias} from ${entry.host}? Its containers are stopped and ${entry.directory} is deleted with its world, keys and data, and with its backups (${entry.directory}/backups). Its images stay in the server's Docker. This cannot be undone.`
    : `Forget ${entry.alias}? It stays installed and running on ${entry.host}; Add remote registers it again.`;
  if (!confirm(question)) return;
  // The backups hold the world, the keys and the data: keeping them moves them beside the directory, on the server.
  const keepBackups = fromServer && confirm(`Keep the backups of ${entry.alias} on ${entry.host}? OK moves them to ${entry.directory}-backups-<date> before the removal; Cancel deletes them with the instance.`);
  if (fromServer) {
    const typed = await askText(`Type the instance name (${entry.alias}) to confirm the removal${keepBackups ? " (its backups are kept)" : " with its backups"}.`, { confirmLabel: "Remove from server", placeholder: entry.alias });
    if (typed === null) return;
    // A wrong name says so: the removal stays undone, and the page says why.
    if (typed.trim() !== entry.alias) { const remote = per(entry.id).remote ??= {}; remote.error = true; remote.feedback = `Not removed: the name typed is not ${entry.alias}.`; render(); return; }
  }
  const remote = per(entry.id).remote ??= {};
  remote.busy = true; remote.error = false; remote.feedback = fromServer ? "Removing it from the server…" : "Forgetting it…"; render();
  try {
    const result = await api(remotePath(entry.id, "remove"), "POST", { delete_from_server: fromServer, keep_backups: keepBackups });
    await refresh();
    navigate("home");
    // The Remote entry is gone: the home page says what happened to it, until the next navigation.
    state.notice = fromServer
      ? `${entry.alias} was removed from ${entry.host}: its containers are stopped and ${entry.directory} is deleted.${result?.kept_backups ? ` Its backups are kept in ${result.kept_backups}.` : ""}`
      : `${entry.alias} was forgotten: it is still installed and running on ${entry.host}, in ${entry.directory}. Add remote registers it again.`;
    render();
  } catch (error) { remote.error = true; remote.feedback = error.message; remote.busy = false; render(); }
}

async function operateRemote(entry, operation) {
  if (operation === "update") return updateRemote(entry);
  if (operation === "forget" || operation === "remove") return removeRemote(entry, operation === "remove");
  if (operation === "backup" || operation === "publish") return runRemoteJob(entry, operation);
  // A start waits for the containers, the launcher, the engine and the proxy: it runs as a job, then the state is read.
  if (operation === "start" || operation === "restart") { await runRemoteJob(entry, operation); return operateRemote(entry, "status"); }
  const remote = per(entry.id).remote ??= {};
  if (remote.busy) return;
  if (operation === "stop" && !confirm(`Stop ${entry.alias} on ${entry.host}?`)) return;
  remote.busy = true; remote.error = false; remote.feedback = "Connecting over SSH…"; render();
  try {
    const read = ["status", "logs"].includes(operation);
    const result = await api(remotePath(entry.id, operation), read ? "GET" : "POST", read ? undefined : {});
    if (operation === "logs") remote.logs = result.output || "No logs.";
    else remote.status = result;
    remote.feedback = "";
  } catch (error) { remote.error = true; remote.feedback = error.message; }
  finally { remote.busy = false; render(); }
}

const remoteRegistration = { host: "", directory: "", busy: false, error: "" };
function remoteAddView() {
  const d = remoteRegistration;
  return `<header class="view-heading"><h1>Add remote deployment</h1></header><div class="creation-scroll">
    <form id="remote-register" class="ov-panel creation-fields">
      <label>SSH host<input name="host" value="${esc(d.host)}" placeholder="my-server or user@hostname" required></label>
      <label>Deployment directory<input name="directory" value="${esc(d.directory)}" placeholder="/srv/brique/my-instance" required></label>
      <button class="btn primary" type="submit" ${d.busy ? "disabled" : ""}>Add remote</button>
      <p class="status-alert" role="status">${esc(d.error)}</p>
    </form></div>`;
}

async function registerRemote(form) {
  const d = remoteRegistration;
  if (d.busy) return;
  d.host = form.elements.host.value.trim(); d.directory = form.elements.directory.value.trim();
  d.busy = true; d.error = ""; render();
  try { const result = await api("/api/remotes", "POST", { host: d.host, directory: d.directory }); await refresh(); navigate("remote", result.id); }
  catch (error) { d.error = error.message; }
  finally { d.busy = false; render(); }
}

// ---- Instance view

function instanceView() {
  const i = current();
  if (!i) return views.home();
  return `<header class="view-heading"><div><h1>${esc(i.alias)}</h1><span class="instance-status"><span class="dot ${running(i) ? "running" : ""}"></span>${esc(label(i))} · ${i.prepared ? "Prepared instance" : "Local instance"}</span></div></header><nav class="view-tabs" aria-label="Instance sections">${["Overview", "Models", ...(i.prepared ? [] : ["BriqueSec", "Deployment"])].map((t) => `<button data-tab="${t}" class="${state.tab === t ? "active" : ""}" aria-current="${state.tab === t ? "page" : "false"}">${t}</button>`).join("")}</nav>${state.tab === "Models" ? modelView(i) : state.tab === "BriqueSec" ? securityView(i) : state.tab === "Deployment" ? deploymentView(i) : localOverview(i)}`;
}

// ---- Settings (D6): browsers, diagnosis and appearance

const settingsState = { selected: "", feedback: "", diagnosis: null, address: "", section: null, drafts: new Map(), loading: false };
const EDITOR_KEY = "brique-launcher-editor";
function editorPreference() {
  try { return localStorage.getItem(EDITOR_KEY) || "vscode"; } catch { return "vscode"; }
}
function saveEditorPreference(host) {
  try { localStorage.setItem(EDITOR_KEY, host); } catch { /* this page only */ }
}
const THEME_KEY = "brique-launcher-theme";
function theme() { try { return localStorage.getItem(THEME_KEY) || "system"; } catch { return "system"; } }
function setTheme(choice) {
  if (choice === "light" || choice === "dark") document.documentElement.dataset.theme = choice; else delete document.documentElement.dataset.theme;
  try { if (choice === "light" || choice === "dark") localStorage.setItem(THEME_KEY, choice); else localStorage.removeItem(THEME_KEY); } catch { /* this page only */ }
}
async function loadBrowsers() {
  if (settingsState.loading) return;
  settingsState.loading = true;
  try { settingsState.section = await api("/api/browser"); } catch (error) { settingsState.feedback = error.message; }
  settingsState.loading = false;
  render();
}
const settingBtn = (text, op, glyph, primary = false, disabled = false) => `<button class="btn ${primary ? "primary" : ""}" data-setting="${esc(op)}" ${disabled ? "disabled" : ""}>${icon(glyph, 16)}${esc(text)}</button>`;
function browserDraft(b) {
  if (!settingsState.drafts.has(b.name)) settingsState.drafts.set(b.name, { instances: [...b.instances], identity: b.identity || "" });
  return settingsState.drafts.get(b.name);
}
function settingsView() {
  const header = `<header class="view-heading accent-title"><div><h1>Settings</h1><span class="note">Launcher configuration</span></div></header>`;
  const diagnosis = settingsState.diagnosis;
  return `<div class="settings-shell">${header}<div class="settings-scroll"><section class="settings-diagnosis settings-first"><div class="settings-head"><div><h2>Connection diagnosis</h2></div></div><p class="note">Check a remote peer independently of the local instances: DNS, connection, TLS certificate and HTTP response. It does not verify a Brique identity, a key or a right.</p><form id="settings-diagnose"><input name="address" aria-label="Peer address" required placeholder="peer.example.org:8443" value="${esc(settingsState.address)}"><button class="btn primary" type="submit">${icon("play", 16)}Diagnose</button></form>${diagnosis ? `<dl class="deployment-checks">${(diagnosis.steps || []).map((s) => `<div><dt>${esc(s.name)}</dt><dd>${esc([s.status, s.duration_ms !== undefined ? s.duration_ms + " ms" : "", s.code || "", s.status === "ok" ? "" : s.message || ""].filter(Boolean).join(" · "))}</dd></div>`).join("")}</dl><p class="settings-feedback">${esc(diagnosis.ok ? "The peer answers. Its identity and signature are not verified." : diagnosis.error || "A step failed.")}</p>` : ""}</section><section class="settings-diagnosis"><div class="settings-head"><div><h2>Appearance</h2></div></div><div class="appearance-row"><label class="field">Theme<select data-theme-choice>${opts([["system", "Follow the system"], ["dark", "Dark"], ["light", "Light"]], theme())}</select></label><span class="note">Light and dark share the same layout. The choice is kept in this browser.</span></div></section></div></div>`;
}

// ---- Browser extension: why it exists, which instances it reaches, the one that signs, how to install it.

function extensionInstallSteps(b) {
  const copy = settingBtn("Copy path", "copy", "copy"), page = settingBtn(b.family === "firefox" ? "Open about:debugging" : "Open extensions page", "extensions", "external", false, !b.installed);
  const folder = `<div class="settings-folder"><code>${esc(b.folder)}</code>${copy}</div>`;
  if (b.family === "firefox") return `<ol class="extension-steps">
    <li><strong>Copy the folder path.</strong> It is the only thing to copy: the Launcher has already registered the extension with Brique.${folder}</li>
    <li><strong>Open the debugging page of Firefox</strong> (<code>about:debugging</code>), then <em>This Firefox</em>. ${page}</li>
    <li><strong>Load Temporary Add-on…</strong>, go to the copied folder, and choose its <code>manifest.json</code>.</li>
    <li><strong>Firefox removes a temporary add-on when it quits</strong>: load it again after each restart of Firefox.</li></ol>`;
  return `<ol class="extension-steps">
    <li><strong>Copy the folder path.</strong> It is the only thing to copy: the Launcher has already registered the extension with Brique.${folder}</li>
    <li><strong>Open the extensions page</strong> of ${esc(b.label)} (<code>${b.name === "brave" ? "brave://extensions" : "chrome://extensions"}</code>). ${page}</li>
    <li><strong>Turn on Developer mode</strong>, at the top right of that page.</li>
    <li><strong>Load unpacked</strong>, then choose the copied folder.</li>
    <li><strong>Check its identifier.</strong> The Brique extension appears with the identifier <code>${esc(b.extension_id)}</code>. If the browser shows another one, the folder loaded is not this one.</li>
    <li><strong>After each Update here</strong>, select the reload arrow of the extension on that page.</li></ol>`;
}

function extensionView() {
  const section = settingsState.section;
  const header = `<header class="view-heading accent-title"><div><h1>Browser extension</h1><span class="note">Use your Brique instances from web pages</span></div></header>`;
  if (!section) { if (!settingsState.loading) void loadBrowsers(); return `<div class="settings-shell">${header}<p class="note">${esc(settingsState.feedback || "Loading…")}</p></div>`; }
  const browsers = section.browsers;
  if (!browsers.some((x) => x.name === settingsState.selected)) settingsState.selected = browsers.find((x) => x.associated)?.name || browsers.find((x) => x.installed)?.name || browsers[0]?.name || "";
  const b = browsers.find((x) => x.name === settingsState.selected), draft = b ? browserDraft(b) : null;
  const dirty = draft && JSON.stringify([[...draft.instances].sort(), draft.identity]) !== JSON.stringify([[...b.instances].sort(), b.identity || ""]);
  const why = `<section class="ov-panel extension-why"><div class="ov-heading heading-accent blue"><div><h2>Why this extension</h2></div></div>
    <p>A web page cannot reach your computer and holds no key. Pages published by Brique instances, yours or other people's, need a bridge to talk to your instances: this extension.</p>
    <ul><li>It lets a page in this browser send requests to the <strong>local instances</strong> you associate below.</li>
    <li>When a page addresses another instance, the <strong>signing identity</strong> signs the request with its key, so that instance knows it comes from you and applies the rights it gave you.</li>
    <li>The page never sees a key. The extension only relays; your instance checks the origin of the page before it answers.</li></ul>
    <p class="note">Without the extension, web pages work on their own and cannot use your instances. The Launcher opens the Web UI of an instance only in a browser whose extension is associated with it: until then, Web UI stays greyed out in its Open instance.</p></section>`;
  if (!b) return `<div class="settings-shell">${header}<div class="settings-scroll">${why}<p class="note">No supported browser (Chrome, Brave, Firefox) was found.</p></div></div>`;
  const instances = section.instances.length ? section.instances.map((alias) => `<label class="extension-instance"><input type="checkbox" data-browser-instance="${esc(alias)}" ${draft.instances.includes(alias) ? "checked" : ""}><span>${esc(alias)}</span>${draft.identity === alias ? '<small class="count">signs</small>' : ""}</label>`).join("") : '<p class="note">No instance runs from a runtime package yet (npm run setup): only those can be associated.</p>';
  const identity = draft.instances.length ? `<label class="field extension-identity">Signing identity<select data-browser-identity-select>${opts(draft.instances.map((alias) => [alias, alias]), draft.identity || draft.instances[0])}</select></label><p class="note">One signing identity per extension: the instance whose key signs every request this browser sends to other instances. It must be running when a page uses the extension.</p>` : '<p class="note">Tick at least one instance, then choose the one that signs.</p>';
  const label = !b.associated ? "Associate" : draft.instances.length ? "Update" : "Stop using the extension";
  const associate = `<section class="ov-panel"><div class="ov-heading heading-accent green"><div><h2>1 · Associate</h2><p>${b.associated ? "● Associated with " + esc(b.instances.join(", ")) : "Not associated yet"}</p></div></div>
    <p class="note">Tick the local instances this browser may reach. Associate prepares the extension for ${esc(b.label)} and registers it with Brique.</p>
    <div class="extension-instances">${instances}</div>${identity}
    <div class="action-row">${settingBtn(label, "associate", "link", true, !dirty || (!b.associated && !draft.instances.length))}</div></section>`;
  const install = `<section class="ov-panel"><div class="ov-heading heading-accent orange"><div><h2>2 · Install in ${esc(b.label)}</h2><p>${b.installed ? "Load the prepared folder once; the Launcher keeps it up to date." : "This browser was not found on this computer."}</p></div></div>
    ${b.associated ? extensionInstallSteps(b) : '<p class="note">Associate first: it prepares the folder to load.</p>'}</section>`;
  return `<div class="settings-shell">${header}<div class="settings-scroll"><div class="settings-grid"><nav class="browser-nav" aria-label="Browsers"><span class="note">Browsers</span>${browsers.map((x) => `<button class="btn ${x === b ? "active" : ""}" data-browser="${esc(x.name)}"><span>${esc(x.label)}<small>${x.associated ? "Associated" : x.installed ? "Not associated" : "Not installed"}</small></span></button>`).join("")}</nav><section class="settings-detail extension-detail">${why}${associate}${install}<div class="settings-feedback" role="status">${esc(settingsState.feedback || (dirty ? "Pending changes: select " + label + "." : ""))}</div></section></div></div></div>`;
}

async function settingOperate(op) {
  const section = settingsState.section, b = section?.browsers.find((x) => x.name === settingsState.selected);
  if (!b) return;
  const draft = browserDraft(b);
  try {
    if (op === "associate") {
      const instances = draft.instances.filter((alias) => section.instances.includes(alias));
      if (!instances.length) {
        // Unticking every instance ends the association: the extension then reaches no instance.
        if (!confirm(`No instance is ticked: the extension of ${b.label} will no longer reach any instance. Continue?`)) return;
        await api("/api/browser/dissociate", "POST", { browser: b.name });
        settingsState.drafts.delete(b.name);
        settingsState.feedback = `The extension of ${b.label} no longer reaches any instance. You can remove it from the browser.`;
      } else {
        const identity = draft.identity && instances.includes(draft.identity) ? draft.identity : instances[0];
        await api("/api/browser/associate", "POST", { browser: b.name, instances, identity });
        settingsState.drafts.delete(b.name);
        settingsState.feedback = b.associated ? `Updated. Reload the extension in ${b.label} to apply it.` : `Associated. Now install it in ${b.label} (step 2).`;
      }
    } else if (op === "extensions") {
      await api("/api/browser/open", "POST", { browser: b.name, target: "extensions" });
      return;
    } else if (op === "copy") {
      await navigator.clipboard.writeText(b.folder).then(() => { settingsState.feedback = "Folder path copied."; }, () => { settingsState.feedback = "Copy failed: select the path and copy it."; });
      render();
      return;
    }
  } catch (error) { settingsState.feedback = error.message; }
  settingsState.section = null;
  await loadBrowsers();
}

// ---- Creation and registration (A2, A3)

const creationSteps = [
  ["security", "Signing key, local principals & security policy", "Initializing BriqueSec"],
  ["mcp", "MCP authority & private files", "Configuring MCP authority"],
  ["environments", "Environments", "Preparing environments"],
  ["dependencies", "Editor dependencies (npm)", "Installing npm dependencies"],
  ["wrappers", "Compiled wrappers", "Compiling wrappers"],
  ["publication", "Web publication", "Publishing the Web UI"],
  ["registration", "Registration", "Registering the instance"],
];
const emptyCreation = () => ({ name: "", source: "template", location: "", directory: "", phase: 0, busy: false, job: null, result: null, feedback: "", error: false });
const creationSessionKey = "brique-launcher-creation";
let creation = emptyCreation();
const createBtn = (text, op, glyph, primary = false, disabled = false) => `<button class="btn ${primary ? "primary" : ""}" data-create="${op}" ${disabled ? "disabled" : ""}>${icon(glyph, 16)}${esc(text)}</button>`;
function creationView() {
  const c = creation, phase = c.phase, activate = c.source === "folder";
  const available = activate ? (listing.create?.activation_available ?? listing.create?.available) : listing.create?.available;
  const steps = [
    activate ? ["inspect", "Existing instance folder", "Checking the instance folder"] : ["copy", "World structure & capacities", "Copying the template"],
    ...creationSteps,
  ];
  if (!c.location && listing.create?.parent) c.location = listing.create.parent;
  const target = c.location.replace(/\/$/, "") + "/" + c.name;
  const authority = c.result?.mcp_authority || {};
  const stageIndex = Math.max(0, steps.findIndex(([key]) => key === c.job?.stage));
  const stepState = (key, index) => {
    if (phase === 0 || phase === 1 && stageIndex < index) return "Pending";
    if (phase === 1) return stageIndex === index ? "Running…" : "Finished";
    if (key === "mcp") return authority.public_key ? "Done" : authority.skipped ? "Skipped" : "See warnings";
    if (key === "environments" && !c.result.environments_ready || key === "dependencies" && !c.result.dependencies_ready || key === "wrappers" && !c.result.wrappers_ready) return "See warnings";
    if (key === "publication") return c.result.publication === "published" ? "Done" : c.result.publication === "failed" ? "See warnings" : "Skipped";
    return "Done";
  };
  const preparationWarning = !!c.result?.warnings?.length;
  const webReady = c.result?.publication === "published";
  const commands = phase === 0 ? createBtn("Cancel", "cancel", "back") + createBtn(activate ? "Activate instance" : "Create instance", "begin", "plus", true, !available)
    : phase === 1 ? ""
      : createBtn("Open overview", "finish", "back") + createBtn("Open Models", "models", "external", !webReady)
        + (webReady ? createBtn("Open Web UI", "web", "globe", true) : "");
  const folder = activate
    ? `<label>Existing instance folder<input id="create-directory" value="${esc(c.directory)}" placeholder="/path/to/instance"></label><p class="creation-summary">Choose the folder containing <code>root/context.json</code>. The Launcher initializes it in place.</p>`
    : `<label>Parent directory<input id="create-location" value="${esc(c.location)}" placeholder="/path/to/instances"></label><p class="creation-summary">Instance directory<br><strong id="create-target">${esc(target)}</strong></p>`;
  const left = phase === 0
    ? `<div class="creation-fields"><label>Source<select id="create-source">${opts([["template", "Brique template"], ["folder", "Existing folder"]], c.source)}</select></label><label>${activate ? "Launcher alias" : "Instance name"}<input id="create-name" placeholder="my-brique" value="${esc(c.name)}" autocomplete="off" maxlength="64"></label>${folder}${available ? `<p class="creation-summary">Setup uses Go, Cargo, Python and npm installed on this computer. The Prolog environment also needs SWI-Prolog.</p>` : `<p class="creation-summary status-alert">Setup unavailable: ${esc(listing.create?.reason || "")}</p>`}</div>`
    : phase === 1 ? `<progress class="creation-progress" aria-label="Initialization stages completed" max="${steps.length}" value="${stageIndex}"></progress><p class="creation-summary" role="status"><strong>${steps[stageIndex][2]}</strong>${c.job?.current ? `<br><code>${esc(c.job.current)}</code> · ${c.job.index}/${c.job.total}` : ""}</p><p class="creation-summary">The first setup can take several minutes while build tools, Python and npm download dependencies.</p>`
      : `<div class="creation-fields"><p class="creation-summary"><strong>${esc(c.result.alias)}</strong><br>${esc(c.result.root)}</p>${authority.public_key ? `<p class="creation-summary">MCP authority created and authorized for ${esc((authority.wrappers || []).join(", "))}.</p>` : authority.skipped ? `<p class="creation-summary">MCP authority: ${esc(authority.skipped)}.</p>` : ""}${(c.result.warnings || []).map((w) => `<p class="creation-summary status-alert">${esc(w)}</p>`).join("")}${c.result.policy_notes?.length ? `<details class="creation-summary"><summary>What the access policy grants (${c.result.policy_notes.length} notes)</summary><p>These are the choices of the template for a local instance: local stays open, and you can restrict it in <code>security/access.json</code>, then apply with <code>brique-sec</code>. Defining capacities and controlling contexts amount to running code on this computer.</p><ul>${c.result.policy_notes.map((n) => `<li>${esc(n)}</li>`).join("")}</ul></details>` : ""}<p class="creation-summary"><strong>Next: models.</strong> The instance is registered but has no model yet. Its Models page (instance › Models) is where you add a provider, set its API key and configure Fast, Standard and Deep.</p><div class="action-row">${createBtn("Open Models", "models", "external", true)}</div></div>`;
  const title = ["Instance details", "Initializing instance", preparationWarning ? "Setup completed with warnings" : "Instance ready"][phase];
  const subtitle = [activate ? "Alias and existing folder" : "Name and parent directory", "Automatic setup", preparationWarning ? "" : webReady ? "Web UI published" : "Wrappers and environments prepared"][phase];
  const checklist = steps.map(([key, text], index) => {
    const status = stepState(key, index);
    return `<li class="${status === "Running…" ? "active" : status === "Done" ? "done" : ""}">${text}<small>${status}</small></li>`;
  }).join("");
  return `<div class="creation"><header class="view-heading accent-title"><div><h1>Create instance</h1><span class="note">Initialize a new local Brique world</span></div></header><nav class="creation-toolbar"><div class="creation-track" style="margin:0">${["Instance", "Initialization", "Models"].map((x, n) => n === 2 && phase === 2 ? `<button class="track-link active" data-create="models" title="Open the Models page of this instance">Models: configure ›</button>` : `<span class="${phase > n ? "done" : phase === n ? "active" : ""}">${x}</span>`).join("")}</div><div class="action-row">${commands}</div></nav><div class="creation-scroll"><div class="creation-layout"><section class="ov-panel"><div class="ov-heading heading-accent ${phase === 2 && !preparationWarning ? "green" : "blue"}"><div><h2>${title}</h2>${subtitle ? `<p>${subtitle}</p>` : ""}</div></div>${left}<p class="feedback ${c.error ? "status-alert" : ""}" role="status">${esc(c.feedback)}</p></section><section class="ov-panel"><ul class="creation-plan">${checklist}</ul><p class="creation-note">HTTPS certificates are configured when exposing the instance, not during local creation. No provider key is included.</p></section></div></div></div>`;
}

const emptyRegistration = () => ({ alias: "", root: "", autostart: false, feedback: "", busy: false });
let registration = emptyRegistration();
function registrationView() {
  const r = registration;
  return `<div class="creation"><header class="view-heading accent-title"><div><h1>Add existing</h1><span class="note">Register a local Brique instance</span></div></header><nav class="creation-toolbar"><span class="creation-track" style="margin:0">Local instance</span><div class="action-row"><button class="btn" data-register="cancel">${icon("back", 16)}Cancel</button><button class="btn primary" data-register="submit" ${r.busy ? "disabled" : ""}>${icon("plus", 16)}Register instance</button></div></nav><div class="creation-scroll"><div class="creation-layout"><section class="ov-panel"><div class="ov-heading heading-accent blue"><div><h2>Instance details</h2></div></div><div class="creation-fields"><label>Root folder<input id="register-root" data-register-field="root" placeholder="/path/to/instance/root" value="${esc(r.root)}" autocomplete="off"></label><label>Alias<input data-register-field="alias" placeholder="my-brique" value="${esc(r.alias)}" autocomplete="off" maxlength="64"></label><label style="display:flex;align-items:center;gap:8px"><input style="width:auto" type="checkbox" data-register-field="autostart" ${r.autostart ? "checked" : ""}> Start automatically with Launcher</label></div><p class="creation-summary">Registration references an existing world; it does not copy or move it.</p>${r.feedback ? `<p class="creation-summary status-alert" role="alert">${esc(r.feedback)}</p>` : ""}</section></div></div></div>`;
}

async function createOperate(op) {
  const c = creation;
  if (op === "cancel") { creation = emptyCreation(); return navigate("home"); }
  if (op === "finish" || op === "models" || op === "web") {
    const alias = c.result?.alias;
    try { sessionStorage.removeItem(creationSessionKey); } catch { /* optional */ }
    creation = emptyCreation();
    navigate("instance", alias, op === "models" ? "Models" : "Overview");
    if (op === "web" && current()?.alias === alias) return operate("web");
    return;
  }
  if (op !== "begin" || c.busy) return;
  c.name = c.name.trim(); c.location = c.location.trim(); c.directory = c.directory.trim();
  const activate = c.source === "folder";
  const directory = activate ? c.directory : c.location;
  if (!/^[a-z][a-z0-9._-]{0,63}$/.test(c.name) || !directory) { c.feedback = "Enter a name starting with a lower-case letter and a folder path."; c.error = true; return render(); }
  c.busy = true; c.phase = 1; c.job = null; c.feedback = ""; c.error = false; render();
  try {
    const request = activate ? { name: c.name, directory } : { name: c.name, parent: directory };
    c.job = await api("/api/create-instance", "POST", request);
    try { sessionStorage.setItem(creationSessionKey, JSON.stringify({ name: c.job.alias, source: c.source, location: c.location, directory: c.directory })); } catch { /* optional */ }
    await followInstanceCreation(c);
  } catch (error) { c.phase = 0; c.feedback = error.message; c.error = true; }
  c.busy = false; render();
}

async function followInstanceCreation(c) {
  const url = `/api/create-instance/${encodeURIComponent(c.name)}`;
  try {
    while (!state.stopped) {
      try {
        c.job = await api(url);
        c.feedback = "";
      } catch (error) {
        if (error.status === 404 || error.status === 401) throw error;
        c.feedback = "Reconnecting to the Launcher…";
      }
      if (c.job && !c.job.running) break;
      render(false);
      await new Promise((resolve) => setTimeout(resolve, 1000));
    }
    if (state.stopped) return;
    if (c.job.error || !c.job.result) throw new Error(c.job.error || "Creation did not return an instance.");
    c.result = c.job.result;
    try { localStorage.setItem(`brique-launcher-setup:${c.result.root}`, "[]"); } catch { /* optional */ }
    await refresh();
    if (!listing.instances.some((instance) => instance.alias === c.result.alias)) await refresh();
    c.phase = 2;
  } catch (error) {
    try { sessionStorage.removeItem(creationSessionKey); } catch { /* optional */ }
    c.phase = 0; c.feedback = error.message; c.error = true;
  } finally {
    c.busy = false;
    render(false);
  }
}

function resumeInstanceCreation() {
  let saved;
  try { saved = sessionStorage.getItem(creationSessionKey); } catch { return; }
  if (!saved) return;
  let details = { name: saved };
  try { details = JSON.parse(saved); } catch { /* previous versions stored the name alone */ }
  if (!details?.name) return;
  Object.assign(creation, details, { phase: 1, busy: true });
  navigate("create");
  void followInstanceCreation(creation);
}

async function registerOperate(op) {
  const r = registration;
  if (op === "cancel") { registration = emptyRegistration(); return navigate("home"); }
  const alias = r.alias.trim(), root = r.root.trim();
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(alias)) { r.feedback = "Enter a valid alias (lowercase letters, digits, dots, underscores or hyphens)."; return render(); }
  if (!root) { r.feedback = "Enter the existing instance root folder."; return render(); }
  r.busy = true; r.feedback = ""; render();
  try {
    await api("/api/instances", "POST", { alias, root, runtime: "", engine: "", autostart: r.autostart });
    registration = emptyRegistration();
    await refresh();
    navigate("instance", alias);
  } catch (error) { r.feedback = error.message; r.busy = false; render(); }
}

async function stopSupervisor() {
  let owned = [];
  try { owned = (await api("/api/instances")).instances.filter((x) => x.state !== "stopped" && x.owned).map((x) => x.alias); } catch { /* confirm anyway */ }
  if (!confirm("Stop the supervisor and every instance it manages?" + (owned.length ? "\n\nInstances to stop: " + owned.join(", ") + "." : ""))) return;
  try { await api("/api/shutdown", "POST", {}); } catch (error) { alert(error.message); return; }
  state.stopped = true;
  renderNavigation();
  document.getElementById("workspace").innerHTML = `<div class="home"><h1>Supervisor stopped</h1><p class="empty-message">${window.briqueDesktop ? "Choose Start supervisor to start it again." : "Open Brique Launcher to start again."}</p></div>`;
}

// startSupervisor asks the desktop application to start a supervisor and load its page in place of this one.
async function startSupervisor() {
  if (!window.briqueDesktop || state.starting) return;
  state.starting = true;
  renderNavigation();
  try { await window.briqueDesktop.startSupervisor(); }
  catch (error) { alert(error.message); }
  finally { state.starting = false; renderNavigation(); }
}

// ---- Rendering and navigation

const views = {
  add: registrationView, create: creationView, settings: settingsView, extension: extensionView, instance: instanceView, remote: remoteView, remoteAdd: remoteAddView,
  home: () => `<div class="home"><h1>Your Brique worlds</h1><p class="empty-message">${listing.instances.length ? "Select an instance or create a new Brique world." : "Welcome to Brique. Create or connect to a world in which information, knowledge and capacities can be structured, related and mobilized."}</p>${state.notice ? `<p class="note" role="status">${esc(state.notice)}</p>` : ""}</div>`,
};

let lastHtml = "";
// render draws the current view. A redraw that comes from polling (force false) waits while the person types in a
// field or chooses in a list, and leaves the page untouched when nothing changed, so focus and scroll stay.
function render(force = true) {
  renderNavigation();
  refreshContextHelp();
  const w = document.getElementById("workspace"), active = document.activeElement;
  if (!force && (popup || (w.contains(active) && ["INPUT", "SELECT", "TEXTAREA"].includes(active.tagName)))) return;
  const i = current();
  w.classList.toggle("settings-active", state.view === "settings" || state.view === "extension");
  w.classList.toggle("deployment-active", state.view === "instance" && state.tab === "Deployment" && !!i);
  w.classList.toggle("overview-active", state.view === "instance" && state.tab === "Overview" && !!i);
  w.classList.toggle("models-active", state.view === "instance" && state.tab === "Models" && !!i);
  w.classList.toggle("security-active", (state.view === "instance" && !!i || state.view === "remote") && state.tab === "BriqueSec");
  const html = (views[state.view] || views.home)();
  if (html === lastHtml) return;
  const focusKey = active && w.contains(active) ? (active.dataset.operation && "[data-operation=\"" + CSS.escape(active.dataset.operation) + "\"]") || (active.dataset.tab && "[data-tab=\"" + CSS.escape(active.dataset.tab) + "\"]") || (active.dataset.secTab && "[data-sec-tab=\"" + CSS.escape(active.dataset.secTab) + "\"]") || (active.id && "#" + CSS.escape(active.id)) : "";
  const scrollers = ".model-scroll, .sec-scroll, .settings-scroll, .creation-scroll, .deployment-scroll, .overview, .workspace-content";
  const scroll = [...w.querySelectorAll(scrollers)].map((n) => n.scrollTop).concat(w.scrollTop);
  closePicker();
  const typed = typedFields(w);
  w.innerHTML = html;
  lastHtml = html;
  restoreTypedFields(w, typed);
  refreshInferenceEndpoint(w);
  [...w.querySelectorAll(scrollers)].forEach((n, k) => { if (scroll[k]) n.scrollTop = scroll[k]; });
  w.scrollTop = scroll[scroll.length - 1] || 0;
  if (focusKey) w.querySelector(focusKey)?.focus({ preventScroll: true });
  refreshContextHelp();
}

// What the person typed in a field survives a render that an answer triggers (review F-13): a field keeps its value
// when the new page renders it with the same value as before, so it was not the state that changed it. Secrets stay
// in the page only, never in the state.
function fieldKey(el) {
  if (el.id) return "#" + el.id;
  return el.name && el.form?.id ? el.form.id + "/" + el.name : "";
}
function typedFields(root) {
  const typed = new Map();
  for (const el of root.querySelectorAll("input, textarea")) {
    if (["checkbox", "radio", "file", "hidden", "submit", "button"].includes(el.type)) continue;
    const key = fieldKey(el);
    if (key && el.value !== el.defaultValue) typed.set(key, { value: el.value, rendered: el.defaultValue });
  }
  return typed;
}
function restoreTypedFields(root, typed) {
  if (!typed.size) return;
  for (const el of root.querySelectorAll("input, textarea")) {
    const kept = typed.get(fieldKey(el));
    if (kept && el.defaultValue === kept.rendered && el.value === el.defaultValue) el.value = kept.value;
  }
}

function leaveModels() {
  const i = viewed(), m = i && per(i.alias).models;
  if ((state.view === "instance" || state.view === "remote") && state.tab === "Models" && m && modelDirty(m)) {
    if (!confirm("The model configuration has unsaved changes. Leave and discard them?")) return false;
    m.draft = JSON.parse(m.saved);
  }
  return true;
}

function navigate(view, selected = null, tab = "Overview") {
  if (!leaveModels()) return;
  state.view = view; state.selected = selected; state.tab = tab; state.notice = "";
  if (view === "settings" || view === "extension") { settingsState.section = null; settingsState.feedback = ""; }
  render();
  if (view === "instance" && tab === "Models" && catalogStatus === "idle") void loadCatalog();
  if (view === "instance" && selected) void refreshMcp(selected);
  if (view === "remote" && remoteItem()) void operateRemote(remoteItem(), "status");
}

// ---- Events

document.addEventListener("click", async (e) => {
  const b = e.target.closest("button");
  if (popup && !popup.el.contains(e.target) && !popup.anchor.contains(e.target)) closePicker();
  if (!b || b.disabled) return;
  const i = current() || remoteSecurityInstance();
  if (b.dataset.grantPreset) { for (const box of b.closest("fieldset").querySelectorAll('input[type="checkbox"]')) box.checked = GRANT_PRESETS[b.dataset.grantPreset].includes(box.value); }
  else if (b.dataset.secTab) { const m = secState(i); m.tab = b.dataset.secTab; m.editor = null; m.output = ""; m.feedback = ""; render(); }
  else if (b.dataset.secPrincipal) { const m = secState(i); m.selected = b.dataset.secPrincipal; m.editor = null; m.output = ""; render(); }
  else if (b.dataset.catalogChoice) chooseCatalog(b.dataset.catalogChoice);
  else if (b.dataset.modelPicker !== undefined) { if (popup?.anchor === b) closePicker(); else openPicker(b, "model", b.dataset.modelPicker); }
  else if (b.dataset.modelProvider) { const m = modelState(i); m.selected = b.dataset.modelProvider; m.keyEdit = false; m.feedback = ""; render(); }
  else if (b.dataset.remote) navigate("remote", b.dataset.remote);
  else if (b.dataset.remoteTab) {
    if (!leaveModels()) return;
    state.tab = b.dataset.remoteTab; render();
    if (state.tab === "Models" && catalogStatus === "idle") void loadCatalog();
    // The Models of a remote instance need its engine running: read its state once if it is not known yet.
    if (state.tab === "Models" && !per(state.selected).remote?.status) void operateRemote(remoteItem(), "status");
  }
  else if (b.dataset.remoteOperation) void operateRemote(remoteItem(), b.dataset.remoteOperation);
  else if (b.dataset.instance) navigate("instance", b.dataset.instance, state.selected === b.dataset.instance ? state.tab : "Overview");
  else if (b.dataset.tab) { if (!leaveModels()) return; state.tab = b.dataset.tab; render(); if (state.tab === "Models" && catalogStatus === "idle") void loadCatalog(); if (state.tab === "Overview") void refreshMcp(i.alias); }
  else if (b.dataset.copyText !== undefined) copy(b.dataset.copyText, null);
  else if (b.dataset.remoteGit) void runRemoteGit(remoteItem(), b.dataset.remoteGit);
  else if (b.dataset.operation) {
    const kind = state.view === "remote" ? remoteOperationKind(b.dataset.operation) : "";
    if (kind === "security") void secOperate(b.dataset.operation.slice(4), i);
    else if (kind === "models") void operateModel(b.dataset.operation, i);
    else if (state.view !== "remote") operate(b.dataset.operation);
  }
  else if (b.dataset.browser) { settingsState.selected = b.dataset.browser; settingsState.feedback = ""; render(); }
  else if (b.dataset.setting) settingOperate(b.dataset.setting);
  else if (b.dataset.create) createOperate(b.dataset.create);
  else if (b.dataset.register) registerOperate(b.dataset.register);
  else if (b.dataset.action === "supervisor") void (b.dataset.label === "Start supervisor" ? startSupervisor() : stopSupervisor());
  else if (b.dataset.action) navigate(b.dataset.action);
});

document.addEventListener("change", async (e) => {
  const t = e.target, i = current();
  if (t.id === "create-source") { creation.source = t.value; creation.feedback = ""; creation.error = false; render(); }
  else if (t.matches("[data-model-default]")) { const m = modelState(viewed()); m.draft[t.dataset.modelDefault] = t.value; m.feedback = ""; render(); }
  else if (t.matches("[data-model-effort]")) { const m = modelState(viewed()), route = m.draft.providers[m.selected].levels[t.dataset.modelEffort]; if (t.value) route.effort = t.value; else delete route.effort; m.feedback = ""; render(); }
  else if (t.matches("[data-model-connection]")) { const instance = viewed(), m = modelState(instance); m.draft.providers[m.selected].connection[t.dataset.modelConnection] = t.value.trim(); m.verified.delete(m.selected); void loadCredentials(instance.alias); render(); }
  else if (t.matches("[data-autostart]")) {
    t.disabled = true;
    try { await api(instancePath(i.alias, "autostart"), "POST", { enabled: t.checked }); i.autostart = t.checked; }
    catch (error) { t.checked = !t.checked; feedback(i.alias, error.message, true); }
    t.disabled = false;
  }
  else if (t.dataset.browserInstance) { const b = settingsState.section.browsers.find((x) => x.name === settingsState.selected), d = browserDraft(b), id = t.dataset.browserInstance; if (t.checked) { d.instances.push(id); if (!d.identity) d.identity = id; } else { d.instances = d.instances.filter((x) => x !== id); if (d.identity === id) d.identity = d.instances[0] || ""; } settingsState.feedback = ""; render(); }
  else if (t.matches("[data-browser-identity-select]")) { const b = settingsState.section.browsers.find((x) => x.name === settingsState.selected); browserDraft(b).identity = t.value; settingsState.feedback = ""; render(); }
  else if (t.matches("[data-theme-choice]")) setTheme(t.value);
});

document.addEventListener("input", (e) => {
  if (e.target.id === "instance-alias" && current()) per(state.selected).aliasDraft = e.target.value;
  const t = e.target;
  if (t.matches("[data-model-connection]")) refreshInferenceEndpoint(t.closest(".model-provider-detail"));
  else if (t.id === "create-directory") creation.directory = t.value;
  else if (t.id === "create-name" || t.id === "create-location") { creation[t.id === "create-name" ? "name" : "location"] = t.value; const node = document.getElementById("create-target"); if (node) node.textContent = creation.location.replace(/\/$/, "") + "/" + creation.name; }
  else if (t.dataset.registerField) registration[t.dataset.registerField] = t.type === "checkbox" ? t.checked : t.value;
  else if (t.dataset.deployField) {
    const d = per(current().alias).deployment, field = t.dataset.deployField;
    d[field] = t.type === "checkbox" ? t.checked : t.value;
    if (field === "build_on") render();
    if (["host", "directory"].includes(field) && d.result) {
      d.result = null; d.job = null; d.feedback = ""; d.error = false;
      render();
      const input = document.querySelector(`[data-deploy-field="${field}"]`);
      if (input) { input.focus(); input.setSelectionRange(t.selectionStart, t.selectionEnd); }
    }
  }
});

document.addEventListener("submit", async (e) => {
  e.preventDefault();
  if (e.target.id === "instance-alias-form") return changeInstanceAlias(current(), e.target.elements.alias.value.trim());
  if (e.target.id === "sec-editor") return submitSecEditor(e.target);
  if (e.target.id === "deployment-form") return checkDeployment(current());
  if (e.target.id === "remote-git-connect") {
    const values = Object.fromEntries(new FormData(e.target));
    for (const input of e.target.querySelectorAll("input")) input.value = "";
    return runRemoteGit(remoteItem(), "connect", { username: values.username.trim(), token: values.token });
  }
  if (e.target.id === "remote-register") return registerRemote(e.target);
  if (e.target.id === "settings-diagnose") {
    settingsState.address = e.target.elements.address.value.trim();
    try { settingsState.diagnosis = await api("/api/diagnose", "POST", { address: settingsState.address }); }
    catch (error) { settingsState.diagnosis = { steps: [], error: error.message }; }
    render();
  }
});

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") { closePicker(); if (!document.getElementById("context-help").hidden) toggleContextHelp(false); }
  if (e.key === "Enter" && e.target.id === "provider-key") { e.preventDefault(); void operate("model-key-save"); }
});
window.addEventListener("resize", closePicker);
document.addEventListener("scroll", (e) => { if (popup && !popup.el.contains(e.target)) closePicker(); }, true);
window.addEventListener("beforeunload", (e) => { const i = viewed(), m = i && per(i.alias).models; if (m && modelDirty(m)) e.preventDefault(); });

// ---- Contextual help: help.js describes the screen from this summary of the real state.

function helpContext() {
  const i = current() || remoteSecurityInstance(), ctx = { view: state.view, tab: state.tab, supervisorUp: listing.supervisor_up, instanceCount: listing.instances.length };
  if (state.view === "create") ctx.creation = { phase: creation.phase, warnings: !!creation.result?.warnings?.length, unavailable: listing.create?.available ? "" : listing.create?.reason || "" };
  if (!["instance", "remote"].includes(state.view) || !i) return ctx;
  const s = per(i.alias);
  ctx.instance = { state: i.state, running: running(i), owned: i.owned, busy: BUSY.has(i.state), error: i.error, publication: i.publication,
    publishing: i.publishing?.state === "running", workspaceFailed: i.workspace?.state === "failed", extension: !!i.browser };
  ctx.mcp = mcp.get(i.alias)?.states;
  const m = s.models;
  if (state.tab === "Models") ctx.models = !m?.draft ? { loaded: false, error: m?.loadError } : {
    loaded: true, dirty: modelDirty(m), pending: m.pending && m.running, conflict: m.conflict,
    defaultOk: !!m.draft.providers[m.draft.default_provider]?.levels?.[m.draft.default_level]?.model,
    providers: Object.entries(m.draft.providers).map(([id, entry]) => ({ name: providerName(id), connection: !!entry.connection,
      keyState: entry.connection?.authentication === "none" ? "not_required" : m.credentials[id]?.state, levels: LEVELS.some((l) => entry.levels?.[l]?.model) })),
  };
  const d = s.deployment;
  if (state.tab === "Deployment" && d) ctx.deployment = { checked: !!d.result, running: !!d.job?.running, step: d.job?.step || "", remote: !!d.job?.remote,
    error: d.job?.error || (d.error ? d.feedback : ""), pause: !!d.pause_source };
  if (state.view === "remote") {
    const r = s.remote || {};
    ctx.remote = { state: r.status?.state, error: r.error ? r.feedback : r.status?.error || "" };
    ctx.instance.running = r.status?.state === "ready";
  }
  const sec = s.security;
  if (state.tab === "BriqueSec" && sec) {
    ctx.secTab = sec.tab;
    ctx.editor = sec.editor?.op;
    const p = sec.inventory?.principals.find((x) => x.id === sec.selected);
    const endpoints = p?.peer ? (p.peer.endpoints?.length ? p.peer.endpoints : p.peer.target ? [{ name: "" }] : []) : [];
    ctx.security = {
      error: sec.error ? sec.feedback : "", source: sec.source, reviewed: !!sec.review,
      missingValues: (sec.inventory?.secrets || []).filter((x) => !x.stored && !sec.modelKeys.has(x.name)).length,
      keyWaiting: !!(sec.keys?.active_generation && sec.keys.installed_generation !== sec.keys.active_generation), keyPrepared: !!sec.keys?.prepared,
      tlsExpired: (sec.tls?.trusted || []).some((c) => c.problem),
      principal: p && { id: p.id, kind: p.kind, keyed: !["local", "public"].includes(p.kind), keys: p.keys.length, destinations: endpoints.length,
        unnamed: endpoints.some((e) => !e.name), rights: p.grants.length + (p.actors || []).reduce((n, a) => n + a.grants.length, 0) },
    };
  }
  return ctx;
}

function refreshContextHelp() {
  if (document.getElementById("context-help").hidden) return;
  const help = helpFor(helpContext());
  document.getElementById("help-title").textContent = help.title;
  const content = document.getElementById("help-content"), html = renderHelp(help);
  if (content.dataset.html === html) return;
  const open = new Set([...content.querySelectorAll("details[open] > summary")].map((x) => x.textContent));
  content.innerHTML = html; content.dataset.html = html;
  for (const summary of content.querySelectorAll("details > summary")) if (open.has(summary.textContent)) summary.parentElement.open = true;
}
function toggleContextHelp(open) {
  const panel = document.getElementById("context-help"), button = document.getElementById("help-toggle");
  panel.hidden = !open; button.setAttribute("aria-expanded", String(open));
  if (open) refreshContextHelp();
}
document.getElementById("help-toggle").addEventListener("click", () => toggleContextHelp(document.getElementById("context-help").hidden));
document.getElementById("help-close").addEventListener("click", () => { toggleContextHelp(false); document.getElementById("help-toggle").focus(); });

// ---- Polling

let refreshTask;
function refresh() {
  if (state.stopped) return Promise.resolve();
  refreshTask ??= (async () => {
    try { listing = { remotes: [], ...await api("/api/instances") }; }
    catch { listing = { ...listing, supervisor_up: false }; }
    const i = current();
    if (state.view === "instance" && !i && !ui.get(state.selected)?.aliasBusy) { state.view = "home"; state.selected = null; }
    if (i && state.view === "instance") {
      if (state.tab === "Overview") void refreshMcp(i.alias);
      if (per(i.alias).logsOpen) void refreshLogs(i.alias);
      const d = per(i.alias).deployment;
      if (state.tab === "Deployment") {
        try {
          const job = await api(instancePath(i.alias, "deployment"));
          if (job.step) {
            const draft = d || (per(i.alias).deployment = { host: job.target?.host || "", directory: job.target?.directory || "", alias: i.alias });
            if (draft.job?.running && job.remote) listing.remotes = listing.remotes.some(r => r.id === job.remote.id) ? listing.remotes : [...listing.remotes, job.remote];
            if (!draft.busy && followsDeployment(job, draft)) draft.job = job;
          }
        } catch { /* the next refresh will retrieve the job */ }
      }
    }
    render(false);
  })().finally(() => { refreshTask = undefined; });
  return refreshTask;
}

setTheme(theme());
render();
resumeInstanceCreation();
void refresh();
setInterval(refresh, 3000);
window.briqueLauncher = { state, navigate };
