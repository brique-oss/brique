/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::fs::{self, OpenOptions};
use std::io::{self, Write};
use std::path::Path;

/// Replace a file atomically with bytes already serialized by the caller. The file is created readable by its owner only
/// (0600), as in every runtime and in the engine; the file and then its directory are synced, so the replacement survives a
/// power cut (the directory sync is best effort: some platforms cannot sync a directory).
pub fn write_atomic(path: impl AsRef<Path>, data: &[u8]) -> io::Result<()> {
    let target = path.as_ref();
    let directory = target.parent().unwrap_or_else(|| Path::new("."));
    let temporary = directory.join(format!(".brique-write-{}", crate::ids::new_id()));
    let mut file = create_private(&temporary)?;
    let result = file.write_all(data).and_then(|_| file.sync_all());
    drop(file);
    let result = result.and_then(|_| replace_retrying(|| fs::rename(&temporary, target), held_open, std::thread::sleep));
    if result.is_err() {
        let _ = fs::remove_file(temporary);
        return result;
    }
    sync_directory(directory);
    result
}

/// The waits, in milliseconds, between attempts to replace a file another process holds open. On Windows a file being read
/// (by the engine, an editor, an antivirus) cannot be replaced until it is closed: the replacement is retried for about two
/// seconds, as the engine and every runtime do.
pub(crate) const REPLACE_DELAYS_MS: [u64; 9] = [5, 10, 20, 50, 100, 200, 400, 600, 800];

pub(crate) fn replace_retrying(
    mut replace: impl FnMut() -> io::Result<()>,
    held: impl Fn(&io::Error) -> bool,
    sleep: impl Fn(std::time::Duration),
) -> io::Result<()> {
    let mut result = replace();
    for delay in REPLACE_DELAYS_MS {
        match &result {
            Err(error) if held(error) => {
                sleep(std::time::Duration::from_millis(delay));
                result = replace();
            }
            _ => return result,
        }
    }
    result
}

/// A Windows replacement refused because the file is open elsewhere (access denied, sharing or lock violation).
/// Elsewhere a rename never fails that way.
fn held_open(error: &io::Error) -> bool {
    cfg!(windows) && matches!(error.raw_os_error(), Some(5) | Some(32) | Some(33))
}

/// Creates a new file readable and writable by its owner only (0600 on Unix), failing if it exists.
pub(crate) fn create_private(path: &Path) -> io::Result<fs::File> {
    let mut options = OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    options.open(path)
}

/// Flushes a directory's entries (a rename) to stable storage, best effort.
pub(crate) fn sync_directory(directory: &Path) {
    if let Ok(handle) = fs::File::open(directory) {
        let _ = handle.sync_all();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn replacement_and_failed_rename_leave_no_temporary_file() {
        let directory = std::env::temp_dir().join(crate::ids::new_id());
        fs::create_dir(&directory).unwrap();
        let target = directory.join("matter.json");
        write_atomic(&target, br#"{"value":1}"#).unwrap();
        write_atomic(&target, br#"{"value":2}"#).unwrap();
        assert_eq!(fs::read(&target).unwrap(), br#"{"value":2}"#);

        let existing_directory = directory.join("existing");
        fs::create_dir(&existing_directory).unwrap();
        assert!(write_atomic(&existing_directory, b"cannot replace a directory").is_err());
        assert_eq!(fs::read_dir(&directory).unwrap().count(), 2);

        fs::remove_dir_all(&directory).unwrap();
    }
}
