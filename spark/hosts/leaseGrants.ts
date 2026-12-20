/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import { extractHTTPLease, extractHTTPWriteLease } from "../../pulse/runtime/matter/MatterRuntime.js";

// The Matter leases a host relays for a renderer that cannot reach the engine
// itself (VS Code webview: connect-src 'none', H-04). Same rules as the
// Electron host (window.cjs rememberLease/serveLease): only a lease the engine
// granted on this relay, to a loopback /substance/<id> URL, with its token;
// a write lease serves once. Tokens are never logged.

const LOCAL_HOST = /^(127(?:\.\d{1,3}){3}|localhost|\[::1\])$/i;
const MAX_GRANTS = 512;
const TOKEN = /^[A-Za-z0-9_-]{16,256}$/;

export function parseLeaseURL(source: string): URL | undefined {
  try {
    const url = new URL(source);
    if (url.protocol === "http:" && LOCAL_HOST.test(url.hostname) && url.port && !url.search && !url.hash &&
        !url.username && !url.password && /^\/substance\/[A-Za-z0-9_-]+$/.test(url.pathname)) return url;
  } catch { /* An invalid lease is not granted to the renderer. */ }
  return undefined;
}

export class LeaseGrants {
  private readonly grants = new Map<string, string>();

  /** Reads a frame the relay delivers; a lease it grants becomes servable. */
  remember(frame: string): void {
    try {
      const message = JSON.parse(frame);
      if (message?.kind !== "response" || message.response?.status !== "ok") return;
      const payload = message.response.payload;
      for (const [method, lease] of [["GET", extractHTTPLease(payload)], ["PUT", extractHTTPWriteLease(payload)]] as const) {
        if (!lease || typeof lease.token !== "string" || !TOKEN.test(lease.token)) continue;
        const url = parseLeaseURL(lease.url);
        if (!url) continue;
        this.grants.set(`${method} ${url.href}`, `Bearer ${lease.token}`);
        if (this.grants.size > MAX_GRANTS) this.grants.delete(this.grants.keys().next().value as string);
      }
    } catch { /* The relay still delivers the frame to Pulse. */ }
  }

  /** The URL to fetch if this request matches a granted lease; a write lease is used up. */
  take(method: string, source: string, authorization: string | undefined): URL | undefined {
    const url = parseLeaseURL(source);
    if (!url || !authorization) return undefined;
    const key = `${method} ${url.href}`;
    if (this.grants.get(key) !== authorization) return undefined;
    if (method === "PUT") this.grants.delete(key);
    return url;
  }

  clear(): void {
    this.grants.clear();
  }
}

// A lease answer crosses the webview message channel whole; past this size the host answers 413.
export const MAX_RELAYED_LEASE_BYTES = 64 << 20;

export type LeaseFetchRequest = {
  kind: "spark.lease.fetch";
  requestId: string;
  url: string;
  method: "GET" | "PUT";
  authorization?: string;
  body?: Uint8Array;
};

export type LeaseFetchResult = {
  kind: "spark.lease.result";
  requestId: string;
  status: number;
  contentType?: string;
  body?: Uint8Array;
};

export function isLeaseFetchRequest(value: unknown): value is LeaseFetchRequest {
  const v = value as Partial<LeaseFetchRequest> | null;
  return typeof v === "object" && v !== null && v.kind === "spark.lease.fetch" && typeof v.requestId === "string" &&
    typeof v.url === "string" && (v.method === "GET" || v.method === "PUT");
}

/** Serves one lease request for a webview: checked against the grants, fetched by the host. */
export async function relayLeaseFetch(
  request: LeaseFetchRequest,
  grants: LeaseGrants,
  fetchImpl: typeof fetch = fetch,
): Promise<LeaseFetchResult> {
  const answer = (status: number, extra: Partial<LeaseFetchResult> = {}): LeaseFetchResult =>
    ({ kind: "spark.lease.result", requestId: request.requestId, status, ...extra });
  const url = grants.take(request.method, request.url, request.authorization);
  if (!url) return answer(403);
  try {
    const response = await fetchImpl(url.href, {
      method: request.method,
      headers: { Authorization: request.authorization! },
      ...(request.method === "PUT" && request.body ? { body: request.body as unknown as BodyInit } : {}),
      redirect: "error",
    });
    const bytes = await readBounded(response, MAX_RELAYED_LEASE_BYTES);
    if (!bytes) return answer(413);
    const contentType = response.headers.get("content-type") ?? undefined;
    return answer(response.status, { ...(contentType ? { contentType } : {}), body: bytes });
  } catch {
    return answer(502);
  }
}

async function readBounded(response: Response, limit: number): Promise<Uint8Array | undefined> {
  if (!response.body) return new Uint8Array();
  const reader = response.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > limit) {
      await reader.cancel().catch(() => {});
      return undefined;
    }
    chunks.push(value);
  }
  const bytes = new Uint8Array(size);
  let offset = 0;
  for (const chunk of chunks) { bytes.set(chunk, offset); offset += chunk.byteLength; }
  return bytes;
}
