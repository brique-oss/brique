/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A minimal WebSocket client (RFC 6455) for the local link to the engine: text messages, fragmentation, ping/pong and close.
//! Reading and writing are separate halves of one TCP stream, so a thread can wait for a message while others send.

use std::io::{self, BufRead, BufReader, Read, Write};
use std::net::{Shutdown, TcpStream};
use std::sync::Mutex;

use crate::CONTROL_MESSAGE_LIMIT_BYTES;

pub(crate) struct WsUrl {
    pub host_port: String,
    pub host_header: String,
    pub path: String,
}

pub(crate) fn parse_ws_url(raw: &str) -> Result<WsUrl, String> {
    let rest = raw.strip_prefix("ws://").ok_or_else(|| "unsupported websocket url: only ws:// is supported".to_string())?;
    let (authority, path) = match rest.find('/') {
        Some(slash) => (&rest[..slash], &rest[slash..]),
        None => (rest, "/"),
    };
    let port_separator = authority.rfind(':').filter(|&i| !authority[i..].contains(']'));
    if authority.is_empty() || port_separator.is_none() {
        return Err("websocket url missing port".into());
    }
    Ok(WsUrl { host_port: authority.to_string(), host_header: authority.to_string(), path: path.to_string() })
}

pub(crate) struct WsConn {
    writer: Mutex<TcpStream>,
    reader: Mutex<BufReader<TcpStream>>,
    control: TcpStream,
    /// A client frame is masked by a client and unmasked by a server (the second is for the tests' engine).
    mask: bool,
}

impl WsConn {
    pub fn connect(raw_url: &str) -> io::Result<WsConn> {
        let url = parse_ws_url(raw_url).map_err(io::Error::other)?;
        let stream = TcpStream::connect(&url.host_port)?;
        stream.set_nodelay(true).ok();
        let mut key = [0u8; 16];
        crate::ids::random_bytes(&mut key);
        let request = format!(
            "GET {} HTTP/1.1\r\nHost: {}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {}\r\nSec-WebSocket-Version: 13\r\n\r\n",
            url.path,
            url.host_header,
            crate::ids::base64_encode(&key)
        );
        (&stream).write_all(request.as_bytes())?;
        let mut reader = BufReader::new(stream.try_clone()?);
        let mut status = String::new();
        reader.read_line(&mut status)?;
        if !status.split_whitespace().nth(1).is_some_and(|code| code == "101") {
            return Err(io::Error::other(format!("websocket handshake failed: {}", status.trim())));
        }
        loop {
            let mut line = String::new();
            if reader.read_line(&mut line)? == 0 {
                return Err(io::Error::other("websocket handshake response read failed"));
            }
            if line == "\r\n" || line == "\n" {
                break;
            }
        }
        Ok(WsConn { writer: Mutex::new(stream.try_clone()?), reader: Mutex::new(reader), control: stream, mask: true })
    }

    /// The server side of an upgraded stream (the HTTP exchange already done); used by the tests' engine.
    #[cfg(test)]
    pub fn server(stream: TcpStream, reader: BufReader<TcpStream>) -> io::Result<WsConn> {
        Ok(WsConn { writer: Mutex::new(stream.try_clone()?), reader: Mutex::new(reader), control: stream, mask: false })
    }

    pub fn send_text(&self, payload: &str) -> io::Result<()> {
        if payload.len() > CONTROL_MESSAGE_LIMIT_BYTES {
            return Err(io::Error::other("control message exceeds 4 MiB; store large payloads in Matter substance"));
        }
        self.send_frame(0x1, payload.as_bytes())
    }

    fn send_frame(&self, opcode: u8, payload: &[u8]) -> io::Result<()> {
        let mut frame = Vec::with_capacity(payload.len() + 14);
        frame.push(0x80 | (opcode & 0x0f));
        let mask_bit = if self.mask { 0x80 } else { 0 };
        let size = payload.len();
        if size < 126 {
            frame.push(mask_bit | size as u8);
        } else if size <= 0xffff {
            frame.push(mask_bit | 126);
            frame.extend_from_slice(&(size as u16).to_be_bytes());
        } else {
            frame.push(mask_bit | 127);
            frame.extend_from_slice(&(size as u64).to_be_bytes());
        }
        if self.mask {
            let mut mask = [0u8; 4];
            crate::ids::random_bytes(&mut mask);
            frame.extend_from_slice(&mask);
            frame.extend(payload.iter().enumerate().map(|(i, byte)| byte ^ mask[i % 4]));
        } else {
            frame.extend_from_slice(payload);
        }
        let mut writer = self.writer.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        writer.write_all(&frame)?;
        writer.flush()
    }

    /// The next text message, or `None` when the peer closed the connection.
    pub fn receive_text(&self) -> io::Result<Option<String>> {
        let mut reader = self.reader.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
        let mut message: Vec<u8> = Vec::new();
        let mut fragmented = false;
        loop {
            let Some((fin, opcode, payload)) = read_frame(&mut *reader)? else {
                return Ok(None);
            };
            match opcode {
                0x1 | 0x2 if !fragmented => {
                    if fin {
                        if opcode == 0x2 {
                            continue;
                        }
                        return text(payload).map(Some);
                    }
                    message = payload;
                    fragmented = true;
                }
                0x0 if fragmented => {
                    message.extend_from_slice(&payload);
                    if message.len() > CONTROL_MESSAGE_LIMIT_BYTES {
                        return Err(io::Error::other("fragmented control message exceeds 4 MiB"));
                    }
                    if fin {
                        return text(std::mem::take(&mut message)).map(Some);
                    }
                }
                0x0..=0x2 => return Err(io::Error::other("unexpected websocket frame sequence")),
                0x8 => {
                    let _ = self.send_frame(0x8, &payload[..payload.len().min(2)]);
                    return Ok(None);
                }
                0x9 => self.send_frame(0xA, &payload)?,
                _ => {}
            }
        }
    }

    /// Closes both halves; a thread blocked in `receive_text` returns.
    pub fn close(&self) {
        let _ = self.control.shutdown(Shutdown::Both);
    }
}

fn text(payload: Vec<u8>) -> io::Result<String> {
    String::from_utf8(payload).map_err(|_| io::Error::other("websocket text message is not UTF-8"))
}

fn read_exact_or_eof(reader: &mut impl Read, out: &mut [u8]) -> io::Result<bool> {
    match reader.read_exact(out) {
        Ok(()) => Ok(true),
        Err(err) if err.kind() == io::ErrorKind::UnexpectedEof => Ok(false),
        Err(err) => Err(err),
    }
}

fn read_frame(reader: &mut impl Read) -> io::Result<Option<(bool, u8, Vec<u8>)>> {
    let mut header = [0u8; 2];
    if !read_exact_or_eof(reader, &mut header)? {
        return Ok(None);
    }
    let fin = header[0] & 0x80 != 0;
    let opcode = header[0] & 0x0f;
    let masked = header[1] & 0x80 != 0;
    let mut len = u64::from(header[1] & 0x7f);
    if len == 126 {
        let mut ext = [0u8; 2];
        if !read_exact_or_eof(reader, &mut ext)? {
            return Ok(None);
        }
        len = u64::from(u16::from_be_bytes(ext));
    } else if len == 127 {
        let mut ext = [0u8; 8];
        if !read_exact_or_eof(reader, &mut ext)? {
            return Ok(None);
        }
        len = u64::from_be_bytes(ext);
    }
    let mut mask = [0u8; 4];
    if masked && !read_exact_or_eof(reader, &mut mask)? {
        return Ok(None);
    }
    if len > CONTROL_MESSAGE_LIMIT_BYTES as u64 {
        return Err(io::Error::other("control message exceeds 4 MiB"));
    }
    let mut payload = vec![0u8; len as usize];
    if !read_exact_or_eof(reader, &mut payload)? {
        return Ok(None);
    }
    if masked {
        payload.iter_mut().enumerate().for_each(|(i, byte)| *byte ^= mask[i % 4]);
    }
    Ok(Some((fin, opcode, payload)))
}
