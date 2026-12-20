/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

const { contextBridge, ipcRenderer } = require("electron");

function subscribe(channel, callback) {
  const listener = (_event, value) => callback(value);
  ipcRenderer.on(channel, listener);
  return () => ipcRenderer.removeListener(channel, listener);
}

const editor = process.argv.includes("--spark-editor-window") ? {
  launchContextUI: (contextPath) => ipcRenderer.invoke("spark:editor:launch-ui", contextPath),
  openLocalPath: (input) => ipcRenderer.invoke("spark:editor:open-path", input),
  openWithOS: (input) => ipcRenderer.invoke("spark:editor:open-path", input),
  startFileDrag: (input) => ipcRenderer.invoke("spark:editor:drag", input),
  clearTraceFiles: (input) => ipcRenderer.invoke("spark:editor:clear-trace", input),
} : undefined;

contextBridge.exposeInMainWorld("__SPARK_ELECTRON__", {
  payload: () => ipcRenderer.invoke("spark:payload"),
  ready: () => ipcRenderer.send("spark:ready"),
  failed: () => ipcRenderer.send("spark:failed"),
  editor,
  transport: {
    open: () => ipcRenderer.send("spark:transport:open"),
    reconnect: () => ipcRenderer.send("spark:transport:reconnect"),
    close: () => ipcRenderer.send("spark:transport:close"),
    send: (frame) => ipcRenderer.invoke("spark:transport:send", frame),
    subscribe: (callback) => subscribe("spark:transport:message", callback),
    subscribeToConnectionState: (callback) => {
      callback("disconnected");
      return subscribe("spark:transport:state", callback);
    },
  },
});
