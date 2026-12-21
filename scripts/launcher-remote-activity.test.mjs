import assert from "node:assert/strict";
import test from "node:test";

import { remoteActivity } from "../launcher/web_ui_static/remote_activity.js";

test("nothing running on the server shows nothing", () => {
  assert.equal(remoteActivity(), "");
  assert.equal(remoteActivity({ remote: { feedback: "Done." }, security: { busy: false }, models: { busy: false } }), "");
});

test("every kind of remote command says it is in progress, with its step", () => {
  assert.equal(remoteActivity({ remote: { busy: true, feedback: "Connecting over SSH…" } }), "Command in progress on the server · Connecting over SSH…");
  assert.equal(remoteActivity({ remote: { jobRunning: "backup", feedback: "…" } }), "Backup in progress on the server");
  assert.equal(remoteActivity({ remote: { jobRunning: "publish", feedback: "Copying the publication" } }), "Web UI publication in progress on the server · Copying the publication");
  assert.equal(remoteActivity({ remote: { updating: true, feedback: "Building the image" } }), "Update in progress on the server · Building the image");
  assert.equal(remoteActivity({ remote: { gitBusy: true } }), "Git operation in progress on the server…");
  assert.equal(remoteActivity({ security: { busy: true } }), "BriqueSec command in progress on the server…");
  assert.equal(remoteActivity({ models: { busy: true } }), "Models command in progress on the server…");
});
