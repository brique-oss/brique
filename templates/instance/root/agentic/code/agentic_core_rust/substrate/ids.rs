/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Identifiers, names of the Matters of a continuity, and the only sources of time and randomness of agentic_core (substrate/ids.py).
//! The sources sit behind one replaceable object: the conformance corpus puts fixed sequences in their place.

use std::io::Read;
use std::sync::Mutex;

use brique_wrapper::Value;

use super::errors::{invalid, Res};

pub const CONTEXT: &str = "/root/agentic";
pub const STRUCTURE_ID: &str = "continuities";
/// The Matter whose text opens every continuity: the cognitive frame of a pilot (kind framework).
pub const FRAMEWORK_CONTEXT: &str = "/root/agentic/prompt";
pub const FRAMEWORK_MATTER: &str = "pilot_framework";

#[derive(Clone, Debug, PartialEq)]
pub struct MatterIds {
    pub continuity: String,
    pub mailbox: String,
    pub runtime: String,
    pub journal: String,
}

fn valid_id(value: &str) -> bool {
    let mut chars = value.chars();
    match chars.next() {
        Some(c) if c.is_ascii_alphanumeric() => {}
        _ => return false,
    }
    chars.all(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '.' | '-'))
}

/// continuity_id is the logical key; it must be usable inside a Matter name.
pub fn check_continuity_id(continuity_id: Option<&Value>) -> Res<String> {
    let raw = continuity_id.cloned().unwrap_or(Value::Null);
    let value = if super::py::truthy(Some(&raw)) { super::py::str_of(&raw).trim().to_string() } else { String::new() };
    if value.is_empty() || !valid_id(&value) || value.contains("..") {
        return Err(invalid("continuity_id is missing or not a valid identifier", crate::details! {"continuity_id": raw}));
    }
    Ok(value)
}

pub fn check_id(continuity_id: &str) -> Res<String> {
    check_continuity_id(Some(&Value::from(continuity_id)))
}

pub fn matter_ids(continuity_id: &str) -> Res<MatterIds> {
    let cid = check_id(continuity_id)?;
    Ok(MatterIds {
        continuity: format!("continuity_{cid}"),
        mailbox: format!("mailbox_{cid}"),
        runtime: format!("runtime_{cid}"),
        journal: format!("journal_{cid}"),
    })
}

/// The sources of time and randomness.
pub trait Source: Send {
    /// Milliseconds since the Unix epoch, UTC.
    fn utc_millis(&mut self) -> i64;
    fn unix_seconds(&mut self) -> i64;
    fn random_bytes(&mut self, count: usize) -> Vec<u8>;
    fn hex16(&mut self) -> String;
}

pub struct SystemSource;

fn system_millis() -> i64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_millis() as i64).unwrap_or(0)
}

fn os_random(count: usize) -> Vec<u8> {
    let mut out = vec![0u8; count];
    if let Ok(mut file) = std::fs::File::open("/dev/urandom") {
        if file.read_exact(&mut out).is_ok() {
            return out;
        }
    }
    // no system source: a hash of the clock and of a counter (never reached on the machines Brique runs on)
    use std::hash::{BuildHasher, Hasher};
    for (i, byte) in out.iter_mut().enumerate() {
        let mut h = std::collections::hash_map::RandomState::new().build_hasher();
        h.write_i64(system_millis());
        h.write_usize(i);
        *byte = h.finish() as u8;
    }
    out
}

impl Source for SystemSource {
    fn utc_millis(&mut self) -> i64 {
        system_millis()
    }
    fn unix_seconds(&mut self) -> i64 {
        system_millis() / 1000
    }
    fn random_bytes(&mut self, count: usize) -> Vec<u8> {
        os_random(count)
    }
    fn hex16(&mut self) -> String {
        os_random(8).iter().map(|b| format!("{b:02x}")).collect()
    }
}

/// The fixed sequences of the conformance corpus (FixedSource of record_conformance.py): each source counts its own calls.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct FixedSource {
    pub clock: i64,
    pub seconds: i64,
    pub random: i64,
    pub hex: i64,
}

/// 2026-01-01T00:00:00Z.
pub const EPOCH_SECONDS: i64 = 1_767_225_600;

impl Source for FixedSource {
    fn utc_millis(&mut self) -> i64 {
        self.clock += 1;
        EPOCH_SECONDS * 1000 + self.clock
    }
    fn unix_seconds(&mut self) -> i64 {
        self.seconds += 1;
        EPOCH_SECONDS + self.seconds
    }
    fn random_bytes(&mut self, count: usize) -> Vec<u8> {
        self.random += 1;
        (0..count).map(|i| ((self.random + i as i64) % 256) as u8).collect()
    }
    fn hex16(&mut self) -> String {
        self.hex += 1;
        format!("{:016x}", self.hex)
    }
}

static SOURCE: Mutex<Option<Box<dyn Source>>> = Mutex::new(None);

fn with_source<T>(f: impl FnOnce(&mut dyn Source) -> T) -> T {
    let mut guard = SOURCE.lock().unwrap_or_else(|e| e.into_inner());
    match guard.as_mut() {
        Some(source) => f(source.as_mut()),
        None => f(&mut SystemSource),
    }
}

/// Replace the sources (None: the system ones).
pub fn set_source(source: Option<Box<dyn Source>>) {
    *SOURCE.lock().unwrap_or_else(|e| e.into_inner()) = source;
}

pub fn unix_seconds() -> i64 {
    with_source(|s| s.unix_seconds())
}

pub fn random_bytes(count: usize) -> Vec<u8> {
    with_source(|s| s.random_bytes(count))
}

pub fn utc_millis() -> i64 {
    with_source(|s| s.utc_millis())
}

/// `datetime.isoformat(timespec="milliseconds")` in UTC, with Z.
pub fn iso_millis(millis: i64) -> String {
    let seconds = millis.div_euclid(1000);
    let ms = millis.rem_euclid(1000);
    let (days, rest) = (seconds.div_euclid(86_400), seconds.rem_euclid(86_400));
    let (year, month, day) = civil(days);
    format!("{year:04}-{month:02}-{day:02}T{:02}:{:02}:{:02}.{ms:03}Z", rest / 3600, rest % 3600 / 60, rest % 60)
}

/// The civil date of a count of days since 1970-01-01.
pub fn civil(days: i64) -> (i64, i64, i64) {
    let z = days + 719_468;
    let (era, doe) = (z.div_euclid(146_097), z.rem_euclid(146_097));
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let day = doy - (153 * mp + 2) / 5 + 1;
    let month = if mp < 10 { mp + 3 } else { mp - 9 };
    (yoe + era * 400 + i64::from(month <= 2), month, day)
}

/// Milliseconds since the epoch of an ISO 8601 text (what `datetime.fromisoformat` reads, Z or an offset), or None.
pub fn parse_iso(text: &str) -> Option<i64> {
    let text = text.trim();
    let (date, time) = text.split_once(['T', ' '])?;
    let mut d = date.split('-');
    let (year, month, day): (i64, i64, i64) = (d.next()?.parse().ok()?, d.next()?.parse().ok()?, d.next()?.parse().ok()?);
    let (clock, offset_minutes) = if let Some(stripped) = time.strip_suffix('Z') {
        (stripped, 0)
    } else if let Some(pos) = time.rfind(['+', '-']) {
        let (clock, zone) = time.split_at(pos);
        let sign = if zone.starts_with('-') { -1 } else { 1 };
        let mut z = zone[1..].split(':');
        let hours: i64 = z.next()?.parse().ok()?;
        let minutes: i64 = z.next().unwrap_or("0").parse().ok()?;
        (clock, sign * (hours * 60 + minutes))
    } else {
        (time, 0)
    };
    let mut c = clock.split(':');
    let hour: i64 = c.next()?.parse().ok()?;
    let minute: i64 = c.next()?.parse().ok()?;
    let second_text = c.next().unwrap_or("0");
    let (whole, fraction) = second_text.split_once('.').unwrap_or((second_text, ""));
    let second: i64 = whole.parse().ok()?;
    let millis: i64 = if fraction.is_empty() { 0 } else { format!("{:0<3}", &fraction[..fraction.len().min(3)]).parse().ok()? };
    let y = if month <= 2 { year - 1 } else { year };
    let era = y.div_euclid(400);
    let yoe = y - era * 400;
    let mp = (month + 9) % 12;
    let doy = (153 * mp + 2) / 5 + day - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    let days = era * 146_097 + doe - 719_468;
    Some(((days * 86_400 + hour * 3600 + minute * 60 + second) - offset_minutes * 60) * 1000 + millis)
}

/// The current time, as agentic_core writes it: 2026-01-01T00:00:00.001Z.
pub fn now() -> String {
    iso_millis(utc_millis())
}

/// run_<hex>, and @<wrapper> when the wrapper that holds the run is known: a wrapper that does not know the run asks its owner.
pub fn new_run_id(owner: &str) -> String {
    let id = format!("run_{}", with_source(|s| s.hex16()));
    if owner.is_empty() {
        id
    } else {
        format!("{id}@{owner}")
    }
}

pub fn new_id(prefix: &str) -> String {
    format!("{prefix}_{}", with_source(|s| s.hex16()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn times_are_written_and_read_as_python_does() {
        assert_eq!(iso_millis(EPOCH_SECONDS * 1000 + 1), "2026-01-01T00:00:00.001Z");
        assert_eq!(parse_iso("2026-01-01T00:00:00.001Z"), Some(EPOCH_SECONDS * 1000 + 1));
        assert_eq!(parse_iso("2026-01-01T01:00:00+01:00"), Some(EPOCH_SECONDS * 1000));
        let mut fixed = FixedSource::default();
        assert_eq!(fixed.random_bytes(3), vec![1, 2, 3]);
        assert_eq!(fixed.hex16(), "0000000000000001");
    }
}

/// A fraction in [0, 1) for the pause after a lost race: never from the replaceable sources (Python takes random.random()).
pub fn random_pause_fraction() -> f32 {
    let bytes = os_random(4);
    (u32::from_le_bytes([bytes[0], bytes[1], bytes[2], bytes[3]]) >> 8) as f32 / (1u32 << 24) as f32
}

/// A random name for a temporary file: never from the replaceable sources (Python's tempfile takes its own).
pub fn system_hex16() -> String {
    SystemSource.hex16()
}
