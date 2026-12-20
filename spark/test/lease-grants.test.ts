/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import assert from "node:assert/strict";
import test from "node:test";
import { LeaseGrants, parseLeaseURL, relayLeaseFetch } from "../hosts/leaseGrants.js";

// H-04: the VS Code host carries the Matter leases its webview cannot fetch,
// under the Electron host's rules.

const TOKEN = "tok_abcdefghijklmnop";
const URL_OK = "http://127.0.0.1:18204/substance/abc";

function granted(payload: unknown): string {
  return JSON.stringify({ kind: "response", response: { intention_id: "i", status: "ok", payload } });
}

test("only a loopback /substance URL is a lease", () => {
  assert.ok(parseLeaseURL(URL_OK));
  assert.equal(parseLeaseURL("http://example.com:1/substance/abc"), undefined);
  assert.equal(parseLeaseURL("http://127.0.0.1:1/etc/passwd"), undefined);
  assert.equal(parseLeaseURL("http://127.0.0.1:1/substance/abc?x=1"), undefined);
});

test("a granted read lease is fetched by the host and answered whole", async () => {
  const grants = new LeaseGrants();
  grants.remember(granted({ data: { kind: "http", http: { base_url: "http://127.0.0.1:18204", path: "/substance/abc", tok: TOKEN } } }));
  const seen: Array<{ url: string; auth: unknown }> = [];
  const fake = (async (url: string, init: RequestInit) => {
    seen.push({ url, auth: (init.headers as Record<string, string>).Authorization });
    return new Response("hello", { status: 200, headers: { "content-type": "text/plain" } });
  }) as unknown as typeof fetch;
  const result = await relayLeaseFetch({ kind: "spark.lease.fetch", requestId: "r1", url: URL_OK, method: "GET", authorization: `Bearer ${TOKEN}` }, grants, fake);
  assert.equal(result.status, 200);
  assert.equal(new TextDecoder().decode(result.body), "hello");
  assert.deepEqual(seen, [{ url: URL_OK, auth: `Bearer ${TOKEN}` }]);
});

test("an ungranted lease, a wrong token or a spent write lease is refused", async () => {
  const grants = new LeaseGrants();
  grants.remember(granted({ http_data: { base_url: "http://127.0.0.1:18204", path: "/substance/abc", tok: TOKEN } }));
  const fake = (async () => new Response(null, { status: 204 })) as unknown as typeof fetch;
  const put = (auth: string) => relayLeaseFetch({ kind: "spark.lease.fetch", requestId: "r", url: URL_OK, method: "PUT", authorization: auth, body: new Uint8Array([1]) }, grants, fake);
  assert.equal((await put("Bearer wrong_token_xxxxxxxx")).status, 403);
  assert.equal((await put(`Bearer ${TOKEN}`)).status, 204);
  assert.equal((await put(`Bearer ${TOKEN}`)).status, 403, "a write lease serves once");
  const get = await relayLeaseFetch({ kind: "spark.lease.fetch", requestId: "r", url: URL_OK, method: "GET", authorization: `Bearer ${TOKEN}` }, grants, fake);
  assert.equal(get.status, 403, "no read lease was granted");
});
