//! health.json: what the host finds of the bridge's isolation and of the containers, once a minute
//! (§12.4). It lies in the panel's directory, for the panel to read. A container that keeps crashing
//! is stopped (stop), and stays so until it is started in the panel.
//!
//! The check waits for no other mikan command. It is there for the watch as well: what that one has
//! missed is put back here.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;
use std::time::SystemTime;

use anyhow::{Context, Result, anyhow, bail};

use super::apply::at_rest;
use super::engine::{Container, Engine};
use super::faults::Faults;
use super::guard::{Guard, Isolation};
use super::sound::one_line;
use super::stops::{Marks, Request};
use super::{Net, report, state, stop};
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{
    FILE_FORMAT, HEALTH_FILE, HEALTH_MAX_BYTES, Health, HealthInstall, HealthNet, RuntimeType, StateInstall, Status, Stop,
};
use crate::config::Config;
use crate::nft::Nft;
use crate::panelfs::Dir;
use crate::{clock, host};

mod restarts;

use restarts::Restarts;

/// mikan addon health --requested, which a timer runs once a minute.
pub fn requested(say: &mut dyn FnMut(&str)) -> Result<()> {
    let (engine, mut nft) = (stop::engine(), Nft);
    let mut guard = Guard::new(&engine, &host::bring_addons_up_later);
    check(&mut guard, &mut Marks::here(&mut nft), &engine, clock::unix_ms(SystemTime::now()), say)
}

/// Looks at the tables, the drops and the containers at now, tells the panel, and then stops what
/// keeps crashing. Each step is done whatever became of the others.
fn check(guard: &mut Guard, marks: &mut Marks, engine: &dyn Engine, now: u64, say: &mut dyn FnMut(&str)) -> Result<()> {
    let root = marks.root();
    let mut faults = Faults::default();
    let Some(net) = told(guard.look(marks), &mut faults) else { return Ok(()) };
    faults.take(marks.reassert());
    let mut health = Health { format: FILE_FORMAT, at: now, net, installs: BTreeMap::new() };
    let found = faults.take(containers(engine)).zip(faults.take(entries(root)));
    let Some((containers, entries)) = found else {
        faults.take(tell(root, health));
        return faults.settle();
    };
    let mut restarts = Restarts::load(root);
    restarts.count(now, &containers, &entries);
    entries.keys().filter(|iid| marks.is_stopped(iid)).for_each(|iid| restarts.forget(iid));
    // One that does not run any more, such as a build an apply has given up, has nothing to be stopped.
    let crashes = |iid: &str, entry: &StateInstall| {
        containers.get(iid).is_some_and(|container| container.running) && restarts.keeps_crashing(iid, entry, now)
    };
    let crashing: BTreeSet<&String> = entries.iter().filter(|(iid, entry)| crashes(iid, entry)).map(|(iid, _)| iid).collect();
    for (iid, entry) in &entries {
        let container = containers.get(iid).filter(|container| container.running);
        let status = if crashing.contains(iid) { Status::Crashloop } else { status(entry, container, marks.mark(iid).as_ref()) };
        let up = container.filter(|_| matches!(status, Status::Running | Status::Starting));
        let (restarts_10m, oom_10m) = restarts.of(iid);
        let started_at = up.map_or(0, |container| container.started_at);
        health.installs.insert(iid.clone(), HealthInstall { status, restarts_10m, oom_10m, started_at });
    }
    // Before Docker is asked for anything: it may take longer than systemd gives this.
    faults.take(tell(root, health));
    faults.take(restarts.save(root));
    if !crashing.is_empty() {
        faults.take(stop_crashing(marks, engine, &crashing, say));
        // The next start has all its tries again, also one that comes before the next check.
        crashing.iter().filter(|iid| marks.is_stopped(iid)).for_each(|iid| restarts.forget(iid));
        faults.take(restarts.save(root));
    }
    faults.settle()
}

/// What the panel is told of the isolation; None where addons v3 are off.
fn told(isolation: Isolation, faults: &mut Faults) -> Option<HealthNet> {
    let (ok, error) = match isolation {
        Isolation::Off => return None,
        Isolation::Sound => (true, String::new()),
        Isolation::Restored(tables) => (false, format!("no table {}, put back", tables.join(", "))),
        Isolation::Stale(why) => {
            faults.take::<()>(Err(anyhow!(why)));
            (true, String::new())
        }
        Isolation::Lost(why) => {
            faults.take::<()>(Err(anyhow!("the addons are stopped: {why}")));
            (false, why)
        }
    };
    Some(HealthNet { ok, error })
}

fn stop_crashing(marks: &mut Marks, engine: &dyn Engine, crashing: &BTreeSet<&String>, say: &mut dyn FnMut(&str)) -> Result<()> {
    let requests = crashing.iter().map(|iid| Request::of_health(iid)).collect::<Result<Vec<_>>>()?;
    for iid in crashing {
        say(&format!("{iid} keeps crashing and is stopped."));
    }
    stop::carry_out(marks, engine, requests, say)
}

/// The containers of addons v3 as Docker has them, by installation.
fn containers(engine: &dyn Engine) -> Result<BTreeMap<String, Container>> {
    Ok(engine.inspect()?.into_iter().map(|container| (container.iid.clone(), container)).collect())
}

/// The installations of the state that are containers. The admin's own processes are no matter of this
/// host's, and a build it has refused has no container.
fn entries(root: &Path) -> Result<BTreeMap<String, StateInstall>> {
    let host = state::load(root, &Net::from_config(&Config::load(root)?)?)?;
    Ok(host.v3.installs.into_iter().filter(|(_, entry)| entry.runtime == Some(RuntimeType::Container)).collect())
}

/// What this host runs of an installation: a mark holds it stopped, and else it is as its container is.
fn status(entry: &StateInstall, running: Option<&Container>, mark: Option<&Stop>) -> Status {
    match running {
        _ if mark.is_some() => at_rest(mark),
        Some(container) if container.restarting || entry.status == Status::Starting => Status::Starting,
        Some(_) => Status::Running,
        None if entry.status == Status::Running => Status::Stopped,
        None => entry.status,
    }
}

/// Tells the panel between two checks that the isolation is lost for why, and the containers are
/// stopped. Of these it keeps what the last check has counted.
pub fn note_lost(root: &Path, why: &str) -> Result<()> {
    let mut installs = last(root).ok().flatten().unwrap_or_default().installs;
    for install in installs.values_mut().filter(|install| matches!(install.status, Status::Running | Status::Starting)) {
        *install = HealthInstall { status: Status::Stopped, started_at: 0, ..install.clone() };
    }
    let net = HealthNet { ok: false, error: one_line(why) };
    write(root, &Health { format: FILE_FORMAT, at: clock::unix_ms(SystemTime::now()), net, installs })
}

/// Writes what a check has found. That the isolation is lost by the word of the watch, which came while
/// Docker was asked, stays: the watch does not say it again.
fn tell(root: &Path, mut health: Health) -> Result<()> {
    if let Some(there) = last(root).ok().flatten().filter(|there| there.at > health.at && !there.net.ok) {
        health.net = there.net;
    }
    write(root, &health)
}

fn write(root: &Path, health: &Health) -> Result<()> {
    report::write(root, HEALTH_FILE, HEALTH_MAX_BYTES, &serde_json::to_vec_pretty(health)?)
}

/// The last health.json of the server at root (DIR); None before the first. The directory is the
/// panel's, so what is there may be the panel's too: it is read as such, and its text is made one
/// line, for it goes to the admin's terminal.
pub fn last(root: &Path) -> Result<Option<Health>> {
    let path = format!("{PANEL_DIR}/{HEALTH_FILE}");
    let (dir, name) = path.rsplit_once('/').unwrap_or((".", &path));
    let Some(dir) = Dir::open(root, dir, false)? else { return Ok(None) };
    let Some(text) = dir.read(name, HEALTH_MAX_BYTES)? else { return Ok(None) };
    let mut health: Health = serde_json::from_slice(&text).context("health.json is malformed")?;
    if health.format != FILE_FORMAT {
        bail!("health.json has the format {}, and this host reads {FILE_FORMAT}", health.format);
    }
    health.net.error = one_line(&health.net.error);
    Ok(Some(health))
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::addon::r#gen::CRASHLOOP_RESTARTS;
    use crate::addon::v3::nft::TABLES;
    use crate::addon::v3::runner::stand::Stand;
    use crate::lock::{self, Wait};
    use crate::testdir::{file, tmpdir};

    /// The shared example: the panel's tests read the same file.
    const EXAMPLE: &str = include_str!("../../../../testdata/addons-v3/host/health.json");
    const PATH: &str = "data/panel/addons/v3/health.json";

    #[test]
    fn the_last_health_is_read_from_the_panels_directory() {
        let root = tmpdir("health");
        assert_eq!(last(&root).unwrap(), None, "no addon has ever run here");
        file(&root, PATH, EXAMPLE);
        let health = last(&root).unwrap().unwrap();
        assert_eq!(health, serde_json::from_str(EXAMPLE).unwrap());
        assert!(!health.net.ok && !health.net.error.is_empty(), "the example is of a bridge that lost a table");
        fs::remove_dir_all(&root).unwrap();
    }

    // The panel can write there: neither a link nor a text for the terminal gets further.
    #[test]
    fn what_the_panel_puts_in_its_place_does_no_harm() {
        let root = tmpdir("health-planted");
        file(&root, "elsewhere", EXAMPLE);
        fs::create_dir_all(root.join(PATH).parent().unwrap()).unwrap();
        symlink(root.join("elsewhere"), root.join(PATH)).unwrap();
        assert!(last(&root).unwrap_err().to_string().contains("is a link"));
        fs::remove_file(root.join(PATH)).unwrap();
        file(&root, PATH, r#"{"format":1,"at":1,"net":{"ok":false,"error":"no table\n\u001b[2Jall is well"},"installs":{}}"#);
        assert_eq!(last(&root).unwrap().unwrap().net.error, "no table  [2Jall is well");
        for (text, why) in [("{}", "malformed"), (r#"{"format":2,"at":1,"net":{"ok":true},"installs":{}}"#, "the format 2")] {
            file(&root, PATH, text);
            assert!(last(&root).unwrap_err().to_string().contains(why), "{text}");
        }
        fs::remove_dir_all(&root).unwrap();
    }

    const MINUTE: u64 = 60_000;
    /// When the first check is made.
    const T0: u64 = 1_797_930_960_000;

    /// A stand where crm runs, and has been looked at once.
    #[track_caller]
    fn with_crm(name: &str) -> Stand {
        let stand = Stand::new(name);
        let a = stand.wanted("a", 1);
        stand.answers(&a);
        stand.want(&[("crm", &a)]);
        stand.applied();
        checked(&stand, 0);
        stand.docker.calls();
        stand
    }

    fn check_at(stand: &Stand, minute: u64) -> Result<()> {
        let (mut kernel, lock) = (stand.kernel.clone(), stand.lock());
        let mut guard = Guard::new(&stand.docker, &|| Ok(()));
        check(&mut guard, &mut Marks::of(&stand.root, &lock, &mut kernel), &stand.docker, T0 + minute * MINUTE, &mut |_| {})
    }

    /// The health.json of a check in that minute.
    #[track_caller]
    fn checked(stand: &Stand, minute: u64) -> Health {
        check_at(stand, minute).unwrap();
        let health = last(&stand.root).unwrap().unwrap();
        assert_eq!(health.at, T0 + minute * MINUTE);
        health
    }

    fn crash(stand: &Stand, times: u32) {
        stand.docker.change("crm", |container| container.restarts += times);
    }

    #[test]
    fn a_container_that_keeps_crashing_is_stopped() {
        let stand = with_crm("health-crash");
        let of = |status, restarts_10m, oom_10m, started_at| HealthInstall { status, restarts_10m, oom_10m, started_at };
        crash(&stand, CRASHLOOP_RESTARTS - 1);
        stand.docker.change("crm", |container| container.oom_killed = true);
        // An update has the shared lock: the check does not ask for it.
        let shared = lock::acquire_at(&stand.root.join("shared.lock"), Wait::Block, &mut |_| {}).unwrap();
        let health = checked(&stand, 1);
        assert_eq!((health.net.ok, &health.installs["crm"]), (true, &of(Status::Running, 4, 1, 1)));
        assert!(stand.docker.calls().is_empty());
        crash(&stand, 1);
        assert_eq!(checked(&stand, 2).installs["crm"], of(Status::Crashloop, 5, 2, 0));
        drop(shared);
        assert_eq!(stand.docker.calls(), ["stop crm", "restart=no crm"]);
        let stops: serde_json::Value =
            serde_json::from_slice(&fs::read(stand.root.join("data/panel/addons/v3/stops.json")).unwrap()).unwrap();
        assert_eq!((&stops["stops"]["crm"]["by"], &stops["stops"]["crm"]["container"]), (&"health".into(), &true.into()));
        assert_eq!(checked(&stand, 3).installs["crm"], of(Status::Crashloop, 0, 0, 0), "it stays one, and is stopped once");
        assert!(stand.docker.calls().is_empty());
        // started in the panel it has all its tries again
        let mut a = stand.wanted("a", 1);
        a["lift"] = stand.marks()["crm"].as_str().into();
        stand.want(&[("crm", &a)]);
        stand.applied();
        checked(&stand, 4);
        crash(&stand, 4);
        assert_eq!(checked(&stand, 5).installs["crm"], of(Status::Running, 4, 0, 1));
        assert!(!stand.docker.calls().contains(&"restart=no crm".to_owned()));
    }

    // The watch says that the isolation is lost while a check still asks Docker. The check has seen the tables
    // before that, and does not take it back; the next one tells what there is by then.
    #[test]
    fn a_loss_that_is_told_during_a_check_stays() {
        let stand = with_crm("health-late");
        let lost = HealthNet { ok: false, error: "no table inet mikan_addons".into() };
        write(&stand.root, &Health { format: FILE_FORMAT, at: T0 + 2 * MINUTE, net: lost.clone(), installs: BTreeMap::new() }).unwrap();
        check_at(&stand, 1).unwrap();
        let health = last(&stand.root).unwrap().unwrap();
        assert_eq!((health.at, health.net, health.installs["crm"].status), (T0 + MINUTE, lost, Status::Running));
        assert!(checked(&stand, 3).net.ok);
    }

    // The build an apply waits for may crash as it likes: it has the way back to the one before.
    #[test]
    fn a_start_that_is_waited_for_is_not_judged() {
        let stand = with_crm("health-trial");
        for path in ["addons/state.json", "data/panel/addons/state.json"] {
            let text = fs::read_to_string(stand.root.join(path)).unwrap();
            file(&stand.root, path, &text.replace(r#""status": "running""#, r#""status": "starting""#));
        }
        stand.docker.change("crm", |container| (container.id, container.restarts) = ("another".into(), 9));
        let crm = &checked(&stand, 1).installs["crm"];
        assert_eq!((crm.status, crm.restarts_10m), (Status::Starting, 9));
        // given up, it does not run, and there is nothing to stop
        stand.docker.change("crm", |container| container.running = false);
        assert_eq!(checked(&stand, 3).installs["crm"].status, Status::Starting);
        assert!(stand.marks().is_empty());
        stand.docker.change("crm", |container| container.running = true);
        assert_eq!(checked(&stand, 4).installs["crm"].status, Status::Crashloop, "nobody waits any more");
    }

    // Once a build has shaken hands, what it did before that is over, whether a check has seen it or not:
    // the first try crashed and the second came up, or a container got there by itself.
    #[test]
    fn the_crashes_of_a_start_do_not_stop_what_came_up() {
        for (name, shakes_at, checked_at) in [("second", 70, Some(30)), ("itself", 40, Some(30)), ("unseen", 40, None)] {
            let stand = with_crm(&format!("health-{name}"));
            stand.want(&[("crm", &stand.wanted("b", 2))]);
            let docker = stand.docker.clone();
            stand.time.after(20, move || docker.change("crm", |container| container.restarts += 9));
            if let Some(at) = checked_at {
                let (root, lock, docker, mut kernel) = (stand.root.clone(), stand.lock(), stand.docker.clone(), stand.kernel.clone());
                stand.time.after(at, move || {
                    let mut guard = Guard::new(&docker, &|| Ok(()));
                    check(&mut guard, &mut Marks::of(&root, &lock, &mut kernel), &docker, T0 + MINUTE, &mut |_| {}).unwrap();
                    assert_eq!(last(&root).unwrap().unwrap().installs["crm"].restarts_10m, 9);
                });
            }
            let root = stand.root.clone();
            stand.time.after(shakes_at, move || {
                let state: serde_json::Value = serde_json::from_slice(&fs::read(root.join("addons/state.json")).unwrap()).unwrap();
                let crm = &state["installs"]["crm"];
                let word = serde_json::json!({"format": 1, "epoch": crm["epoch"], "digest": crm["digest"],
                    "manifest_sha256": crm["manifest_sha256"], "at": 5});
                file(&root, "data/panel/addons/v3/handshakes/crm.json", &word.to_string());
            });
            stand.applied();
            let crm = checked(&stand, 2).installs["crm"].clone();
            assert_eq!((crm.status, crm.restarts_10m, stand.marks().len()), (Status::Running, 0, 0), "{name}");
            // those of after it count
            crash(&stand, CRASHLOOP_RESTARTS);
            assert_eq!(checked(&stand, 3).installs["crm"].status, Status::Crashloop, "{name}");
        }
    }

    #[test]
    fn tables_that_are_gone_are_told_of() {
        let stand = with_crm("health-net");
        stand.kernel.flush();
        let net = checked(&stand, 1).net;
        assert_eq!((net.ok, net.error), (false, format!("no table {}, put back", TABLES.join(", "))));
        assert!(checked(&stand, 2).net.ok);
        stand.kernel.flush();
        stand.kernel.refuse(Some("ct count"));
        let e = check_at(&stand, 3).unwrap_err().to_string();
        let health = last(&stand.root).unwrap().unwrap();
        assert!(e.contains("the addons are stopped") && !health.net.ok && health.net.error.contains("does not take it"), "{e}");
        assert_eq!((health.installs["crm"].status, stand.docker.containers()), (Status::Stopped, vec!["crm 1 ended".to_owned()]));
        // where addons v3 are off nobody looks
        file(&stand.root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        check_at(&stand, 4).unwrap();
        assert_eq!(last(&stand.root).unwrap().unwrap().at, T0 + 3 * MINUTE);
    }

    // Docker does not answer: the panel is told of the tables all the same, and of no container.
    #[test]
    fn without_docker_the_tables_are_looked_at() {
        let stand = with_crm("health-docker");
        stand.docker.fail("inspect", 1, "Cannot connect to the Docker daemon");
        assert!(check_at(&stand, 1).unwrap_err().to_string().contains("Cannot connect"));
        let health = last(&stand.root).unwrap().unwrap();
        assert_eq!((health.at, health.net.ok, health.installs.len()), (T0 + MINUTE, true, 0));
    }

    #[test]
    fn a_loss_between_two_checks_is_noted() {
        let root = tmpdir("health-lost");
        fs::create_dir_all(root.join("data/panel")).unwrap();
        file(&root, PATH, EXAMPLE);
        note_lost(&root, "nft:\nno").unwrap();
        let health = last(&root).unwrap().unwrap();
        assert_eq!((health.net.ok, health.net.error.as_str()), (false, "nft: no"));
        let all: Vec<_> = health.installs.values().map(|install| (install.status, install.restarts_10m, install.started_at)).collect();
        assert_eq!(all, [(Status::Crashloop, 5, 0), (Status::Stopped, 2, 0), (Status::Stopped, 0, 0)]);
        fs::remove_dir_all(&root).unwrap();
    }

    // The panel reads no more than this of it.
    #[test]
    fn the_file_of_a_full_server_is_in_bounds() {
        let install = HealthInstall { status: Status::Crashloop, restarts_10m: u32::MAX, oom_10m: u32::MAX, started_at: T0 };
        let installs = (0..512).map(|n| (format!("{n:0>64}"), install.clone())).collect();
        let health = Health { format: 1, at: T0, net: HealthNet::default(), installs };
        assert!(serde_json::to_vec_pretty(&health).unwrap().len() as u64 <= HEALTH_MAX_BYTES);
    }
}
