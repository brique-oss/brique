/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The WebSocket link to the boundary context of the wrapper.

use std::io;
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::Value;

use crate::frame;
use crate::ws::WsConn;
use crate::Envelope;

#[derive(Default)]
pub(crate) struct Transport {
    conn: Mutex<Option<Arc<WsConn>>>,
}

impl Transport {
    /// Connects, asking again while the listener refuses the connection (five attempts, from 100 ms to 1 s apart).
    /// The error keeps the kind of the network failure, so that a refused connection is known by its kind
    /// (`is_connection_refused`), never by its words.
    pub fn connect(&self, url: &str) -> Result<(), io::Error> {
        let mut delay = Duration::from_millis(100);
        for attempt in 1..=5 {
            match WsConn::connect(url) {
                Ok(conn) => {
                    *self.lock() = Some(Arc::new(conn));
                    return Ok(());
                }
                Err(err) if attempt < 5 && err.kind() == io::ErrorKind::ConnectionRefused => {
                    std::thread::sleep(delay);
                    delay = (delay * 2).min(Duration::from_secs(1));
                }
                Err(err) => return Err(io::Error::new(err.kind(), format!("transport connect: {err}"))),
            }
        }
        Err(io::Error::new(io::ErrorKind::Other, "transport connect failed"))
    }

    fn lock(&self) -> std::sync::MutexGuard<'_, Option<Arc<WsConn>>> {
        self.conn.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    fn current(&self) -> Option<Arc<WsConn>> {
        self.lock().clone()
    }

    pub fn send(&self, envelope: &Envelope, delegation: &str) -> Result<(), String> {
        self.send_message(envelope, &envelope.kind, delegation)
    }

    /// Sends any serializable envelope of the given kind (the raw path keeps every field of the intention it was given).
    pub fn send_message<T: serde::Serialize>(&self, envelope: &T, kind: &str, delegation: &str) -> Result<(), String> {
        let conn = self.current().ok_or("transport: not connected")?;
        let data = frame::encode(envelope, kind, delegation)?;
        conn.send_text(&data).map_err(|err| format!("transport send: {err}"))
    }

    /// Calls `handler` for each received message until the connection closes.
    pub fn receive_loop(&self, mut handler: impl FnMut(String)) -> Result<(), String> {
        let conn = self.current().ok_or("transport: not connected")?;
        loop {
            match conn.receive_text() {
                Ok(Some(message)) => handler(message),
                Ok(None) => return Ok(()),
                Err(err) if is_expected_close(&err) => return Ok(()),
                Err(err) => return Err(err.to_string()),
            }
        }
    }

    pub fn close(&self) {
        if let Some(conn) = self.current() {
            conn.close();
        }
    }
}

fn is_expected_close(err: &io::Error) -> bool {
    matches!(
        err.kind(),
        io::ErrorKind::ConnectionReset
            | io::ErrorKind::ConnectionAborted
            | io::ErrorKind::BrokenPipe
            | io::ErrorKind::NotConnected
            | io::ErrorKind::UnexpectedEof
    )
}

/// The WebSocket URL of the wrapper interface named `wrapper_name` in `<ctx_dir>/context.json`. `BRIQUE_WS_URL` (a base URL)
/// or `BRIQUE_WS_ADDR` (the listener address) given by the engine take the place of what the file leaves out.
pub(crate) fn resolve_wrapper_url(ctx_dir: &Path, wrapper_name: &str) -> Result<String, String> {
    let data = std::fs::read_to_string(ctx_dir.join("context.json")).map_err(|err| format!("resolve wrapper url: {err}"))?;
    let doc: Value = serde_json::from_str(&data).map_err(|err| format!("resolve wrapper url parse: {err}"))?;
    let interfaces =
        doc.pointer("/brique/engine_config/communication/interfaces").and_then(Value::as_array).cloned().unwrap_or_default();
    let text = |value: &Value, pointer: &str| value.pointer(pointer).and_then(Value::as_str).unwrap_or("").to_string();
    for interface in &interfaces {
        if text(interface, "/type") != "wrapper" || text(interface, "/name") != wrapper_name || text(interface, "/driver") != "ws"
        {
            continue;
        }
        let mut path = text(interface, "/config/path");
        if path.is_empty() {
            path = "/ws".into();
        }
        let base = std::env::var("BRIQUE_WS_URL").unwrap_or_default();
        let base = base.trim().trim_end_matches('/');
        if !base.is_empty() {
            return Ok(format!("{base}{path}"));
        }
        let mut addr = text(interface, "/config/addr").trim().to_string();
        if addr.is_empty() {
            addr = std::env::var("BRIQUE_WS_ADDR").unwrap_or_default().trim().to_string();
        }
        if addr.is_empty() {
            return Err("shared websocket listener addr not provided".into());
        }
        if addr.starts_with(':') {
            return Ok(format!("ws://127.0.0.1{addr}{path}"));
        }
        let colon = addr.rfind(':').ok_or_else(|| format!("resolve wrapper url addr: missing port in {addr:?}"))?;
        let (host, port) = (&addr[..colon], &addr[colon + 1..]);
        let host = if host.is_empty() || host == "0.0.0.0" { "127.0.0.1" } else { host };
        return Ok(format!("ws://{host}:{port}{path}"));
    }
    Err(format!("wrapper interface {wrapper_name:?} not found in context.json"))
}

#[cfg(test)]
mod refused_tests {
    use super::*;
    use crate::errors::{is_connection_refused, Error};

    // A refused connection is known by the kind of the error, not by its words (review X3-10).
    #[test]
    fn a_refused_connection_is_known_by_its_kind() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        drop(listener);
        let err: Error = Box::new(Transport::default().connect(&format!("ws://{address}/ws")).unwrap_err());
        assert!(is_connection_refused(&err), "not recognised: {err}");
        let words: Error = "transport connect: Connection refused (os error 61)".into();
        assert!(!is_connection_refused(&words), "the words of an error were read");
    }
}
