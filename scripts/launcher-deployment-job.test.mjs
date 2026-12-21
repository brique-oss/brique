import assert from "node:assert/strict";
import test from "node:test";

import { followsDeployment } from "../launcher/web_ui_static/deployment_job.js";

const job = { step: "Building the image", running: true, target: { host: "brique@my-server", directory: "/home/brique/brique/alpha" } };

test("a deployment to the default directory is followed through the resolved destination", () => {
  const draft = { host: "brique@my-server", directory: "", result: { host: "brique@my-server", directory: "/home/brique/brique/alpha" } };
  assert.equal(followsDeployment(job, draft), true);
});

test("a directory typed in the form is followed", () => {
  assert.equal(followsDeployment(job, { host: "brique@my-server", directory: "/home/brique/brique/alpha" }), true);
});

test("the job of another destination is not followed", () => {
  const draft = { host: "brique@my-server", directory: "", result: { host: "brique@my-server", directory: "/home/brique/brique/beta" } };
  assert.equal(followsDeployment(job, draft), false);
  assert.equal(followsDeployment(job, { host: "other", directory: "/home/brique/brique/alpha" }), false);
  assert.equal(followsDeployment({ step: "x" }, draft), false);
});

test("the running step shows the time spent on it", async () => {
  const { stepElapsed } = await import("../launcher/web_ui_static/deployment_job.js");
  const since = "2026-12-21T18:00:00Z", start = Date.parse(since);
  assert.equal(stepElapsed({ running: true, step_since: since }, start + 12_000), "12 s");
  assert.equal(stepElapsed({ running: true, step_since: since }, start + 185_000), "3 min 05 s");
  assert.equal(stepElapsed({ running: false, step_since: since }, start + 185_000), "");
  assert.equal(stepElapsed({ running: true }, start), "");
});
