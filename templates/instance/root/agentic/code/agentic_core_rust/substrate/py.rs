/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The Python semantics the capacities rely on, so that they answer exactly as code/agentic_core_python: what a value is worth as a
//! condition, how `str()`, `repr()` and `json.dumps` write it, how `len()` counts a text and how `int()` reads a value.

use std::fmt::Write as _;

use brique_wrapper::{Map, Value};

/// `bool(value)`: null, false, 0, "", [] and {} are false; an absent key too.
pub fn truthy(value: Option<&Value>) -> bool {
    match value {
        None | Some(Value::Null) => false,
        Some(Value::Bool(b)) => *b,
        Some(Value::Number(n)) => n.as_f64().is_some_and(|f| f != 0.0),
        Some(Value::String(s)) => !s.is_empty(),
        Some(Value::Array(a)) => !a.is_empty(),
        Some(Value::Object(o)) => !o.is_empty(),
    }
}

/// `value or default` (a copy).
pub fn or(value: Option<&Value>, default: Value) -> Value {
    if truthy(value) {
        value.cloned().unwrap_or(default)
    } else {
        default
    }
}

/// `x.get(key)` of a JSON value that may not be an object (then None, as a Python `isinstance` guard would read it).
pub fn get<'a>(value: &'a Value, key: &str) -> Option<&'a Value> {
    value.as_object().and_then(|o| o.get(key))
}

/// `(x.get(key) or {})` kept only when it is a dict.
pub fn obj(value: Option<&Value>) -> Map<String, Value> {
    match value {
        Some(Value::Object(o)) => o.clone(),
        _ => Map::new(),
    }
}

/// `(x.get(key) or [])` kept only when it is a list.
pub fn list(value: Option<&Value>) -> Vec<Value> {
    match value {
        Some(Value::Array(a)) => a.clone(),
        _ => Vec::new(),
    }
}

/// `isinstance(value, int) and not isinstance(value, bool)`.
pub fn is_int(value: Option<&Value>) -> bool {
    matches!(value, Some(Value::Number(n)) if n.is_i64() || n.is_u64())
}

/// `isinstance(value, (int, float)) and not isinstance(value, bool)`.
pub fn is_number(value: Option<&Value>) -> bool {
    matches!(value, Some(Value::Number(_)))
}

/// `isinstance(value, str)`.
pub fn is_str(value: Option<&Value>) -> bool {
    matches!(value, Some(Value::String(_)))
}

/// `int(value)` of a number or of the decimal text of one; None when Python would raise.
pub fn int_of(value: &Value) -> Option<i64> {
    match value {
        Value::Bool(b) => Some(i64::from(*b)),
        Value::Number(n) => n.as_i64().or_else(|| n.as_f64().map(|f| f.trunc() as i64)),
        Value::String(s) => s.trim().parse::<i64>().ok(),
        _ => None,
    }
}

/// `type(value).__name__`.
pub fn type_name(value: &Value) -> &'static str {
    match value {
        Value::Null => "NoneType",
        Value::Bool(_) => "bool",
        Value::Number(n) if n.is_f64() => "float",
        Value::Number(_) => "int",
        Value::String(_) => "str",
        Value::Array(_) => "list",
        Value::Object(_) => "dict",
    }
}

/// `len(text)`: Unicode code points.
pub fn len(text: &str) -> usize {
    text.chars().count()
}

/// `text[:n]` in code points.
pub fn head(text: &str, n: usize) -> String {
    text.chars().take(n).collect()
}

/// `repr()` of a float.
pub fn float_repr(f: f64) -> String {
    if f.is_nan() {
        return "nan".into();
    }
    if f.is_infinite() {
        return if f > 0.0 { "inf".into() } else { "-inf".into() };
    }
    if f == 0.0 {
        return if f.is_sign_negative() { "-0.0".into() } else { "0.0".into() };
    }
    // the shortest digits that read back as f, as Rust writes them: d.ddde<exp>
    let sci = format!("{:e}", f.abs());
    let (mantissa, exponent) = sci.split_once('e').unwrap_or((&sci, "0"));
    let exponent: i32 = exponent.parse().unwrap_or(0);
    let digits: String = mantissa.chars().filter(|c| c.is_ascii_digit()).collect();
    let decpt = exponent + 1; // value = 0.<digits> x 10^decpt
    let sign = if f < 0.0 { "-" } else { "" };
    let n = digits.len() as i32;
    if -4 < decpt && decpt <= 16 {
        let body = if decpt <= 0 {
            format!("0.{}{}", "0".repeat((-decpt) as usize), digits)
        } else if decpt >= n {
            format!("{}{}.0", digits, "0".repeat((decpt - n) as usize))
        } else {
            format!("{}.{}", &digits[..decpt as usize], &digits[decpt as usize..])
        };
        return format!("{sign}{body}");
    }
    let rest = if digits.len() > 1 { format!(".{}", &digits[1..]) } else { String::new() };
    let e = decpt - 1;
    format!("{sign}{}{rest}e{}{:02}", &digits[..1], if e < 0 { '-' } else { '+' }, e.abs())
}

fn number_text(n: &serde_json::Number) -> String {
    if let Some(i) = n.as_i64() {
        i.to_string()
    } else if let Some(u) = n.as_u64() {
        u.to_string()
    } else {
        float_repr(n.as_f64().unwrap_or(0.0))
    }
}

/// `str(value)`.
pub fn str_of(value: &Value) -> String {
    match value {
        Value::String(s) => s.clone(),
        other => repr_of(other),
    }
}

/// `repr()` of a text: single quotes unless the text holds one and no double quote.
pub fn repr_str(text: &str) -> String {
    let quote = if text.contains('\'') && !text.contains('"') { '"' } else { '\'' };
    let mut out = String::with_capacity(text.len() + 2);
    out.push(quote);
    for c in text.chars() {
        match c {
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if c == quote => {
                out.push('\\');
                out.push(c);
            }
            c if (c as u32) < 0x20 || c as u32 == 0x7f => {
                let _ = write!(out, "\\x{:02x}", c as u32);
            }
            c if (0x80..0xa0).contains(&(c as u32)) => {
                let _ = write!(out, "\\x{:02x}", c as u32);
            }
            c => out.push(c),
        }
    }
    out.push(quote);
    out
}

/// `repr()` of a JSON value read by Python.
pub fn repr_of(value: &Value) -> String {
    match value {
        Value::Null => "None".into(),
        Value::Bool(true) => "True".into(),
        Value::Bool(false) => "False".into(),
        Value::Number(n) => number_text(n),
        Value::String(s) => repr_str(s),
        Value::Array(items) => format!("[{}]", items.iter().map(repr_of).collect::<Vec<_>>().join(", ")),
        Value::Object(map) => {
            format!("{{{}}}", map.iter().map(|(k, v)| format!("{}: {}", repr_str(k), repr_of(v))).collect::<Vec<_>>().join(", "))
        }
    }
}

/// `repr()` of a list of texts.
pub fn repr_strs<S: AsRef<str>>(texts: &[S]) -> String {
    format!("[{}]", texts.iter().map(|t| repr_str(t.as_ref())).collect::<Vec<_>>().join(", "))
}

/// The options of `json.dumps`.
#[derive(Clone, Copy)]
pub struct Dumps {
    pub sort_keys: bool,
    pub ensure_ascii: bool,
    pub compact: bool,
}

/// `json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"))`: the canonical text of agentic_core.
pub const CANONICAL: Dumps = Dumps { sort_keys: true, ensure_ascii: false, compact: true };
/// `json.dumps(value)`.
pub const DEFAULT: Dumps = Dumps { sort_keys: false, ensure_ascii: true, compact: false };

pub fn dumps(value: &Value, options: Dumps) -> String {
    let mut out = String::new();
    write_json(&mut out, value, options);
    out
}

/// The canonical text: compact, keys sorted, text as it is.
pub fn canonical(value: &Value) -> String {
    dumps(value, CANONICAL)
}

fn write_json(out: &mut String, value: &Value, o: Dumps) {
    match value {
        Value::Null => out.push_str("null"),
        Value::Bool(b) => out.push_str(if *b { "true" } else { "false" }),
        Value::Number(n) => out.push_str(&number_text(n)),
        Value::String(s) => write_string(out, s, o.ensure_ascii),
        Value::Array(items) => {
            out.push('[');
            for (i, item) in items.iter().enumerate() {
                if i > 0 {
                    out.push_str(if o.compact { "," } else { ", " });
                }
                write_json(out, item, o);
            }
            out.push(']');
        }
        Value::Object(map) => {
            out.push('{');
            let mut keys: Vec<&String> = map.keys().collect();
            if o.sort_keys {
                keys.sort(); // UTF-8 byte order is the code point order of Python
            }
            for (i, key) in keys.iter().enumerate() {
                if i > 0 {
                    out.push_str(if o.compact { "," } else { ", " });
                }
                write_string(out, key, o.ensure_ascii);
                out.push_str(if o.compact { ":" } else { ": " });
                write_json(out, &map[key.as_str()], o);
            }
            out.push('}');
        }
    }
}

fn write_string(out: &mut String, text: &str, ensure_ascii: bool) {
    out.push('"');
    for c in text.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '\u{8}' => out.push_str("\\b"),
            '\u{c}' => out.push_str("\\f"),
            c if (c as u32) < 0x20 => {
                let _ = write!(out, "\\u{:04x}", c as u32);
            }
            c if ensure_ascii && (c as u32) > 0x7e => {
                let mut units = [0u16; 2];
                for unit in c.encode_utf16(&mut units) {
                    let _ = write!(out, "\\u{:04x}", unit);
                }
            }
            c => out.push(c),
        }
    }
    out.push('"');
}

/// `sha256(text).hexdigest()`.
pub fn sha256_hex(data: &[u8]) -> String {
    use sha2::Digest;
    let digest = sha2::Sha256::digest(data);
    let mut out = String::with_capacity(64);
    for byte in digest {
        let _ = write!(out, "{byte:02x}");
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use brique_wrapper::json;

    #[test]
    fn floats_are_written_as_python_writes_them() {
        for (f, text) in [(1.0, "1.0"), (0.5, "0.5"), (1e16, "1e+16"), (1e15, "1000000000000000.0"), (0.0001, "0.0001"), (0.00001, "1e-05"),
            (123.456, "123.456"), (-2.5e-7, "-2.5e-07"), (0.1 + 0.2, "0.30000000000000004"), (1.5e300, "1.5e+300")]
        {
            assert_eq!(float_repr(f), text, "{f}");
        }
    }

    #[test]
    fn json_dumps_as_python() {
        let v = json!({"b": 1, "a": [true, null, 1.5, "é\n\u{1F600}"]});
        assert_eq!(dumps(&v, CANONICAL), "{\"a\":[true,null,1.5,\"é\\n\u{1F600}\"],\"b\":1}");
        assert_eq!(dumps(&v, DEFAULT), "{\"b\": 1, \"a\": [true, null, 1.5, \"\\u00e9\\n\\ud83d\\ude00\"]}");
        assert_eq!(repr_of(&v), "{'b': 1, 'a': [True, None, 1.5, 'é\\n\u{1F600}']}");
    }
}

/// `json.loads(text)`, with the message of Python's JSONDecodeError when the text is not JSON.
pub fn json_loads(text: &str) -> Result<Value, String> {
    let chars: Vec<char> = text.chars().collect();
    let scanner = Scanner { s: &chars, text };
    let mut pos = scanner.ws(0);
    pos = scanner.value(pos)?;
    pos = scanner.ws(pos);
    if pos != chars.len() {
        return Err(scanner.error("Extra data", pos));
    }
    serde_json::from_str(text).map_err(|e| e.to_string())
}

struct Scanner<'a> {
    s: &'a [char],
    text: &'a str,
}

impl Scanner<'_> {
    fn error(&self, message: &str, pos: usize) -> String {
        let before: String = self.s[..pos.min(self.s.len())].iter().collect();
        let line = before.matches('\n').count() + 1;
        let column = match before.rfind('\n') {
            Some(i) => before[i + 1..].chars().count() + 1,
            None => pos + 1,
        };
        let _ = self.text;
        format!("{message}: line {line} column {column} (char {pos})")
    }

    fn ws(&self, mut pos: usize) -> usize {
        while pos < self.s.len() && matches!(self.s[pos], ' ' | '\t' | '\n' | '\r') {
            pos += 1;
        }
        pos
    }

    fn literal(&self, pos: usize, word: &str) -> bool {
        let w: Vec<char> = word.chars().collect();
        self.s.len() >= pos + w.len() && self.s[pos..pos + w.len()] == w[..]
    }

    fn value(&self, pos: usize) -> Result<usize, String> {
        let Some(&c) = self.s.get(pos) else { return Err(self.error("Expecting value", pos)) };
        match c {
            '"' => self.string(pos),
            '{' => self.object(pos),
            '[' => self.array(pos),
            _ => {
                for word in ["null", "true", "false", "NaN", "Infinity", "-Infinity"] {
                    if self.literal(pos, word) {
                        return Ok(pos + word.chars().count());
                    }
                }
                let mut end = pos;
                if self.s.get(end) == Some(&'-') {
                    end += 1;
                }
                let digits = |mut i: usize| {
                    while i < self.s.len() && self.s[i].is_ascii_digit() {
                        i += 1;
                    }
                    i
                };
                let after = digits(end);
                if after == end {
                    return Err(self.error("Expecting value", pos));
                }
                // Python's number: -?(0|[1-9]\d*)(\.\d+)?([eE][-+]?\d+)?
                end = if self.s[end] == '0' { end + 1 } else { after };
                if self.s.get(end) == Some(&'.') && self.s.get(end + 1).is_some_and(char::is_ascii_digit) {
                    end = digits(end + 1);
                }
                if matches!(self.s.get(end), Some('e' | 'E')) {
                    let mut e = end + 1;
                    if matches!(self.s.get(e), Some('+' | '-')) {
                        e += 1;
                    }
                    if self.s.get(e).is_some_and(char::is_ascii_digit) {
                        end = digits(e);
                    }
                }
                Ok(end)
            }
        }
    }

    fn string(&self, start: usize) -> Result<usize, String> {
        let mut pos = start + 1;
        loop {
            let Some(&c) = self.s.get(pos) else { return Err(self.error("Unterminated string starting at", start)) };
            match c {
                '"' => return Ok(pos + 1),
                '\\' => {
                    let Some(&e) = self.s.get(pos + 1) else { return Err(self.error("Unterminated string starting at", start)) };
                    if e == 'u' {
                        let hex: String = self.s.get(pos + 2..pos + 6).map(|h| h.iter().collect()).unwrap_or_default();
                        if hex.len() != 4 || !hex.chars().all(|h| h.is_ascii_hexdigit()) {
                            return Err(self.error("Invalid \\uXXXX escape", pos + 1));
                        }
                        pos += 6;
                    } else if "\"\\/bfnrt".contains(e) {
                        pos += 2;
                    } else {
                        return Err(self.error(&format!("Invalid \\escape: {}", repr_str(&e.to_string())), pos));
                    }
                }
                c if (c as u32) < 0x20 => return Err(self.error("Invalid control character at", pos)),
                _ => pos += 1,
            }
        }
    }

    fn object(&self, start: usize) -> Result<usize, String> {
        let mut pos = self.ws(start + 1);
        if self.s.get(pos) == Some(&'}') {
            return Ok(pos + 1);
        }
        loop {
            if self.s.get(pos) != Some(&'"') {
                return Err(self.error("Expecting property name enclosed in double quotes", pos));
            }
            pos = self.ws(self.string(pos)?);
            if self.s.get(pos) != Some(&':') {
                return Err(self.error("Expecting ':' delimiter", pos));
            }
            pos = self.ws(pos + 1);
            pos = self.ws(self.value(pos)?);
            match self.s.get(pos) {
                Some('}') => return Ok(pos + 1),
                Some(',') => {}
                _ => return Err(self.error("Expecting ',' delimiter", pos)),
            }
            let comma = pos;
            pos = self.ws(pos + 1);
            if self.s.get(pos) != Some(&'"') {
                return Err(self.error("Expecting property name enclosed in double quotes", if pos == comma + 1 { pos } else { pos }));
            }
        }
    }

    fn array(&self, start: usize) -> Result<usize, String> {
        let mut pos = self.ws(start + 1);
        if self.s.get(pos) == Some(&']') {
            return Ok(pos + 1);
        }
        loop {
            pos = self.ws(self.value(pos)?);
            match self.s.get(pos) {
                Some(']') => return Ok(pos + 1),
                Some(',') => pos = self.ws(pos + 1),
                _ => return Err(self.error("Expecting ',' delimiter", pos)),
            }
        }
    }
}

#[cfg(test)]
mod json_errors {
    #[test]
    fn json_errors_read_as_python_writes_them() {
        assert_eq!(super::json_loads("{x}").unwrap_err(), "Expecting property name enclosed in double quotes: line 1 column 2 (char 1)");
        assert_eq!(super::json_loads("not json").unwrap_err(), "Expecting value: line 1 column 1 (char 0)");
        assert_eq!(super::json_loads("{\"a\": 1} x").unwrap_err(), "Extra data: line 1 column 10 (char 9)");
        assert_eq!(super::json_loads("{\"a\" 1}").unwrap_err(), "Expecting ':' delimiter: line 1 column 6 (char 5)");
        assert!(super::json_loads("{\"a\": [1, 2.5e3, \"é\"]}").is_ok());
    }
}
