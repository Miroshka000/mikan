//! The panel's word that a build is up (§11.5): v3/handshakes/<iid>.json, written once the handshake of
//! an epoch has committed. The host looks for it after every start.

use std::path::Path;
use std::thread;
use std::time::{Duration, Instant, SystemTime};

use anyhow::{Result, anyhow, bail};

use super::sound::one_line;
use super::trust::strict::decode;
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{FILE_FORMAT, HANDSHAKE_DIR, HANDSHAKE_EXT, HANDSHAKE_MAX_BYTES, Handshake, StateInstall};
use crate::clock;
use crate::panelfs::Dir;

/// The time a wait goes by. A test has its own.
pub trait Clock {
    fn now(&self) -> Instant;
    fn sleep(&self, time: Duration);
    /// The time of day, in unix seconds: documents of trust end by it.
    fn unix(&self) -> i64;
}

/// The clock of this server.
pub struct Uptime;

impl Clock for Uptime {
    fn now(&self) -> Instant {
        Instant::now()
    }

    fn sleep(&self, time: Duration) {
        thread::sleep(time);
    }

    fn unix(&self) -> i64 {
        clock::unix(SystemTime::now())
    }
}

/// Whether the build of entry, which is that of iid, has shaken hands in its epoch. The file of a
/// start before this one, or none, is no word of it.
pub fn shaken(root: &Path, iid: &str, entry: &StateInstall) -> Result<bool> {
    let Some(dir) = Dir::open(root, &format!("{PANEL_DIR}/{HANDSHAKE_DIR}"), false)? else { return Ok(false) };
    let name = format!("{iid}{HANDSHAKE_EXT}");
    let Some(text) = dir.read(&name, HANDSHAKE_MAX_BYTES)? else { return Ok(false) };
    let word: Handshake = decode(&text, text.len())
        .map_err(|fault| anyhow!("{HANDSHAKE_DIR}/{name} of the panel does not read: {}", one_line(&fault.to_string())))?;
    if word.format != FILE_FORMAT {
        bail!("{HANDSHAKE_DIR}/{name} of the panel has format {}, and this mikan reads {FILE_FORMAT}", word.format);
    }
    Ok((word.epoch, &word.digest, &word.manifest_sha256) == (entry.epoch, &entry.digest, &entry.manifest_sha256))
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;

    use serde_json::{Value, json};

    use super::*;
    use crate::testdir::{file, tmpdir};

    const AT: &str = "data/panel/addons/v3/handshakes/telegram.json";

    /// The word of the shared example, and the entry of the build it is of.
    fn example() -> (Value, StateInstall) {
        let state: Value = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/state.json")).unwrap();
        let word = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/handshake.json")).unwrap();
        (word, serde_json::from_value(state["installs"]["telegram"].clone()).unwrap())
    }

    // The panel writes the example, and the state it answers to is the example's as well.
    #[test]
    fn the_word_is_of_the_epoch_and_the_build() {
        let root = tmpdir("word");
        let (word, entry) = example();
        assert!(!shaken(&root, "telegram", &entry).unwrap(), "no directory of the panel's");
        file(&root, AT, &word.to_string());
        assert!(shaken(&root, "telegram", &entry).unwrap());
        assert!(!shaken(&root, "crm", &entry).unwrap(), "that is another installation's");
        for (key, value) in [
            ("epoch", json!(11)),
            ("epoch", json!(13)),
            ("digest", json!(format!("sha256:{}", "a".repeat(64)))),
            ("manifest_sha256", json!("a".repeat(64))),
        ] {
            let mut other = word.clone();
            other[key] = value;
            file(&root, AT, &other.to_string());
            assert!(!shaken(&root, "telegram", &entry).unwrap(), "{key}");
        }
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn what_does_not_read_is_no_word() {
        let root = tmpdir("unread");
        let (word, entry) = example();
        let mut extra = word.clone();
        extra["by"] = json!("me");
        let mut later = word.clone();
        later["format"] = json!(2);
        for (text, why) in [
            (String::new(), "does not read"),
            ("{}".into(), "does not read"),
            (extra.to_string(), "at \"/by\": unknown field"),
            (later.to_string(), "has format 2, and this mikan reads 1"),
            (" ".repeat(4097), "is larger than 4096 bytes"),
        ] {
            file(&root, AT, &text);
            let e = shaken(&root, "telegram", &entry).unwrap_err().to_string();
            assert!(e.contains(why), "{e}");
        }
        fs::remove_file(root.join(AT)).unwrap();
        file(&root, "elsewhere", &word.to_string());
        symlink(root.join("elsewhere"), root.join(AT)).unwrap();
        assert!(shaken(&root, "telegram", &entry).unwrap_err().to_string().ends_with("is a link"));
        fs::remove_dir_all(&root).unwrap();
    }
}
