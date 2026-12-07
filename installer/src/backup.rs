//! Backups and restore. A backup is a tar.gz of what mikan keeps in /opt/mikan: config.json
//! and secrets/ (.env on a server set up before them), compose.yaml, a consistent copy of the panel's database, its certificates and the node's
//! data. It holds every secret of the server, so it is born private: the directory is 0700
//! and the archive is created 0600 before tar writes a byte into it.
//!
//! A restore does not trust the archive (it may be somebody else's file): the names and
//! types are checked, it is unpacked into a directory of its own, and only then, with the
//! containers stopped and the current data in a snapshot, does it replace anything.

use std::fs::{self, File, OpenOptions};
use std::io::ErrorKind;
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail};

use crate::clock::Utc;
use crate::config::{self, Config};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::panelfs::{self, Dir};
use crate::scratch::Scratch;
use crate::{DIR, docker, setup, signals, system};

/// The kinds of archive mikan makes on its own; the admin's are "mikan".
pub const PRE_UPDATE: &str = "pre-update";
/// An update that moves SQLite to PostgreSQL: the archives with the original SQLite. A
/// failed move leaves the settings on PostgreSQL, so its retries are "pre-update" and can never
/// rotate these away.
pub const PRE_POSTGRES: &str = "pre-postgres";
const PRE_RESTORE: &str = "pre-restore";

/// How many archives of a kind are kept; the admin's own are never removed.
fn keep(kind: &str) -> Option<usize> {
    match kind {
        PRE_UPDATE => Some(5),
        PRE_POSTGRES | PRE_RESTORE => Some(3),
        _ => None,
    }
}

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

/// Room left for a dump and an archive beyond the estimate, which is generous anyway.
const MARGIN: u64 = 256 << 20;

/// A full disk half way through a dump or an archive is found out before it starts: the
/// data as they are plus the database's volume (a dump is smaller than its tables and
/// indexes) must fit with a margin.
fn ensure_room(root: &Path, postgres: bool) -> Result<()> {
    let Some(free) = system::disk_free_bytes(root) else { return Ok(()) };
    let db = if postgres { docker::volume_mountpoint(docker::PG_VOLUME).map_or(0, |p| system::tree_bytes(&p)) } else { 0 };
    let need = system::tree_bytes(&root.join("data")) + db + MARGIN;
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

/// What a restore may put back, below /opt/mikan: the settings, and the data of the panel
/// and the node. Anything else in an archive is not a mikan backup.
const TOP: [&str; 4] = [config::FILE, config::SECRETS, config::LEGACY, "compose.yaml"];

/// The backups' directory, private.
fn backups_dir(root: &Path) -> Result<PathBuf> {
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
enum Squeeze {
    Normal,
    Fast,
}

/// What tar leaves out of every archive. What the node's panel and the updater say to each
/// other (data/node/update) is of the moment: a restore must not bring back an old request,
/// or a status that says an update runs. The panel's own directory is not a member at all.
/// A secret's write cut short leaves its temporary file in secrets/, which is no secret: each
/// goes by its own name, as a pattern matches below any directory in GNU's tar and BusyBox's
/// alike, and only GNU's takes --anchored.
fn excludes(root: &Path) -> Vec<String> {
    let mut out = vec!["--exclude=data/node/update".to_owned()];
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
fn pack(root: &Path, dir: &Path, kind: &str, members: &[String], squeeze: Squeeze) -> Result<PathBuf> {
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
    let piped = tar.stdout.take().expect("tar's stdout is piped");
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

fn exists(root: &Path, rel: &str) -> bool {
    fs::symlink_metadata(root.join(rel)).is_ok()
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
    if exists(root, "data/node") {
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

/// Whether f, a name in secrets/, is what a secret's write cut short left there.
fn secret_leftover(f: &str) -> bool {
    config::SECRET_KEYS.iter().any(|s| config::leftover_of(f, s.file))
}

/// Whether an archive path is one a restore takes: relative, without "..", and one of the
/// settings files, a secret's file in secrets/ (or the leftover of its write, which the
/// archives made before it was left out hold), or inside the panel's or the node's data.
fn allowed_name(name: &str) -> bool {
    let n = name.strip_prefix("./").unwrap_or(name).trim_end_matches('/');
    if n.is_empty() || n.split('/').any(|c| c.is_empty() || c == ".." || c == ".") {
        return false;
    }
    TOP.contains(&n)
        || ["data", "data/panel", "data/node", "addons", "addons/state.json"].contains(&n)
        || n.starts_with("data/panel/")
        || n.starts_with("data/node/")
        || n.strip_prefix(config::SECRETS)
            .and_then(|f| f.strip_prefix('/'))
            .is_some_and(|f| config::SECRET_KEYS.iter().any(|s| s.file == f) || secret_leftover(f))
}

/// Judges the two listings of an archive (`tar -tzf`, names; `tar -tvzf`, with types).
/// Only plain files and directories pass: a link could lead the unpacking out of the
/// directory it is meant for, a device or a FIFO has no place in a backup.
fn check_listing(names: &str, verbose: &str) -> Result<()> {
    let names: Vec<&str> = names.lines().collect();
    if names.is_empty() {
        bail!("the archive is empty");
    }
    // A name with a line break would make the two listings disagree.
    if names.len() != verbose.lines().count() {
        bail!("the archive has file names with line breaks");
    }
    if let Some(l) = verbose.lines().find(|l| !matches!(l.chars().next(), Some('-' | 'd'))) {
        bail!("the archive has an entry that is not a plain file or directory: {}", l.trim());
    }
    if let Some(n) = names.iter().find(|n| !allowed_name(n)) {
        bail!("the archive has a path a mikan backup does not: {n}");
    }
    Ok(())
}

fn check_archive(file: &Path) -> Result<()> {
    let list = |flags: &str| -> Result<String> {
        let out = Command::new("tar").arg(flags).arg(file).stdin(Stdio::null()).output().context("run tar")?;
        if !out.status.success() {
            bail!("{} is not a readable tar.gz archive: {}", file.display(), String::from_utf8_lossy(&out.stderr).trim());
        }
        Ok(String::from_utf8_lossy(&out.stdout).into_owned())
    };
    check_listing(&list("-tzf")?, &list("-tvzf")?)
}

/// Where an archive is unpacked: a directory of its own below /opt/mikan, removed when done.
fn new_stage(root: &Path) -> Result<Scratch> {
    Scratch::new(root, ".restore")
}

fn extract(file: &Path, into: &Path) -> Result<()> {
    let out = Command::new("tar")
        .args(["-xzf"])
        .arg(file)
        .arg("-C")
        .arg(into)
        .args(["--no-same-owner", "--no-same-permissions"])
        .stdin(Stdio::null())
        .output()
        .context("run tar")?;
    if !out.status.success() {
        bail!("tar could not unpack {}: {}", file.display(), String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(())
}

/// What was unpacked is plain files and directories, none with a setuid bit: checked
/// again on the disk, whatever the listing said.
fn verify_tree(dir: &Path, depth: usize) -> Result<()> {
    if depth > 32 {
        bail!("the archive is nested too deep");
    }
    for entry in fs::read_dir(dir)? {
        let entry = entry?;
        let meta = fs::symlink_metadata(entry.path())?;
        if meta.permissions().mode() & 0o7000 != 0 {
            bail!("{} has a setuid, setgid or sticky bit", entry.path().display());
        }
        if meta.is_dir() {
            verify_tree(&entry.path(), depth + 1)?;
        } else if !meta.is_file() {
            bail!("{} is not a plain file", entry.path().display());
        }
    }
    Ok(())
}

/// The leftovers of secrets' writes an older archive brought along do not go back.
fn drop_leftovers(stage: &Path) -> Result<()> {
    let Ok(dir) = fs::read_dir(stage.join(config::SECRETS)) else { return Ok(()) };
    for entry in dir.flatten() {
        if entry.file_name().to_str().is_some_and(secret_leftover) {
            fs::remove_file(entry.path()).with_context(|| format!("remove {}", entry.path().display()))?;
        }
    }
    Ok(())
}

/// What an unpacked archive puts back: (where it is, where it goes below /opt/mikan).
fn plan(stage: &Path) -> Result<Vec<(PathBuf, &'static str)>> {
    let items = plan_items(stage);
    if !items.iter().any(|(_, r)| *r == config::FILE || *r == config::LEGACY) {
        bail!("the archive has no settings (config.json or .env): it is not a mikan backup");
    }
    Ok(items)
}

/// What an archive without settings puts back: the panel's PostgreSQL dump alone, as the panel
/// sends it to Telegram. The server's settings, certificates, adapters and node data stay
/// as they are.
fn plan_database(stage: &Path) -> Result<Vec<(PathBuf, &'static str)>> {
    let items: Vec<_> = plan_items(stage).into_iter().filter(|(_, r)| *r == RESTORE_DUMP).collect();
    if items.is_empty() {
        bail!("the archive has neither settings nor the panel's PostgreSQL dump: it is not a mikan backup");
    }
    Ok(items)
}

fn plan_items(stage: &Path) -> Vec<(PathBuf, &'static str)> {
    let mut items = Vec::new();
    for rel in [
        config::FILE,
        config::SECRETS,
        config::LEGACY,
        "compose.yaml",
        "data/panel/tls",
        "data/node",
        "addons/state.json",
        "data/panel/addons",
    ] {
        if fs::symlink_metadata(stage.join(rel)).is_ok() {
            items.push((stage.join(rel), rel));
        }
    }
    // The panel's database comes as the consistent copy a backup makes, or as the file a
    // snapshot took with the panel stopped.
    for db in [DUMP, SQLITE_COPY, SQLITE] {
        if fs::symlink_metadata(stage.join(db)).is_ok() {
            items.push((stage.join(db), if db == DUMP { RESTORE_DUMP } else { SQLITE }));
            if db == SQLITE && stage.join(SQLITE_WAL).is_file() {
                // Raw stopped snapshots can still contain committed transactions in
                // WAL (a forced shutdown). VACUUM backup.db has no accompanying WAL.
                items.push((stage.join(SQLITE_WAL), SQLITE_WAL));
            }
            break;
        }
    }
    items
}

/// The settings an unpacked archive brings back: the ones this installer knows, each as
/// set() takes it. The archive may be somebody else's file, and nothing else in it goes
/// into .env, config.json or compose.yaml.
fn archived_settings(stage: &Path) -> Result<Config> {
    let read = Config::load(stage).context("the archive's settings")?;
    let mut archived = Config::new(stage);
    for key in config::KEYS {
        if let Some(v) = read.get(key) {
            archived.set(key, v)?;
        }
    }
    Ok(archived)
}

/// Fits what a panel's archive puts back to this server: its database credentials and
/// image stay (POSTGRES_PASSWORD on an existing volume does not change the role's
/// password, and an image runs the database it was made for). A server that went back to
/// SQLite (an update that could not move it) keeps its compose file and takes only an
/// SQLite database: a PostgreSQL dump needs the move first.
fn fit_to_panel(items: &mut Vec<(PathBuf, &'static str)>, archived: &mut Config, current: &Config) -> Result<()> {
    for key in ["MIKAN_DATABASE_URL", "MIKAN_POSTGRES_PASSWORD", "MIKAN_IMAGE", "MIKAN_VERSION"] {
        match current.get(key) {
            Some(v) => archived.set(key, v)?,
            None => archived.remove(key),
        }
    }
    if current.get("MIKAN_DATABASE_URL").is_none() {
        items.retain(|(_, r)| *r != "compose.yaml");
        if items.iter().any(|(_, r)| *r == RESTORE_DUMP) {
            bail!("this server still runs SQLite and the backup holds a PostgreSQL database: run mikan update first, then restore");
        }
    }
    if !items.iter().any(|(_, r)| [SQLITE, RESTORE_DUMP].contains(r)) {
        bail!("the panel backup has no database");
    }
    // A backup of 0.4 holds SQLite alone: only a panel that still moves it can take it.
    let version = current.get("MIKAN_VERSION").unwrap_or_default();
    if current.get("MIKAN_DATABASE_URL").is_some()
        && !items.iter().any(|(_, r)| *r == RESTORE_DUMP)
        && !crate::release::moves_sqlite(version)
    {
        bail!(
            "this backup is of mikan 0.4 (SQLite), and mikan {version} no longer moves SQLite to PostgreSQL: restore it on a server of mikan {}",
            crate::release::LAST_SQLITE_MOVE
        );
    }
    Ok(())
}

/// Fits what a node's archive puts back to this server: the image stays the one this
/// server runs. The archive may be somebody else's file, and its MIKAN_IMAGE would run
/// whatever image it names, outside the signed releases.
fn fit_to_node(archived: &mut Config, current: &Config) -> Result<()> {
    for key in ["MIKAN_IMAGE", "MIKAN_VERSION"] {
        match current.get(key) {
            Some(v) => archived.set(key, v)?,
            None => archived.remove(key),
        }
    }
    Ok(())
}

/// How a swap that failed left the data.
#[derive(Debug)]
enum SwapFailed {
    /// Everything that moved went back: the server is what it was.
    Undone(anyhow::Error),
    /// Not everything went back: what did not is still aside, in a directory that stays, and
    /// the error names it.
    Stranded(anyhow::Error),
}

/// Moves the items in, each current one aside first; when one step fails, everything that
/// moved goes back. The directory aside is removed only when nothing of the current data
/// is left in it.
fn swap(root: &Path, items: &[(PathBuf, &str)]) -> Result<(), SwapFailed> {
    let aside = root.join(format!(".restore-old-{}", std::process::id()));
    let _ = fs::remove_dir_all(&aside);
    fs::DirBuilder::new().mode(0o700).create(&aside).map_err(|e| SwapFailed::Undone(e.into()))?;
    let (mut parked, mut placed) = (Vec::new(), Vec::new());
    let Err(e) = move_in(root, &aside, items, &mut parked, &mut placed) else {
        let _ = fs::remove_dir_all(&aside);
        return Ok(());
    };
    let failed = put_back(&placed, &parked);
    if failed.is_empty() {
        // Empty again: remove_dir takes nothing with it.
        let _ = fs::remove_dir(&aside);
        return Err(SwapFailed::Undone(e));
    }
    Err(SwapFailed::Stranded(e.context(format!("not everything went back ({}): it is in {}", failed.join("; "), aside.display()))))
}

/// The moves of swap: each current item to aside (into parked, with where it was), then the
/// new one in its place (into placed).
fn move_in(
    root: &Path,
    aside: &Path,
    items: &[(PathBuf, &str)],
    parked: &mut Vec<(PathBuf, PathBuf)>,
    placed: &mut Vec<PathBuf>,
) -> Result<()> {
    let mut away = |rel: &str| -> Result<()> {
        let to = root.join(rel);
        if fs::symlink_metadata(&to).is_ok() {
            let spot = aside.join(rel.replace('/', "__"));
            fs::rename(&to, &spot).with_context(|| format!("move {} aside", to.display()))?;
            parked.push((to, spot));
        }
        Ok(())
    };
    for (from, rel) in items {
        away(rel)?;
        if *rel == SQLITE {
            // The journal of the old database does not belong to the new one.
            away(SQLITE_WAL)?;
            away(SQLITE_SHM)?;
        }
        let to = root.join(rel);
        if let Some(parent) = to.parent() {
            fs::create_dir_all(parent)?;
        }
        fs::rename(from, &to).with_context(|| format!("put {} in place", to.display()))?;
        placed.push(to);
    }
    Ok(())
}

/// Takes out what a failed swap placed and moves the parked items back, last first; what
/// could not be done.
fn put_back(placed: &[PathBuf], parked: &[(PathBuf, PathBuf)]) -> Vec<String> {
    let mut failed = Vec::new();
    for p in placed.iter().rev() {
        let removed = if fs::symlink_metadata(p).is_ok_and(|m| m.is_dir()) { fs::remove_dir_all(p) } else { fs::remove_file(p) };
        // Gone already: a later item took it aside with its directory.
        if let Err(e) = removed
            && e.kind() != ErrorKind::NotFound
        {
            failed.push(format!("remove {}: {e}", p.display()));
        }
    }
    for (orig, spot) in parked.iter().rev() {
        if let Err(e) = fs::rename(spot, orig) {
            failed.push(format!("move {} back: {e}", orig.display()));
        }
    }
    failed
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

/// data/panel and data/node are directories, not links the panel put there: the swap
/// below renames paths inside them, and with the containers stopped this cannot change
/// between this look and the swap.
fn real_data_dirs(root: &Path) -> Result<()> {
    for part in ["data/panel", "data/node"] {
        Dir::open(root, part, false)?;
    }
    Ok(())
}

/// Replaces the data with a backup's. The archive is checked first and unpacked aside; the
/// current data go to a pre-restore archive before anything changes, and a restore that
/// fails half way puts them back. no_db_snapshot leaves the current PostgreSQL data out of
/// that archive: a database too broken to dump can still be replaced.
pub fn restore(file: &Path, no_db_snapshot: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let install = Install::load()?;
    let root = Path::new(DIR);
    let postgres = !install.node && install.config.get("MIKAN_DATABASE_URL").is_some();
    if !file.is_file() {
        bail!("no file {}", file.display());
    }
    if !install.node && Dir::open(root, "data/panel", false)?.is_none() {
        bail!("{} is missing", root.join("data/panel").display());
    }
    say("Checking the archive");
    check_archive(file)?;
    let stage = new_stage(root)?;
    extract(file, &stage.0)?;
    verify_tree(&stage.0, 0)?;
    drop_leftovers(&stage.0)?;
    let items = if config::installed(&stage.0) {
        let mut items = plan(&stage.0)?;
        let mut archived = archived_settings(&stage.0)?;
        if (archived.get("MIKAN_MODE") == Some("node")) != install.node {
            bail!(
                "the backup is a {}'s, this server is a {}",
                if install.node { "panel" } else { "node" },
                if install.node { "node" } else { "panel" }
            );
        }
        if install.node {
            fit_to_node(&mut archived, &install.config)?;
        } else {
            fit_to_panel(&mut items, &mut archived, &install.config)?;
        }
        // Whatever form the archive keeps them in, they go back in both: the secrets as files
        // for the current compose.yaml, and .env for the moment between the swap and the start
        // (an SQLite server's older compose.yaml reads only it); .env goes once mikan runs.
        archived.save()?;
        archived.write_legacy()?;
        let keep_compose = items.iter().any(|(_, r)| *r == "compose.yaml");
        let mut items = plan(&stage.0)?;
        if !keep_compose {
            items.retain(|(_, r)| *r != "compose.yaml");
        }
        items
    } else {
        if !postgres {
            bail!(
                "the archive holds only a panel's PostgreSQL database; this server is a node or still runs SQLite (run mikan update first)"
            );
        }
        let items = plan_database(&stage.0)?;
        say("The archive holds only the panel's database: the settings, certificates, adapters and node data stay as they are");
        items
    };

    let _critical = signals::critical();
    say("Stopping mikan");
    crate::addon::down();
    docker::compose_run(&["stop"])?;
    let again = |say: &mut dyn FnMut(&str)| {
        if let Err(e) = docker::compose_run(&["up", "-d"]) {
            say(&format!("mikan did not start again: {e:#}"));
        }
        if !install.node
            && let Err(e) = crate::addon::resume(say)
        {
            say(&format!("Payment adapters did not start again: {e:#}"));
        }
    };
    // With the containers down nothing can swap a directory for a link any more: this is
    // the look that counts (the one before it only fails early).
    if let Err(e) = real_data_dirs(root) {
        again(say);
        return Err(e);
    }
    let dump = !(postgres && no_db_snapshot);
    if !dump {
        say("--no-db-snapshot: the current PostgreSQL data are NOT saved, only the files; if this restore fails, they are lost");
    }
    let snap = match archive_stopped(root, PRE_RESTORE, dump) {
        Ok(s) => s,
        Err(e) => {
            again(say);
            let hint = if dump && postgres {
                format!(
                    ". If PostgreSQL itself is broken and its current data are not needed, save only the files first: mikan restore --no-db-snapshot {}",
                    file.display()
                )
            } else {
                String::new()
            };
            return Err(e.context(format!("the current data could not be saved first, so nothing was replaced{hint}")));
        }
    };
    say(&format!("The current data are saved in {}", snap.display()));
    match swap(root, &items) {
        Ok(()) => {}
        Err(SwapFailed::Undone(e)) => {
            again(say);
            return Err(e.context("the data were not replaced"));
        }
        // Part old, part new: mikan does not start on that.
        Err(SwapFailed::Stranded(e)) => {
            return Err(e.context(format!(
                "the data are half replaced and mikan stays stopped: put the current ones back with mikan restore {}",
                snap.display()
            )));
        }
    }
    let started = (|| -> Result<()> {
        if postgres {
            // The backup may carry the compose file of an older mikan: it gets the current one.
            docker::ensure_compose(root, &Config::load(root)?)?;
            panelfs::layout(root, true)?;
            docker::postgres_ready()?;
            let source = if items.iter().any(|(_, r)| *r == RESTORE_DUMP) { RESTORE_DUMP } else { SQLITE };
            docker::database(&["restore", &format!("/{source}")])?;
        } else if install.node {
            docker::ensure_compose(root, &Config::load(root)?)?;
            panelfs::layout(root, false)?;
        } else {
            // Back on SQLite with the compose file it went back to, which may mount all of
            // data/: it is not sealed, and the panel reads its database itself on start.
            panelfs::own_dirs(root, true)?;
        }
        docker::compose_run(&["up", "-d"])?;
        setup::wait_ready(Install::load()?.node_port(), Duration::from_secs(90))
    })();
    // A full copy of the database with its secrets: the archive keeps it, data/panel not.
    if items.iter().any(|(_, r)| *r == RESTORE_DUMP)
        && let Some(panel) = Dir::open(root, "data/panel", false).ok().flatten()
        && let Err(e) = panel.discard(panel_name(RESTORE_DUMP))
    {
        say(&format!("Remove {} by hand: {e:#}", root.join(RESTORE_DUMP).display()));
    }
    if let Err(e) = started {
        let _ = docker::compose_run(&["stop", "panel"]);
        return Err(e.context(format!(
            "the backup is in place but mikan does not start; the data before it are in {}: mikan restore {}",
            snap.display(),
            snap.display()
        )));
    }
    // The containers run on config.json and secrets/: .env, put back for the swap, goes.
    // An SQLite server keeps it, as its compose.yaml reads it.
    if (postgres || install.node)
        && let Err(e) = Config::load(root).and_then(|mut c| c.retire_legacy())
    {
        say(&format!("Remove {} by hand: {e:#}", root.join(config::LEGACY).display()));
    }
    if !install.node {
        crate::addon::resume(say)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::symlink;

    fn tmpdir(name: &str) -> PathBuf {
        let d = std::env::temp_dir().join(format!("backup-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&d);
        fs::create_dir_all(&d).unwrap();
        d
    }

    fn file(root: &Path, rel: &str, text: &str) {
        let p = root.join(rel);
        fs::create_dir_all(p.parent().unwrap()).unwrap();
        fs::write(p, text).unwrap();
    }

    // The secrets of the server are in the archive: nobody but root may see the file
    // while tar writes it, and the directory keeps the names private too.
    #[test]
    fn a_database_backup_puts_back_the_database_alone() {
        let d = tmpdir("plan-db");
        assert!(plan_database(&d).is_err(), "nothing in it");
        file(&d, "data/panel/backup.dump", "PGDMP");
        let items = plan_database(&d).unwrap();
        assert_eq!(items.iter().map(|(_, r)| *r).collect::<Vec<_>>(), ["data/panel/restore.dump"]);
        assert!(plan(&d).is_err(), "a database alone is not a full backup");
        // Whatever else came along is not taken without the full restore.
        file(&d, "data/node/state.json", "{}");
        file(&d, "data/panel/tls/panel.key", "k");
        assert_eq!(plan_database(&d).unwrap().len(), 1);
        // A SQLite copy alone is not what the panel sends.
        let e = tmpdir("plan-db-sqlite");
        file(&e, "data/panel/backup.db", "db");
        assert!(plan_database(&e).is_err());
        fs::remove_dir_all(&d).unwrap();
        fs::remove_dir_all(&e).unwrap();
    }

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

    // An archive may be somebody else's file. A line break in a value of its config.json
    // (or of a secret's file) would put a MIKAN_IMAGE of its own into .env after the one the
    // restore pinned, and the last one wins: such an archive is refused. Of the rest only the
    // settings this installer knows come back.
    #[test]
    fn an_archive_brings_back_known_plain_settings_only() {
        let d = tmpdir("hostile-settings");
        file(&d, config::FILE, r#"{"MIKAN_MODE":"node","NODE_API_PORT":"25305","ZZZ":"x\nMIKAN_IMAGE=docker.io/evil/img"}"#);
        let e = format!("{:#}", archived_settings(&d).err().unwrap());
        assert!(e.contains("the archive's settings") && e.contains("ZZZ"), "{e}");
        file(&d, config::FILE, r#"{"MIKAN_MODE":"node","NODE_API_PORT":"25305"}"#);
        file(&d, "secrets/node_join", "mk1.abcdef\nMIKAN_IMAGE=docker.io/evil/img\n");
        assert!(archived_settings(&d).is_err(), "a line break in a secret's file");
        file(&d, "secrets/node_join", "mk1.abcdef\n");
        file(&d, config::FILE, r#"{"MIKAN_MODE":"node","NODE_API_PORT":"25305","MIKAN_IMAGE":"evil.example/x","ZZZ":"x"}"#);
        let mut archived = archived_settings(&d).unwrap();
        assert_eq!(archived.get("ZZZ"), None, "a key nobody reads stays out");
        assert_eq!((archived.get("NODE_API_PORT"), archived.get("MIKAN_NODE_JOIN")), (Some("25305"), Some("mk1.abcdef")));
        let current = Config::from_env_text("x", "MIKAN_MODE=node\nMIKAN_IMAGE=ghcr.io/miroshka000/mikan@sha256:aa\n").unwrap();
        fit_to_node(&mut archived, &current).unwrap();
        archived.save().unwrap();
        archived.write_legacy().unwrap();
        let env = fs::read_to_string(d.join(config::LEGACY)).unwrap();
        assert_eq!(env.matches("MIKAN_IMAGE=").count(), 1, "{env}");
        assert!(env.contains("MIKAN_IMAGE=ghcr.io/miroshka000/mikan@sha256:aa\n") && !env.contains("ZZZ"), "{env}");
        fs::remove_dir_all(&d).unwrap();
    }

    // A node's archive keeps this server's image: one it names would run outside the
    // signed releases.
    #[test]
    fn a_node_archive_keeps_the_image() {
        let mut archived =
            Config::from_env_text("x", "MIKAN_MODE=node\nMIKAN_IMAGE=evil.example/x\nMIKAN_VERSION=9.9.9\nNODE_PORT=1\n").unwrap();
        let current =
            Config::from_env_text("x", "MIKAN_MODE=node\nMIKAN_IMAGE=ghcr.io/miroshka000/mikan@sha256:aa\nMIKAN_VERSION=0.5.0.5\n")
                .unwrap();
        fit_to_node(&mut archived, &current).unwrap();
        assert_eq!(archived.get("MIKAN_IMAGE"), current.get("MIKAN_IMAGE"));
        assert_eq!(archived.get("MIKAN_VERSION"), current.get("MIKAN_VERSION"));
        assert_eq!(archived.get("NODE_PORT"), Some("1"), "the settings are the archive's");
    }

    // A panel's archive keeps this server's database credentials and image; a server back
    // on SQLite keeps its compose file and refuses a PostgreSQL dump.
    #[test]
    fn an_archive_is_fitted_to_the_server_it_is_restored_on() {
        let d = tmpdir("fit");
        file(
            &d,
            ".env",
            "MIKAN_DATABASE_URL=postgresql://mikan:old@localhost/mikan?host=/run/postgresql\nMIKAN_POSTGRES_PASSWORD=old\nMIKAN_IMAGE=archived\nPANEL_PORT=1\n",
        );
        file(&d, "compose.yaml", "archived compose");
        file(&d, "data/panel/backup.dump", "pgdump");
        let current = Config::from_env_text(
            "x",
            "MIKAN_IMAGE=live\nMIKAN_VERSION=0.5.0.1\nMIKAN_POSTGRES_PASSWORD=live\nMIKAN_DATABASE_URL=postgresql://mikan:live@localhost/mikan?host=/run/postgresql\n",
        ).unwrap();
        let mut items = plan(&d).unwrap();
        let mut archived = Config::load(&d).unwrap();
        fit_to_panel(&mut items, &mut archived, &current).unwrap();
        for key in ["MIKAN_IMAGE", "MIKAN_VERSION", "MIKAN_POSTGRES_PASSWORD", "MIKAN_DATABASE_URL"] {
            assert_eq!(archived.get(key), current.get(key), "{key}");
        }
        assert_eq!(archived.get("PANEL_PORT"), Some("1"), "the settings are the archive's");
        assert!(items.iter().any(|(_, r)| *r == "compose.yaml") && items.iter().any(|(_, r)| *r == RESTORE_DUMP));

        // back on SQLite, with the password of a volume an update initialized
        let sqlite = Config::from_env_text("x", "MIKAN_IMAGE=old\nMIKAN_VERSION=0.4.4\nMIKAN_POSTGRES_PASSWORD=kept\n").unwrap();
        let mut archived = Config::load(&d).unwrap();
        let err = fit_to_panel(&mut plan(&d).unwrap(), &mut archived, &sqlite).unwrap_err();
        assert!(format!("{err}").contains("mikan update first"), "{err}");
        fs::remove_file(d.join("data/panel/backup.dump")).unwrap();
        file(&d, "data/panel/backup.db", "sqlite copy");
        let mut items = plan(&d).unwrap();
        let mut archived = Config::load(&d).unwrap();
        fit_to_panel(&mut items, &mut archived, &sqlite).unwrap();
        assert_eq!((archived.get("MIKAN_DATABASE_URL"), archived.get("MIKAN_POSTGRES_PASSWORD")), (None, Some("kept")));
        assert_eq!(archived.get("MIKAN_IMAGE"), Some("old"));
        assert!(!items.iter().any(|(_, r)| *r == "compose.yaml"), "its own compose file stays");
        assert!(items.iter().any(|(_, r)| *r == SQLITE));
        // the same SQLite backup on a panel of 0.5.0.x moves; on 0.5.1.0 it is refused
        let mut archived = Config::load(&d).unwrap();
        fit_to_panel(&mut plan(&d).unwrap(), &mut archived, &current).unwrap();
        let newer = Config::from_env_text(
            "x",
            "MIKAN_IMAGE=live\nMIKAN_VERSION=0.5.1.0\nMIKAN_POSTGRES_PASSWORD=live\nMIKAN_DATABASE_URL=postgresql://mikan:live@localhost/mikan?host=/run/postgresql\n",
        ).unwrap();
        let mut archived = Config::load(&d).unwrap();
        let err = fit_to_panel(&mut plan(&d).unwrap(), &mut archived, &newer).unwrap_err();
        assert!(format!("{err}").contains(crate::release::LAST_SQLITE_MOVE), "{err}");
        // no database at all
        fs::remove_file(d.join("data/panel/backup.db")).unwrap();
        assert!(fit_to_panel(&mut plan(&d).unwrap(), &mut Config::load(&d).unwrap(), &current).is_err());
        fs::remove_dir_all(&d).unwrap();
    }

    // Without the dump of a server on PostgreSQL, neither a stale dump nor the SQLite of
    // before the move goes in: a restore of the archive must not take them for the data.
    #[test]
    fn a_files_only_snapshot_holds_no_stale_database() {
        let root = tmpdir("no-db");
        server(&root);
        file(&root, ".env", "MIKAN_DATABASE_URL=postgresql://mikan:p@localhost/mikan?host=/run/postgresql\n");
        file(&root, DUMP, "interrupted dump");
        let snap = archive_stopped(&root, PRE_RESTORE, false).unwrap();
        let out = Command::new("tar").arg("-tzf").arg(&snap).output().unwrap();
        let names = String::from_utf8_lossy(&out.stdout);
        assert!(names.lines().any(|n| n == ".env") && names.lines().any(|n| n == "data/panel/tls/stale.key"), "{names}");
        assert!(!names.lines().any(|n| n.starts_with("data/panel/mikan.db") || n == DUMP), "{names}");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn only_mikan_backups_pass_the_listing() {
        let names = ".env\ncompose.yaml\ndata/\ndata/panel/\ndata/panel/backup.db\ndata/panel/tls/\ndata/panel/tls/panel.key\ndata/node/\ndata/node/state.json\n";
        let verbose: String = names
            .lines()
            .map(|n| format!("{} root/root 1 2026-10-01 00:00 {n}\n", if n.ends_with('/') { "drwx------" } else { "-rw-------" }))
            .collect();
        check_listing(names, &verbose).unwrap();
        let with = |n: &str, kind: &str| {
            let names = format!("{names}{n}\n");
            let verbose = format!("{verbose}{kind}rwxrwxrwx root/root 0 2026-10-01 00:00 {n}\n");
            check_listing(&names, &verbose)
        };
        assert!(with("data/panel/ok", "-").is_ok());
        for n in [
            "secrets/",
            "secrets/postgres_password",
            "secrets/database_url",
            "secrets/node_join",
            "secrets/.node_join.4242.1761523200123456789.tmp",
        ] {
            assert!(with(n, if n.ends_with('/') { "d" } else { "-" }).is_ok(), "{n}");
        }
        for (n, why) in [
            ("/etc/passwd", "absolute"),
            ("../etc/passwd", "outside"),
            ("data/../../etc/cron.d/x", "a way out inside"),
            ("etc/passwd", "somewhere else"),
            ("data/unknown/state.json", "unknown data"),
            ("data/panel/../../x", "nested dots"),
            ("evil", "a stranger"),
            ("secrets/evil", "a file no secret is kept in"),
            ("secrets/.evil.1.2.tmp", "the leftover of no secret"),
            ("secrets/postgres_password/x", "below a secret"),
            ("secrets/../etc/passwd", "a way out of secrets"),
            ("secretsx/postgres_password", "a lookalike of secrets"),
        ] {
            assert!(with(n, "-").is_err(), "{why}: {n}");
        }
        for kind in ["l", "h", "c", "b", "p"] {
            assert!(with("data/panel/link", kind).is_err(), "type {kind} passed");
        }
        assert!(check_listing("", "").is_err(), "an empty archive");
        // a name with a line break makes the listings disagree: refused
        assert!(check_listing(".env\ndata/panel/a\n../../etc/x\n", "-rw 1 .env\n-rw 1 data/panel/a\n../../etc/x\n").is_err());
    }

    #[test]
    fn a_hostile_archive_is_refused_before_it_is_unpacked() {
        let d = tmpdir("hostile");
        let src = d.join("src");
        file(&src, ".env", "MIKAN_MODE=panel\n");
        fs::create_dir_all(src.join("data/panel")).unwrap();
        symlink("/etc", src.join("data/panel/tls")).unwrap();
        let tgz = d.join("evil.tar.gz");
        let ok = Command::new("tar").args(["-czf"]).arg(&tgz).arg("-C").arg(&src).args([".env", "data"]).status().unwrap().success();
        assert!(ok);
        let err = check_archive(&tgz).unwrap_err();
        assert!(format!("{err:#}").contains("not a plain file"), "{err:#}");
        // not an archive at all
        file(&d, "plain.tar.gz", "this is not gzip");
        assert!(check_archive(&d.join("plain.tar.gz")).is_err());
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn an_unpacked_tree_is_plain_files_only() {
        let d = tmpdir("tree");
        file(&d, "a/b/c", "x");
        verify_tree(&d, 0).unwrap();
        symlink("/etc/passwd", d.join("a/link")).unwrap();
        assert!(verify_tree(&d, 0).is_err());
        fs::remove_file(d.join("a/link")).unwrap();
        fs::set_permissions(d.join("a/b/c"), fs::Permissions::from_mode(0o4755)).unwrap();
        assert!(verify_tree(&d, 0).is_err(), "setuid");
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn what_a_backup_puts_back() {
        let d = tmpdir("plan");
        assert!(plan(&d).is_err(), "no .env, not a backup");
        file(&d, ".env", "MIKAN_MODE=node\n");
        file(&d, "data/node/state.json", "{}");
        let items = plan(&d).unwrap();
        assert_eq!(items.iter().map(|(_, r)| *r).collect::<Vec<_>>(), [".env", "data/node"]);
        file(&d, "data/panel/backup.db", "db");
        file(&d, "data/panel/tls/panel.key", "k");
        let items = plan(&d).unwrap();
        let to: Vec<&str> = items.iter().map(|(_, r)| *r).collect();
        assert!(to.contains(&"data/panel/mikan.db") && to.contains(&"data/panel/tls"), "{to:?}");
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn postgres_archive_wins_over_preserved_sqlite_and_keeps_addons() {
        let d = tmpdir("postgres-plan");
        file(&d, ".env", "MIKAN_DATABASE_URL=postgresql://x\n");
        file(&d, "data/panel/backup.dump", "pgdump");
        file(&d, "data/panel/mikan.db", "old sqlite");
        file(&d, "addons/state.json", "{}");
        let items = plan(&d).unwrap();
        let to: Vec<&str> = items.iter().map(|(_, r)| *r).collect();
        assert!(to.contains(&"data/panel/restore.dump"));
        assert!(!to.contains(&"data/panel/mikan.db"));
        assert!(to.contains(&"addons/state.json"));
        fs::remove_dir_all(d).unwrap();
    }

    #[test]
    fn raw_sqlite_snapshots_restore_their_committed_wal() {
        let root = tmpdir("wal-swap");
        server(&root);
        let stage = root.join("stage");
        file(&stage, ".env", "RESTORED=1\n");
        file(&stage, "data/panel/mikan.db", "checkpointed pages");
        file(&stage, "data/panel/mikan.db-wal", "committed payment after checkpoint");
        let items = plan(&stage).unwrap();
        assert!(items.iter().any(|(_, to)| *to == "data/panel/mikan.db-wal"));
        swap(&root, &items).unwrap();
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db-wal")).unwrap(), "committed payment after checkpoint");
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db")).unwrap(), "checkpointed pages");
        fs::remove_dir_all(root).unwrap();
    }

    fn server(root: &Path) {
        file(root, ".env", "OLD=1\n");
        file(root, "compose.yaml", "old compose");
        file(root, "data/panel/mikan.db", "old db");
        file(root, "data/panel/mikan.db-wal", "old wal");
        file(root, "data/panel/tls/stale.key", "stale");
        file(root, "data/panel/update/status.json", "{}");
        file(root, "data/node/old", "old node");
    }

    #[test]
    fn the_swap_replaces_what_the_backup_has_and_keeps_the_rest() {
        let root = tmpdir("swap");
        server(&root);
        let stage = root.join("stage");
        file(&stage, ".env", "NEW=1\n");
        file(&stage, "data/panel/backup.db", "new db");
        file(&stage, "data/panel/tls/fresh.key", "fresh");
        file(&stage, "data/node/new", "new node");
        let items = plan(&stage).unwrap();
        swap(&root, &items).unwrap();
        assert_eq!(fs::read_to_string(root.join(".env")).unwrap(), "NEW=1\n");
        assert_eq!(fs::read_to_string(root.join("compose.yaml")).unwrap(), "old compose", "not in the backup: stays");
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db")).unwrap(), "new db");
        assert!(!root.join("data/panel/mikan.db-wal").exists(), "the old database's journal is gone");
        assert!(root.join("data/panel/tls/fresh.key").exists() && !root.join("data/panel/tls/stale.key").exists(), "no stale certificate");
        assert!(root.join("data/node/new").exists() && !root.join("data/node/old").exists());
        assert!(root.join("data/panel/update/status.json").exists(), "what the backup does not hold stays");
        assert!(
            fs::read_dir(&root).unwrap().flatten().all(|e| !e.file_name().to_string_lossy().starts_with(".restore-old")),
            "the parked files are cleaned"
        );
        fs::remove_dir_all(&root).unwrap();
    }

    // The step that fails puts everything back: the server is what it was.
    #[test]
    fn a_swap_that_fails_half_way_puts_the_data_back() {
        let root = tmpdir("rollback");
        server(&root);
        let stage = root.join("stage");
        file(&stage, ".env", "NEW=1\n");
        file(&stage, "data/node/new", "new node");
        let mut items = plan(&stage).unwrap();
        items.push((stage.join("gone"), "data/panel/tls"));
        assert!(matches!(swap(&root, &items), Err(SwapFailed::Undone(_))));
        assert_eq!(fs::read_to_string(root.join(".env")).unwrap(), "OLD=1\n");
        assert_eq!(fs::read_to_string(root.join("data/node/old")).unwrap(), "old node");
        assert!(!root.join("data/node/new").exists());
        assert_eq!(fs::read_to_string(root.join("data/panel/tls/stale.key")).unwrap(), "stale");
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db")).unwrap(), "old db");
        assert!(!aside_of(&root).exists(), "nothing is left aside");
        fs::remove_dir_all(&root).unwrap();
    }

    fn aside_of(root: &Path) -> PathBuf {
        root.join(format!(".restore-old-{}", std::process::id()))
    }

    // A step back that fails leaves the current data aside, never removes them with it, and
    // says where they are.
    #[test]
    fn a_swap_that_cannot_go_back_keeps_what_is_aside() {
        let root = tmpdir("stranded");
        server(&root);
        let stage = root.join("stage");
        file(&stage, "tls/fresh.key", "fresh");
        file(&stage, "panel/backup.db", "new db");
        // data/panel/tls goes in, then data/panel over it, and the third item is not there.
        // Going back, data/panel returns with the new tls in it, so the old tls cannot.
        let items = [(stage.join("tls"), "data/panel/tls"), (stage.join("panel"), "data/panel"), (stage.join("gone"), "data/node")];
        let Err(SwapFailed::Stranded(e)) = swap(&root, &items) else { panic!("the old tls cannot go back") };
        let aside = aside_of(&root);
        assert!(format!("{e:#}").contains(&aside.display().to_string()), "{e:#}");
        assert_eq!(fs::read_to_string(aside.join("data__panel__tls/stale.key")).unwrap(), "stale");
        assert_eq!(fs::read_to_string(root.join("data/node/old")).unwrap(), "old node", "what could go back did");
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db")).unwrap(), "old db");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_snapshot_holds_the_current_data() {
        let root = tmpdir("snapshot");
        server(&root);
        let snap = archive_stopped(&root, PRE_RESTORE, true).unwrap();
        assert!(snap.starts_with(root.join("backups")));
        let out = Command::new("tar").arg("-tzf").arg(&snap).output().unwrap();
        let names = String::from_utf8_lossy(&out.stdout);
        for want in [".env", "compose.yaml", "data/panel/mikan.db", "data/panel/mikan.db-wal", "data/panel/tls/stale.key", "data/node/old"]
        {
            assert!(names.lines().any(|n| n == want), "{want} is not in {names}");
        }
        // a snapshot is a backup restore takes
        check_archive(&snap).unwrap();
        let stage = tmpdir("snapshot-stage");
        extract(&snap, &stage).unwrap();
        assert!(plan(&stage).unwrap().iter().any(|(_, r)| *r == "data/panel/mikan.db"));
        fs::remove_dir_all(&stage).unwrap();
        fs::remove_dir_all(&root).unwrap();
    }
}
