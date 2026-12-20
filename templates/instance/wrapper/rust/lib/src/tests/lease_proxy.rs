/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A Matter lease goes straight to the engine, never through a proxy of the environment: its URL carries a one-shot token
//! (Wrapper.md section 14.1, vector V13).

use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use crate::http::{LeaseHttp, Ureq};

/// A listener on the loopback that answers every connection with `answer` and counts the connections.
fn listener(answer: &'static str) -> (String, Arc<AtomicUsize>) {
    let socket = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = format!("http://{}", socket.local_addr().unwrap());
    let seen = Arc::new(AtomicUsize::new(0));
    let count = seen.clone();
    std::thread::spawn(move || {
        for stream in socket.incoming() {
            let Ok(mut stream) = stream else { return };
            count.fetch_add(1, Ordering::SeqCst);
            let mut request = Vec::new();
            let mut buffer = [0u8; 4096];
            while !request.windows(4).any(|w| w == b"\r\n\r\n") {
                match stream.read(&mut buffer) {
                    Ok(0) | Err(_) => break,
                    Ok(n) => request.extend_from_slice(&buffer[..n]),
                }
            }
            let _ = stream.write_all(answer.as_bytes());
        }
    });
    (address, seen)
}

#[test]
fn a_lease_never_goes_through_a_proxy_of_the_environment() {
    let (engine, _) = listener("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello");
    let (proxy, through_proxy) = listener("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
    for name in ["http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"] {
        std::env::set_var(name, &proxy);
    }
    std::env::remove_var("no_proxy");
    std::env::remove_var("NO_PROXY");
    let got = Ureq.get(&format!("{engine}/lease?tok=one-shot"), 1024, Duration::from_secs(5));
    for name in ["http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"] {
        std::env::remove_var(name);
    }
    assert_eq!(got.expect("the lease answers"), b"hello".to_vec());
    assert_eq!(through_proxy.load(Ordering::SeqCst), 0, "the lease went through the proxy of the environment");
}
