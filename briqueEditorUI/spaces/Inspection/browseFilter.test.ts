/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// What Browse asks on Cmd+Enter is computed from the windows, the kinds and
// the context filter, and the same question is not asked twice.
import assert from "node:assert/strict";
import test from "node:test";

import { browseFilterFrom, browseHint, meaningQueryFilters, reconcileBrowseSelection, sameBrowseFilter } from "./browseFilter.ts";
import type { SemanticWindowConfig } from "../Projection/Semantic/contracts.ts";

const window = (id: string, path: string[], defaultKeys: string[] = []): SemanticWindowConfig => ({
  id, path, pos: { x: 0, y: 0 }, size: { width: 1, height: 1 }, valueLevel: true, defaultKeys, defaultCombinator: "OR",
});

test("nothing selected asks nothing", () => {
  assert.equal(browseFilterFrom([window("w1", ["domain"])], {}, [], "off", "/root/a"), null);
});

test("only the windows with a selected value take part, with their combination", () => {
  const filter = browseFilterFrom(
    [window("w1", ["domain"]), window("w2", ["status"]), window("w3", [])],
    { w1: { selectedKeys: ["billing"], combinator: "OR" }, w2: { selectedKeys: [], combinator: "AND" }, w3: { selectedKeys: ["x"], combinator: "OR" } },
    [], "off", undefined
  );
  assert.deepEqual(filter, {
    windows: [{ windowId: "w1", activePath: ["domain"], selectedKeys: ["billing"], combinator: "OR", valueLevel: true }],
    kinds: [],
    context: undefined,
  });
});

test("kinds or the context filter alone are a question", () => {
  assert.deepEqual(browseFilterFrom([], {}, new Set(["capacity"]), "off", undefined)?.kinds, ["capacity"]);
  assert.deepEqual(browseFilterFrom([], {}, [], "subtree", "/root/a")?.context, { ctxId: "/root/a", mode: "subtree" });
  assert.equal(browseFilterFrom([], {}, [], "subtree", undefined), null);
});

test("the same selection is the same question", () => {
  const selections = { w1: { selectedKeys: ["billing"], combinator: "OR" as const } };
  const a = browseFilterFrom([window("w1", ["domain"])], selections, [], "off", undefined);
  const b = browseFilterFrom([window("w1", ["domain"])], { ...selections }, [], "off", undefined);
  const c = browseFilterFrom([window("w1", ["domain"])], { w1: { selectedKeys: ["sales"], combinator: "OR" } }, [], "off", undefined);
  assert.ok(sameBrowseFilter(a, b));
  assert.ok(!sameBrowseFilter(a, c));
  assert.ok(sameBrowseFilter(null, null));
});

// Browse runs only on Cmd+Enter: it always says what pressing it would do.
test("Browse says whether Cmd+Enter has something new to run", () => {
  const selected = (key: string) => browseFilterFrom([window("w1", ["domain"])], { w1: { selectedKeys: [key], combinator: "OR" } }, [], "off", undefined);
  assert.equal(browseHint(null, null), "select");
  assert.equal(browseHint(null, selected("billing")), "run");
  assert.equal(browseHint(selected("billing"), selected("billing")), "current");
  assert.equal(browseHint(selected("billing"), selected("sales")), "rerun");
  assert.equal(browseHint(selected("billing"), null), "select");
});

// Back in Browse, the selection left there comes back as it was; only when there is none yet (or on Use) do
// the default values of the windows apply.
test("the Browse selection comes back as it was, even emptied on purpose", () => {
  const windows = [window("w1", ["domain"], ["billing"]), window("w2", ["status"], ["draft"])];
  assert.deepEqual(reconcileBrowseSelection(windows, null), {
    w1: { selectedKeys: ["billing"], combinator: "OR" },
    w2: { selectedKeys: ["draft"], combinator: "OR" },
  });
  assert.deepEqual(reconcileBrowseSelection(windows, {}), {});
  assert.deepEqual(
    reconcileBrowseSelection(windows, { w1: { selectedKeys: ["sales"], combinator: "AND" }, gone: { selectedKeys: ["x"], combinator: "OR" } }),
    { w1: { selectedKeys: ["sales"], combinator: "AND" } }
  );
});

// A window of keys honours OR and AND like a window of values: one EXISTS filter with its keys, not one EXISTS
// per key (meaning.query joins its filters with AND, so OR was lost).
test("each window is one meaning.query filter, with its combination", () => {
  const filter = {
    windows: [
      { windowId: "w1", activePath: ["objective", "cognition"], selectedKeys: ["evaluation", "reasoning"], combinator: "OR" as const, valueLevel: false },
      { windowId: "w2", activePath: ["objective", "domain"], selectedKeys: ["billing", "sales"], combinator: "AND" as const, valueLevel: true },
    ],
    kinds: [],
  };
  assert.deepEqual(meaningQueryFilters(filter), [
    { path: "objective.cognition", op: "EXISTS", value: ["evaluation", "reasoning"], match: "ANY" },
    { path: "objective.domain", op: "EQ", value: ["billing", "sales"], match: "ALL" },
  ]);
});
