//! Backups and restore. A backup is a tar.gz of what mikan keeps in /opt/mikan: config.json
//! and secrets/ (.env on a server set up before them), compose.yaml, a consistent copy of the panel's database, its certificates and the node's
//! data. It holds every secret of the server, so it is born private: the directory is 0700
//! and the archive is created 0600 before tar writes a byte into it.
//!
//! A restore does not trust the archive (it may be somebody else's file): the names and
//! types are checked, it is unpacked into a directory of its own, and only then, with the
//! containers stopped and the current data in a snapshot, does it replace anything.

use std::fs;
use std::path::Path;

use anyhow::Result;

use crate::panelfs::Dir;
use crate::{config, docker};

mod archive;
mod check;
mod restore;

pub use archive::{archive_stopped, backup, backup_as, backups, room_for};
pub use restore::restore;

/// The kinds of archive mikan makes on its own; the admin's are "mikan".
pub const PRE_UPDATE: &str = "pre-update";
/// An update that moves SQLite to PostgreSQL: the archives with the original SQLite. A
/// failed move leaves the settings on PostgreSQL, so its retries are "pre-update" and can never
/// rotate these away.
pub const PRE_POSTGRES: &str = "pre-postgres";
/// The update that moves the panel to v3: the archives of the panel from before, the only way back to it. Once
/// the database has moved the retries are "pre-update", and can never rotate these away either.
pub const PRE_V3: &str = "pre-v3";
const PRE_RESTORE: &str = "pre-restore";

/// Where the panel's database lies below /opt/mikan: a backup's PostgreSQL dump or
/// SQLite copy, a restore's dump, and the SQLite file itself with its journal.
const DUMP: &str = "data/panel/backup.dump";
const SQLITE_COPY: &str = "data/panel/backup.db";
const RESTORE_DUMP: &str = "data/panel/restore.dump";
const SQLITE: &str = "data/panel/mikan.db";
const SQLITE_WAL: &str = "data/panel/mikan.db-wal";
const SQLITE_SHM: &str = "data/panel/mikan.db-shm";

/// The name in data/panel of one of the paths above.
fn panel_name(rel: &str) -> &str {
    rel.rsplit_once('/').map_or(rel, |(_, n)| n)
}

/// A dump of PostgreSQL at DUMP; what an interrupted one left there goes first.
fn dump_postgres(panel: &Dir) -> Result<()> {
    docker::postgres_ready()?;
    panel.discard(panel_name(DUMP))?;
    docker::database(&["backup", &format!("/{DUMP}")])?;
    Ok(())
}

/// What a restore may put back, below /opt/mikan: the settings, and the data of the panel
/// and the node. Anything else in an archive is not a mikan backup.
const TOP: [&str; 4] = [config::FILE, config::SECRETS, config::LEGACY, "compose.yaml"];

/// What of addons v3 is of the moment, below the panel's directory of addons: the emergency stops
/// that are asked for, the marks and the health this host tells the panel of, the handshakes of
/// the epochs of before, and the plan and the mark of a move from before v3 (transition), which hold for
/// the database they were made of alone. No archive has them, and none that has brings them back.
const ADDONS_MOMENT: [&str; 8] = [
    "data/panel/addons/stop",
    "data/panel/addons/stop.tmp",
    "data/panel/addons/v3/stops.json",
    "data/panel/addons/v3/health.json",
    "data/panel/addons/v3/handshakes",
    "data/panel/addons/v3/plan.json",
    "data/panel/addons/v3/plan",
    "data/panel/addons/v3/status.json",
];

fn exists(root: &Path, rel: &str) -> bool {
    fs::symlink_metadata(root.join(rel)).is_ok()
}

#[cfg(test)]
mod tests {
    use super::archive::{Squeeze, backups_dir, pack};
    use super::check::{check_archive, drop_leftovers, extract, new_stage, verify_tree};
    use super::restore::plan;
    use super::*;
    use crate::config::Config;
    use crate::testdir::{file, tmpdir};
    use std::process::Command;

    // Since 0.5.2.0 the settings are config.json and secrets/: the archive a backup makes of
    // them is one a restore takes, secrets and all. It was refused for secrets/postgres_password.
    #[test]
    fn a_backup_with_secrets_is_one_a_restore_takes() {
        let root = tmpdir("secrets");
        let mut c = Config::new(&root);
        c.set("MIKAN_POSTGRES_PASSWORD", "pw").unwrap();
        c.set("MIKAN_DATABASE_URL", "postgresql://mikan:pw@localhost/mikan?host=/run/postgresql").unwrap();
        c.save().unwrap();
        file(&root, "compose.yaml", "name: mikan\n");
        file(&root, DUMP, "PGDMP");
        let mut members: Vec<String> = TOP.iter().filter(|m| exists(&root, m)).map(|s| (*s).to_owned()).collect();
        members.push(DUMP.into());
        let a = pack(&root, &backups_dir(&root).unwrap(), "mikan", &members, Squeeze::Normal).unwrap();
        check_archive(&a).unwrap();
        let stage = new_stage(&root).unwrap();
        extract(&a, &stage.0).unwrap();
        verify_tree(&stage.0, 0).unwrap();
        let to: Vec<&str> = plan(&stage.0).unwrap().iter().map(|(_, r)| *r).collect();
        assert!(to.contains(&config::SECRETS) && to.contains(&RESTORE_DUMP), "{to:?}");
        assert_eq!(Config::load(&stage.0).unwrap().get("MIKAN_POSTGRES_PASSWORD"), Some("pw"));
        drop(stage);
        fs::remove_dir_all(&root).unwrap();
    }

    // A node's join key writes to a temporary file in secrets/ first: one a kill left there
    // stays out of the archive, and an archive of before that holds one is still restored,
    // without it. Both were refused for ".node_join.<pid>.<nanos>.tmp".
    #[test]
    fn a_node_backup_leaves_out_what_a_cut_write_left_in_secrets() {
        let root = tmpdir("node-secrets");
        let mut c = Config::new(&root);
        c.set("MIKAN_MODE", "node").unwrap();
        c.set("MIKAN_NODE_JOIN", "mk1.abcdef").unwrap();
        c.save().unwrap();
        file(&root, "data/node/state.json", "{}");
        let leftover = format!("{}/.node_join.4242.1761523200123456789.tmp", config::SECRETS);
        file(&root, &leftover, "mk1.half");
        // only secrets/ itself: a like name in the node's data is the node's own file
        file(&root, "data/node/secrets/.keep.tmp", "node's");
        let mut members: Vec<String> = TOP.iter().filter(|m| exists(&root, m)).map(|s| (*s).to_owned()).collect();
        members.push("data/node".into());
        let dir = backups_dir(&root).unwrap();
        for squeeze in [Squeeze::Normal, Squeeze::Fast] {
            let a = pack(&root, &dir, "mikan", &members, squeeze).unwrap();
            let names = String::from_utf8_lossy(&Command::new("tar").arg("-tzf").arg(&a).output().unwrap().stdout).into_owned();
            assert!(names.lines().any(|n| n == "secrets/node_join") && !names.contains(".node_join."), "{names}");
            assert!(names.lines().any(|n| n == "data/node/secrets/.keep.tmp"), "{names}");
            check_archive(&a).unwrap();
        }
        // an archive made before the leftover was left out
        let old = dir.join("old.tar.gz");
        let mut tar = Command::new("tar");
        tar.arg("-czf").arg(&old).arg("-C").arg(&root).args(&members);
        assert!(tar.status().unwrap().success());
        check_archive(&old).unwrap();
        let stage = new_stage(&root).unwrap();
        extract(&old, &stage.0).unwrap();
        verify_tree(&stage.0, 0).unwrap();
        assert!(stage.0.join(&leftover).exists());
        drop_leftovers(&stage.0).unwrap();
        assert!(!stage.0.join(&leftover).exists(), "the leftover does not go back");
        let to: Vec<&str> = plan(&stage.0).unwrap().iter().map(|(_, r)| *r).collect();
        assert!(to.contains(&config::SECRETS) && to.contains(&"data/node"), "{to:?}");
        let back = Config::load(&stage.0).unwrap();
        assert_eq!((back.get("MIKAN_MODE"), back.get("MIKAN_NODE_JOIN")), (Some("node"), Some("mk1.abcdef")));
        drop(stage);
        fs::remove_dir_all(&root).unwrap();
    }
}
