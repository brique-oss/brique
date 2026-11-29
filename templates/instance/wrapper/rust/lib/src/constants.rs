/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

pub const KIND_INTENTION: &str = "intention";
pub const KIND_RESPONSE: &str = "response";
pub const TYPE_EXECUTION: &str = "execution";
pub const TYPE_USER: &str = "user";
pub const TYPE_MATTER: &str = "matter";
pub const TYPE_CONTROL: &str = "control";
pub const CAP_WRAPPER_READY: &str = "wrapper_ready";
pub const CAP_WRAPPER_STOP: &str = "wrapper_stop";
pub const CAP_MATTER_READ: &str = "matter.read";
pub const CAP_MATTER_WRITE: &str = "matter.write";
pub const CAP_MATTER_SUBSCRIBE: &str = "matter.subscribe";
pub const CAP_MATTER_UNSUBSCRIBE: &str = "matter.unsubscribe";
pub const MODE_WRAPPER: &str = "wrapper";
pub const STATUS_OK: &str = "ok";
pub const STATUS_ERROR: &str = "error";
pub const STATUS_RUNNING: &str = "running";
/// Ceiling of one serialized control message, in both directions (Wrapper.md §11).
pub const CONTROL_MESSAGE_LIMIT_BYTES: usize = 4 * 1024 * 1024;
/// Format of the transport frame that carries an opaque delegation handle (Wrapper.md §13.1).
pub const WRAPPER_FRAME_FORMAT: &str = "brique.wrapper/1";
