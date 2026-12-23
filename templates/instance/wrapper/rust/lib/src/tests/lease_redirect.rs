/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A lease is answered by the engine itself: a redirect is refused, never followed, and no error repeats the lease URL,
//! which carries a one-shot token (as in every runtime).

use std::io::{Read, Write};
use std::net::TcpListener;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use crate::http::{LeaseHttp, Ureq};

const TOKEN: &str = "one-shot-lease-token-0123456789";

/// A server that redirects every request to /elsewhere and counts the requests that reach /elsewhere.
fn redirecting() -> (String, Arc<AtomicUsize>) {
    let socket = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = format!("http://{}", socket.local_addr().unwrap());
    let followed = Arc::new(AtomicUsize::new(0));
    let count = followed.clone();
    std::thread::spawn(move || {
        for stream in socket.incoming() {
            let Ok(mut stream) = stream else { return };
            let mut request = Vec::new();
            let mut buffer = [0u8; 4096];
            while !request.windows(4).any(|w| w == b"\r\n\r\n") {
                match stream.read(&mut buffer) {
                    Ok(0) | Err(_) => break,
                    Ok(n) => request.extend_from_slice(&buffer[..n]),
                }
            }
            let answer = if String::from_utf8_lossy(&request).contains(" /elsewhere") {
                count.fetch_add(1, Ordering::SeqCst);
                "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
            } else {
                "HTTP/1.1 307 Temporary Redirect\r\nLocation: /elsewhere\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
            };
            let _ = stream.write_all(answer.as_bytes());
        }
    });
    (address, followed)
}

#[test]
fn a_lease_never_follows_a_redirect() {
    let (engine, followed) = redirecting();
    let url = format!("{engine}/lease?tok={TOKEN}");
    let got = Ureq.get(&url, 1024, Duration::from_secs(5)).err().expect("the download is refused").to_string();
    assert!(got.contains("HTTP 307"), "{got}");
    let put = Ureq.put(&url, b"data", Duration::from_secs(5)).err().expect("the upload is refused").to_string();
    assert!(put.contains("HTTP 307"), "{put}");
    assert_eq!(followed.load(Ordering::SeqCst), 0, "a redirect was followed");
}

#[test]
fn a_lease_error_never_carries_the_token() {
    let closed = TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
    for base in [format!("http://127.0.0.1:{closed}"), "http://engine.invalid".to_string(), "engine".to_string()] {
        let url = format!("{base}/lease?tok={TOKEN}");
        for error in [
            Ureq.get(&url, 1024, Duration::from_secs(5)).err().expect("the download fails").to_string(),
            Ureq.put(&url, b"data", Duration::from_secs(5)).err().expect("the upload fails").to_string(),
        ] {
            assert!(!error.contains(TOKEN) && !error.contains("/lease"), "{base}: {error}");
        }
    }
}
