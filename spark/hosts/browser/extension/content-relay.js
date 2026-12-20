/* Copyright 2026 Nicolas Cassan. Licensed under Apache-2.0. */

(() => {
  const marker = "brique.browser.page/1";
  const port = chrome.runtime.connect({ name: "brique.browser.bridge/1" });
  let pendingOpen;
  let closed = false;
  // The instance descriptor is renewed every ~90 seconds and the hello binds the current one, so the relay asks the
  // page for a fresh one at the moment of the open and accepts the answer only within this window. The window is
  // longer than the 5 s an instance may take to sign a descriptor; a descriptor that still comes late starts a new
  // request, a bounded number of times, instead of leaving the page unopened.
  const DESCRIPTOR_WINDOW_MS = 6000;
  const DESCRIPTOR_RETRIES = 2;
  let descriptorWindowEnd = 0;
  let descriptorRetries = 0;

  const toPage = (message) => window.postMessage({ marker, direction: "extension", message }, location.origin);
  // No click is asked (engine/SECURITY.md D52): the extension is injected only where a Brique page can be (the
  // loopback over HTTP, as protocol.js canonicalSender also requires, and HTTPS pages), and no native process starts before a page asks to open. A page of the local
  // instance carries no descriptor and the native host accepts only the exact address of the web server of an
  // associated instance. A page that carries a descriptor (another instance, reached
  // with the identity of the person) can act only if its browser origin is in the descriptor's signed ui_origins:
  // the instance of the person checks it before signing anything.
  const askDescriptor = () => { descriptorWindowEnd = Date.now() + DESCRIPTOR_WINDOW_MS; toPage({ kind: "descriptor-request" }); };
  const tryOpen = () => {
    if (closed || !pendingOpen) return;
    if (pendingOpen.refreshDescriptor) { descriptorRetries = 0; askDescriptor(); return; }
    port.postMessage(pendingOpen);
    pendingOpen = undefined;
  };
  const releaseWithDescriptor = (descriptorB64) => {
    if (closed || !pendingOpen?.refreshDescriptor || descriptorWindowEnd === 0) return;
    if (Date.now() > descriptorWindowEnd) {
      if (descriptorRetries < DESCRIPTOR_RETRIES) { descriptorRetries += 1; askDescriptor(); return; }
      // The retries are spent: the page learns the open failed, and may ask again (H-11).
      pendingOpen = undefined;
      descriptorWindowEnd = 0;
      toPage({ kind: "open-result", ok: false, reason: "descriptor_late" });
      return;
    }
    const open = { kind: "open", uiName: pendingOpen.uiName, ...(descriptorB64 === undefined ? {} : { descriptorB64 }) };
    pendingOpen = undefined;
    descriptorWindowEnd = 0;
    port.postMessage(open);
  };
  // A port closed here never sees its own onDisconnect: the relay closes itself and tells the page, so a page
  // restored from the back-forward cache does not keep sending into a dead port (H-09).
  addEventListener("pagehide", () => {
    if (!closed) { closed = true; toPage({ kind: "disconnected" }); }
    port.disconnect();
  }, { once: true });

  port.onMessage.addListener((message) => {
    if (message?.kind === "ready") { toPage(message); return; }
    toPage(message);
  });
  port.onDisconnect.addListener(() => {
    closed = true;
    toPage({ kind: "disconnected" });
  });
  addEventListener("message", (event) => {
    if (event.source !== window || event.origin !== location.origin || event.data?.marker !== marker ||
        event.data?.direction !== "page" || typeof event.data.message?.kind !== "string") return;
    const message = event.data.message;
    // The MAIN and ISOLATED content-script worlds have no specified startup order.
    // Repeat readiness when the page announces itself after our first message.
    if (message.kind === "page-ready") { toPage({ kind: "relay-ready" }); return; }
    if (message.kind === "open") { pendingOpen = message; tryOpen(); return; }
    if (message.kind === "descriptor") { releaseWithDescriptor(message.descriptorB64); return; }
    if (message.kind === "send" || message.kind === "close") port.postMessage(message);
  });
  toPage({ kind: "relay-ready" });
})();
