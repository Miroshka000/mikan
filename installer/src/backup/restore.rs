//! A restore: what an unpacked archive puts back, fitted to the server it is restored on, and
//! the swap that moves it in with the current data aside, all of it back when a step fails.

use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::time::Duration;

use anyhow::{Context, Result, bail};

use super::archive::archive_stopped;
use super::check::{check_archive, drop_leftovers, extract, new_stage, verify_tree};
use super::{DUMP, PRE_RESTORE, RESTORE_DUMP, SQLITE, SQLITE_COPY, SQLITE_SHM, SQLITE_WAL, panel_name};
use crate::addon::v3::{self, enable};
use crate::config::{self, ADDON_MASTER_KEY, ADDONS_PORT, ADDONS_SUBNET, ADDONS_V3, Config, EGRESS_PORT, Kind};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::panelfs::{self, Dir};
use crate::transition::stage;
use crate::{DIR, docker, scratch, setup, signals};

/// What an unpacked archive puts back: (where it is, where it goes below /opt/mikan).
pub(super) fn plan(stage: &Path) -> Result<Vec<(PathBuf, &'static str)>> {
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

/// Addons v3 to be switched on with a restore, on a server that runs none.
#[derive(Debug, PartialEq, Eq)]
struct SwitchOn {
    /// They are on here already, as an install leaves them, and nothing goes by what was made for them.
    anew: bool,
    /// The port of the panel's listener where the archive is from: the admin's own processes know it.
    port_hint: Option<u16>,
}

/// Fits the settings of addons v3 a panel's archive puts back to this server. The bridge, the tables
/// and the units there are were made by this server's, so those stay: an archive of before addons v3
/// does not switch them off. A server without them gets them with an archive that has them, by the
/// steps of `mikan addon v3 on`; until then the switch is off. So does one that has them from its install
/// and no addon yet (has_installs): its port is known to nobody, and the archive's is. The key is of the
/// database, so it is the archive's, and this server's only where the archive has none.
fn fit_addons(archived: &mut Config, current: &Config, has_installs: bool) -> Result<Option<SwitchOn>> {
    if archived.get(ADDON_MASTER_KEY).is_none()
        && let Some(key) = current.get(ADDON_MASTER_KEY)
    {
        archived.set(ADDON_MASTER_KEY, key)?;
    }
    let on = v3::enabled(current);
    let differs = [ADDONS_SUBNET, ADDONS_PORT].iter().any(|key| archived.get(key) != current.get(key));
    let anew = on && !has_installs && differs;
    if v3::enabled(archived) && (!on || anew) && current.get("MIKAN_DATABASE_URL").is_some() {
        let port_hint = archived.get(ADDONS_PORT).and_then(|port| port.parse().ok());
        for key in [ADDONS_V3, ADDONS_PORT, EGRESS_PORT] {
            archived.remove(key);
        }
        return Ok(Some(SwitchOn { anew, port_hint }));
    }
    for key in [ADDONS_V3, ADDONS_SUBNET, ADDONS_PORT, EGRESS_PORT] {
        match current.get(key) {
            Some(v) => archived.set(key, v)?,
            None => archived.remove(key),
        }
    }
    Ok(None)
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
/// moved goes back. The directory aside is new each time (one an earlier restore left holds
/// data its error named, and stays), and is removed only when nothing of the current data
/// is left in it.
fn swap(root: &Path, items: &[(PathBuf, &str)]) -> Result<(), SwapFailed> {
    let aside = scratch::make(root, ".restore-old").map_err(SwapFailed::Undone)?;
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

/// data/panel and data/node are directories, not links the panel put there: the swap
/// below renames paths inside them, and with the containers stopped this cannot change
/// between this look and the swap.
fn real_data_dirs(root: &Path) -> Result<()> {
    for part in ["data/panel", "data/node"] {
        Dir::open(root, part, false)?;
    }
    Ok(())
}

/// What a restore whose settings brought the panel's own node back, or took it away, says of
/// it; a node that came back gets its ports in ufw, as an install opens them, and one that went
/// leaves them closed.
fn changed_kind(before: Kind, restored: &Install, say: &mut dyn FnMut(&str)) {
    match (before, restored.kind()) {
        (Kind::PanelAlone, Kind::Panel) => {
            say("The backup is of a panel with its own node: the node runs on this server now.");
            crate::localnode::open_ports(restored, say);
        }
        (Kind::Panel, Kind::PanelAlone) => {
            say(&format!(
                "The backup is of a panel alone: the node of this server is stopped and its container removed. A node here again: {}",
                crate::localnode::COMMAND
            ));
            crate::localnode::close_ports(restored, say);
        }
        _ => {}
    }
}

/// An unpacked archive fitted to this server; keeps its staging directory alive until `swap`.
struct Stage {
    _dir: scratch::Scratch,
    items: Vec<(PathBuf, &'static str)>,
    /// None where addons v3 stay as they are on this server.
    addons: Option<SwitchOn>,
}

/// Checks, unpacks and fits a backup archive to this server, returning the staged items.
fn prepare_archive(root: &Path, file: &Path, install: &Install, postgres: bool, say: &mut dyn FnMut(&str)) -> Result<Stage> {
    say("Checking the archive");
    check_archive(file)?;
    let dir = new_stage(root)?;
    extract(file, &dir.0)?;
    verify_tree(&dir.0, 0)?;
    drop_leftovers(&dir.0)?;
    let mut addons = None;
    let items = if config::installed(&dir.0) {
        let mut items = plan(&dir.0)?;
        let mut archived = archived_settings(&dir.0)?;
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
            // A state that does not read may have some: what runs by the settings here keeps them.
            let has_installs = v3::state::has_installs(root).unwrap_or(true);
            addons = fit_addons(&mut archived, &install.config, has_installs)?;
        }
        // Whatever form the archive keeps them in, they go back in both: the secrets as files
        // for the current compose.yaml, and .env for the moment between the swap and the start
        // (an SQLite server's older compose.yaml reads only it); .env goes once mikan runs.
        archived.save()?;
        archived.write_legacy()?;
        let keep_compose = items.iter().any(|(_, r)| *r == "compose.yaml");
        let mut items = plan(&dir.0)?;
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
        let items = plan_database(&dir.0)?;
        say("The archive holds only the panel's database: the settings, certificates, adapters and node data stay as they are");
        items
    };
    Ok(Stage { _dir: dir, items, addons })
}

/// Brings the previous mikan and payment adapters back up after an early restore failure.
fn again(install: &Install, say: &mut dyn FnMut(&str)) {
    let _back = signals::steadfast();
    if let Err(e) = docker::up(install.kind()) {
        say(&format!("mikan did not start again: {e:#}"));
    }
    if !install.node
        && let Err(e) = crate::addon::resume(say)
    {
        say(&format!("Payment adapters did not start again: {e:#}"));
    }
}

/// Switches addons v3 on for a panel that ran them where its archive is from. The panel is stopped, and
/// starts with them. A server that cannot run them is no reason to go without the panel: it is said,
/// and they are off here.
fn switch_addons_on(config: &mut Config, on: &SwitchOn, say: &mut dyn FnMut(&str)) {
    let cleared = if on.anew { enable::disable(config, say) } else { Ok(()) };
    let Err(e) = cleared.and_then(|()| enable::enable(config, on.port_hint, say)) else {
        say("The backup is of a panel with addons of protocol 3: they are on here now.");
        return;
    };
    say(&format!("The addons of protocol 3 the backup has do not run on this server: {e:#}. Once it can run them: mikan addon v3 on"));
    if let Err(e) = enable::disable(config, say) {
        say(&format!("Not all that was made for them is gone: {e:#}"));
    }
}

/// Applies the swapped backup data, starts mikan and waits for it to become ready.
fn start_restored(root: &Path, stage: &Stage, postgres: bool, node: bool, say: &mut dyn FnMut(&str)) -> Result<Install> {
    // The server as the archive's settings make it: they may bring the panel's own node back,
    // or take it away (MIKAN_LOCAL_NODE).
    let mut restored = Install::load()?;
    let kind = restored.kind();
    if postgres {
        // The backup may carry the compose file of an older mikan: it gets the current one.
        docker::ensure_compose(root, &restored.config)?;
        panelfs::layout(root, kind)?;
        docker::postgres_ready()?;
        let source = if stage.items.iter().any(|(_, r)| *r == RESTORE_DUMP) { RESTORE_DUMP } else { SQLITE };
        docker::database(&["restore", &format!("/{source}")])?;
        if let Some(on) = &stage.addons {
            // The switch goes into config.json, which counts only once .env is gone.
            restored.config.retire_legacy()?;
            switch_addons_on(&mut restored.config, on, say);
        }
    } else if node {
        docker::ensure_compose(root, &restored.config)?;
        panelfs::layout(root, kind)?;
    } else {
        // Back on SQLite with the compose file it went back to, which may mount all of
        // data/: it is not sealed, and the panel reads its database itself on start.
        panelfs::own_dirs(root, kind)?;
    }
    docker::up(kind)?;
    setup::wait_ready(restored.node_port(), Duration::from_secs(90))?;
    Ok(restored)
}

/// Replaces the data with a backup's. The archive is checked first and unpacked aside; the
/// current data go to a pre-restore archive before anything changes, and a restore that
/// fails half way puts them back. no_db_snapshot leaves the current PostgreSQL data out of
/// that archive: a database too broken to dump can still be replaced.
pub fn restore(file: &Path, no_db_snapshot: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let install = Install::load()?;
    stage::refuse(&install.config, "mikan restore")?;
    let root = Path::new(DIR);
    let postgres = !install.node && install.config.get("MIKAN_DATABASE_URL").is_some();
    if !file.is_file() {
        bail!("no file {}", file.display());
    }
    if !install.node && Dir::open(root, "data/panel", false)?.is_none() {
        bail!("{} is missing", root.join("data/panel").display());
    }
    let stage = prepare_archive(root, file, &install, postgres, say)?;

    let _critical = signals::critical();
    say("Stopping mikan");
    crate::addon::down();
    // A stop that fails (Ctrl+C ends the command that runs, signals.rs) may have stopped a
    // part of mikan, and the adapters are down: all of it starts again.
    if let Err(e) = docker::compose_run(&["stop"]) {
        again(&install, say);
        return Err(e.context("mikan could not be stopped, so nothing was replaced"));
    }
    // With the containers down nothing can swap a directory for a link any more: this is
    // the look that counts (the one before it only fails early).
    if let Err(e) = real_data_dirs(root) {
        again(&install, say);
        return Err(e);
    }
    let dump = !(postgres && no_db_snapshot);
    if !dump {
        say("--no-db-snapshot: the current PostgreSQL data are NOT saved, only the files; if this restore fails, they are lost");
    }
    let snap = match archive_stopped(root, PRE_RESTORE, dump) {
        Ok(s) => s,
        Err(e) => {
            again(&install, say);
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
    match swap(root, &stage.items) {
        Ok(()) => {}
        Err(SwapFailed::Undone(e)) => {
            again(&install, say);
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
    let started = start_restored(root, &stage, postgres, install.node, say);
    // A full copy of the database with its secrets: the archive keeps it, data/panel not.
    if stage.items.iter().any(|(_, r)| *r == RESTORE_DUMP)
        && let Some(panel) = Dir::open(root, "data/panel", false).ok().flatten()
        && let Err(e) = panel.discard(panel_name(RESTORE_DUMP))
    {
        say(&format!("Remove {} by hand: {e:#}", root.join(RESTORE_DUMP).display()));
    }
    let restored = match started {
        Ok(restored) => restored,
        Err(e) => {
            let _back = signals::steadfast();
            let _ = docker::compose_run(&["stop", "panel"]);
            return Err(e.context(format!(
                "the backup is in place but mikan does not start; the data before it are in {}: mikan restore {}",
                snap.display(),
                snap.display()
            )));
        }
    };
    changed_kind(install.kind(), &restored, say);
    // The containers run on config.json and secrets/: .env, put back for the swap, goes.
    // An SQLite server keeps it, as its compose.yaml reads it.
    if (postgres || install.node)
        && let Err(e) = Config::load(root).and_then(|mut c| c.retire_legacy())
    {
        say(&format!("Remove {} by hand: {e:#}", root.join(config::LEGACY).display()));
    }
    if !install.node {
        // The archive's state tells what the server it is from can do.
        crate::addon::touch(say);
        crate::addon::resume(say)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::super::archive::{Squeeze, backups_dir, pack};
    use super::*;
    use crate::addon::v3::{alloc, fixture, state};
    use crate::testdir::{file, tmpdir};
    use std::collections::BTreeMap;
    use std::process::Command;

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

    // MIKAN_LOCAL_NODE is the archive's, as every setting it knows: a panel alone comes back
    // alone. A restore that changes what the server runs says so, and the ports of a node that
    // came back or went are opened or closed as the settings let it.
    #[test]
    fn a_panel_alone_comes_back_alone() {
        let d = tmpdir("alone-settings");
        file(&d, config::FILE, r#"{"PANEL_PORT":"443","MIKAN_LOCAL_NODE":"off","MIKAN_UFW":"0"}"#);
        let archived = archived_settings(&d).unwrap();
        assert_eq!(archived.kind(), Kind::PanelAlone);
        let mut said = Vec::new();
        changed_kind(Kind::Panel, &Install { config: archived, node: false }, &mut |l| said.push(l.to_owned()));
        assert!(
            said.len() == 2
                && said[0].contains("a panel alone")
                && said[0].ends_with(crate::localnode::COMMAND)
                && said[1].starts_with("ufw is left alone")
                && said[1].contains("443, 8443"),
            "{said:?}"
        );
        let with_node = Install { config: Config::from_env_text("x", "PANEL_PORT=2053\nMIKAN_UFW=0\n").unwrap(), node: false };
        said.clear();
        changed_kind(Kind::PanelAlone, &with_node, &mut |l| said.push(l.to_owned()));
        assert!(
            said.len() == 2 && said[0].contains("the node runs on this server now") && said[1].starts_with("ufw is left alone"),
            "{said:?}"
        );
        said.clear();
        changed_kind(Kind::Panel, &with_node, &mut |l| said.push(l.to_owned()));
        assert!(said.is_empty(), "nothing changed, nothing said");
        fs::remove_dir_all(&d).unwrap();
    }

    // The settings of addons v3 come back with an archive, and so does the master key: without it
    // the addons' secrets in the restored database cannot be read. An archive of before them brings
    // none and makes no file of an empty key.
    #[test]
    fn the_settings_and_the_master_key_of_addons_v3_come_back() {
        let d = tmpdir("addons-v3");
        let key = "5a".repeat(32);
        let plain = [
            (config::ADDONS_V3, "on"),
            (config::ADDONS_SUBNET, "172.29.0.0/24"),
            (config::ADDONS_PORT, "41990"),
            (config::EGRESS_PORT, "41991"),
        ];
        file(&d, config::FILE, &serde_json::to_string(&BTreeMap::from(plain)).unwrap());
        file(&d, "secrets/addon_master_key", &key);
        let archived = archived_settings(&d).unwrap();
        archived.save().unwrap();
        let back = Config::load(&d).unwrap();
        for (setting, value) in plain.into_iter().chain([(config::ADDON_MASTER_KEY, key.as_str())]) {
            assert_eq!(back.get(setting), Some(value), "{setting}");
        }
        let before = tmpdir("before-addons-v3");
        file(&before, config::FILE, r#"{"PANEL_PORT":"443"}"#);
        archived_settings(&before).unwrap().save().unwrap();
        assert!(!before.join("secrets/addon_master_key").exists());
        for dir in [&d, &before] {
            fs::remove_dir_all(dir).unwrap();
        }
    }

    fn panel(more: &str) -> Config {
        Config::from_env_text("x", &format!("MIKAN_DATABASE_URL=postgresql://x\n{more}")).unwrap()
    }

    fn addons_of(config: &Config) -> [Option<&str>; 4] {
        [ADDONS_V3, ADDONS_SUBNET, ADDONS_PORT, EGRESS_PORT].map(|key| config.get(key))
    }

    // An archive of before addons v3 switches nothing off, and one with them puts no other bridge under the
    // addons there are; a server without them gets them by the steps of the switch, and not by a setting
    // alone.
    #[test]
    fn the_addons_are_switched_as_this_server_has_them() {
        const HERE: &str = "MIKAN_ADDONS_V3=on\nMIKAN_ADDONS_SUBNET=172.30.0.0/24\nMIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41991\n";
        const THERE: &str = "MIKAN_ADDONS_V3=on\nMIKAN_ADDONS_SUBNET=172.29.0.0/24\nMIKAN_ADDONS_PORT=45000\nMIKAN_EGRESS_PORT=45001\n";
        for archive in ["", THERE, "MIKAN_ADDONS_V3=off\n"] {
            let mut archived = panel(archive);
            assert_eq!(fit_addons(&mut archived, &panel(HERE), true).unwrap(), None);
            assert_eq!(addons_of(&archived), addons_of(&panel(HERE)), "{archive}");
        }
        let mut archived = panel(THERE);
        assert_eq!(fit_addons(&mut archived, &panel(""), false).unwrap(), Some(SwitchOn { anew: false, port_hint: Some(45000) }));
        assert_eq!(addons_of(&archived), [None, Some("172.29.0.0/24"), None, None], "the subnet it had, if it is free here");
        // An install switches them on by itself: the admin's own processes know the port of before all the same.
        let mut archived = panel(THERE);
        assert_eq!(fit_addons(&mut archived, &panel(HERE), false).unwrap(), Some(SwitchOn { anew: true, port_hint: Some(45000) }));
        assert_eq!(addons_of(&archived), [None, Some("172.29.0.0/24"), None, None]);
        for archive in ["", HERE] {
            let mut archived = panel(archive);
            assert_eq!(fit_addons(&mut archived, &panel(HERE), false).unwrap(), None, "nothing is made anew for the same");
            assert_eq!(addons_of(&archived), addons_of(&panel(HERE)), "{archive}");
        }
        // A panel back on SQLite cannot run them.
        let mut archived = panel(THERE);
        assert_eq!(fit_addons(&mut archived, &Config::new("x"), false).unwrap(), None);
        assert_eq!(addons_of(&archived), [None; 4]);
    }

    #[test]
    fn the_master_key_is_the_archives_or_else_this_servers() {
        let (theirs, ours) = ("5a".repeat(32), "6b".repeat(32));
        let with = |key: &str| panel(&format!("{ADDON_MASTER_KEY}={key}\n"));
        for (archive, here, key) in
            [(&*theirs, &*ours, Some(&*theirs)), ("", &ours, Some(&ours)), (&theirs, "", Some(&theirs)), ("", "", None)]
        {
            let mut archived = with(archive);
            fit_addons(&mut archived, &with(here), false).unwrap();
            assert_eq!(archived.get(ADDON_MASTER_KEY), key, "{archive:?} over {here:?}");
        }
    }

    // What is root's own of addons v3 is in no archive and stays through a restore, so an epoch after it is
    // above all this server has given. What was of the moment is in none either, and one that has it all the
    // same brings none back.
    #[test]
    fn a_restore_gives_no_epoch_twice_and_brings_no_moment_back() {
        const HOSTS: [&str; 5] = [
            "addons/v3/stops/crm.json",
            "addons/v3/seen.json",
            "addons/v3/sources.json",
            "addons/v3/before.json",
            "addons/v3/restarts.json",
        ];
        let (root, net) = fixture::server("restore-addons", "172.30.0.0/24");
        let mut config = Config::load(&root).unwrap();
        config.set("MIKAN_DATABASE_URL", "postgresql://x").unwrap();
        config.save().unwrap();
        let run_again = |iid: &str| {
            let mut host = state::load(&root, &net).unwrap();
            let place = alloc::assign(&mut host, iid).unwrap();
            let epoch = alloc::next_epoch(&mut host, iid);
            host.v3.installs.insert(iid.to_owned(), fixture::container(place, epoch));
            state::save(&mut host).unwrap();
            epoch
        };
        assert_eq!(run_again("crm"), 1);
        file(&root, DUMP, "PGDMP");
        file(&root, "data/panel/addons/v3/want.json", "{}");
        let moment = [
            "data/panel/addons/stop/crm.json",
            "data/panel/addons/stop.tmp/crm.json",
            "data/panel/addons/v3/stops.json",
            "data/panel/addons/v3/health.json",
            "data/panel/addons/v3/handshakes/crm.json",
            "data/panel/addons/v3/plan.json",
            "data/panel/addons/v3/plan/index",
            "data/panel/addons/v3/status.json",
        ];
        for path in HOSTS.iter().chain(&moment) {
            file(&root, path, "{}");
        }
        let members = [config::FILE, config::SECRETS, "addons/state.json", "data/panel/addons", DUMP].map(str::to_owned);
        let dir = backups_dir(&root).unwrap();
        let archives = [Squeeze::Normal, Squeeze::Fast].map(|squeeze| pack(&root, &dir, "mikan", &members, squeeze).unwrap());
        for archive in &archives {
            let out = Command::new("tar").arg("-tzf").arg(archive).output().unwrap();
            let names = String::from_utf8_lossy(&out.stdout);
            assert!(names.lines().any(|name| name == "data/panel/addons/v3/want.json"), "{names}");
            for left_out in [
                "addons/v3/stops",
                "epochs",
                "seen",
                "sources",
                "v3/before",
                "restarts",
                "panel/addons/stop",
                "health",
                "handshakes",
                "v3/plan",
                "v3/status.json",
            ] {
                assert!(!names.contains(left_out), "{left_out}: {names}");
            }
        }
        let whole = dir.join("whole.tar.gz");
        assert!(Command::new("tar").arg("-czf").arg(&whole).arg("-C").arg(&root).args(&members).status().unwrap().success());

        for (archive, given) in [(&archives[0], 2), (&whole, 4)] {
            assert_eq!(run_again("crm"), given);
            let install = Install { config: Config::load(&root).unwrap(), node: false };
            let stage = prepare_archive(&root, archive, &install, true, &mut |_| {}).unwrap();
            assert_eq!(stage.addons, None);
            swap(&root, &stage.items).unwrap();
            assert_eq!(state::load(&root, &net).unwrap().v3.installs["crm"].epoch, 1, "the state is the archive's");
            assert_eq!(run_again("crm"), given + 1);
            assert!(HOSTS.iter().all(|path| root.join(path).exists()));
            assert!(!moment.iter().any(|path| root.join(path).exists()));
            fs::remove_file(root.join(config::LEGACY)).unwrap();
        }
        fs::remove_dir_all(&root).unwrap();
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
        assert!(asides(&root).is_empty(), "the parked files are cleaned");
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
        assert!(asides(&root).is_empty(), "nothing is left aside");
        fs::remove_dir_all(&root).unwrap();
    }

    /// The directories aside in root, of this swap or an earlier one.
    fn asides(root: &Path) -> Vec<PathBuf> {
        let mut found: Vec<PathBuf> = fs::read_dir(root)
            .unwrap()
            .flatten()
            .filter(|e| e.file_name().to_string_lossy().starts_with(".restore-old-"))
            .map(|e| e.path())
            .collect();
        found.sort();
        found
    }

    // What an earlier restore left aside, which its error named, stays as it is: a later swap
    // makes a directory of its own, also under the same pid (pids come round after a reboot).
    #[test]
    fn a_swap_leaves_what_an_earlier_one_left_aside() {
        let root = tmpdir("earlier");
        server(&root);
        let earlier = root.join(format!(".restore-old-{}", std::process::id()));
        file(&earlier, "data__panel__tls/stale.key", "the admin's");
        let stage = root.join("stage");
        file(&stage, ".env", "NEW=1\n");
        swap(&root, &plan(&stage).unwrap()).unwrap();
        file(&stage, ".env", "NEW=2\n");
        let mut items = plan(&stage).unwrap();
        items.push((stage.join("gone"), "data/node"));
        assert!(matches!(swap(&root, &items), Err(SwapFailed::Undone(_))));
        assert_eq!(fs::read_to_string(root.join(".env")).unwrap(), "NEW=1\n", "the failed swap put it back");
        assert_eq!(fs::read_to_string(earlier.join("data__panel__tls/stale.key")).unwrap(), "the admin's");
        assert_eq!(asides(&root), [earlier], "the swaps' own directories are gone");
        fs::remove_dir_all(&root).unwrap();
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
        let [aside] = &asides(&root)[..] else { panic!("one directory aside: {:?}", asides(&root)) };
        assert!(format!("{e:#}").contains(&aside.display().to_string()), "{e:#}");
        assert_eq!(fs::read_to_string(aside.join("data__panel__tls/stale.key")).unwrap(), "stale");
        assert_eq!(fs::read_to_string(root.join("data/node/old")).unwrap(), "old node", "what could go back did");
        assert_eq!(fs::read_to_string(root.join("data/panel/mikan.db")).unwrap(), "old db");
        fs::remove_dir_all(&root).unwrap();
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
