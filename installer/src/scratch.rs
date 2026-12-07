//! A directory of its own for one job (an archive unpacked, a key looked at): made new under
//! a name nobody else has, private to root, and removed with what is in it once done.

use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::DirBuilderExt;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use anyhow::{Context, Result, bail};

pub struct Scratch(pub PathBuf);

impl Scratch {
    /// A directory make() makes, removed with what is in it when this is dropped.
    pub fn new(parent: &Path, prefix: &str) -> Result<Self> {
        make(parent, prefix).map(Self)
    }
}

impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

/// Makes parent/<prefix>-<pid>-<nanos>, 0700, and gives its path: never one that was there,
/// nor a link of that name. What is in it stays the caller's to remove.
pub fn make(parent: &Path, prefix: &str) -> Result<PathBuf> {
    let nanos = SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_nanos()).unwrap_or(0);
    make_from(parent, prefix, nanos)
}

/// How many names make tries: the pid and the clock's nanoseconds rarely meet a name that is
/// there, and the next few cover what one burst of jobs in one process can leave.
const NAME_TRIES: u128 = 16;

/// make, with the names counted from nanos: a name that is taken is passed over for the next.
fn make_from(parent: &Path, prefix: &str, nanos: u128) -> Result<PathBuf> {
    for next in 0..NAME_TRIES {
        let path = parent.join(format!("{prefix}-{}-{}", std::process::id(), nanos + next));
        match fs::DirBuilder::new().mode(0o700).create(&path) {
            Ok(()) => return Ok(path),
            Err(e) if e.kind() == ErrorKind::AlreadyExists => {}
            Err(e) => return Err(e).with_context(|| format!("create {}", path.display())),
        }
    }
    bail!("no free name for {prefix} in {}: the {NAME_TRIES} names tried are all taken", parent.display())
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::PermissionsExt;

    use super::*;
    use crate::testdir::tmpdir;

    // A name that is there, as a directory or a link, is passed over, never taken.
    #[test]
    fn a_new_directory_is_never_one_that_was_there() {
        let d = tmpdir("make");
        let name = |n: u128| d.join(format!("job-{}-{n}", std::process::id()));
        fs::create_dir(name(7)).unwrap();
        fs::write(name(7).join("kept"), "x").unwrap();
        std::os::unix::fs::symlink("/", name(8)).unwrap();
        let made = make_from(&d, "job", 7).unwrap();
        assert_eq!(made, name(9));
        assert_eq!(fs::metadata(&made).unwrap().permissions().mode() & 0o777, 0o700);
        assert!(name(7).join("kept").exists() && fs::symlink_metadata(name(8)).unwrap().is_symlink());
        for n in 10..7 + NAME_TRIES {
            fs::create_dir(name(n)).unwrap();
        }
        let err = make_from(&d, "job", 7).unwrap_err().to_string();
        assert!(err.contains(&format!("the {NAME_TRIES} names tried are all taken")), "{err}");
        assert_ne!(make(&d, "job").unwrap(), make(&d, "job").unwrap());
        fs::remove_dir_all(&d).unwrap();
    }
}
