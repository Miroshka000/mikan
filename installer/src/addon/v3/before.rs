//! The builds that others took the place of, for as long as none of those has come up. The state has one
//! build of an installation, the one that was started last: when an update is cut short, that is the update,
//! and want.json still names the build before as the way back. It has run here, so it is held to no new
//! chain of trust (§2.7), and it gets back what it had.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::Result;
use serde::{Deserialize, Serialize};

use super::runner::holds_bot;
use super::trust::pins::{load_json, save_json};
use crate::addon::r#gen::StateInstall;

/// Where they are below DIR: root's own, and in no backup.
const FILE: &str = "addons/v3/before.json";

/// The most builds an installation has here: so many updates in a row, each cut short.
const BUILDS_MAX: usize = 8;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
struct Ran {
    digest: String,
    manifest_sha256: String,
    /// It held the bot.
    holder: bool,
}

impl Ran {
    fn is(&self, digest: &str, manifest_sha256: &str) -> bool {
        (self.digest.as_str(), self.manifest_sha256.as_str()) == (digest, manifest_sha256)
    }
}

#[derive(Debug, Default)]
pub struct Before {
    /// By installation, the first one that made way first.
    builds: BTreeMap<String, Vec<Ran>>,
    changed: bool,
}

impl Before {
    /// Those of the server at root. Without the file every build is new to this server, and is held to
    /// its chain: one that does not read keeps nobody from anything else.
    pub fn load(root: &Path) -> Self {
        let builds = load_json(root, FILE).unwrap_or_else(|e| {
            crate::warn(&format!("mikan: the builds that ran here before are not known: {e:#}"));
            BTreeMap::new()
        });
        Self { builds, changed: false }
    }

    /// Writes them, unless the disk has them as they are.
    pub fn save(&mut self, root: &Path) -> Result<()> {
        if self.changed {
            save_json(root, FILE, &self.builds)?;
            self.changed = false;
        }
        Ok(())
    }

    /// Whether a build that has made way as iid held the bot; None for one that is not here.
    pub fn held_bot(&self, iid: &str, digest: &str, manifest_sha256: &str) -> Option<bool> {
        self.builds.get(iid)?.iter().find(|ran| ran.is(digest, manifest_sha256)).map(|ran| ran.holder)
    }

    /// Notes the build of entry, which is about to make way for another.
    pub fn keep(&mut self, iid: &str, entry: &StateInstall) {
        let ran = Ran { digest: entry.digest.clone(), manifest_sha256: entry.manifest_sha256.clone(), holder: holds_bot(entry) };
        let builds = self.builds.entry(iid.to_owned()).or_default();
        if let Some(there) = builds.iter_mut().find(|there| there.is(&ran.digest, &ran.manifest_sha256)) {
            self.changed |= *there != ran;
            *there = ran;
            return;
        }
        if builds.len() >= BUILDS_MAX {
            // Never the first: that is the one that was up when the updates began.
            builds.remove(1);
        }
        builds.push(ran);
        self.changed = true;
    }

    /// Forgets those of iid: another build is up, or the installation is gone.
    pub fn forget(&mut self, iid: &str) {
        self.changed |= self.builds.remove(iid).is_some();
    }
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::fixture::container;
    use crate::testdir::{file, tmpdir};

    fn entry(n: usize, bot: &str) -> StateInstall {
        let place = Place { addr: "172.30.0.2".parse().unwrap(), uid: 60902 };
        StateInstall {
            digest: format!("sha256:{n:064}"),
            manifest_sha256: format!("{n:064}"),
            bot_token_sha256: bot.into(),
            ..container(place, 7)
        }
    }

    fn held(before: &Before, n: usize) -> Option<bool> {
        let entry = entry(n, "");
        before.held_bot("crm", &entry.digest, &entry.manifest_sha256)
    }

    // The one that was up when a row of updates began is what want.json goes back to, however long the row.
    #[test]
    fn the_first_of_a_row_is_kept_to_its_end() {
        let root = tmpdir("before");
        let mut before = Before::load(&root);
        (0..20).for_each(|n| before.keep("crm", &entry(n, if n == 0 { "d" } else { "" })));
        before.save(&root).unwrap();
        let mut before = Before::load(&root);
        assert_eq!([0, 1, 12, 13, 19].map(|n| held(&before, n)), [Some(true), None, None, Some(false), Some(false)]);
        assert_eq!(before.held_bot("mailer", &entry(0, "").digest, &entry(0, "").manifest_sha256), None);
        before.keep("crm", &entry(0, ""));
        assert_eq!((held(&before, 0), before.builds["crm"].len()), (Some(false), BUILDS_MAX), "as it ran last");
        before.forget("crm");
        before.save(&root).unwrap();
        assert_eq!(held(&Before::load(&root), 0), None);
        file(&root, FILE, "{");
        assert_eq!(held(&Before::load(&root), 0), None);
        fs::remove_dir_all(&root).unwrap();
    }
}
