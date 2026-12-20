/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The management page is served by the supervisor: once it is stopped, the page cannot start it again.
// The desktop application can, so it offers that one operation to the page, and nothing else.
const { contextBridge, ipcRenderer } = require("electron");

contextBridge.exposeInMainWorld("briqueDesktop", {
  startSupervisor: () => ipcRenderer.invoke("brique:start-supervisor"),
});
