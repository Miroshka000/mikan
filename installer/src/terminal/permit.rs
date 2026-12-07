//! The host's own say on the support terminal. A grant in the panel names whom a shell on this
//! server is for, but the panel, or a node, only writes a request: a container that is taken
//! over can write one too. So the agent opens a shell only while root has allowed it on this
//! server, in a file no container reaches (it is in /opt/mikan, outside data/ and every volume):
//!
//!   /opt/mikan/support-terminal.json   {"until": <unix seconds>}, root's, 0600
//!
//! `mikan support-access on --for 24h` writes it (a week at most), `off` removes it, `status`
//! reads it. No file, a time that is past, or a file that is not root's alone or not of this
//! shape: the terminal is off. An install or an update makes none, so the terminal is off on
//! every server until its root allows it.

use std::path::Path;

use anyhow::{Context, Result, anyhow, bail};
use serde::{Deserialize, Serialize};

use crate::clock::Utc;
use crate::panelfs::Dir;

/// The file, in /opt/mikan.
pub const FILE: &str = "support-terminal.json";
/// The longest the terminal is allowed for at once: a week.
const MAX_FOR: u64 = 7 * 24 * 3600;
/// What the file may hold; it holds about twenty bytes.
const LIMIT: u64 = 4096;

#[derive(Serialize, Deserialize)]
struct Body {
    until: u64,
}

/// What the file says.
#[derive(Debug, PartialEq, Eq)]
pub enum Permit {
    /// No file: the terminal is off, as after an install.
    Absent,
    /// Allowed until this unix second, off from then on.
    Until(u64),
    /// A file that is no permission, and why: the terminal is off.
    Broken(String),
}

impl Permit {
    /// The end of the permission when the terminal is allowed at now; None when it is off.
    pub fn open_until(&self, now: u64) -> Option<u64> {
        match self {
            Permit::Until(until) if *until > now => Some(*until),
            _ => None,
        }
    }

    /// The terminal's state at now in a few words, for `status` and the agent's log.
    pub fn state(&self, now: u64) -> String {
        match self {
            Permit::Until(until) if *until > now => format!("allowed until {} ({} left)", at(*until), left(until - now)),
            Permit::Until(until) => format!("off: root's permission ended at {}", at(*until)),
            Permit::Absent => "off: root has not allowed it on this server".into(),
            Permit::Broken(why) => format!("off: {why}"),
        }
    }
}

/// A unix second as the time of day it is in UTC.
fn at(secs: u64) -> String {
    Utc::from_unix(i64::try_from(secs).unwrap_or(i64::MAX)).rfc3339()
}

/// /opt/mikan, or a test's root, opened as the directory the file is read from.
pub fn host_dir(root: &Path) -> Result<Dir> {
    Dir::open(root, "", false)?.with_context(|| format!("no {}", root.display()))
}

/// The permission in host (host_dir).
pub fn read(host: &Dir) -> Permit {
    match host.read_private(FILE, LIMIT) {
        Ok(None) => Permit::Absent,
        Ok(Some(data)) => parse(&data),
        Err(e) => Permit::Broken(format!("{e:#}")),
    }
}

fn parse(data: &[u8]) -> Permit {
    match serde_json::from_slice::<Body>(data) {
        Ok(body) => Permit::Until(body.until),
        Err(_) => Permit::Broken(format!("{FILE} is not {{\"until\": <unix seconds>}}")),
    }
}

/// Allows the terminal until the given unix second: the file, root's and 0600, replaced at once.
pub fn allow(root: &Path, until: u64) -> Result<()> {
    crate::config::write_private(&root.join(FILE), &serde_json::to_vec(&Body { until })?)
}

/// Takes the permission away; there being none is no error.
pub fn remove(root: &Path) -> Result<()> {
    let path = root.join(FILE);
    match std::fs::remove_file(&path) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e).with_context(|| format!("remove {}", path.display())),
        _ => Ok(()),
    }
}

/// A time like 30m, 24h or 7d, in seconds: a whole number of minutes, hours or days, more
/// than none and MAX_FOR at most.
pub fn parse_for(text: &str) -> Result<u64> {
    let text = text.trim();
    let bad = || anyhow!("{text:?} is not a time like 30m, 24h or 7d");
    let unit = match text.chars().last().ok_or_else(bad)? {
        'm' => 60,
        'h' => 3600,
        'd' => 24 * 3600,
        _ => return Err(bad()),
    };
    let number = &text[..text.len() - 1];
    if number.is_empty() || !number.bytes().all(|b| b.is_ascii_digit()) {
        return Err(bad());
    }
    let secs = number.parse::<u64>().ok().and_then(|n| n.checked_mul(unit)).ok_or_else(bad)?;
    if secs == 0 {
        bail!("{text:?} is no time: the support terminal is allowed for a minute at least");
    }
    if secs > MAX_FOR {
        bail!("the support terminal is allowed for 7d at most");
    }
    Ok(secs)
}

/// What is left of a permission, roughly: 6d 23h, 23h 59m, 59m, or less than a minute.
fn left(secs: u64) -> String {
    let (days, hours, minutes) = (secs / 86_400, secs % 86_400 / 3600, secs % 3600 / 60);
    match (days, hours, minutes) {
        (0, 0, 0) => "less than a minute".into(),
        (0, 0, m) => format!("{m}m"),
        (0, h, m) => format!("{h}h {m}m"),
        (d, h, _) => format!("{d}d {h}h"),
    }
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::{PermissionsExt, symlink};
    use std::path::PathBuf;

    use super::*;

    fn tmpdir(name: &str) -> PathBuf {
        let d = std::env::temp_dir().join(format!("permit-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&d);
        fs::create_dir_all(&d).unwrap();
        d
    }

    #[test]
    fn times_for_the_terminal() {
        assert_eq!(parse_for("30m").unwrap(), 1800);
        assert_eq!(parse_for(" 24h\n").unwrap(), 24 * 3600);
        assert_eq!(parse_for("7d").unwrap(), MAX_FOR);
        assert_eq!(parse_for("1m").unwrap(), 60);
        assert_eq!(parse_for("168h").unwrap(), MAX_FOR);
        for bad in [
            "",
            "m",
            "24",
            "24 h",
            "1.5h",
            "-1h",
            "+1h",
            "1w",
            "1H",
            "24hh",
            "8d",
            "169h",
            "10081m",
            "0m",
            "0d",
            "99999999999999999999d",
            "24ч",
        ] {
            assert!(parse_for(bad).is_err(), "{bad:?}");
        }
    }

    #[test]
    fn what_is_left() {
        assert_eq!(left(0), "less than a minute");
        assert_eq!(left(59), "less than a minute");
        assert_eq!(left(60), "1m");
        assert_eq!(left(24 * 3600 - 1), "23h 59m");
        assert_eq!(left(MAX_FOR - 1), "6d 23h");
    }

    #[test]
    fn the_state_in_words() {
        let now = 1_800_000_000; // 2027-01-15T08:00:00Z
        assert_eq!(Permit::Until(now + 3600).state(now), "allowed until 2027-01-15T09:00:00Z (1h 0m left)");
        assert_eq!(Permit::Until(now).state(now), "off: root's permission ended at 2027-01-15T08:00:00Z");
        assert_eq!(Permit::Absent.state(now), "off: root has not allowed it on this server");
        assert_eq!(Permit::Broken("why".into()).state(now), "off: why");
    }

    // The file root writes is read back, and only while it is root's alone and of its shape;
    // the end is the end: at that second the terminal is off.
    #[test]
    fn the_permission_is_roots_file_with_an_end() {
        let d = tmpdir("read");
        let host = host_dir(&d).unwrap();
        assert_eq!(read(&host), Permit::Absent);
        allow(&d, 1_800_000_000).unwrap();
        let path = d.join(FILE);
        assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        assert_eq!(read(&host), Permit::Until(1_800_000_000));
        assert_eq!(read(&host).open_until(1_799_999_999), Some(1_800_000_000));
        assert_eq!(read(&host).open_until(1_800_000_000), None, "the end itself is off");
        assert_eq!(Permit::Absent.open_until(0), None);
        assert_eq!(Permit::Broken("x".into()).open_until(0), None);

        // Root's alone: a file others may read or write is no permission.
        fs::set_permissions(&path, fs::Permissions::from_mode(0o644)).unwrap();
        assert!(matches!(read(&host), Permit::Broken(_)));
        fs::set_permissions(&path, fs::Permissions::from_mode(0o600)).unwrap();
        for junk in ["", "{}", "null", r#"{"until":-1}"#, r#"{"until":"1800000000"}"#, r#"{"until":1.5}"#, "until=1800000000"] {
            fs::write(&path, junk).unwrap();
            assert!(matches!(read(&host), Permit::Broken(_)), "{junk:?}");
        }
        fs::write(&path, vec![b' '; LIMIT as usize + 1]).unwrap();
        assert!(matches!(read(&host), Permit::Broken(_)), "too large");
        // A link, even to a good permission, is not followed.
        fs::remove_file(&path).unwrap();
        let elsewhere = d.join("elsewhere.json");
        fs::write(&elsewhere, r#"{"until":1800000000}"#).unwrap();
        fs::set_permissions(&elsewhere, fs::Permissions::from_mode(0o600)).unwrap();
        symlink(&elsewhere, &path).unwrap();
        assert!(matches!(read(&host), Permit::Broken(_)));
        fs::remove_file(&path).unwrap();
        fs::create_dir(&path).unwrap();
        assert!(matches!(read(&host), Permit::Broken(_)), "a directory");
        fs::remove_dir(&path).unwrap();

        allow(&d, 1_800_000_000).unwrap();
        remove(&d).unwrap();
        assert_eq!(read(&host), Permit::Absent);
        remove(&d).unwrap();
        fs::remove_dir_all(&d).unwrap();
    }
}
