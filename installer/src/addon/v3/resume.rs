//! The installations of addons v3 taken down and brought up again as they are: for a restore, a move to
//! another server and the end of mikan on this one. No build is chosen here, and none is gone back
//! from: that is for an apply of want.json.

use anyhow::Result;

use super::apply::{apply, at_rest};
use super::build::Build;
use super::enabled;
use super::engine::cli::Docker;
use super::engine::{Container, Engine};
use super::faults::Faults;
use super::runner::{self, Launch, Runner, STOP_GRACE, Trouble, at_once, holds_bot, is_to_run};
use crate::DIR;
use crate::addon::r#gen::RuntimeType;
use crate::config::Config;

/// Brings the installations back after a restore, or after one that came to nothing. The marks are
/// root's own and no archive has them: they come first, and the panel is told of them. What the state
/// does not bring up, such as a container of another subnet than this server's, want.json does.
pub fn resume(say: &mut dyn FnMut(&str)) -> Result<()> {
    runner::here(|runner| bring_back(runner, say))
}

fn bring_back(runner: &mut Runner, say: &mut dyn FnMut(&str)) -> Result<()> {
    runner.tools.marks.reassert()?;
    // The state of an archive may have no key of v3, and the panel waits for them.
    runner.save_anyway();
    let mut faults = Faults::default();
    faults.take(raise(runner, say));
    faults.take(apply(runner, say));
    faults.settle()
}

/// Brings up every installation that is to run, as the state has it, and does not: each in a new epoch,
/// with the build it had. An external process gets the files of its tokens. What does not come up is
/// said and is to run still, so the next raise or apply tries it again. A start whose end nobody has seen
/// (Status::Starting) stays one: no one here waits for a handshake either.
pub fn raise(runner: &mut Runner, say: &mut dyn FnMut(&str)) -> Result<()> {
    let containers = runner.containers()?;
    let to_run = runner.host.v3.installs.iter().filter(|(_, entry)| is_to_run(entry)).map(|(iid, _)| iid.clone());
    let mut faults = Faults::default();
    for iid in to_run.collect::<Vec<_>>() {
        faults.take(raise_again(runner, &iid, containers.get(&iid), say));
    }
    faults.take(runner.save());
    faults.settle()
}

/// raise for one installation that is to run, whose container is this one. The caller saves the state.
pub(super) fn raise_again(runner: &mut Runner, iid: &str, container: Option<&Container>, say: &mut dyn FnMut(&str)) -> Result<()> {
    match raise_one(runner, iid, container, say) {
        Ok(true) => {}
        Ok(false) => runner.set_status(iid, at_rest(runner.tools.marks.mark(iid).as_ref())),
        Err(Trouble::Build(failure)) => say(&format!("{iid} did not start again: {}", failure.error)),
        Err(Trouble::Server(e)) => return Err(e.context(format!("start {iid}"))),
    }
    Ok(())
}

/// Whether iid runs now; a stop may hold it.
fn raise_one(runner: &mut Runner, iid: &str, container: Option<&Container>, say: &mut dyn FnMut(&str)) -> Result<bool, Trouble> {
    let Some(entry) = runner.entry(iid).cloned() else { return Ok(false) };
    if runner.held(iid) {
        return Ok(false);
    }
    if entry.runtime == Some(RuntimeType::External) {
        runner.reissue(iid, holds_bot(&entry), say);
        return Ok(true);
    }
    let up = container.is_some_and(|container| container.running && container.epoch == entry.epoch);
    if up && runner.tools.files.current(iid, &entry)?.is_some() {
        return Ok(true);
    }
    let build = Build::read(runner.root, &entry.digest, &entry.manifest_sha256)?;
    runner.start(&Launch { iid, build: &build, holder: holds_bot(&entry), status: entry.status, last: entry.last.clone() }, say)
}

/// Takes every container of addons v3 off this server. The state and all else stay, for a resume.
pub fn down(say: &mut dyn FnMut(&str)) {
    // Settings that do not read say nothing of containers there may be.
    if Config::load(DIR).is_ok_and(|config| !enabled(&config)) {
        return;
    }
    if let Err(e) = take_down(&Docker::default()) {
        say(&format!("The addons are not all stopped: {e:#}"));
    }
}

/// Stops the containers of addons v3 and takes them away; nothing else of the server is changed. One that
/// does not stop in time is killed, and what counts in the end is that it is gone.
pub fn take_down(engine: &dyn Engine) -> Result<()> {
    let containers = engine.inspect()?;
    let iids: Vec<&str> = containers.iter().map(|container| container.iid.as_str()).collect();
    let mut faults = Faults::default();
    let take_away = |iid: &str| {
        let _ = engine.stop(iid, STOP_GRACE).or_else(|_| engine.kill(iid));
        engine.rm(iid)
    };
    for (iid, e) in at_once(&iids, take_away) {
        faults.take::<()>(Err(e.context(format!("take {iid} away"))));
    }
    faults.settle()
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::time::Duration;

    use serde_json::{Value, json};

    use super::*;
    use crate::addon::r#gen::{Last, Outcome, Status};
    use crate::addon::v3::fixture::net;
    use crate::addon::v3::runner::stand::Stand;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::testdir::file;

    /// A stand where crm runs the build a and mailer the build b, and whose panel answers both.
    #[track_caller]
    fn with_two(name: &str) -> (Stand, Value, Value) {
        let stand = Stand::new(name);
        let (a, b) = (stand.wanted("a", 1), stand.wanted("b", 1));
        stand.answers(&a);
        stand.answers(&b);
        stand.want(&[("crm", &a), ("mailer", &b)]);
        stand.applied();
        stand.docker.calls();
        stand.said();
        (stand, a, b)
    }

    /// The state in both copies, as a restore puts it there.
    fn put_state(stand: &Stand, state: &Value) {
        for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
            file(&stand.root, &path, &serde_json::to_string_pretty(state).unwrap());
        }
    }

    // The archive has the state of an earlier day and none of the tokens; the containers were taken down for
    // it. Every installation that ran runs again, with tokens and an epoch nobody has had, and with the
    // build it had: a restore chooses none.
    #[test]
    fn a_restore_brings_back_what_ran() {
        let (stand, a, b) = with_two("restore");
        let archived = stand.state();
        for rev in 2..5 {
            stand.want(&[
                ("crm", &{
                    let mut wanted = a.clone();
                    wanted["holder"] = json!(rev % 2 == 0);
                    wanted
                }),
                ("mailer", &b),
            ]);
            stand.applied();
        }
        assert_eq!(stand.is("crm"), "running 4 a");
        stand.stop("mailer", "r1", 5);
        stand.docker.clear();
        stand.docker.calls();
        fs::remove_dir_all(stand.credentials()).unwrap();
        put_state(&stand, &archived);
        fs::remove_file(stand.root.join(PANEL_DIR).join("v3/stops.json")).unwrap();
        fs::remove_file(stand.root.join(PANEL_DIR).join("v3/want.json")).unwrap();
        let began = stand.time.passed();
        stand.run(bring_back).unwrap();
        assert_eq!((stand.is("crm"), stand.is("mailer")), ("running 5 a".into(), "stopped 1 b".into()));
        assert_eq!((stand.docker.calls(), stand.docker.containers()), (vec!["up crm 5".to_owned()], vec!["crm 5 up".to_owned()]));
        assert_eq!(stand.marks()["mailer"], "r1", "the mark is root's own, and the panel is told of it again");
        assert_eq!(stand.time.passed(), began, "there is no other build, so nobody waits for the handshake");
        assert_eq!(stand.last("crm").state, Outcome::Done, "what the panel was told of the last build stays");
    }

    // What want.json asks for beyond that an apply does right after: here for containers of another subnet,
    // whose places are none on this server's bridge.
    #[test]
    fn another_subnet_gives_new_places() {
        let (stand, ..) = with_two("moved");
        stand.docker.clear();
        stand.docker.calls();
        stand.net.set(net("172.29.0.0/24"));
        stand.run(bring_back).unwrap();
        assert_eq!((stand.is("crm"), stand.is("mailer")), ("running 2 a".into(), "running 2 b".into()));
        assert_eq!((stand.entry("crm").unwrap().addr, stand.entry("mailer").unwrap().addr), ("172.29.0.2".into(), "172.29.0.3".into()));
        assert_eq!(stand.state()["bridge"]["subnet"], "172.29.0.0/24");
    }

    // A state without a key of v3 is one the panel takes for no report at all, and waits.
    #[test]
    fn the_panel_is_told_of_a_server_without_addons() {
        let stand = Stand::new("empty");
        put_state(&stand, &json!({"adapters": {}}));
        stand.run(bring_back).unwrap();
        assert_eq!(stand.state()["bridge"]["subnet"], "172.30.0.0/24");
    }

    #[test]
    fn what_runs_with_its_tokens_is_left_alone() {
        let (stand, ..) = with_two("untouched");
        let state = stand.state();
        stand.run(raise).unwrap();
        assert_eq!((stand.state(), stand.docker.calls()), (state, vec![]));
        // a reboot takes the files, and Docker does not start a container without them
        fs::remove_dir_all(stand.credentials().join("crm")).unwrap();
        stand.docker.change("crm", |container| container.running = false);
        stand.run(raise).unwrap();
        assert_eq!(
            (stand.is("crm"), stand.is("mailer"), stand.docker.calls()),
            ("running 2 a".into(), "running 1 b".into(), vec!["up crm 2".into()])
        );
        // files that are another epoch's are none
        file(&stand.credentials(), "mailer/x", "");
        fs::remove_file(stand.credentials().join("mailer/bootstrap")).unwrap();
        stand.run(raise).unwrap();
        assert_eq!((stand.is("mailer"), stand.docker.calls()), ("running 2 b".into(), vec!["stop mailer".into(), "up mailer 2".into()]));
    }

    // The update that did not come up is not forgotten: the panel may not have dropped it yet.
    #[test]
    fn the_build_that_ran_is_brought_back_and_not_the_one_that_did_not() {
        let (stand, a, b) = with_two("no-choice");
        let mut c = stand.wanted("c", 7);
        c["fallback"] = json!({"digest": a["digest"], "manifest_sha256": a["manifest_sha256"]});
        stand.want(&[("crm", &c), ("mailer", &b)]);
        stand.applied();
        stand.docker.clear();
        stand.docker.calls();
        let last = stand.last("crm");
        assert_eq!((stand.is("crm"), last.state), ("running 4 a".into(), Outcome::Failed));
        stand.run(bring_back).unwrap();
        assert_eq!(
            (stand.is("crm"), stand.last("crm"), stand.docker.calls()),
            ("running 5 a".into(), last, vec!["up crm 5".to_owned(), "up mailer 2".into()])
        );
    }

    // An apply that was cut short leaves a start it has not seen the end of. The build runs again as any
    // other, and is not taken for one that came up: that is for an apply, which waits for its handshake.
    #[test]
    fn a_start_without_an_end_stays_one() {
        let (stand, a, b) = with_two("unfinished");
        let mut state = stand.state();
        state["installs"]["crm"]["status"] = json!("starting");
        state["installs"]["crm"].as_object_mut().unwrap().remove("last");
        put_state(&stand, &state);
        stand.docker.clear();
        stand.run(raise).unwrap();
        assert_eq!(
            (stand.is("crm"), stand.is("mailer"), stand.docker.containers()),
            ("starting 2 a".into(), "running 2 b".into(), vec!["crm 2 up".to_owned(), "mailer 2 up".into()])
        );
        stand.docker.calls();
        stand.run(raise).unwrap();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("starting 2 a".into(), vec![]), "it is up");
        stand.want(&[("crm", &a), ("mailer", &b)]);
        stand.run(bring_back).unwrap();
        assert_eq!((stand.is("crm"), stand.last("crm").state), ("running 3 a".into(), Outcome::Done));
    }

    // Whoever is cut short himself leaves a state by which the next one starts what is down.
    #[test]
    fn what_is_brought_up_is_to_run_from_the_start_on() {
        let (stand, ..) = with_two("cut-short");
        stand.docker.clear();
        for epoch in [2, 3] {
            let root = stand.root.clone();
            stand.docker.during_up(&format!("crm {epoch}"), move || {
                let state: Value = serde_json::from_slice(&fs::read(root.join(PANEL_DIR).join("state.json")).unwrap()).unwrap();
                let crm = &state["installs"]["crm"];
                assert_eq!((&crm["status"], &crm["epoch"], &crm["last"]["state"]), (&json!("running"), &json!(epoch), &json!("done")));
            });
            stand.run(raise).unwrap();
            stand.docker.clear();
        }
    }

    // One that does not come up holds up no other; what it lacks the apply that follows tells the panel.
    #[test]
    fn one_that_does_not_start_holds_up_no_other() {
        let (stand, a, _) = with_two("one-fails");
        stand.docker.clear();
        stand.docker.calls();
        stand.docker.fail("up crm 2", 1, "docker compose up: no space left on device");
        stand.run(bring_back).unwrap();
        assert_eq!((stand.is("crm"), stand.is("mailer")), ("running 3 a".into(), "running 2 b".into()));
        assert_eq!(stand.said()[0], "crm did not start again: docker compose up: no space left on device");
        // without a want.json to go by it is tried again by whoever raises next
        stand.docker.clear();
        stand.docker.fail("up crm 4", 1, "docker compose up: no space left on device");
        stand.run(raise).unwrap();
        assert_eq!((stand.is("crm"), stand.is("mailer")), ("running 4 a".into(), "running 3 b".into()));
        stand.run(raise).unwrap();
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 5 a".into(), vec!["crm 5 up".to_owned(), "mailer 3 up".into()]));
        let manifest = stand.root.join(PANEL_DIR).join("v3/manifests").join(a["manifest_sha256"].as_str().unwrap());
        fs::remove_file(manifest).unwrap();
        stand.docker.clear();
        stand.run(bring_back).unwrap();
        assert_eq!((stand.entry("crm").unwrap().status, stand.is("mailer")), (Status::Failed, "running 4 b".into()));
        let Last { state, code, .. } = stand.last("crm");
        assert_eq!((state, code.as_str()), (Outcome::Refused, "manifest_mismatch"));
    }

    #[test]
    fn nothing_comes_up_without_its_isolation() {
        let (stand, ..) = with_two("no-ground");
        stand.docker.clear();
        stand.docker.calls();
        stand.no_bridge.set(Some("no bridge"));
        let e = format!("{:#}", stand.run(raise).unwrap_err());
        assert_eq!(e, "start crm: no bridge; start mailer: no bridge");
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec![]), "it is to run still");
        stand.no_bridge.set(None);
        stand.run(raise).unwrap();
        assert_eq!((stand.is("crm"), stand.is("mailer")), ("running 2 a".into(), "running 2 b".into()));
    }

    // What the apply makes good is told of all the same: the admin who restores looks at what is said here.
    #[test]
    fn a_fault_on_the_way_is_not_lost() {
        let (stand, ..) = with_two("fault");
        fs::remove_dir_all(stand.credentials().join("crm")).unwrap();
        stand.docker.fail("stop crm", 1, "Cannot connect to the Docker daemon");
        let e = format!("{:#}", stand.run(bring_back).unwrap_err());
        assert_eq!((e.as_str(), stand.is("crm")), ("start crm: Cannot connect to the Docker daemon", "running 1 a".into()));
        stand.docker.fail("stop crm", 1, "Cannot connect to the Docker daemon");
        stand.want_text("{");
        let e = format!("{:#}", stand.run(bring_back).unwrap_err());
        assert!(e.starts_with("start crm: Cannot connect to the Docker daemon; ") && e.contains("want.json"), "{e}");
    }

    // The admin's process gets new files for the user it runs as, when it had some; nobody else is given any.
    #[test]
    fn an_external_process_gets_its_files_back() {
        let stand = Stand::new("external");
        let (own, other) = (stand.wanted_external("a", 1), stand.wanted_external("b", 1));
        stand.want(&[("other-bot", &other), ("own-bot", &own)]);
        stand.applied();
        let mut state = stand.state();
        state["installs"]["own-bot"]["owner"] = json!("1001");
        for key in ["bootstrap_sha256", "bot_token_sha256"] {
            state["installs"]["own-bot"][key] = json!("c".repeat(64));
        }
        put_state(&stand, &state);
        stand.run(bring_back).unwrap();
        let entry = stand.entry("own-bot").unwrap();
        assert_eq!((entry.status, entry.epoch, entry.owner.as_str()), (Status::Running, 2, "1001"));
        for name in ["bootstrap", "bot_token"] {
            assert!(stand.credentials().join("own-bot").join(name).exists(), "{name}");
        }
        assert!(entry.bootstrap_sha256 != "c".repeat(64) && entry.bot_token_sha256 != "c".repeat(64));
        assert_eq!((stand.entry("other-bot").unwrap().epoch, stand.credentials().join("other-bot").exists()), (1, false));
        // one that is stopped gets none: its tokens would open nothing
        fs::remove_dir_all(stand.credentials()).unwrap();
        stand.stop("own-bot", "r1", 5);
        stand.run(raise).unwrap();
        let held = stand.entry("own-bot").unwrap();
        assert_eq!((held.status, held.epoch, stand.credentials().exists()), (Status::Stopped, 2, false));
        // a user this server does not have is told of, and holds up nobody
        stand.run(|runner, _| runner.tools.marks.clear("own-bot")).unwrap();
        state["installs"]["own-bot"]["owner"] = json!("no-such-user-here");
        put_state(&stand, &state);
        stand.said();
        stand.run(bring_back).unwrap();
        let said = stand.said().join("\n");
        assert!(said.contains("own-bot has no tokens until mikan addon credentials gives it new ones: this server has no user"), "{said}");
        assert_eq!(stand.entry("own-bot").unwrap().status, Status::Running);
    }

    // uninstall, a restore and a move take all containers away, whatever the state says of them; the state
    // is what they come back by.
    #[test]
    fn every_container_is_taken_down() {
        let (stand, ..) = with_two("down");
        let state = stand.state();
        stand.docker.fail("rm crm", 1, "Cannot connect to the Docker daemon");
        let e = format!("{:#}", take_down(&stand.docker).unwrap_err());
        let left = vec!["crm 1 ended".to_owned()];
        assert_eq!((e.as_str(), stand.docker.containers()), ("take crm away: Cannot connect to the Docker daemon", left));
        take_down(&stand.docker).unwrap();
        assert_eq!((stand.docker.containers(), stand.state(), stand.time.passed() < Duration::from_secs(1)), (vec![], state, true));
        take_down(&stand.docker).unwrap();
        // one that does not stop in time is killed, and goes even where neither is told to have worked
        for fails in [&["stop crm"][..], &["stop crm", "kill crm"]] {
            stand.run(raise).unwrap();
            fails.iter().for_each(|call| stand.docker.fail(call, 1, "it did not answer in time"));
            take_down(&stand.docker).unwrap();
            assert!(stand.docker.containers().is_empty(), "{fails:?}");
        }
    }
}
