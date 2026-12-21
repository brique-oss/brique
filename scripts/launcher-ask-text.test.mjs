import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import test from "node:test";

import { askText } from "../launcher/web_ui_static/ask_text.js";

const staticDir = new URL("../launcher/web_ui_static/", import.meta.url);

test("no Launcher screen relies on window.prompt, which the desktop Launcher does not answer", () => {
  for (const name of readdirSync(staticDir).filter((file) => file.endsWith(".js"))) {
    const code = readFileSync(new URL(name, staticDir), "utf8").replace(/\/\/.*$/gm, "");
    assert.doesNotMatch(code, /(^|[^.\w])prompt\(|window\.prompt\(/, `${name} calls prompt()`);
  }
});

// A minimal document: enough for askText to build its dialog and for the test to answer it.
function fakeDocument() {
  const element = (tag) => {
    const node = { tag, children: [], listeners: {}, value: "", returnValue: "", className: "", textContent: "",
      append(...items) { node.children.push(...items); },
      addEventListener(type, listener) { node.listeners[type] = listener; },
      remove() { node.removed = true; },
      focus() {},
      showModal() { node.open = true; },
      close(value = "") { node.returnValue = value; node.open = false; node.listeners.close?.(); },
    };
    return node;
  };
  const doc = { created: [], body: element("body"), createElement(tag) { const node = element(tag); doc.created.push(node); return node; } };
  return doc;
}

test("the typed text comes back when the person confirms", async () => {
  const doc = fakeDocument();
  const answer = askText("Type the instance name", {}, doc);
  const dialog = doc.created.find((node) => node.tag === "dialog");
  assert.equal(dialog.open, true);
  doc.created.find((node) => node.tag === "input").value = "brique-onvps";
  dialog.close("ok");
  assert.equal(await answer, "brique-onvps");
  assert.equal(dialog.removed, true);
});

test("confirming submits the form, which closes the dialog even though the page prevents every submission", async () => {
  const doc = fakeDocument();
  const answer = askText("Type the instance name", {}, doc);
  doc.created.find((node) => node.tag === "input").value = "brique-onvps";
  let prevented = false, stopped = false;
  doc.created.find((node) => node.tag === "form").listeners.submit({ preventDefault: () => { prevented = true; }, stopPropagation: () => { stopped = true; } });
  assert.equal(await answer, "brique-onvps");
  assert.equal(prevented && stopped, true);
});

test("Cancel or Escape gives null", async () => {
  for (const value of ["cancel", ""]) {
    const doc = fakeDocument();
    const answer = askText("Commit message", {}, doc);
    doc.created.find((node) => node.tag === "input").value = "typed anyway";
    doc.created.find((node) => node.tag === "dialog").close(value);
    assert.equal(await answer, null);
  }
});
