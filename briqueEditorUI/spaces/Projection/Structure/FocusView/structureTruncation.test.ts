import { test } from "node:test";
import assert from "node:assert/strict";
import { FOCUS_MAX_PER_PATH, structureTruncationNotice, truncatedFolders } from "./structureTruncation.ts";

test("the focus view asks for the engine's maximum per folder", () => {
  assert.equal(FOCUS_MAX_PER_PATH, 1000);
});

test("a folder the engine cut is named with what is shown and its real count", () => {
  const payload = {
    root: {
      name: "ctx",
      children: [
        { name: "capacities", children: [{ name: "a" }, { name: "b" }], children_truncated: true, children_total: 1200 },
        { name: "documents", children: [{ name: "d" }] },
      ],
    },
  };
  assert.deepEqual(truncatedFolders(payload), [{ name: "capacities", shown: 2, total: 1200 }]);
  assert.equal(structureTruncationNotice(payload), "Shown in part — capacities: 2 of 1200");
});

test("a whole answer has no notice; a cut answer says so", () => {
  assert.equal(structureTruncationNotice({ root: { name: "ctx", children: [] } }), undefined);
  assert.match(structureTruncationNotice({ root: { name: "ctx" }, truncated: true, nodes_total: 9000, nodes_returned: 5000 }) ?? "", /5000 of 9000 nodes/);
});
