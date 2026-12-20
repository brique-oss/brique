import { test } from "node:test";
import assert from "node:assert/strict";
import { mergeBrowseAnswers } from "./browseResults.ts";

const rows = (n: number, prefix: string) => Array.from({ length: n }, (_, i) => ({ element_id: `${prefix}${i}` }));

test("a full page says more may match", () => {
  const { items, notices } = mergeBrowseAnswers([{ kind: "capacity", ok: true, rows: rows(3, "c") }], 3);
  assert.equal(items.length, 3);
  assert.deepEqual(notices, ["capacity: first 3 shown, more may match; narrow the filter"]);
});

test("a failed query is reported, not dropped in silence", () => {
  const { items, notices } = mergeBrowseAnswers([
    { kind: "capacity", ok: true, rows: rows(2, "c") },
    { kind: "document", ok: false, error: "timeout" },
  ]);
  assert.equal(items.length, 2);
  assert.deepEqual(notices, ["document: query failed (timeout)"]);
});

test("a complete answer has no notice, and the engine's truncated flag is shown", () => {
  assert.deepEqual(mergeBrowseAnswers([{ ok: true, rows: rows(2, "a") }]).notices, []);
  assert.equal(mergeBrowseAnswers([{ ok: true, rows: [], truncated: true }]).notices.length, 1);
});
