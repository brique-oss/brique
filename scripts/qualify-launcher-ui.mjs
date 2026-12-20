// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

// Interaction qualification of the Launcher page: drives a headless Chrome through the DevTools protocol against a
// running Launcher and checks the sidebar, the main views, the sections of an instance, the help panel, both themes
// and the absence of script errors, then saves real screenshots.
//
//   node scripts/qualify-launcher-ui.mjs --url "http://127.0.0.1:18399/#token=…" --instance <alias> --out <dir>
//
// Use an isolated Launcher (its own --data-dir and HOME) and a test instance: the run only navigates and reads; it
// starts nothing, saves nothing and associates no browser extension.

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
const check = (name, ok, detail = "") => results.push({ name, ok: !!ok, detail });

try {
  let targets;
  for (let i = 0; i < 50 && !targets; i++) {
    try { targets = await (await fetch(`http://127.0.0.1:${values.port}/json`)).json(); } catch { await sleep(200); }
  }
  const socket = new WebSocket(targets.find((target) => target.type === "page").webSocketDebuggerUrl);
  await new Promise((resolve) => { socket.onopen = resolve; });
  let next = 0;
  const pending = new Map();
  socket.onmessage = (message) => {
    const data = JSON.parse(message.data);
    if (data.id && pending.has(data.id)) { pending.get(data.id)(data); pending.delete(data.id); }
    if (data.method === "Runtime.exceptionThrown") errors.push(data.params.exceptionDetails.exception?.description?.slice(0, 300) || "exception");
  };
  const send = (method, params = {}) => new Promise((resolve) => { const id = ++next; pending.set(id, resolve); socket.send(JSON.stringify({ id, method, params })); });
  const evaluate = async (body) => {
    const answer = await send("Runtime.evaluate", { expression: `(async () => { ${body} })()`, awaitPromise: true, returnByValue: true });
    if (answer.result?.exceptionDetails) throw new Error(answer.result.exceptionDetails.exception?.description || "evaluation failed");
    return answer.result?.result?.value;
  };
  const shot = async (name) => {
    const image = await send("Page.captureScreenshot", { format: "png" });
    writeFileSync(path.join(values.out, `${name}.png`), Buffer.from(image.result.data, "base64"));
  };
  const helpers = `
    const $ = (selector) => document.querySelector(selector);
    const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
    const heading = () => $("#workspace h1")?.textContent || "";
    const action = (name) => $('[data-action="' + name + '"]');
  `;

  await send("Page.enable"); await send("Runtime.enable");
  await send("Page.navigate", { url: values.url });
  await sleep(2500);

  // Sidebar: the persistent actions, the browser extension apart, and the instances.
  const sidebar = await evaluate(`${helpers}
    return { create: !!action("create"), add: !!action("add"), extension: !!action("extension"), settings: !!action("settings"),
      instance: !!$('[data-instance="' + ${JSON.stringify(values.instance)} + '"]'),
      separated: !!$(".actions-tools [data-action=extension]") };`);
  check("sidebar offers Create instance, Add existing and Settings", sidebar.create && sidebar.add && sidebar.settings, JSON.stringify(sidebar));
  check("Browser extension sits in its own section", sidebar.extension && sidebar.separated, JSON.stringify(sidebar));
  check("the instance is listed", sidebar.instance);
  await evaluate(`localStorage.setItem("brique-launcher-theme", "light"); document.documentElement.dataset.theme = "light";`);
  await shot("01-home-light");

  // Main views reached from the sidebar.
  const views = await evaluate(`${helpers}
    const seen = {};
    for (const [name, label] of [["create", "Create instance"], ["add", "Add existing"], ["extension", "Browser extension"], ["settings", "Settings"]]) {
      action(name).click(); await wait(700); seen[name] = heading();
    }
    return seen;`);
  check("Create instance opens its view", views.create === "Create instance", views.create);
  check("Add existing opens its view", views.add === "Add existing", views.add);
  check("Browser extension opens its view", views.extension === "Browser extension", views.extension);
  check("Settings opens its view", views.settings === "Settings", views.settings);
  const extension = await evaluate(`${helpers}
    action("extension").click(); await wait(1200);
    return { why: !!$(".extension-why"), browsers: document.querySelectorAll(".browser-nav [data-browser]").length,
      dissociate: !!$('[data-setting="dissociate"]') };`);
  check("the extension view explains why it is needed", extension.why, JSON.stringify(extension));
  check("the extension view lists the browsers and has no Dissociate", extension.browsers > 0 && !extension.dissociate, JSON.stringify(extension));
  await shot("02-extension-light");

  // An instance: its sections, and Web UI greyed with a reason when no extension is associated with it.
  const instance = await evaluate(`${helpers}
    $('[data-instance="' + ${JSON.stringify(values.instance)} + '"]').click(); await wait(1200);
    const tabs = [...document.querySelectorAll(".view-tabs [data-tab]")].map((b) => b.dataset.tab);
    const web = $('[data-operation="web"]');
    return { title: heading(), tabs, webDisabled: !!web?.disabled, note: $(".ov-web-note")?.textContent || "" };`);
  check("the instance opens on its overview", instance.title === values.instance, instance.title);
  check("the instance has its sections", ["Overview", "Models"].every((t) => instance.tabs.includes(t)), instance.tabs.join("|"));
  check("Web UI is greyed with a reason, or enabled with an extension", instance.webDisabled ? /extension/i.test(instance.note) : !instance.note, JSON.stringify(instance));
  await shot("03-overview-light");

  for (const tab of instance.tabs.filter((t) => t !== "Overview")) {
    const view = await evaluate(`${helpers}
      $('.view-tabs [data-tab="${tab}"]').click(); await wait(2500);
      const content = $("#workspace").textContent;
      return { active: $('.view-tabs [aria-current="page"]')?.dataset.tab, alert: !!$(".status-alert, .model-error") , length: content.length };`);
    check(`${tab} opens`, view.active === tab && view.length > 0, JSON.stringify(view));
    await shot(`04-${tab.toLowerCase()}-light`);
  }
  if (instance.tabs.includes("BriqueSec")) {
    const security = await evaluate(`${helpers}
      $('.view-tabs [data-tab="BriqueSec"]').click(); await wait(2000);
      const seen = [];
      for (const button of [...document.querySelectorAll("[data-sec-tab]")]) { button.click(); await wait(800); seen.push(button.dataset.secTab); }
      return seen;`);
    check("every BriqueSec section opens", security.length >= 5, security.join("|"));
  }

  // Contextual help.
  const help = await evaluate(`${helpers}
    $('.view-tabs [data-tab="Overview"]').click(); await wait(800);
    $("#help-toggle").click(); await wait(600);
    const open = !$("#context-help").hidden, title = $("#help-title").textContent, text = $("#help-content").textContent.length;
    $("#help-close").click(); await wait(300);
    return { open, title, text, closed: $("#context-help").hidden };`);
  check("help opens with content and closes", help.open && help.text > 100 && help.closed, JSON.stringify(help));

  // Dark theme: the same views.
  await evaluate(`localStorage.setItem("brique-launcher-theme", "dark"); document.documentElement.dataset.theme = "dark";`);
  await sleep(300);
  await shot("05-overview-dark");
  await evaluate(`${helpers} action("extension").click(); await wait(800);`);
  await shot("06-extension-dark");
  await evaluate(`localStorage.removeItem("brique-launcher-theme"); delete document.documentElement.dataset.theme;`);

  check("no script error", errors.length === 0, errors.join(" | "));
} finally {
  chrome.kill();
  await sleep(300);
  rmSync(profile, { recursive: true, force: true });
}

let failed = 0;
for (const result of results) {
  if (!result.ok) failed++;
  console.log(`${result.ok ? "ok  " : "FAIL"} ${result.name}${result.ok || !result.detail ? "" : `: ${result.detail}`}`);
}
console.log(failed ? `\n${failed} check(s) failed. Screenshots: ${values.out}` : `\nAll ${results.length} checks passed. Screenshots: ${values.out}`);
process.exit(failed ? 1 : 0);
