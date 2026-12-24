//! The archives: made private from their first byte, of what mikan keeps in /opt/mikan, while
//! the panel runs or once it has stopped, and rotated by kind (the admin's own are never
//! removed).

use std::fs::{self, File, OpenOptions};
use std::io::ErrorKind;
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

use anyhow::{Context, Result, bail};

use super::check::secret_leftover;
use super::{
    ADDONS_MOMENT, DUMP, PRE_POSTGRES, PRE_RESTORE, PRE_UPDATE, PRE_V3, SQLITE, SQLITE_COPY, SQLITE_SHM, SQLITE_WAL, TOP, dump_postgres,
    exists, panel_name,
};
use crate::clock::Utc;
use crate::config::{self, Config};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::panelfs::Dir;
use crate::{DIR, docker, system};

/// How many archives of a kind are kept; the admin's own are never removed.
fn keep(kind: &str) -> Option<usize> {
    match kind {
        PRE_UPDATE => Some(5),
        PRE_POSTGRES | PRE_V3 | PRE_RESTORE => Some(3),
        _ => None,
    }
}

/// Room left for a dump and an archive beyond the estimate, which is generous anyway.
const MARGIN: u64 = 256 << 20;

/// The free disk so many archives of this server need, one made after the other and all of them kept:
/// for each the data as they are plus the database's volume (a dump is smaller than its tables and
/// indexes), and a margin.
pub fn room_for(root: &Path, postgres: bool, archives: u64) -> u64 {
    // An engine that does not answer leaves the database out: its dump would fail anyway.
    let db = if postgres { docker::volume_mountpoint(docker::PG_VOLUME).ok().flatten().map_or(0, |p| system::tree_bytes(&p)) } else { 0 };
    (system::tree_bytes(&root.join("data")) + db) * archives + MARGIN
}

/// A full disk half way through a dump or an archive is found out before it starts.
fn ensure_room(root: &Path, postgres: bool) -> Result<()> {
    let Some(free) = system::disk_free_bytes(root) else { return Ok(()) };
    let need = room_for(root, postgres, 1);
    if free < need {
        bail!(
            "not enough free disk for a backup: {} MB free in {}, about {} MB needed; free some space (old archives are in {}) and try again",
            free >> 20,
            root.display(),
            need >> 20,
            root.join("backups").display()
        );
    }
    Ok(())
}

/// The backups' directory, private.
pub(super) fn backups_dir(root: &Path) -> Result<PathBuf> {
    let dir = root.join("backups");
    match fs::DirBuilder::new().mode(0o700).create(&dir) {
        Ok(()) => {}
        Err(e) if e.kind() == ErrorKind::AlreadyExists => fs::set_permissions(&dir, fs::Permissions::from_mode(0o700))?,
        Err(e) => return Err(e).with_context(|| format!("create {}", dir.display())),
    }
    Ok(dir)
}

/// A new file kind-<time>.tar.gz in dir, for its owner only; never one that is there.
fn create(dir: &Path, kind: &str) -> Result<(File, PathBuf)> {
    let stamp = Utc::now().stamp();
    for n in 0..100 {
        let name = if n == 0 { format!("{kind}-{stamp}.tar.gz") } else { format!("{kind}-{stamp}-{n}.tar.gz") };
        let path = dir.join(name);
        match OpenOptions::new().write(true).create_new(true).mode(0o600).custom_flags(libc::O_NOFOLLOW).open(&path) {
            Ok(f) => return Ok((f, path)),
            Err(e) if e.kind() == ErrorKind::AlreadyExists => {}
            Err(e) => return Err(e).with_context(|| format!("create {}", path.display())),
        }
    }
    bail!("no free name for a backup in {}", dir.display())
}

/// How hard an archive is compressed: an archive made while the panel is stopped is
/// downtime, so it takes gzip's fastest level (a PostgreSQL dump is compressed already).
#[derive(Clone, Copy, PartialEq)]
pub(super) enum Squeeze {
    Normal,
    Fast,
}

/// What tar leaves out of every archive. What the node's panel and the updater say to each
/// other (data/node/update) is of the moment: a restore must not bring back an old request,
/// or a status that says an update runs. The panel's own directory is not a member at all. The
/// same goes for what the panel and this host say of addons v3 (ADDONS_MOMENT).
/// A secret's write cut short leaves its temporary file in secrets/, which is no secret: each
/// goes by its own name, as a pattern matches below any directory in GNU's tar and BusyBox's
/// alike, and only GNU's takes --anchored.
fn excludes(root: &Path) -> Vec<String> {
    let mut out: Vec<String> = ["data/node/update"].iter().chain(&ADDONS_MOMENT).map(|path| format!("--exclude={path}")).collect();
    if let Ok(dir) = fs::read_dir(root.join(config::SECRETS)) {
        out.extend(
            dir.flatten()
                .filter_map(|e| e.file_name().into_string().ok())
                .filter(|n| secret_leftover(n))
                .map(|n| format!("--exclude={}/{n}", config::SECRETS)),
        );
    }
    out
}

/// tar of members (paths below root) into a new private archive in dir.
pub(super) fn pack(root: &Path, dir: &Path, kind: &str, members: &[String], squeeze: Squeeze) -> Result<PathBuf> {
    let (file, path) = create(dir, kind)?;
    let out = match squeeze {
        Squeeze::Normal => Command::new("tar")
            .args(["-czf", "-"])
            .args(excludes(root))
            .arg("-C")
            .arg(root)
            .args(members)
            .stdin(Stdio::null())
            .stdout(Stdio::from(file))
            .stderr(Stdio::piped())
            .output(),
        // tar into gzip's fastest level: any tar (BusyBox's too) and any gzip take this.
        Squeeze::Fast => fast_tar(root, members, file),
    };
    match out {
        // GNU tar exits 1 when a file changed while it was read (a node's counters): the
        // archive is whole, that one file is as of a moment ago.
        Ok(o)
            if o.status.success()
                || (o.status.code() == Some(1) && String::from_utf8_lossy(&o.stderr).contains("changed as we read it")) =>
        {
            Ok(path)
        }
        Ok(o) => {
            let _ = fs::remove_file(&path);
            bail!("tar failed ({}): {}", o.status, String::from_utf8_lossy(&o.stderr).trim())
        }
        Err(e) => {
            let _ = fs::remove_file(&path);
            Err(e).context("run tar")
        }
    }
}

/// `tar -c members | gzip -1 > file`: tar's own status and complaint, or gzip's when gzip
/// failed.
fn fast_tar(root: &Path, members: &[String], file: File) -> std::io::Result<std::process::Output> {
    let mut tar = Command::new("tar")
        .args(["-cf", "-"])
        .args(excludes(root))
        .arg("-C")
        .arg(root)
        .args(members)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()?;
    let piped = tar.stdout.take().ok_or_else(|| std::io::Error::other("tar's stdout is not piped"))?;
    let gzip = Command::new("gzip").arg("-1").stdin(Stdio::from(piped)).stdout(Stdio::from(file)).stderr(Stdio::piped()).spawn();
    let out = tar.wait_with_output()?;
    let gz = gzip?.wait_with_output()?;
    if !gz.status.success() {
        return Ok(gz);
    }
    Ok(out)
}

/// Removes the oldest archives of a kind beyond what it keeps.
fn prune(dir: &Path, kind: &str) {
    let Some(keep) = keep(kind) else { return };
    let prefix = format!("{kind}-");
    let mut archives: Vec<((String, u32), String)> = fs::read_dir(dir)
        .map(|d| {
            d.flatten().filter_map(|e| e.file_name().into_string().ok()).filter_map(|n| Some((archive_order(&n, &prefix)?, n))).collect()
        })
        .unwrap_or_default();
    archives.sort();
    let excess = archives.len().saturating_sub(keep);
    for (_, name) in archives.into_iter().take(excess) {
        let _ = fs::remove_file(dir.join(name));
    }
}

/// When an archive was made, from the name create gave it, <prefix><stamp>[-n].tar.gz: its
/// time, then n (the names do not sort so: "-1" before ".tar.gz", "-10" before "-9"). None
/// for a name create does not make, a file renamed by hand, which the rotation leaves alone.
fn archive_order(name: &str, prefix: &str) -> Option<(String, u32)> {
    let rest = name.strip_prefix(prefix)?.strip_suffix(".tar.gz")?;
    let (date, rest) = rest.split_once('-')?;
    let (time, n) = match rest.split_once('-') {
        Some((time, n)) => (time, n.parse().ok()?),
        None => (rest, 0),
    };
    let digits = |s: &str, len: usize| s.len() == len && s.bytes().all(|b| b.is_ascii_digit());
    (digits(date, 8) && digits(time, 6)).then(|| (format!("{date}{time}"), n))
}

/// The backup the admin asks for.
pub fn backup(say: &mut dyn FnMut(&str)) -> Result<PathBuf> {
    backup_as("mikan", say)
}

/// A backup of the database (a consistent copy while the panel runs), certificates and
/// settings, in /opt/mikan/backups. kind names the file: an update's own are rotated.
pub fn backup_as(kind: &str, say: &mut dyn FnMut(&str)) -> Result<PathBuf> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let install = Install::load()?;
    let root = Path::new(DIR);
    let dir = backups_dir(root)?;
    let postgres = !install.node && install.config.get("MIKAN_DATABASE_URL").is_some();
    ensure_room(root, postgres)?;
    let mut members: Vec<String> = TOP.iter().filter(|m| exists(root, m)).map(|s| (*s).to_owned()).collect();
    let panel = if install.node {
        None
    } else {
        let panel = Dir::open(root, "data/panel", false)?.context("data/panel is not there")?;
        // What an interrupted backup left would make the database copy fail.
        let copy = if postgres {
            dump_postgres(&panel)?;
            DUMP
        } else {
            panel.discard(panel_name(SQLITE_COPY))?;
            docker::check(docker::admin(&["backup", &format!("/{SQLITE_COPY}")], None)?)?;
            SQLITE_COPY
        };
        members.push(copy.into());
        if exists(root, "data/panel/tls") {
            members.push("data/panel/tls".into());
        }
        Some(panel)
    };
    // A panel alone runs no node: what an earlier one left in data/node is no part of it.
    if install.kind().runs_node() && exists(root, "data/node") {
        members.push("data/node".into());
    }
    if exists(root, "addons/state.json") {
        members.push("addons/state.json".into());
    }
    if exists(root, "data/panel/addons") {
        members.push("data/panel/addons".into());
    }
    let packed = pack(root, &dir, kind, &members, Squeeze::Normal);
    if let Some(panel) = &panel {
        let _ = panel.discard(panel_name(SQLITE_COPY));
        let _ = panel.discard(panel_name(DUMP));
    }
    let file = packed?;
    prune(&dir, kind);
    Ok(file)
}

/// The archives in /opt/mikan/backups, the newest first.
pub fn backups() -> Vec<PathBuf> {
    let mut list: Vec<(std::time::SystemTime, PathBuf)> = fs::read_dir(Path::new(DIR).join("backups"))
        .map(|d| {
            d.flatten()
                .filter(|e| e.path().extension().is_some_and(|x| x == "gz"))
                .filter_map(|e| Some((e.metadata().ok()?.modified().ok()?, e.path())))
                .collect()
        })
        .unwrap_or_default();
    list.sort_by(|a, b| b.cmp(a));
    list.into_iter().map(|(_, p)| p).collect()
}

/// The data as they are once the panel has stopped, in a kind archive: nothing it wrote
/// before the stop is missing. SQLite goes as its raw file with the WAL (a forced
/// shutdown leaves committed transactions there), PostgreSQL as a dump taken now; with
/// dump false only the files go (a database that cannot be dumped, `restore
/// --no-db-snapshot`).
pub fn archive_stopped(root: &Path, kind: &str, dump: bool) -> Result<PathBuf> {
    let dir = backups_dir(root)?;
    let postgres = Config::load(root)?.get("MIKAN_DATABASE_URL").is_some();
    let pg = dump && postgres;
    ensure_room(root, pg)?;
    if pg {
        dump_postgres(&Dir::open(root, "data/panel", false)?.context("data/panel is missing")?)?;
    }
    let members: Vec<String> = [
        config::FILE,
        config::SECRETS,
        config::LEGACY,
        "compose.yaml",
        SQLITE,
        SQLITE_WAL,
        SQLITE_SHM,
        "data/panel/tls",
        "data/node",
        "addons/state.json",
        "data/panel/addons",
        DUMP,
    ]
    .iter()
    .filter(|m| exists(root, m))
    // A dump not taken now is a stale one, and so is the SQLite of a server on
    // PostgreSQL without its dump: a restore of this archive would take either for
    // the database.
    .filter(|m| match **m {
        DUMP => pg,
        SQLITE | SQLITE_WAL | SQLITE_SHM => pg || !postgres,
        _ => true,
    })
    .map(|m| (*m).to_owned())
    .collect();
    let packed = pack(root, &dir, kind, &members, Squeeze::Fast);
    if pg && let Some(panel) = Dir::open(root, "data/panel", false)? {
        panel.discard(panel_name(DUMP))?;
    }
    let file = packed?;
    prune(&dir, kind);
    Ok(file)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::backup::check::check_archive;
    use crate::testdir::{file, tmpdir};

    #[test]
    fn a_backup_is_private_from_its_first_byte() {
        let root = tmpdir("private");
        file(&root, ".env", "MIKAN_IMAGE=x\n");
        file(&root, "compose.yaml", "name: mikan\n");
        file(&root, "data/panel/backup.db", "db");
        file(&root, "data/node/state.json", "{}");
        let dir = backups_dir(&root).unwrap();
        assert_eq!(fs::metadata(&dir).unwrap().permissions().mode() & 0o777, 0o700);
        // an old 0755 directory is made private too
        fs::set_permissions(&dir, fs::Permissions::from_mode(0o755)).unwrap();
        backups_dir(&root).unwrap();
        assert_eq!(fs::metadata(&dir).unwrap().permissions().mode() & 0o777, 0o700);
        let a = pack(
            &root,
            &dir,
            "mikan",
            &[".env".into(), "compose.yaml".into(), "data/panel/backup.db".into(), "data/node".into()],
            Squeeze::Normal,
        )
        .unwrap();
        let b = pack(&root, &dir, "mikan", &[".env".into()], Squeeze::Fast).unwrap();
        assert_ne!(a, b, "two backups of one second must not share a name");
        assert_eq!(fs::metadata(&a).unwrap().permissions().mode() & 0o777, 0o600);
        // the archive is what restore accepts, the fast one too
        check_archive(&a).unwrap();
        check_archive(&b).unwrap();
        // a failed tar leaves no file
        let before = fs::read_dir(&dir).unwrap().count();
        assert!(pack(&root, &dir, "mikan", &["no-such-file".into()], Squeeze::Normal).is_err());
        assert_eq!(fs::read_dir(&dir).unwrap().count(), before, "a broken archive stayed");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn every_archive_that_is_kept_needs_its_own_room() {
        let root = tmpdir("room");
        file(&root, "data/panel/mikan.db", "0123456789");
        file(&root, "backups/mikan-20260101-000000.tar.gz", "what is there has its room already");
        assert_eq!([1, 2].map(|archives| room_for(&root, false, archives) - MARGIN), [10, 20]);
        fs::remove_dir_all(&root).unwrap();
    }

    // The node's talk with the updater is no part of a backup: the pre-update backup is made
    // while its status says "running", and a restore must not bring that back.
    #[test]
    fn a_backup_leaves_out_what_the_nodes_updater_and_panel_say() {
        let root = tmpdir("node-update");
        file(&root, ".env", "MIKAN_MODE=node\n");
        file(&root, "data/node/state.json", "{}");
        file(&root, "data/node/update/status.json", r#"{"state":"running"}"#);
        file(&root, "data/node/update/request", r#"{"version":"0.5.0.2"}"#);
        let dir = backups_dir(&root).unwrap();
        let a = pack(&root, &dir, "mikan", &[".env".into(), "data/node".into()], Squeeze::Normal).unwrap();
        let listing = Command::new("tar").arg("-tzf").arg(&a).output().unwrap();
        let names = String::from_utf8_lossy(&listing.stdout);
        assert!(names.contains("data/node/state.json"), "{names}");
        assert!(!names.contains("update"), "{names}");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn automatic_backups_are_rotated_and_the_admins_stay() {
        let dir = tmpdir("prune");
        for n in 1..=8 {
            fs::write(dir.join(format!("pre-update-2026100{n}-000000.tar.gz")), "x").unwrap();
        }
        fs::write(dir.join("mikan-20260101-000000.tar.gz"), "mine").unwrap();
        fs::write(dir.join("pre-restore-20260101-000000.tar.gz"), "snap").unwrap();
        // the original SQLite of the move to PostgreSQL, older than every retry after it
        fs::write(dir.join("pre-postgres-20260101-000000.tar.gz"), "sqlite").unwrap();
        prune(&dir, PRE_UPDATE);
        prune(&dir, "mikan");
        let mut left: Vec<String> = fs::read_dir(&dir).unwrap().map(|e| e.unwrap().file_name().into_string().unwrap()).collect();
        left.sort();
        assert_eq!(left.iter().filter(|n| n.starts_with("pre-update-")).count(), 5);
        assert!(left.contains(&"pre-update-20261008-000000.tar.gz".to_string()), "the newest stays");
        assert!(!left.contains(&"pre-update-20261001-000000.tar.gz".to_string()), "the oldest goes");
        for kept in ["mikan-20260101-000000.tar.gz", "pre-restore-20260101-000000.tar.gz", "pre-postgres-20260101-000000.tar.gz"] {
            assert!(left.contains(&kept.to_string()), "{kept}");
        }
        for n in 2..=5 {
            fs::write(dir.join(format!("pre-postgres-2026010{n}-000000.tar.gz")), "x").unwrap();
        }
        prune(&dir, PRE_POSTGRES);
        assert_eq!(
            fs::read_dir(&dir).unwrap().flatten().filter(|e| e.file_name().to_string_lossy().starts_with("pre-postgres-")).count(),
            3
        );
        assert!(dir.join("pre-postgres-20260105-000000.tar.gz").exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    // Two archives in one second are <stamp> and <stamp>-1, and the second is the newer:
    // the rotation goes by when they were made, not by how their names sort ("-1" before
    // ".tar.gz", "-10" before "-9"). A file renamed by hand is not the rotation's.
    #[test]
    fn the_rotation_goes_by_when_archives_were_made() {
        let after = ["20261006-000000", "20261007-000000", "20261008-000000", "20261009-000000"];
        for (older, newer) in [("20261005-000000", "20261005-000000-1"), ("20261005-000000-9", "20261005-000000-10")] {
            let dir = tmpdir("prune-order");
            for stamp in after.iter().chain([&older, &newer]) {
                fs::write(dir.join(format!("pre-update-{stamp}.tar.gz")), "x").unwrap();
            }
            fs::write(dir.join("pre-update-before-the-move.tar.gz"), "mine").unwrap();
            prune(&dir, PRE_UPDATE);
            assert!(!dir.join(format!("pre-update-{older}.tar.gz")).exists(), "{older} is the oldest");
            assert!(dir.join(format!("pre-update-{newer}.tar.gz")).exists(), "{newer} stays");
            assert!(after.iter().all(|s| dir.join(format!("pre-update-{s}.tar.gz")).exists()));
            assert!(dir.join("pre-update-before-the-move.tar.gz").exists());
            fs::remove_dir_all(&dir).unwrap();
        }
    }
}
