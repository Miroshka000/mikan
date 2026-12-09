//! Directories and files of the tests' own, under the system's temp directory.

use std::fs;
use std::io::ErrorKind;
use std::panic::Location;
use std::path::{Path, PathBuf};

/// A new empty directory for one test. The calling module's path is part of its name, so two test
/// modules may both use a name in one run of the suite, and the pid keeps apart two runs at once.
/// The name stays short: the terminal's tests make unix sockets below it (108 bytes at most).
#[track_caller]
pub fn tmpdir(name: &str) -> PathBuf {
    let file = Location::caller().file();
    let module = file.strip_prefix("src/").unwrap_or(file).trim_end_matches(".rs").replace(['/', '\\'], "-");
    let d = std::env::temp_dir().join(format!("mikan-{module}-{name}-{}", std::process::id()));
    match fs::remove_dir_all(&d) {
        Ok(()) => {}
        Err(e) if e.kind() == ErrorKind::NotFound => {}
        Err(e) => panic!("clear {}: {e}", d.display()),
    }
    fs::create_dir_all(&d).unwrap();
    d
}

/// A file of text at rel below root, with the directories it needs.
pub fn file(root: &Path, rel: &str, text: &str) {
    let p = root.join(rel);
    fs::create_dir_all(p.parent().unwrap()).unwrap();
    fs::write(p, text).unwrap();
}
