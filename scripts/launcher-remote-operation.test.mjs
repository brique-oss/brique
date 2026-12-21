import assert from "node:assert/strict";
import test from "node:test";

import { remoteOperationKind } from "../launcher/web_ui_static/remote_operation.js";

test("the Models and BriqueSec buttons of a remote instance reach their handler", () => {
  assert.equal(remoteOperationKind("model-add"), "models");
  assert.equal(remoteOperationKind("model-save"), "models");
  assert.equal(remoteOperationKind("sec-principal-add"), "security");
});

test("an operation of a local instance does nothing on a remote one", () => {
  assert.equal(remoteOperationKind("start"), "");
  assert.equal(remoteOperationKind("publish"), "");
});
