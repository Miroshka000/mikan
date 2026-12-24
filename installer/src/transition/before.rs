//! The server as it was when the update to v3 began to change it: its settings, its compose.yaml and the
//! version of its schema. The update has them in its memory as well. This copy is for the next one, where the
//! first was cut short by a kill or a power cut: by then the files are those of v3, and what fails next would
//! lead back to them, past all that the move checks.
//!
//! It is there only as long as there is a way back: from before the panel stops until the database has moved.

use std::path::Path;

use anyhow::{Context, Result, bail};
use serde::{Deserialize, Serialize};

use super::plan::{self, Phase};
use super::{form, ports};
use crate::panelfs::Dir;

/// Beside this host's own plan, in a directory of root's.
const FILE: &str = "before.json";
const MAX_BYTES: u64 = 1 << 20;

/// It has the secrets of the settings, so nothing may print it.
#[derive(Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Before {
    pub format: u32,
    /// The settings, as .env lines.
    pub settings: String,
    pub compose: String,
    pub schema: u64,
    /// The version the update goes to, and its image.
    pub release: String,
    pub image: String,
}

/// Notes that the server is about to change, and what it is before that. The plan has been written.
pub fn begin(root: &Path, before: &Before) -> Result<()> {
    let text = serde_json::to_vec(before)?;
    if text.len() as u64 > MAX_BYTES {
        bail!("the settings and compose.yaml are of {} bytes, over the limit of {MAX_BYTES}", text.len());
    }
    let dir = Dir::open(root, plan::ROOT_DIR, false)?.with_context(|| format!("there is no {}", plan::ROOT_DIR))?;
    dir.write_own(FILE, &text, 0o600)?;
    dir.sync()?;
    plan::set_phase(root, Phase::Changing)
}

/// What the server was before an update that was cut short; None where none was, or it has no way back.
pub fn cut_short(root: &Path) -> Result<Option<Before>> {
    let Some(dir) = Dir::open(root, plan::ROOT_DIR, false)? else { return Ok(None) };
    if !dir.exists(FILE) || !plan::read(root)?.is_some_and(|plan| plan.phase == Some(Phase::Changing)) {
        return Ok(None);
    }
    let Some(text) = dir.read_private(FILE, MAX_BYTES)? else { return Ok(None) };
    // The error of serde may quote a value.
    let before = serde_json::from_slice::<Before>(&text).ok().filter(|before| before.format == form::FORMAT);
    before.with_context(|| format!("{}/{FILE} is malformed", plan::ROOT_DIR)).map(Some)
}

/// Notes that the panel from before runs again: the next update is asked about anew.
pub fn returned(root: &Path) -> Result<()> {
    plan::set_phase(root, Phase::Returned)?;
    forget(root)
}

/// Forgets what the server was. What was confirmed stays as it is.
pub fn forget(root: &Path) -> Result<()> {
    let Some(dir) = Dir::open(root, plan::ROOT_DIR, false)? else { return Ok(()) };
    dir.discard(FILE)?;
    dir.sync()
}

/// Forgets all that was kept for a way back or for another try from the beginning: the database has moved.
pub fn no_way_back(root: &Path) -> Result<()> {
    forget(root)?;
    ports::forget(root)
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::{MetadataExt, PermissionsExt};

    use super::super::plan::tests::{BYTES, plan};
    use super::*;
    use crate::testdir::tmpdir;

    fn before() -> Before {
        Before {
            format: form::FORMAT,
            settings: "MIKAN_VERSION=0.5.3.1\nMIKAN_POSTGRES_PASSWORD=pw\n".into(),
            compose: "services:\n".into(),
            schema: 98,
            release: "3.0.0".into(),
            image: "mikan@sha256:0".into(),
        }
    }

    fn phase(root: &Path) -> Option<Phase> {
        plan::read(root).unwrap().unwrap().phase
    }

    #[test]
    fn a_server_is_kept_from_the_first_change_until_there_is_no_way_back() {
        let root = tmpdir("before");
        let before = before();
        assert!(begin(&root, &before).is_err(), "nothing was confirmed");
        assert!(cut_short(&root).unwrap().is_none());
        plan::write(&root, &plan(), &BYTES).unwrap();
        begin(&root, &before).unwrap();
        assert!(cut_short(&root).unwrap() == Some(before.clone()));
        let own = root.join(plan::ROOT_DIR).join(FILE);
        assert_eq!(fs::metadata(&own).unwrap().mode() & 0o777, 0o600, "it has the password");

        // What was confirmed is asked about again only once the panel from before runs.
        forget(&root).unwrap();
        assert!(cut_short(&root).unwrap().is_none() && phase(&root) == Some(Phase::Changing));
        begin(&root, &before).unwrap();
        returned(&root).unwrap();
        assert!(!own.exists() && phase(&root) == Some(Phase::Returned));
        returned(&root).unwrap();
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_copy_that_nobody_can_go_back_to_is_told_or_is_none() {
        let root = tmpdir("odd");
        plan::write(&root, &plan(), &BYTES).unwrap();
        begin(&root, &before()).unwrap();
        plan::set_phase(&root, Phase::Ready).unwrap();
        assert!(cut_short(&root).unwrap().is_none(), "nothing has changed since");
        plan::set_phase(&root, Phase::Changing).unwrap();
        let own = root.join(plan::ROOT_DIR).join(FILE);
        let refused = |text: &str| {
            crate::panelfs::write_root(&own, text.as_bytes()).unwrap();
            cut_short(&root).err().unwrap().to_string()
        };
        for text in
            ["{", r#"{"format":2,"settings":"pw","compose":"","schema":98,"release":"3.0.0","image":""}"#, r#"{"format":1,"settings":7}"#]
        {
            assert_eq!(refused(text), "addons/v3/before.json is malformed", "{text}");
        }
        fs::set_permissions(&own, PermissionsExt::from_mode(0o644)).unwrap();
        assert!(cut_short(&root).err().unwrap().to_string().contains("is not root's alone"));
        fs::remove_dir_all(&root).unwrap();
    }
}
