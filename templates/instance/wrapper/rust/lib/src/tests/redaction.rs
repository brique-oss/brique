/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A failed connection never writes the launch secret: the wrapper URL carries it in /k/<secret>/, and the error, which the
//! wrapper logs, keeps only the cause (Wrapper.md section 14, vector V12).

use std::io::{Read, Write};
use std::net::TcpListener;

use crate::transport::Transport;

const SECRET: &str = "v12-launch-secret-0123456789abcdef";

#[test]
fn a_connection_failure_never_carries_the_launch_secret() {
    let refused = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap();
    let rejecting = TcpListener::bind("127.0.0.1:0").unwrap();
    let rejecting_at = rejecting.local_addr().unwrap();
    std::thread::spawn(move || {
        for stream in rejecting.incoming() {
            let Ok(mut stream) = stream else { return };
            let mut buffer = [0u8; 4096];
            let _ = stream.read(&mut buffer);
            let _ = stream.write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
        }
    });
    for (name, url) in [
        ("refused", format!("ws://{refused}/k/{SECRET}/ws")),
        ("handshake refused", format!("ws://{rejecting_at}/k/{SECRET}/ws")),
        ("no port", format!("ws://engine.invalid/k/{SECRET}/ws")),
        ("not ws", format!("wss://127.0.0.1:1/k/{SECRET}/ws")),
    ] {
        let text = Transport::default().connect(&url).expect_err(name).to_string();
        assert!(!text.contains("/k/") && !text.contains(SECRET), "{name}: the error carries the launch secret: {text}");
    }
}
