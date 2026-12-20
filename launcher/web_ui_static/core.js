// Shared primitives of the Launcher page: the access token, API calls, element creation and labels.

// The token comes in the URL fragment the first time (`brique-launcher ui` prints it) and is then
// kept in this browser, so the plain address works as a bookmark. It is removed from the address bar.
let token = new URLSearchParams(location.hash.slice(1)).get("token") || "";
try {
  if (token) localStorage.setItem("brique-launcher-token", token);
  else token = localStorage.getItem("brique-launcher-token") || "";
} catch (_) { /* storage unavailable: the token stays in memory only */ }
history.replaceState(null, "", location.pathname);

export const STATE_LABELS = {
  stopped: "stopped", resolving_runtime: "preparing", starting_engine: "starting the engine",
  waiting_engine: "waiting for the engine", starting_web: "starting the web host", ready: "ready",
  stopping: "stopping", failed: "failed", interrupted: "interrupted", unknown: "unavailable",
};
export const BUSY = new Set(["resolving_runtime", "starting_engine", "waiting_engine", "starting_web", "stopping"]);

export const $ = (id) => document.getElementById(id);

export async function api(path, method = "GET", body) {
  const response = await fetch(path, {
    method,
    headers: { Authorization: "Bearer " + token, ...(body ? { "Content-Type": "application/json" } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await response.json().catch(() => ({}));
  if (response.status === 401) {
    try { localStorage.removeItem("brique-launcher-token"); } catch (_) { /* ignore */ }
    throw new Error("Token missing or refused: run \"brique-launcher ui\" to open the page with a valid token.");
  }
  if (!response.ok) {
    const error = new Error(data.error || "error " + response.status);
    error.status = response.status;
    // The page decides on the code (in_progress, conflict, not_found…), never on the words of the error.
    error.code = data.code || "";
    throw error;
  }
  return data;
}

export function instancePath(alias, path) {
  return `/api/instances/${encodeURIComponent(alias)}/${path}`;
}

export function element(tag, text, className = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = className;
  return node;
}

export function cell(row, content) {
  const td = document.createElement("td");
  if (content instanceof Node) td.appendChild(content); else td.textContent = content;
  row.appendChild(td);
  return td;
}

export function stateLabel(instance) {
  return STATE_LABELS[instance.state] || instance.state;
}

// Hooks the application installs: what to redraw after an operation, and where messages go.
export const hooks = { refresh: () => {}, refreshBrowser: () => {}, say: () => {} };

export function say(text, isError) {
  hooks.say(text, isError);
}

export function actionButton(label, handler, disabled) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = label;
  button.disabled = !!disabled;
  button.addEventListener("click", async () => {
    button.disabled = true;
    try { await handler(); } catch (error) { say(error.message, true); }
    button.disabled = !!disabled;
    hooks.refresh();
    hooks.refreshBrowser();
  });
  return button;
}

export async function copyText(text) {
  try { await navigator.clipboard.writeText(text); say("Copied.", false); }
  catch (_) { say("Copy failed. Select and copy the text manually.", true); }
}
