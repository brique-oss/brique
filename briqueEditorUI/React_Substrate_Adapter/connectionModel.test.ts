import { test } from "node:test";
import assert from "node:assert/strict";
import { INITIAL_CONNECTION_TRACK, connectionBanner, trackConnection } from "./connectionModel.ts";

test("the first connection does not count as a return", () => {
  const track = trackConnection(INITIAL_CONNECTION_TRACK, "connected");
  assert.equal(track.epoch, 0);
  assert.equal(track.everConnected, true);
  assert.equal(connectionBanner(track), undefined);
});

test("each return to connected after a loss moves the epoch", () => {
  let track = trackConnection(INITIAL_CONNECTION_TRACK, "connected");
  track = trackConnection(track, "disconnected");
  assert.match(connectionBanner(track) ?? "", /lost; reconnecting/);
  track = trackConnection(track, "connected");
  assert.equal(track.epoch, 1);
  track = trackConnection(track, "connected");
  assert.equal(track.epoch, 1, "a repeated state is not a return");
  track = trackConnection(trackConnection(track, "disconnected"), "connected");
  assert.equal(track.epoch, 2);
});

test("before any connection the banner says connecting, and a replaced window says so", () => {
  assert.equal(connectionBanner(INITIAL_CONNECTION_TRACK), "Connecting to the engine…");
  const replaced = trackConnection(trackConnection(INITIAL_CONNECTION_TRACK, "connected"), "replaced");
  assert.match(connectionBanner(replaced) ?? "", /opened in another window/);
});
