//! Directories of the tests' own, under the system's temp directory.

use std::fs;
use std::io::ErrorKind;
use std::panic::Location;
use std::path::PathBuf;

/// A new empty directory for one test. The calling file's path is part of its name, so two test
/// modules may both use a name in one run of the suite, and the pid keeps apart two runs at once.
#[track_caller]
pub fn tmpdir(name: &str) -> PathBuf {
    let file = Location::caller().file().replace(['/', '\\', '.'], "-");
    let d = std::env::temp_dir().join(format!("mikan-{file}-{name}-{}", std::process::id()));
    match fs::remove_dir_all(&d) {
        Ok(()) => {}
        Err(e) if e.kind() == ErrorKind::NotFound => {}
        Err(e) => panic!("clear {}: {e}", d.display()),
    }
    fs::create_dir_all(&d).unwrap();
    d
}
