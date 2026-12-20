/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The runtime against an engine of the tests, over a real local WebSocket.

use std::io::{BufRead, BufReader, Write};
use std::net::TcpListener;
use std::sync::mpsc::{channel, Receiver};
use std::sync::{Arc, Mutex};
use std::thread::JoinHandle;
use std::time::Duration;

use serde_json::{json, Value};

use crate::ws::WsConn;
use crate::{is_busy, BindingsFragment, MatterBinding, OutboundParams, PublicError, Runtime, RuntimeConfig, Timeout, TYPE_USER};

const HANDLE: &str = "Qm9ndXNIYW5kbGVGb3JWZWN0b3JzMDEyMzQ1Njc4OTA";

struct Engine {
    conn: Arc<WsConn>,
    inbox: Receiver<Value>,
    wrapper: Option<JoinHandle<Result<(), String>>>,
}

impl Engine {
    fn start(build: impl FnOnce(&Runtime) -> BindingsFragment + Send + 'static) -> Engine {
        Engine::start_with(None, build)
    }

    fn start_with(
        scheduler: Option<crate::Scheduler>,
        build: impl FnOnce(&Runtime) -> BindingsFragment + Send + 'static,
    ) -> Engine {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("ws://{}/wrapper/w", listener.local_addr().unwrap());
        let runtime = Runtime::with_config(RuntimeConfig {
            ctx_dir: std::env::temp_dir(),
            ctx_id: "/root/boundary".into(),
            wrapper_name: "w".into(),
            url: Some(url),
        });
        if let Some(scheduler) = scheduler {
            runtime.preset_scheduler(scheduler);
        }
        let wrapper = std::thread::spawn(move || runtime.run(build).map_err(|err| err.to_string()));
        let (stream, _) = listener.accept().unwrap();
        let mut reader = BufReader::new(stream.try_clone().unwrap());
        let mut request = String::new();
        loop {
            let mut line = String::new();
            reader.read_line(&mut line).unwrap();
            request.push_str(&line);
            if line == "\r\n" {
                break;
            }
        }
        assert!(request.starts_with("GET /wrapper/w HTTP/1.1\r\n") && request.contains("Upgrade: websocket"), "{request}");
        (&stream)
            .write_all(b"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: test\r\n\r\n")
            .unwrap();
        let conn = Arc::new(WsConn::server(stream, reader).unwrap());
        let (sender, inbox) = channel();
        let reading = conn.clone();
        std::thread::spawn(move || {
            while let Ok(Some(text)) = reading.receive_text() {
                if sender.send(serde_json::from_str::<Value>(&text).unwrap()).is_err() {
                    return;
                }
            }
        });
        let engine = Engine { conn, inbox, wrapper: Some(wrapper) };
        let ready = engine.next();
        assert_eq!(ready["kind"], "intention");
        assert_eq!(ready["intention"]["to"], json!({"context": "/root/boundary", "cap": "wrapper_ready", "type": "execution"}));
        assert_eq!(ready["intention"]["identity"], json!({"id": "w", "kind": "wrapper"}));
        assert_eq!(ready["intention"]["params"], json!({"wrapper": "w"}));
        engine
    }

    fn send(&self, message: Value) {
        self.conn.send_text(&message.to_string()).unwrap();
    }

    fn next(&self) -> Value {
        self.inbox.recv_timeout(Duration::from_secs(5)).expect("a message of the wrapper")
    }

    fn nothing_for(&self, wait: Duration) {
        if let Ok(message) = self.inbox.recv_timeout(wait) {
            panic!("unexpected message {message}");
        }
    }

    fn call(&self, id: &str, cap: &str, params: Value, await_response: bool) {
        self.send(intention(id, "@wrapper_w:/", cap, TYPE_USER, params, await_response));
    }

    fn stop(mut self) -> Result<(), String> {
        self.send(intention("stop", "/root/boundary", "wrapper_stop", "execution", json!({}), false));
        self.wrapper.take().unwrap().join().unwrap()
    }
}

fn intention(id: &str, context: &str, cap: &str, r#type: &str, params: Value, await_response: bool) -> Value {
    json!({
        "kind": "intention",
        "ts": "2026-01-01T00:00:00Z",
        "intention": {
            "intention_id": id,
            "await_response": await_response,
            "to": {"context": context, "cap": cap, "type": r#type},
            "from": {"context": "/root/caller", "cap": "caller.cap", "type": "user"},
            "params": params,
            "correlation": {"root_intention_id": "root-1", "parent_intention_id": "parent-1"},
        }
    })
}

fn response_to(intention: &Value, status: &str, payload: Value, error: Value) -> Value {
    json!({
        "kind": "response",
        "response": {
            "intention_id": intention["intention_id"],
            "to": intention["from"],
            "from": intention["to"],
            "status": status,
            "payload": payload,
            "error": error,
        }
    })
}

#[test]
fn serves_a_capacity_and_stops() {
    let hooks = Arc::new(Mutex::new(Vec::new()));
    let (cancel, shutdown) = (hooks.clone(), hooks.clone());
    let engine = Engine::start(move |_| {
        BindingsFragment::new()
            .capacity("", "rust.echo", |params| Ok(json!({"echo": params.string("message"), "n": params.int("n")})))
            .capacity("sub", "rust.nothing", |_| Ok(Value::Null))
            .capacity("", "rust.scalar", |_| Ok(json!(42)))
            .on_cancel(move || cancel.lock().unwrap().push("cancel"))
            .on_shutdown(move || shutdown.lock().unwrap().push("shutdown"))
    });
    engine.call("i1", "rust.echo", json!({"message": "hello", "n": 1_776_000_000_123_456_789u64}), true);
    let answer = engine.next();
    assert_eq!(answer["kind"], "response");
    let response = &answer["response"];
    assert_eq!(response["intention_id"], "i1");
    assert_eq!(response["status"], "ok");
    assert_eq!(
        response["payload"],
        json!({"echo": "hello", "n": 1_776_000_000_123_456_789u64}),
        "an integer above 2^53 stays exact"
    );
    assert_eq!(response["to"], json!({"context": "/root/caller", "cap": "caller.cap", "type": "user"}));
    assert_eq!(response["from"], json!({"context": "", "cap": "rust.echo", "type": "user"}));
    assert_eq!(response["identity"], json!({"id": "w", "kind": "wrapper"}));

    engine.send(intention("i2", "@wrapper_w:/sub/", "rust.nothing", TYPE_USER, json!({}), true));
    let response = &engine.next()["response"];
    assert_eq!(response["payload"], json!({"ok": true}));
    assert_eq!(response["from"]["context"], "sub");
    engine.call("i3", "rust.scalar", json!({}), true);
    assert_eq!(engine.next()["response"]["payload"], json!({"result": 42}));

    // the engine correlates the answer of a call it delivered even when the intention does not ask for one
    engine.call("i4", "rust.echo", json!({"message": "unawaited"}), false);
    assert_eq!(engine.next()["response"]["payload"]["echo"], "unawaited");

    assert_eq!(engine.stop(), Ok(()));
    assert_eq!(*hooks.lock().unwrap(), vec!["cancel", "shutdown"]);
}

#[test]
fn answers_failures() {
    let engine = Engine::start(|_| {
        BindingsFragment::new()
            .capacity("", "rust.refuse", |_| Err(PublicError::new("invalid", "message is required", "missing_message").into()))
            .capacity("", "rust.fail", |_| Err("a secret detail".into()))
            .capacity("", "rust.panic", |_| panic!("boom"))
            .capacity("", "rust.typed", |_| {
                Err(crate::CallError::new(
                    "refused",
                    "typed on purpose",
                    json!({"reason": "busy", "n": 3}).as_object().unwrap().clone(),
                )
                .into())
            })
    });
    engine.call("e1", "rust.refuse", json!({}), true);
    let error = &engine.next()["response"]["error"];
    assert_eq!(
        *error,
        json!({"origin": "wrapper", "code": "invalid", "message": "message is required", "details": {"reason": "missing_message"}})
    );

    engine.call("e4", "rust.unknown", json!({}), true);
    assert_eq!(
        engine.next()["response"]["error"],
        json!({"origin": "wrapper", "code": "not_found", "message": "unknown wrapper capacity rust.unknown", "details": {"reason": "unknown_cap"}})
    );
    engine.call("e6", "rust.typed", json!({}), true);
    assert_eq!(
        engine.next()["response"]["error"],
        json!({"origin": "wrapper", "code": "refused", "message": "typed on purpose", "details": {"reason": "busy", "n": 3}}),
        "a typed error travels up unchanged"
    );
    engine.send(intention("e7", "@wrapper_w:/", "matter.read", "matter", json!({"matter_id": "none"}), true));
    assert_eq!(engine.next()["response"]["error"]["details"]["reason"], "unknown_matter");
    for (id, cap) in [("e2", "rust.fail"), ("e3", "rust.panic")] {
        engine.call(id, cap, json!({}), true);
        let response = engine.next()["response"].clone();
        assert_eq!(response["status"], "error", "{cap}");
        assert_eq!(response["error"]["code"], "internal", "{cap}");
        assert_eq!(response["error"]["message"], "wrapper capacity failed", "{cap}");
        assert_eq!(response["error"]["details"]["reason"], "wrapper_capacity_failed", "{cap}");
        assert_eq!(response["error"]["details"]["error_id"].as_str().map(str::len), Some(36), "{cap}");
        assert!(!response.to_string().contains("secret"), "the detail stays in the log");
    }

    engine.send(intention("e5", "@wrapper_w:/", "x", "control", json!({}), true));
    assert_eq!(engine.next()["response"]["error"]["details"]["reason"], "unsupported_type");
    engine.send(json!({"kind": "trace"}));
    engine.send(json!("not an envelope"));
    engine.nothing_for(Duration::from_millis(50));
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn a_delegated_call_keeps_its_frame_and_forces_its_children() {
    let engine = Engine::start(|_| {
        BindingsFragment::new().capacity("", "rust.relay", |params| {
            params.notify_running()?;
            let payload = params.outbound().emit_and_wait(OutboundParams {
                to_context: "/root/other".into(),
                to_cap: "other.cap".into(),
                to_type: TYPE_USER.into(),
                from_context: "".into(),
                from_cap: "rust.relay".into(),
                params: json!({"q": 1}).as_object().unwrap().clone(),
                ..OutboundParams::default()
            })?;
            Ok(json!({"relayed": payload["answer"]}))
        })
    });
    let call = intention("d1", "@wrapper_w:/", "rust.relay", TYPE_USER, json!({}), true);
    engine.send(json!({"brique_wrapper_frame": "brique.wrapper/1", "message": call, "delegation": HANDLE}));

    let running = engine.next();
    assert_eq!(running["brique_wrapper_frame"], "brique.wrapper/1");
    assert_eq!(running["delegation"], HANDLE);
    assert_eq!(running["message"]["response"]["status"], "running");
    assert!(running["message"]["response"].get("identity").is_none(), "the engine stamps the identity of a delegated call");

    let child = engine.next();
    assert_eq!(child["delegation"], HANDLE, "a child of a delegated call is framed with the same handle");
    let child = child["message"]["intention"].clone();
    assert!(child.get("identity").is_none());
    assert_eq!(child["correlation"], json!({"root_intention_id": "root-1", "parent_intention_id": "d1"}));
    assert_eq!(child["from"], json!({"context": "", "cap": "rust.relay", "type": "execution"}));
    assert_eq!(child["await_response"], true);

    let frame = |message: Value| json!({"brique_wrapper_frame": "brique.wrapper/1", "message": message, "delegation": HANDLE});
    engine.send(frame(response_to(&child, "running", json!({}), Value::Null)));
    engine.send(frame(response_to(&child, "ok", json!({"answer": "yes"}), Value::Null)));
    let done = engine.next();
    assert_eq!(done["delegation"], HANDLE);
    assert_eq!(done["message"]["response"]["payload"], json!({"relayed": "yes"}));
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn background_and_one_way_calls_choose_transit_and_keep_delegation() {
    let data = "x".repeat(crate::TRANSIT_INLINE_LIMIT + 1);
    let sent_data = data.clone();
    let engine = Engine::start(move |_| {
        BindingsFragment::new().capacity("", "rust.relay", move |params| {
            let outbound = params.outbound();
            let wait = params.get("wait") == Some(&Value::Bool(true));
            let args = json!({"data": sent_data});
            std::thread::spawn(move || {
                let result = outbound.emit_with_transit(
                    OutboundParams {
                        to_context: "/root/boundary".into(),
                        to_cap: "rust.relay".into(),
                        to_type: TYPE_USER.into(),
                        from_cap: "rust.relay".into(),
                        await_response: wait,
                        ..OutboundParams::default()
                    },
                    args,
                )?;
                if wait {
                    return Ok(json!({"size": result.string("echo").len()}));
                }
                Ok(json!({"sent": true}))
            })
            .join()
            .unwrap()
        })
    });
    let frame = |message: Value| json!({"brique_wrapper_frame": "brique.wrapper/1", "message": message, "delegation": HANDLE});

    engine.send(frame(intention("notify", "@wrapper_w:/", "rust.relay", TYPE_USER, json!({"wait": false}), true)));
    let outbound = engine.next();
    assert_eq!(outbound["delegation"], HANDLE);
    let child = &outbound["message"]["intention"];
    assert_eq!(child["await_response"], false);
    assert_eq!(child["correlation"]["parent_intention_id"], "notify");
    let path = child["params"]["data"]["@file"].as_str().unwrap();
    assert_eq!(std::fs::read_to_string(path).unwrap(), data);
    assert_eq!(engine.next()["message"]["response"]["payload"]["sent"], true);
    std::fs::remove_file(path).unwrap();

    engine.send(frame(intention("background", "@wrapper_w:/", "rust.relay", TYPE_USER, json!({"wait": true}), true)));
    let outbound = engine.next();
    assert_eq!(outbound["delegation"], HANDLE);
    let child = &outbound["message"]["intention"];
    assert_eq!(child["await_response"], true);
    assert_eq!(child["correlation"]["parent_intention_id"], "background");
    let reference = &child["params"]["data"];
    let object = reference["@object"].as_str().unwrap();
    assert!(object.starts_with("obj_"));
    engine.send(frame(response_to(child, "ok", json!({"echo": reference}), Value::Null)));
    assert_eq!(engine.next()["message"]["response"]["payload"]["size"], data.len());
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn outbound_calls_retry_busy_and_renew_on_running() {
    let (results, collected) = channel::<String>();
    let results = Arc::new(Mutex::new(results));
    let engine = Engine::start(move |_| {
        BindingsFragment::new().capacity("", "rust.caller", move |params| {
            let outbound = params.outbound();
            let call = |timeout: Duration| OutboundParams {
                to_context: "/root/other".into(),
                to_cap: "other.cap".into(),
                to_type: TYPE_USER.into(),
                from_cap: "rust.caller".into(),
                timeout,
                ..OutboundParams::default()
            };
            let report = match params.string("case").as_str() {
                "busy" => format!(
                    "{:?}",
                    outbound
                        .emit_and_wait(call(Duration::from_secs(5)))
                        .map(|payload| payload["n"].clone())
                        .map_err(|e| e.to_string())
                ),
                "exhausted" => {
                    let mut params = call(Duration::from_secs(5));
                    params.busy_attempts = 2;
                    match outbound.emit_and_wait(params) {
                        Err(err) => format!("busy={}", is_busy(err.as_ref())),
                        Ok(_) => "ok".into(),
                    }
                }
                "silent" => match outbound.emit_and_wait(call(Duration::from_millis(150))) {
                    Err(err) => format!("timeout={}", err.downcast_ref::<Timeout>().is_some()),
                    Ok(_) => "ok".into(),
                },
                _ => format!(
                    "{:?}",
                    outbound
                        .emit_and_wait(call(Duration::from_millis(150)))
                        .map(|payload| payload["n"].clone())
                        .map_err(|e| e.to_string())
                ),
            };
            results.lock().unwrap().send(report).unwrap();
            Ok(Value::Null)
        })
    });
    let busy = json!({"code": "refused", "message": "queue full", "details": {"reason": "busy"}});

    engine.call("o1", "rust.caller", json!({"case": "busy"}), false);
    let mut ids = Vec::new();
    for attempt in 0..3 {
        let child = engine.next()["intention"].clone();
        ids.push(child["intention_id"].as_str().unwrap().to_string());
        if attempt < 2 {
            engine.send(response_to(&child, "error", Value::Null, busy.clone()));
        } else {
            engine.send(response_to(&child, "ok", json!({"n": 3}), Value::Null));
        }
    }
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap(), "Ok(Number(3))");
    assert_eq!(engine.next()["response"]["status"], "ok", "the call itself is answered");
    ids.dedup();
    assert_eq!(ids.len(), 3, "each attempt has an id of its own");

    engine.call("o2", "rust.caller", json!({"case": "exhausted"}), false);
    for _ in 0..2 {
        let child = engine.next()["intention"].clone();
        engine.send(response_to(&child, "error", Value::Null, busy.clone()));
    }
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap(), "busy=true");
    assert_eq!(engine.next()["response"]["status"], "ok", "the call itself is answered");

    engine.call("o3", "rust.caller", json!({"case": "silent"}), false);
    let _ignored = engine.next();
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap(), "timeout=true");
    assert_eq!(engine.next()["response"]["status"], "ok", "the call itself is answered");

    // running every 60 ms keeps a 150 ms budget alive for 400 ms
    engine.call("o4", "rust.caller", json!({"case": "renewed"}), false);
    let child = engine.next()["intention"].clone();
    for _ in 0..7 {
        std::thread::sleep(Duration::from_millis(60));
        engine.send(response_to(&child, "running", json!({}), Value::Null));
    }
    engine.send(response_to(&child, "ok", json!({"n": 4}), Value::Null));
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap(), "Ok(Number(4))");
    assert_eq!(engine.next()["response"]["status"], "ok", "the call itself is answered");
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn wrapper_matters_read_write_and_notify() {
    let engine = Engine::start(|_| {
        let state = Arc::new(Mutex::new(json!({"count": 0})));
        let (reader, writer) = (state.clone(), state.clone());
        BindingsFragment::new()
            .matter(
                MatterBinding::new("", "counter")
                    .read(move || Ok(reader.lock().unwrap().clone()))
                    .write(move |value| {
                        *writer.lock().unwrap() = value;
                        Ok(())
                    })
                    .notify_on_write(),
            )
            .matter(MatterBinding::new("", "label").read(|| Ok(json!("plain text"))))
    });
    let matter = |id: &str, cap: &str, params: Value| intention(id, "@wrapper_w:/", cap, "matter", params, true);

    engine.send(matter("m1", "matter.read", json!({"matter_id": "counter"})));
    let payload = engine.next()["response"]["payload"].clone();
    assert_eq!(payload["kind"], "inline");
    assert_eq!(crate::ids::base64_decode(payload["bytes"].as_str().unwrap()).unwrap(), br#"{"count":0}"#);
    engine.send(matter("m2", "matter.read", json!({"matter_id": "label"})));
    let payload = engine.next()["response"]["payload"].clone();
    assert_eq!(crate::ids::base64_decode(payload["bytes"].as_str().unwrap()).unwrap(), b"plain text");
    assert_eq!(payload["size"], 10);

    let target = json!({"context": "/root/watcher", "cap": "on.change", "type": "user"});
    engine.send(matter("m3", "matter.subscribe", json!({"matter_id": "counter", "sub_id": "s1", "target": target})));
    assert_eq!(
        engine.next()["response"]["payload"],
        json!({"ok": true, "matter_id": "counter", "sub_id": "s1", "substance_mode": "wrapper"})
    );
    engine.send(matter("m3b", "matter.subscribe", json!({"matter_id": "counter", "sub_id": "s1", "target": target})));
    assert_eq!(engine.next()["response"]["status"], "ok", "the same subscription again is accepted");
    engine.send(matter("m3c", "matter.subscribe", json!({"matter_id": "other", "sub_id": "s1", "target": target})));
    assert_eq!(engine.next()["response"]["error"]["details"]["reason"], "duplicate_sub_id");

    engine.send(matter("m4", "matter.write", json!({"matter_id": "counter", "value": {"count": 5}})));
    let first = engine.next();
    let (notification, answer) = if first["kind"] == "intention" { (first, engine.next()) } else { (engine.next(), first) };
    assert_eq!(notification["intention"]["to"], target);
    assert_eq!(notification["intention"]["from"], json!({"context": "", "cap": "matter_event", "type": "matter"}));
    assert_eq!(notification["intention"]["params"]["event"], "matter_written");
    assert_eq!(notification["intention"]["params"]["value"], json!({"count": 5}));
    assert_eq!(answer["response"]["payload"]["notified"], 1);

    let inline = crate::ids::base64_encode(br#"{"count":6}"#);
    engine.send(matter("m5", "matter.write", json!({"matter_id": "counter", "payload": {"kind": "inline", "bytes": inline}})));
    let _notification = engine.next();
    let _answer = engine.next();
    engine.send(matter("m6", "matter.read", json!({"matter_id": "counter"})));
    let payload = engine.next()["response"]["payload"].clone();
    assert_eq!(crate::ids::base64_decode(payload["bytes"].as_str().unwrap()).unwrap(), br#"{"count":6}"#);

    let mut foreign = matter("m7", "matter.unsubscribe", json!({"matter_id": "counter", "sub_id": "s1"}));
    foreign["intention"]["from"]["cap"] = json!("someone.else");
    engine.send(foreign);
    assert_eq!(engine.next()["response"]["error"]["details"]["reason"], "subscription_owner_mismatch");
    engine.send(matter("m8", "matter.unsubscribe", json!({"matter_id": "counter", "sub_id": "s1"})));
    assert_eq!(engine.next()["response"]["payload"]["removed"], true);
    engine.send(matter("m9", "matter.write", json!({"matter_id": "label", "value": "x"})));
    assert_eq!(engine.next()["response"]["error"]["code"], "internal", "a read-only matter is not writable");
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn serial_capacities_run_one_call_at_a_time() {
    let engine = Engine::start(|_| {
        let inside = Arc::new(Mutex::new(0));
        BindingsFragment::new().serial_capacity("", "rust.serial", move |params| {
            {
                let mut count = inside.lock().unwrap();
                *count += 1;
                assert_eq!(*count, 1, "two calls at once");
            }
            std::thread::sleep(Duration::from_millis(5));
            *inside.lock().unwrap() -= 1;
            Ok(json!({"i": params.int("i")}))
        })
    });
    for i in 0..10 {
        engine.call(&format!("s{i}"), "rust.serial", json!({"i": i}), true);
    }
    let order: Vec<i64> = (0..10).map(|_| engine.next()["response"]["payload"]["i"].as_i64().unwrap()).collect();
    assert_eq!(order, (0..10).collect::<Vec<_>>(), "arrival order");
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn every_call_is_answered_even_unawaited() {
    let (release, gate) = channel::<()>();
    let gate = Arc::new(Mutex::new(gate));
    let (started, running) = channel::<()>();
    let started = Arc::new(Mutex::new(started));
    let engine = Engine::start_with(Some(crate::Scheduler::new(1, 1).unwrap()), move |_| {
        BindingsFragment::new()
            .capacity("", "rust.fail", |_| Err(PublicError::new("invalid", "refused on purpose", "on_purpose").into()))
            .capacity("", "rust.hold", move |_| {
                started.lock().unwrap().send(()).unwrap();
                let _ = gate.lock().unwrap().recv();
                Ok(Value::Null)
            })
            .matter(MatterBinding::new("", "m").read(|| Ok(json!("v"))))
    });
    engine.call("u1", "rust.fail", json!({}), false);
    assert_eq!(engine.next()["response"]["error"]["details"]["reason"], "on_purpose");
    engine.send(intention("u2", "@wrapper_w:/", "matter.read", "matter", json!({"matter_id": "m"}), false));
    assert_eq!(engine.next()["response"]["status"], "ok");

    engine.call("h1", "rust.hold", json!({}), false); // takes the one slot
    running.recv_timeout(Duration::from_secs(5)).unwrap();
    engine.call("h2", "rust.hold", json!({}), false); // waits in the queue of one
    engine.call("h3", "rust.hold", json!({}), false); // refused
    let refusal = engine.next()["response"].clone();
    assert_eq!((refusal["intention_id"].as_str(), refusal["error"]["details"]["reason"].as_str()), (Some("h3"), Some("busy")));
    release.send(()).unwrap();
    release.send(()).unwrap();
    for _ in 0..2 {
        assert_eq!(engine.next()["response"]["status"], "ok");
    }
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn a_call_sends_matters_apart_and_releases_what_it_posted_on_an_error_only() {
    use crate::{Address, Args, CallOptions, MatterRef};
    let (results, collected) = channel::<Value>();
    let results = Arc::new(Mutex::new(results));
    let engine = Engine::start(move |_| {
        BindingsFragment::new().capacity("", "rust.caller", move |params| {
            let big = "x".repeat(crate::TRANSIT_INLINE_LIMIT + 1);
            let args = Args::new()
                .arg("text", big)
                .arg("n", json!(1))
                .arg("source", MatterRef::new("/root/a", "one"))
                .arg("prompts", vec![MatterRef::new("/root/a", "p1"), MatterRef::new("/root/b", "p2").with_mode("read")]);
            let options = CallOptions { timeout: Duration::from_millis(200), busy_attempts: 1 };
            let report = match params.call_with(&Address::user("/root/other", "other.cap"), args, options) {
                Ok(result) => {
                    let reference = result.get("file").cloned().unwrap_or(Value::Null);
                    json!({"ok": result.value("echo").unwrap_or(Value::Null), "file": reference})
                }
                Err(err) => json!({"error": err.to_string(), "timeout": err.downcast_ref::<Timeout>().is_some()}),
            };
            results.lock().unwrap().send(report).unwrap();
            Ok(Value::Null)
        })
    });
    let posted_file = |child: &Value| std::path::PathBuf::from(child["params"]["text"]["@file"].as_str().unwrap());

    // an error answer: the file posted for the callee is released
    engine.call("c1", "rust.caller", json!({}), false);
    let child = engine.next()["intention"].clone();
    assert_eq!(child["params"]["n"], 1);
    assert_eq!(child["params"]["text"]["format"], "text");
    assert_eq!(
        child["matters"],
        json!([
            {"context": "/root/a", "id": "one", "repr": "source"},
            {"context": "/root/a", "id": "p1", "repr": "prompts"},
            {"context": "/root/b", "id": "p2", "repr": "prompts", "mode": "read"},
        ])
    );
    assert_eq!(child["from"], json!({"context": "", "cap": "rust.caller", "type": "execution"}));
    let file = posted_file(&child);
    assert!(file.exists());
    engine.send(response_to(&child, "error", Value::Null, json!({"code": "not_found", "message": "no such capacity"})));
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap()["timeout"], false);
    assert!(!file.exists(), "released after an error answer");
    let _answer = engine.next();

    // a timeout: the callee may still take it, so it stays
    engine.call("c2", "rust.caller", json!({}), false);
    let child = engine.next()["intention"].clone();
    let file = posted_file(&child);
    assert_eq!(collected.recv_timeout(Duration::from_secs(5)).unwrap()["timeout"], true);
    assert!(file.exists(), "kept after a timeout");
    let _ = std::fs::remove_file(&file);
    let _answer = engine.next();

    // a success: a reference received in the result and not read is released with the result
    engine.call("c3", "rust.caller", json!({}), false);
    let child = engine.next()["intention"].clone();
    let transit_dir = std::path::PathBuf::from(posted_file(&child).parent().unwrap());
    let returned = transit_dir.join(format!("transit_{}.bin", crate::ids::new_id()));
    std::fs::write(&returned, b"\"unread\"").unwrap();
    let _ = std::fs::remove_file(posted_file(&child));
    let reference = json!({"@file": returned.display().to_string(), "format": "json"});
    engine.send(response_to(&child, "ok", json!({"echo": "done", "file": reference}), Value::Null));
    let report = collected.recv_timeout(Duration::from_secs(5)).unwrap();
    assert_eq!(report["ok"], "done");
    assert!(!returned.exists(), "an unread reference of a result is released with it");
    let _answer = engine.next();
    assert_eq!(engine.stop(), Ok(()));
}

/// A capacity bounds its own run (Wrapper.md §9.1): past its maximum duration the caller is answered `timeout` at once, its
/// heartbeat stops, and the result it returns later is dropped. A capacity within its bound answers as ever.
#[test]
fn a_capacity_past_its_maximum_duration_is_answered_timeout_once() {
    crate::duration::set_durations(r#"{"sub/rust.slow": 150, "rust.quick": 5000, "bad": "x"}"#);
    let (release, released) = channel::<()>();
    let released = Arc::new(Mutex::new(released));
    let engine = Engine::start(move |_| {
        BindingsFragment::new()
            .capacity("sub", "rust.slow", move |params| {
                // says running every 20 ms until released, past its maximum duration
                let released = released.lock().unwrap();
                while released.recv_timeout(Duration::from_millis(20)).is_err() {
                    params.notify_running()?;
                }
                Ok(json!({"late": true}))
            })
            .capacity("", "rust.quick", |_| Ok(json!({"ok": true})))
    });
    engine.send(intention("slow", "@wrapper_w:/sub", "rust.slow", TYPE_USER, json!({}), true));
    let final_answer = loop {
        let message = engine.next();
        if message["response"]["status"] != "running" {
            break message;
        }
    };
    let response = &final_answer["response"];
    assert_eq!(response["intention_id"], "slow");
    assert_eq!(response["status"], "error");
    assert_eq!(response["error"]["code"], "timeout");
    assert_eq!(response["error"]["details"]["reason"], "max_duration_exceeded");
    engine.nothing_for(Duration::from_millis(120)); // the heartbeat of the handler still runs: nothing may follow the final answer
    release.send(()).unwrap();
    engine.nothing_for(Duration::from_millis(100)); // the late result is dropped

    engine.call("quick", "rust.quick", json!({}), true);
    let response = &engine.next()["response"];
    assert_eq!((response["intention_id"].as_str(), response["status"].as_str()), (Some("quick"), Some("ok")));
    assert_eq!(engine.stop(), Ok(()));
}

#[test]
fn the_maximum_duration_of_a_capacity_comes_from_the_engine_or_the_default() {
    let durations = crate::duration::capacity_durations(r#"{"finance/invoice.check": 1800000, "solve": 0, "x": -5, "y": "7"}"#);
    assert_eq!(durations.get("finance/invoice.check"), Some(&Duration::from_secs(1800)));
    assert_eq!(durations.len(), 1, "{durations:?}");
    assert_eq!(crate::duration::capacity_key("/finance/", "invoice.check"), "finance/invoice.check");
    assert_eq!(crate::duration::capacity_key("", "solve"), "solve");
    assert!(crate::duration::capacity_durations("not json").is_empty());
}
