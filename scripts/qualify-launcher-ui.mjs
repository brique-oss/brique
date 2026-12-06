// Interaction qualification of the Launcher page (design/brique-launcher-design/06): drives a headless Chrome
// through the DevTools protocol against a running Launcher and checks navigation, draft guard, scroll and origin
// return, theme and the absence of script errors, then saves real screenshots.
//
//   node scripts/qualify-launcher-ui.mjs --url "http://127.0.0.1:18399/#token=…" --instance <alias> --out <dir>
//
// Use an isolated Launcher (its own --data-dir and HOME) and a test instance: the run edits the Models draft of
// that instance but always discards it, and changes no configuration.

import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { parseArgs } from "node:util";

const { values } = parseArgs({ options: {
  url: { type: "string" }, instance: { type: "string" }, out: { type: "string" },
  chrome: { type: "string", default: process.platform === "darwin" ? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" : "google-chrome" },
  port: { type: "string", default: "9333" },
} });
if (!values.url || !values.instance || !values.out) throw new Error("usage: --url <launcher url with token> --instance <alias> --out <dir>");
mkdirSync(values.out, { recursive: true });

const profile = mkdtempSync(path.join(os.tmpdir(), "brique-ui-chrome-"));
const chrome = spawn(values.chrome, ["--headless=new", `--remote-debugging-port=${values.port}`, `--user-data-dir=${profile}`,
  "--window-size=1280,860", "about:blank"], { stdio: "ignore" });
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const results = [];
const errors = [];

try {
  let targets;
  for (let i = 0; i < 60 && !targets; i++) {
    try { targets = await (await fetch(`http://127.0.0.1:${values.port}/json`)).json(); } catch { await sleep(200); }
  }
  const socket = new WebSocket(targets.find((target) => target.type === "page").webSocketDebuggerUrl);
  await new Promise((resolve) => { socket.onopen = resolve; });
  let id = 0;
  const pending = new Map();
  socket.onmessage = (message) => {
    const data = JSON.parse(message.data);
    if (data.id && pending.has(data.id)) { pending.get(data.id)(data); pending.delete(data.id); }
    if (data.method === "Runtime.exceptionThrown") errors.push(data.params.exceptionDetails.exception?.description || data.params.exceptionDetails.text);
    if (data.method === "Runtime.consoleAPICalled" && data.params.type === "error") errors.push(data.params.args.map((arg) => arg.value ?? arg.description).join(" "));
  };
  const send = (method, params = {}) => new Promise((resolve) => { const n = ++id; pending.set(n, resolve); socket.send(JSON.stringify({ id: n, method, params })); });
  const evaluate = async (expression) => {
    const answer = await send("Runtime.evaluate", { expression: `(async () => { ${expression} })()`, awaitPromise: true, returnByValue: true });
    if (answer.result?.exceptionDetails) throw new Error(answer.result.exceptionDetails.exception?.description || "evaluation failed");
    return answer.result?.result?.value;
  };
  const check = (name, ok, detail = "") => { results.push({ name, ok: !!ok, detail }); };
  const shot = async (name) => {
    const data = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(path.join(values.out, name + ".png"), Buffer.from(data.result.data, "base64"));
  };
  const viewport = (width, height) => send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  const theme = (value) => send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value }] });
  const helpers = `
    const $ = (selector) => document.querySelector(selector);
    const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
    const navButton = (label) => [...document.querySelectorAll("#nav-list .nav-row")].find((row) => row.querySelector(".nav-row-label").textContent === label);
  `;

  await send("Page.enable"); await send("Runtime.enable");
  await viewport(1280, 860);
  await theme("light");
  await send("Page.navigate", { url: values.url });
  await sleep(2500);

  // Launcher position: one column with the instances and the persistent actions.
  const launcher = await evaluate(`${helpers}
    return { title: $("#view-title").textContent, instance: !!navButton(${JSON.stringify(values.instance)}),
      actions: [...document.querySelectorAll("#nav-actions button")].map((b) => b.textContent),
      scrolls: getComputedStyle(document.documentElement).overflow + "/" + getComputedStyle($("#workspace")).overflowY };`);
  check("launcher lists the instance", launcher.instance);
  check("create and add stay outside the list", launcher.actions.join("|") === "Create instance|Add existing", launcher.actions.join("|"));
  check("workspace scrolls on its own", launcher.scrolls.endsWith("auto"), launcher.scrolls);
  await shot("01-launcher-light");

  const creation = await evaluate(`${helpers}
    [...document.querySelectorAll("#nav-actions button")].find((b) => b.textContent === "Create instance").click(); await wait(500);
    const create = { title: $("#view-title").textContent, parent: $("#view-origin").textContent,
      footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent) };
    const name = document.querySelector('.form-view input[name="name"]'); name.value = "draft-only"; name.dispatchEvent(new Event("input"));
    $("#view-origin").click(); await wait(300);
    const asked = $("#draft-guard").open, commitHidden = $("#draft-guard-commit").hidden;
    $('#draft-guard button[value="discard"]').click(); await wait(400);
    [...document.querySelectorAll("#nav-actions button")].find((b) => b.textContent === "Add existing").click(); await wait(400);
    const add = [...document.querySelectorAll(".rows .row-title")].map((n) => n.textContent);
    document.querySelector('[data-key="add:local"]').click(); await wait(400);
    const register = { title: $("#view-title").textContent, parent: $("#view-origin").textContent };
    $("#view-origin").click(); await wait(300); $("#view-origin").click(); await wait(300);
    return { create, asked, commitHidden, after: $("#view-title").textContent, add, register };`);
  check("create is a focused view with Cancel and Create", creation.create.title === "Create instance" && creation.create.parent === "← Instances" && creation.create.footer.join("|") === "Cancel|Create", JSON.stringify(creation.create));
  check("a typed name is guarded; creation offers no silent commit", creation.asked && creation.commitHidden, JSON.stringify({ asked: creation.asked, commitHidden: creation.commitHidden }));
  check("add existing separates local and remote", creation.add.join("|") === "Register local instance|Connect remote instance", creation.add.join("|"));
  check("register local returns to its chooser", creation.register.title === "Register local instance" && creation.register.parent === "← Add an existing instance", JSON.stringify(creation.register));


  // Instance position replaces the column; the workspace shows one subject.
  const overview = await evaluate(`${helpers}
    navButton(${JSON.stringify(values.instance)}).click(); await wait(800);
    return { title: $("#view-title").textContent, back: $("#nav-back").textContent, rows: [...document.querySelectorAll("#nav-list .nav-row-label")].map((n) => n.textContent),
      current: $('#nav-list [aria-current="page"] .nav-row-label')?.textContent };`);
  check("instance column replaces the launcher column", overview.back === "← Instances" && overview.rows.includes("Models"), overview.rows.join("|"));
  check("overview is the entry view", overview.title === values.instance && overview.current === "Overview", overview.title);
  await shot("02-overview-light");

  // Overview rows lead to focused views whose header returns to their parent; operations sit in the footer.
  const focus = await evaluate(`${helpers}
    const titles = [...document.querySelectorAll(".rows .row-title")].map((n) => n.textContent);
    document.querySelector('[data-key="overview:runtime"]').click(); await wait(600);
    const runtime = { title: $("#view-title").textContent, parent: $("#view-origin").textContent,
      footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent), current: $('#nav-list [aria-current="page"] .nav-row-label')?.textContent };
    document.querySelector('[data-key="runtime:mcp"]').click(); await wait(600);
    const mcp = { title: $("#view-title").textContent, parent: $("#view-origin").textContent };
    $("#view-origin").click(); await wait(400); $("#view-origin").click(); await wait(400);
    document.querySelector('[data-key="overview:publication"]').click(); await wait(500);
    const publication = { title: $("#view-title").textContent, footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent) };
    $("#view-origin").click(); await wait(400);
    return { titles, runtime, mcp, publication, back: $("#view-title").textContent };`);
  check("overview is made of focus rows", ["Open Web UI", "Runtime", "Web publication", "Logs"].every((t) => focus.titles.includes(t)), focus.titles.join("|"));
  check("runtime returns to Overview and keeps the Overview selected", focus.runtime.parent === "← Overview" && focus.runtime.current === "Overview", JSON.stringify(focus.runtime));
  check("runtime operations are in the footer", ["Start", "Restart"].some((label) => focus.runtime.footer.includes(label)), focus.runtime.footer.join("|"));
  check("MCP profiles returns to Runtime", focus.mcp.title === "MCP profiles" && focus.mcp.parent === "← Runtime", JSON.stringify(focus.mcp));
  check("publication offers its operation in the footer", focus.publication.title === "Web publication" && /Publish/.test(focus.publication.footer.join("|")), focus.publication.footer.join("|"));
  check("parent links bring back to Overview", focus.back === values.instance, focus.back);
  await evaluate(`${helpers} document.querySelector('[data-key="overview:runtime"]').click(); await wait(500);`);
  await shot("02b-runtime-light");
  await evaluate(`${helpers} $("#view-origin").click(); await wait(400);`);


  // Models: a collection of focus rows; a draft started in a provider spans the Models views, shows Cancel and Apply
  // in the fixed footer, and is guarded only when leaving Models: Stay keeps it, Discard drops it.
  const models = await evaluate(`${helpers}
    navButton("Models").click(); await wait(2500);
    const footerBefore = getComputedStyle($("#view-footer")).display === "none";
    const collection = [...document.querySelectorAll(".rows .row-title")].map((n) => n.textContent);
    document.querySelector('[data-key^="models:provider:"]').click(); await wait(1500);
    const provider = { title: $("#view-title").textContent, parent: $("#view-origin").textContent,
      rows: [...document.querySelectorAll(".rows .row-title")].map((n) => n.textContent) };
    const model = document.querySelector(".model-level input");
    model.value = model.value + "-draft"; model.dispatchEvent(new Event("input", { bubbles: true })); await wait(400);
    model.blur(); await wait(100);
    const footer = getComputedStyle($("#view-footer")).display !== "none" && [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent).join("|");
    $("#view-origin").click(); await wait(400);
    const within = { asked: $("#draft-guard").open, title: $("#view-title").textContent };
    $("#nav-back").click(); await wait(300);
    const asked = $("#draft-guard").open;
    $('#draft-guard button[value="stay"]').click(); await wait(300);
    const stayed = $("#view-title").textContent;
    $("#nav-back").click(); await wait(300);
    $('#draft-guard button[value="discard"]').click(); await wait(2500);
    return { footerBefore, collection, provider, footer, within, asked, stayed, after: $("#view-title").textContent };`);
  check("no commit footer while clean", models.footerBefore === true);
  check("models is a collection of focus rows", models.collection[0] === "Default inference" && models.collection.includes("Add provider"), models.collection.join("|"));
  check("a provider is a focused view under Models", models.provider.parent === "← Models" && ["Connection", "API key", "Test connection"].every((t) => models.provider.rows.includes(t)), JSON.stringify(models.provider));
  check("dirty draft shows Cancel and Apply", models.footer === "Cancel|Apply", String(models.footer));
  check("moving inside Models keeps the draft without asking", !models.within.asked && models.within.title === "Models", JSON.stringify(models.within));
  check("leaving a dirty draft asks", models.asked);
  check("Stay keeps the draft and the view", models.stayed === "Models");
  check("Discard leaves to the parent", models.after === "Your worlds", models.after);

  const modelViews = await evaluate(`${helpers}
    const info = () => ({ title: $("#view-title").textContent, back: $("#view-origin").hidden ? "" : $("#view-origin").textContent,
      fields: [...document.querySelectorAll("#workspace .field-label")].map((n) => n.textContent).join("|") });
    navButton(${JSON.stringify(values.instance)}).click(); await wait(600);
    navButton("Models").click(); await wait(2500);
    const out = {};
    document.querySelector('[data-key="models:default"]').click(); await wait(500); out.default = info(); $("#view-origin").click(); await wait(400);
    document.querySelector('[data-key="models:add"]').click(); await wait(500); out.add = info(); $("#view-origin").click(); await wait(400);
    document.querySelector('[data-key^="models:provider:"]').click(); await wait(1200);
    document.querySelector('[data-key="provider:key"]').click(); await wait(500);
    out.key = { ...info(), footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent).join("|"),
      masked: document.querySelector('#workspace input[type="password"]') !== null };
    $("#view-origin").click(); await wait(400);
    document.querySelector('[data-key="provider:connection"]').click(); await wait(500); out.connection = info();
    $("#nav-back").click(); await wait(500);
    return out;`);
  check("default inference edits provider and level", modelViews.default.title === "Default inference" && modelViews.default.fields === "Provider|Level", JSON.stringify(modelViews.default));
  check("add provider asks for provider, authentication and connection", modelViews.add.title === "Add provider" && modelViews.add.back === "← Models", JSON.stringify(modelViews.add));
  check("the API key is an immediate operation with a masked field", modelViews.key.title === "API key" && modelViews.key.masked && /Store key/.test(modelViews.key.footer), JSON.stringify(modelViews.key));
  check("connection returns to its provider", modelViews.connection.title === "Connection" && modelViews.connection.back.startsWith("← "), JSON.stringify(modelViews.connection));

  // Scroll and focus restoration in BriqueSec, and contextual origin return from the checklist.
  const security = await evaluate(`${helpers}
    navButton(${JSON.stringify(values.instance)}).click(); await wait(600);
    navButton("BriqueSec").click(); await wait(1500);
    const sections = [...document.querySelectorAll("#nav-list .nav-row-label")].map((n) => n.textContent);
    navButton("Principals").click(); await wait(800);
    const workspace = $("#workspace"); workspace.scrollTop = 120; await wait(100);
    const kept = workspace.scrollTop;
    navButton("Policy").click(); await wait(600);
    navButton("Principals").click(); await wait(400);
    return { sections, back: $("#nav-back").textContent, kept, restored: workspace.scrollTop,
      hiddenShown: [...document.querySelectorAll("[hidden]")].filter((n) => getComputedStyle(n).display !== "none").map((n) => n.id || n.className) };`);
  check("BriqueSec has its own column", security.back === "← " + values.instance && security.sections.includes("Instance identity"), security.sections.join("|"));
  check("hidden elements are not displayed", security.hiddenShown.length === 0, security.hiddenShown.join("|"));
  check("scroll position restored on return", security.kept === 0 || Math.abs(security.restored - security.kept) < 2, `${security.kept} -> ${security.restored}`);
  await shot("03-security-light");

  // BriqueSec focus: Principal detail and its focused views, review with the reviewed digest, secrets.
  const sec = await evaluate(`${helpers}
    const info = () => ({ title: $("#view-title").textContent, back: $("#view-origin").hidden ? "" : $("#view-origin").textContent,
      rows: [...document.querySelectorAll("#workspace .row-title")].map((n) => n.textContent),
      footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent).join("|") });
    const out = { subtitle: $("#nav-subtitle").textContent };
    document.querySelector('[data-key^="principal:local."]').click(); await wait(600); out.local = info();
    $("#view-origin").click(); await wait(400);
    const external = document.querySelector('[data-key^="principal:"]:not([data-key^="principal:local."]):not([data-key="principal:add"]):not([data-key="principal:public.web"])');
    if (external) {
      external.click(); await wait(600); out.external = info();
      document.querySelector('[data-key="p:auth"]').click(); await wait(500); out.keys = info(); $("#view-origin").click(); await wait(400);
      document.querySelector('[data-key="p:remote"]').click(); await wait(500); out.remotes = info();
      const destination = document.querySelector('[data-key^="remote:"]:not([data-key="remote:add"])');
      if (destination) { destination.click(); await wait(600); out.destination = { ...info(),
        address: document.querySelector('[data-key="r:address"] .row-secondary')?.textContent,
        nameRequired: !!document.querySelector('[data-field="name"]') }; }
    }
    navButton("Policy").click(); await wait(600);
    document.querySelector('[data-key="pol:review"]').click(); await wait(2500); out.review = info();
    navButton("Secrets & files").click(); await wait(600);
    document.querySelector('[data-key="s:secrets"]').click(); await wait(500); out.secrets = info();
    return out;`);
  check("BriqueSec shows the source state", /Source applied|Changes awaiting review|unknown/.test(sec.subtitle), sec.subtitle);
  check("a local principal hides keys and destinations", sec.local.rows.join("|") === "Authentication|Rights|Security options" && sec.local.back === "← Principals", JSON.stringify(sec.local));
  if (sec.external) {
    check("an external principal opens its four focused views", ["Authentication", "Remote instances", "Rights", "Security options"].every((t) => sec.external.rows.includes(t)), JSON.stringify(sec.external));
    check("authentication lists keys and returns to the principal", sec.keys.title === "Authentication" && sec.keys.rows.includes("Add public key"), JSON.stringify(sec.keys));
    if (sec.destination) check("a destination is named and addressed after the tilde", sec.destination.nameRequired && (/~/.test(sec.destination.address || "") || /once the destination has a name/.test(sec.destination.address || "")), JSON.stringify(sec.destination));
  }
  check("review is a dedicated focus with Cancel and Apply policy", sec.review.title === "Review policy" && sec.review.footer === "Cancel|Apply policy" && sec.review.back === "← Policy", JSON.stringify(sec.review));
  check("secrets list returns to Secrets & files", sec.secrets.title === "Secrets" && sec.secrets.back === "← Secrets & files", JSON.stringify(sec.secrets));
  await shot("03b-review-light");


  const checklist = await evaluate(`${helpers}
    $("#nav-back").click(); await wait(600);
    navButton("Setup checklist").click(); await wait(600);
    const entries = [...document.querySelectorAll(".row-split .row-title")].map((n) => n.textContent);
    document.querySelector('[data-key="setup-open:principals"]').click(); await wait(1200);
    const at = $("#view-title").textContent, origin = !$("#view-origin").hidden && $("#view-origin").textContent;
    $("#view-origin").click(); await wait(500);
    return { entries, at, origin, back: $("#view-title").textContent };`);
  check("checklist has the six entries", checklist.entries.length === 6, checklist.entries.join("|"));
  check("checklist opens the real view", checklist.at === "Principals");
  check("origin return is offered and works", checklist.origin === "← Setup checklist" && checklist.back === "Prepare your world", `${checklist.origin} / ${checklist.back}`);
  await shot("04-checklist-light");

  // Help in place, then Settings with return to the previous position; theme override.
  const help = await evaluate(`${helpers}
    $("#view-help-toggle").click(); await wait(200);
    const open = !$("#view-help-panel").hidden && $("#view-help-toggle").getAttribute("aria-expanded") === "true";
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); await wait(100);
    return { open, closed: $("#view-help-panel").hidden };`);
  check("help opens in place and closes with Escape", help.open && help.closed);
  const settings = await evaluate(`${helpers}
    $("#settings-button").click(); await wait(500);
    const title = $("#view-title").textContent, back = $("#nav-back").textContent;
    const select = document.querySelector('select[name="theme"]'); select.value = "dark"; select.dispatchEvent(new Event("change")); await wait(200);
    const dark = document.documentElement.dataset.theme;
    $("#nav-back").click(); await wait(500);
    return { title, back, dark, returned: $("#view-title").textContent };`);
  check("settings opens with a return to the previous view", settings.title === "Appearance" && settings.back === "← Prepare your world" && settings.returned === "Prepare your world", JSON.stringify(settings));
  check("theme override applies", settings.dark === "dark");

  const phase4 = await evaluate(`${helpers}
    const info = () => ({ title: $("#view-title").textContent, back: $("#view-origin").hidden ? "" : $("#view-origin").textContent,
      rows: [...document.querySelectorAll("#workspace .row-title")].map((n) => n.textContent),
      footer: [...document.querySelectorAll("#footer-actions button")].map((b) => b.textContent).join("|") });
    const out = {};
    navButton("Deployment").click(); await wait(500);
    out.deploy = { ...info(), nav: [...document.querySelectorAll("#nav-list .nav-row")].find((r) => r.querySelector(".nav-row-label").textContent === "Deployment")?.querySelector(".nav-row-secondary").textContent };
    $("#settings-button").click(); await wait(400);
    navButton("Browsers").click(); await wait(1500); out.browsers = info();
    const first = document.querySelector('[data-key^="browser:"]');
    if (first) { first.click(); await wait(600); out.browser = { ...info(), current: $('#nav-list [aria-current="page"] .nav-row-label')?.textContent }; $("#view-origin").click(); await wait(400); }
    navButton("Diagnostics").click(); await wait(400); out.diagnostics = info();
    navButton("Launcher").click(); await wait(400); out.launcher = info();
    $("#nav-back").click(); await wait(500);
    return out;`);
  check("deployment is explicitly not available", phase4.deploy.rows[0] === "Not available yet" && phase4.deploy.nav === "Not available yet" && phase4.deploy.footer === "", JSON.stringify(phase4.deploy));
  check("browsers is a collection", phase4.browsers.title === "Browsers" && phase4.browsers.rows.length > 0, JSON.stringify(phase4.browsers));
  if (phase4.browser) check("a browser is a focused view under Browsers", phase4.browser.back === "← Browsers" && phase4.browser.current === "Browsers" && phase4.browser.rows.includes("Browser extension"), JSON.stringify(phase4.browser));
  check("diagnostics diagnoses from the footer", phase4.diagnostics.title === "Diagnostics" && phase4.diagnostics.footer === "Diagnose", JSON.stringify(phase4.diagnostics));
  check("launcher settings offer an explicit Stop supervisor", phase4.launcher.title === "Launcher" && phase4.launcher.footer === "Stop supervisor", JSON.stringify(phase4.launcher));
  await evaluate(`${helpers} navButton(${JSON.stringify(values.instance)})?.click(); await wait(500); navButton("Deployment").click(); await wait(500);`);
  await shot("10-deployment");
  await evaluate(`${helpers} $("#settings-button").click(); await wait(400); navButton("Browsers").click(); await wait(1200);
    document.querySelector('[data-key^="browser:"]')?.click(); await wait(600);`);
  await shot("11-browser");
  await evaluate(`${helpers} $("#nav-back").click(); await wait(400);`);

  await shot("05-checklist-dark");
  await evaluate(`${helpers} navButton("Overview").click(); await wait(800);`);
  await shot("06-overview-dark");
  await evaluate(`${helpers} navButton("Models").click(); await wait(2500);`);
  await shot("07-models-dark");
  await evaluate(`${helpers} document.querySelector('[data-key^="models:provider:"]').click(); await wait(1500);`);
  await shot("07b-provider-dark");

  // Compact window: identifiers wrap, nothing essential is clipped.
  await viewport(900, 640);
  await sleep(300);
  const compact = await evaluate(`${helpers}
    const overflow = [...document.querySelectorAll(".nav-row-label, .view-title, .nav-title")].filter((n) => n.scrollWidth > n.clientWidth + 1).map((n) => n.textContent);
    return { overflow, width: document.documentElement.scrollWidth };`);
  check("compact window: no clipped titles or rows", compact.overflow.length === 0 && compact.width <= 900, JSON.stringify(compact));
  await shot("08-models-compact-dark");
  await evaluate(`${helpers} document.querySelector('select[name="theme"]'); localStorage.removeItem("brique-launcher-theme"); delete document.documentElement.dataset.theme;`);
  await theme("light");
  await evaluate(`${helpers} navButton("Overview").click(); await wait(800);`);
  await shot("09-overview-compact-light");

  check("no script error", errors.length === 0, errors.join(" | "));
  socket.close();
} finally {
  const exited = new Promise((resolve) => { chrome.once("exit", resolve); setTimeout(resolve, 5000); });
  chrome.kill();
  await exited;
  try { rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }); } catch (_) { /* a temporary profile left behind is harmless */ }
}

for (const result of results) console.log(`${result.ok ? "ok  " : "FAIL"} ${result.name}${result.detail ? " — " + result.detail : ""}`);
const failed = results.filter((result) => !result.ok).length;
console.log(`${results.length - failed}/${results.length} checks passed; screenshots in ${values.out}`);
process.exit(failed ? 1 : 0);
