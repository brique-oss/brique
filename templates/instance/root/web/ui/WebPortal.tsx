/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import React, { useEffect, useMemo, useState } from "react";
import { PulseRuntime } from "@spark/pulse/runtime";
import { applications } from "./applications";
import { BriqueLogo } from "./BriqueLogo";
import { REFUSED_TEXT, portalAnswer, waitingText } from "./portalStatus";

export type WebPortalProps = {
  pulse?: PulseRuntime;
  transportUrl?: string;
  rootContextId?: string;
};

type Entry = { contextPath: string; uiName: string; url: string };
type Listing = { state: "loading" | "refused" } | { state: "connecting"; unanswered: number } | { state: "ready"; entries: Entry[] };

// The host gives the page its pulse (the connection to the engine); a page opened without a host
// (development) makes its own. The page uses it directly: it needs no context provider.
export function WebPortal({ pulse: providedPulse, transportUrl }: WebPortalProps) {
  const pulse = useMemo(() => {
    if (providedPulse) return providedPulse;
    return new PulseRuntime({ webSocketUrl: transportUrl ?? resolveTransportUrl(), maxMessagesPerFlow: 20, terminalFlowTtlMs: 30000 });
  }, [providedPulse, transportUrl]);
  useEffect(() => {
    if (providedPulse) return;
    return () => pulse.teardown();
  }, [providedPulse, pulse]);
  return <Portal pulse={pulse} />;
}

const RETRY_MS = 1500;

function Portal({ pulse }: { pulse: PulseRuntime }) {
  const [listing, setListing] = useState<Listing>({ state: "loading" });

  // The page starts on the anonymous connection and may be switched to the identified one (the browser
  // extension) a moment later, after the person's first click: a request sent before the switch fails.
  // It is therefore asked again until the engine answers, instead of staying on the first failure. A refusal of the
  // policy is final: the visitor may not list the applications, and asking again changes nothing.
  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let unanswered = 0;
    const attempt = () => {
      pulse.emitUIIntentionAndWait({
        to: { context: "/root", type: "reflexive", cap: "ui.list" },
        params: {},
        sourcePathUI: "/web",
        targetPathUI: "/web",
      }).then(portalAnswer, portalAnswer).then((answer) => {
        if (!active) return;
        if (answer.kind === "listed") { setListing({ state: "ready", entries: answer.result.filter(isEntry) }); return; }
        if (answer.kind === "refused") { setListing({ state: "refused" }); return; }
        unanswered += 1;
        setListing({ state: "connecting", unanswered });
        timer = setTimeout(attempt, RETRY_MS);
      });
    };
    attempt();
    return () => { active = false; if (timer) clearTimeout(timer); };
  }, [pulse]);

  const entries = listing.state === "ready" ? listing.entries : [];
  const availableApps = applications.flatMap((application) => {
    const entry = entries.find(({ contextPath, uiName }) =>
      application.contextPath === contextPath && application.uiName === uiName);
    return entry ? [{ ...application, url: entry.url }] : [];
  });

  return (
    <div style={styles.page}>
      <header style={styles.header}>
        <div style={styles.brand}>
          <BriqueLogo />
          <span>Brique</span>
        </div>
      </header>
      <main style={styles.content}>
        <h1 style={styles.title}>Welcome to your Brique instance</h1>
        <p style={styles.intro}>Choose an application to get started.</p>
        <section aria-labelledby="available-applications" aria-busy={listing.state === "loading"}>
          <h2 id="available-applications" style={styles.sectionTitle}>Applications</h2>
          {listing.state === "loading" && <p role="status" style={styles.status}>Loading applications…</p>}
          {listing.state === "connecting" && (
            <p role="status" style={styles.status}>{waitingText(listing.unanswered, location.protocol === "https:")}</p>
          )}
          {listing.state === "refused" && <p role="status" style={styles.status}>{REFUSED_TEXT}</p>}
          {listing.state === "ready" && availableApps.length === 0 && (
            <p style={styles.status}>No applications are available to you on this instance.</p>
          )}
          {availableApps.length > 0 && (
            <ul style={styles.catalog}>
              {availableApps.map((app) => (
                <li key={`${app.contextPath}/${app.uiName}`} style={styles.card}>
                  <h3 style={styles.cardTitle}>{app.title}</h3>
                  <p style={styles.description}>{app.description}</p>
                  <p style={styles.description}>{app.firstStep}</p>
                  {app.prerequisite && <p style={styles.prerequisite}>{app.prerequisite}</p>}
                  <div style={styles.actions}>
                    <a href={app.url} style={styles.open}>Open {app.title} <span aria-hidden="true">→</span></a>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      </main>
    </div>
  );
}

function isEntry(value: unknown): value is Entry {
  const entry = value as Entry;
  return !!entry && typeof entry.contextPath === "string" && typeof entry.uiName === "string" && typeof entry.url === "string";
}

function resolveTransportUrl(): string {
  const env = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env;
  return env?.SPARK_UI_TRANSPORT_URL ?? "ws://localhost:8080/web/ws";
}

// Light and dark values come from the Launcher palette in launcher/web_ui_static/style.css.
const palette = {
  background: "light-dark(#f0f0f6, #11111c)",
  header: "light-dark(#f0f0f5, #14141e)",
  divider: "light-dark(#e6e6eb, #30313c)",
  text: "light-dark(#111119, #f1f1f5)",
  muted: "light-dark(#40414f, #b4b5c2)",
  card: "light-dark(#edeef3, #191a26)",
  cardBorder: "light-dark(#e5e6ec, #2d303e)",
  button: "light-dark(#073092, #7299f8)",
  buttonText: "light-dark(#edf1f9, #0c1323)",
  buttonBorder: "light-dark(#002686, #81a5ff)",
};

const horizontalPadding = "clamp(16px, 5vw, 40px)";
const styles = {
  page: {
    position: "fixed", inset: 0, overflow: "auto", colorScheme: "light dark",
    background: palette.background, color: palette.text,
    font: '15px/1.45 -apple-system, BlinkMacSystemFont, "Segoe UI", Arial, sans-serif',
  },
  header: { background: palette.header, borderBottom: `1px solid ${palette.divider}` },
  brand: {
    display: "flex", alignItems: "center", gap: 12, maxWidth: 960, margin: "0 auto",
    padding: `14px ${horizontalPadding}`, fontSize: 19, fontWeight: 650, letterSpacing: "-.4px",
  },
  content: { maxWidth: 960, margin: "0 auto", padding: `clamp(32px, 7vw, 72px) ${horizontalPadding}` },
  title: { fontSize: "clamp(28px, 5vw, 38px)", lineHeight: 1.15, letterSpacing: "-.8px", margin: 0 },
  intro: { fontSize: 17, color: palette.muted, margin: "10px 0 34px" },
  sectionTitle: { fontSize: 17, fontWeight: 650, margin: "0 0 12px" },
  status: { color: palette.muted, maxWidth: 520, margin: 0 },
  catalog: {
    display: "grid", gridTemplateColumns: "repeat(auto-fill, minmax(min(100%, 400px), 1fr))",
    gap: 16, listStyle: "none", margin: 0, padding: 0,
  },
  card: {
    display: "flex", flexDirection: "column", background: palette.card, border: `1px solid ${palette.cardBorder}`,
    borderRadius: 10, padding: "clamp(16px, 3vw, 24px)",
  },
  cardTitle: { fontSize: 21, fontWeight: 650, margin: "0 0 8px" },
  description: { color: palette.muted, margin: "0 0 12px" },
  prerequisite: { borderTop: `1px solid ${palette.cardBorder}`, color: palette.muted, fontSize: 13, margin: "4px 0 16px", paddingTop: 12 },
  actions: { marginTop: "auto" },
  open: {
    display: "inline-flex", alignItems: "center", justifyContent: "center", gap: 12, minHeight: 42, padding: "0 16px",
    borderRadius: 8, border: `1px solid ${palette.buttonBorder}`, background: palette.button, color: palette.buttonText,
    fontWeight: 650, fontSize: 14, textDecoration: "none",
  },
} satisfies Record<string, React.CSSProperties>;

export default WebPortal;
