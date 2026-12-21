import assert from "node:assert/strict";
import test from "node:test";

import { GRANT_PRESETS, addRights, chosenVerbs } from "../launcher/web_ui_static/grant_verbs.js";

test("the shortcuts give a whole Context in one go", () => {
  assert.deepEqual(GRANT_PRESETS.Use, ["call", "read", "write", "create"]);
  assert.deepEqual(GRANT_PRESETS.All, ["call", "read", "write", "create", "define", "control"]);
  assert.deepEqual(chosenVerbs(["write", "call", "anything"]), ["call", "write"]);
});

test("one right is recorded per checked action, the last one refreshing the view", async () => {
  const calls = [];
  const result = await addRights(["call", "read", "write"], async (verb, last) => (calls.push([verb, last]), true));
  assert.deepEqual(calls, [["call", false], ["read", false], ["write", true]]);
  assert.deepEqual(result, { added: ["call", "read", "write"], failed: "" });
});

test("a refused action stops the rest and says what was already added", async () => {
  const calls = [];
  const result = await addRights(["call", "read", "write"], async (verb) => (calls.push(verb), verb !== "read"));
  assert.deepEqual(calls, ["call", "read"]);
  assert.deepEqual(result, { added: ["call"], failed: "read" });
});
