/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { createHash, randomUUID } from "node:crypto";
import { setTimeout as sleep } from "node:timers/promises";
import WebSocket from "ws";
import { expectedEcho, fixtureMessage, matterBytes, matterID, qualificationContext } from "./deployment-fixture.mjs";

const [origin, clientsText = "2", callsText = "32", ...extra] = process.argv.slice(2);
const target = origin && new URL(origin);
const clients = Number(clientsText);
const calls = Number(callsText);
if (target?.protocol !== "https:" || target.origin !== origin || extra.length ||
    !Number.isInteger(clients) || clients < 1 || clients > 16 ||
    !Number.isInteger(calls) || calls < 2 || calls > 5000 || calls % 2 !== 0) {
  throw new Error("usage: deployment-load.mjs <https-origin> [clients 1–16] [even calls per client 2–5000]");
}

const timeout = 15000;
const callsPerSecondPerClient = Math.min(8, 16 / clients);
const expectedMatter = createHash("sha256").update(Buffer.alloc(matterBytes, "Q")).digest("hex");
const websocketURL = `${origin.replace(/^https:/u, "wss:")}/__brique/public/main`;

function openSession() {
  const socket = new WebSocket(websocketURL, "brique.public-web.v1", {
    headers: { Origin: origin }, perMessageDeflate: false, handshakeTimeout: timeout,
    maxPayload: 64 << 10,
  });
  return new Promise((resolve, reject) => {
    socket.once("open", () => resolve(socket));
    socket.on("error", reject);
  });
}

function send(socket, context, family, cap, params) {
  const id = randomUUID();
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => finish(new Error(`${cap} timed out`)), timeout);
    function finish(error, payload) {
      clearTimeout(timer);
      socket.off("message", read);
      socket.off("close", closed);
      socket.off("error", failed);
      if (error) reject(error);
      else resolve(payload);
    }
    function closed() { finish(new Error(`${cap} interrupted by closing transport`)); }
    function failed() { finish(new Error(`${cap} transport failed`)); }
    function read(raw) {
      let response;
      try {
        response = JSON.parse(raw.toString()).response;
      } catch {
        finish(new Error("invalid WebSocket JSON"));
        return;
      }
      if (response?.intention_id !== id) return;
      if (response.status !== "ok") {
        const detail = [response.error?.code, response.error?.details?.reason]
          .filter((value) => typeof value === "string" && /^[a-z0-9_]{1,64}$/iu.test(value));
        finish(new Error(`${cap} was refused${detail.length ? ` (${detail.join("/")})` : ""}`));
        return;
      }
      finish(null, response.payload);
    }
    socket.on("message", read);
    socket.once("close", closed);
    socket.once("error", failed);
    socket.send(JSON.stringify({
      kind: "intention", ts: "",
      intention: { intention_id: id, await_response: true, to: { context, type: family, cap }, params },
    }));
  });
}

async function composedCall(socket) {
  const started = performance.now();
  const result = await send(socket, qualificationContext, "user", "qualification.compose", { message: fixtureMessage });
  if (result?.echo !== expectedEcho) throw new Error("composition response differs from the fixture");
  return performance.now() - started;
}

async function transferMatter(socket) {
  const started = performance.now();
  const payload = await send(socket, "/root", "matter", "matter.read", { matter_id: matterID, read_mode: "data" });
  const handle = payload?.data?.http;
  if (handle?.base_url !== origin || !/^\/substance\/[A-Za-z0-9_-]+$/u.test(handle.path) ||
      typeof handle.tok !== "string" || !handle.tok) {
    throw new Error("invalid Matter handle for the declared origin");
  }
  const response = await fetch(`${origin}${handle.path}`, {
    redirect: "error", signal: AbortSignal.timeout(timeout), headers: { Authorization: `Bearer ${handle.tok}` },
  });
  if (response.status !== 200 || !response.body) {
    await response.body?.cancel();
    throw new Error(`Matter download returned HTTP ${response.status}`);
  }
  let bytes = 0;
  const digest = createHash("sha256");
  for await (const chunk of response.body) {
    bytes += chunk.length;
    if (bytes > matterBytes) throw new Error("Matter download exceeds the fixture size");
    digest.update(chunk);
  }
  if (bytes !== matterBytes || digest.digest("hex") !== expectedMatter) throw new Error("Matter bytes differ from the fixture");
  return performance.now() - started;
}

async function worker() {
  const durations = [];
  const handshakes = [];
  const transfers = [];
  for (let half = 0; half < 2; half++) {
    const started = performance.now();
    const socket = await openSession();
    handshakes.push(performance.now() - started);
    try {
      for (let count = 0; count < calls / 2; count++) {
        const duration = await composedCall(socket);
        durations.push(duration);
        if (count + 1 < calls / 2) await sleep(Math.max(0, 1000 / callsPerSecondPerClient - duration));
      }
      transfers.push(await transferMatter(socket));
    } finally {
      socket.close();
    }
  }
  return { durations, handshakes, transfers };
}

function summary(values) {
  values.sort((left, right) => left - right);
  const percentile = (fraction) => Number(values[Math.ceil(values.length * fraction) - 1].toFixed(3));
  return { count: values.length, p50_ms: percentile(0.5), p95_ms: percentile(0.95), max_ms: percentile(1) };
}

const page = await fetch(origin, { redirect: "error", signal: AbortSignal.timeout(timeout) });
if (page.status !== 200) throw new Error(`published UI returned HTTP ${page.status}`);
await page.body?.cancel();
const cold = await openSession();
let first;
try {
  first = await composedCall(cold);
} finally {
  cold.close();
}
const began = performance.now();
const samples = await Promise.all(Array.from({ length: clients }, worker));
const elapsed = performance.now() - began;
console.log(JSON.stringify({
  format: "brique.deployment-load/1",
  clients, calls_per_client: calls, calls_per_second_per_client: callsPerSecondPerClient,
  first_call_ms: Number(first.toFixed(3)),
  elapsed_ms: Number(elapsed.toFixed(3)), calls_per_second_including_transfers: Number((clients * calls * 1000 / elapsed).toFixed(2)),
  intention: summary(samples.flatMap((sample) => sample.durations)),
  websocket: summary(samples.flatMap((sample) => sample.handshakes)),
  matter: { bytes_per_transfer: matterBytes, sha256: expectedMatter, ...summary(samples.flatMap((sample) => sample.transfers)) },
}, null, 2));
