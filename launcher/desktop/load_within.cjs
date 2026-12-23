/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// A panel that never finishes loading (a supervisor that accepts the connection and never answers, a stalled
// proxy) would leave the desktop client with no window and no message. The load is bounded: past the delay it is
// stopped and rejected, so the caller shows its Retry / Quit dialog.
const LOAD_TIMEOUT_MS = 30_000;

function loadWithin(window, url, timeoutMs = LOAD_TIMEOUT_MS) {
  let timer;
  const expired = new Promise((_, reject) => {
    timer = setTimeout(() => {
      if (!window.isDestroyed()) window.webContents.stop();
      reject(new Error(`the Launcher panel did not load within ${Math.round(timeoutMs / 1000)} s`));
    }, timeoutMs);
  });
  const loading = window.loadURL(url);
  // A load stopped by the timeout rejects too: that rejection is already reported by the timeout.
  loading.catch(() => {});
  return Promise.race([loading, expired]).finally(() => clearTimeout(timer));
}

module.exports = { LOAD_TIMEOUT_MS, loadWithin };
