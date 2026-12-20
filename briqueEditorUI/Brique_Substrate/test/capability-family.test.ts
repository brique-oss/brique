import { test } from "node:test";
import assert from "node:assert/strict";
import { resolveCapabilityAddressType } from "../execution/pulseRuntimeBridge.ts";
import { NATIVE_CAPACITIES } from "../capability/nativeCapacityCatalog.generated.ts";

// X7-12 / I-11: the editor addresses every native capacity to the family the
// engine's descriptors give it, read from the generated catalog.

test("every native capacity goes to its catalog family", () => {
  for (const capacity of NATIVE_CAPACITIES) {
    assert.equal(resolveCapabilityAddressType(capacity.name), capacity.family, capacity.name);
  }
});

test("the families a prefix guess got wrong", () => {
  assert.equal(resolveCapabilityAddressType("trace.user"), "trace");
  assert.equal(resolveCapabilityAddressType("ui.open"), "reflexive");
  assert.equal(resolveCapabilityAddressType("context.restart"), "control");
});

test("the Control short names and user capacities", () => {
  assert.equal(resolveCapabilityAddressType("restart"), "control");
  assert.equal(resolveCapabilityAddressType("counter.increment"), "user");
});
