import { test } from "node:test";
import assert from "node:assert/strict";
import { COMPLETE_HIERARCHY_READ, subtreeContexts } from "./subtreeContexts.ts";

const ctx = (name: string, children: object[] = [], extra: object = {}) => ({ kind: "context", name, children, ...extra });

test("the whole hierarchy is asked for: no depth limit and the caps at their maximum", () => {
  assert.equal(COMPLETE_HIERARCHY_READ.depth, 0);
  assert.equal(COMPLETE_HIERARCHY_READ.max_per_path, 1000);
  assert.equal(COMPLETE_HIERARCHY_READ.max_nodes, 5000);
});

test("every context of the subtree is listed, below depth 8 too", () => {
  let deep: object = ctx("l9");
  for (let i = 8; i >= 1; i--) deep = ctx(`l${i}`, [deep]);
  const payload = { root: ctx("a", [deep, { kind: "capacity", name: "x" }, ctx("b")]) };
  const { contexts, children, incomplete } = subtreeContexts(payload, "/root/a");
  assert.deepEqual(children, ["l1", "b"]);
  assert.equal(contexts.length, 10);
  assert.ok(contexts.includes("/root/a/l1/l2/l3/l4/l5/l6/l7/l8/l9"));
  assert.equal(incomplete, false);
});

test("a cut answer or a folder with more children than shown is incomplete", () => {
  assert.equal(subtreeContexts({ root: ctx("a"), truncated: true }, "/root/a").incomplete, true);
  const cut = { root: ctx("a", [ctx("b", [], { children_truncated: true, children_total: 1200 })]) };
  assert.equal(subtreeContexts(cut, "/root/a").incomplete, true);
});
