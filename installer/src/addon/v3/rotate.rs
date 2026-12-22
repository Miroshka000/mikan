//! mikan addon rotate: new tokens for an installation, in a new epoch. Those before are void from
//! then on, whoever has them.

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::apply::at_rest;
use super::build::Build;
use super::creds;
use super::runner::{self, Launch, Runner, Trouble, holds_bot, is_to_run};
use super::{Net, enabled, state};
use crate::DIR;
use crate::addon::r#gen::RuntimeType;
use crate::config::{ADDONS_V3, Config};
use crate::lock::{self, Wait};

pub fn rotate(iid: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    let root = Path::new(DIR);
    let config = Config::load(root)?;
    if !enabled(&config) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\")");
    }
    let host = state::load(root, &Net::from_config(&config)?)?;
    let entry = host.v3.installs.get(iid).with_context(|| format!("this server has no addon {iid:?} of protocol 3"))?;
    if entry.runtime == Some(RuntimeType::External) {
        return creds::renew(iid, &entry.owner, say);
    }
    let _lock = lock::acquire(Wait::Block, &mut crate::warn)?;
    runner::here(|runner| container(runner, iid, say))
}

/// Gives a container new tokens. One that is to run is made anew, as a process may read its tokens once
/// alone; one that is stopped stays so, and starts with others still.
fn container(runner: &mut Runner, iid: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    let entry = runner.entry(iid).filter(|entry| entry.runtime == Some(RuntimeType::Container)).cloned();
    let entry = entry.with_context(|| format!("{iid} is not installed on this server"))?;
    let (holder, uid) = (holds_bot(&entry), entry.uid);
    let up = if is_to_run(&entry) && !runner.held(iid) {
        let build = Build::read(runner.root, &entry.digest, &entry.manifest_sha256).map_err(Trouble::from)?;
        runner.start(&Launch { iid, build: &build, holder, status: entry.status, last: entry.last }, say)?
    } else {
        runner.issue(iid, entry, holder, uid)?;
        false
    };
    if let Some(mark) = runner.tools.marks.mark(iid) {
        runner.set_status(iid, at_rest(Some(&mark)));
        runner.save()?;
    }
    let epoch = runner.entry(iid).map_or(0, |entry| entry.epoch);
    let runs = if up { "it runs anew" } else { "it stays stopped" };
    say(&format!("{iid} has new tokens (epoch {epoch}), and those before are void: {runs}"));
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;
    use crate::addon::r#gen::Outcome;
    use crate::addon::v3::resume::raise;
    use crate::addon::v3::runner::stand::{Stand, stop};
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::testdir::file;

    fn bootstrap(stand: &Stand) -> String {
        fs::read_to_string(stand.credentials().join("crm/bootstrap")).unwrap()
    }

    #[track_caller]
    fn with_crm(name: &str) -> Stand {
        let stand = Stand::new(name);
        let a = stand.wanted("a", 1);
        stand.answers(&a);
        stand.want(&[("crm", &a)]);
        stand.applied();
        stand.docker.calls();
        stand.said();
        stand
    }

    fn rotated(stand: &Stand, iid: &str) -> Result<()> {
        stand.run(|runner, say| container(runner, iid, say))
    }

    // The stand holds the start to the order of every other: the state has the new epoch and the files of
    // the last one are gone before the container is made.
    #[test]
    fn a_container_that_runs_is_made_anew() {
        let stand = with_crm("runs");
        let before = bootstrap(&stand);
        rotated(&stand, "crm").unwrap();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 2 a".into(), vec!["stop crm".to_owned(), "up crm 2".into()]));
        assert!(bootstrap(&stand) != before && fs::read_dir(stand.credentials().join("crm")).unwrap().count() == 1);
        assert_eq!(stand.said(), ["crm has new tokens (epoch 2), and those before are void: it runs anew"]);
        assert_eq!(stand.last("crm").state, Outcome::Done, "the build is the same");
        // and the next apply has nothing to do about it
        stand.apply().unwrap();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 2 a".into(), vec![]));
    }

    // Its tokens are void all the same: whoever has them may be why it was stopped.
    #[test]
    fn a_container_that_is_stopped_stays_so() {
        let stand = with_crm("held");
        stand.stop("crm", "r1", 5);
        let before = bootstrap(&stand);
        rotated(&stand, "crm").unwrap();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("stopped 2 a".into(), vec![]));
        assert!(bootstrap(&stand) != before);
        assert_eq!(stand.said(), ["crm has new tokens (epoch 2), and those before are void: it stays stopped"]);
        stand.want(&[]);
        stand.applied();
        stand.docker.calls();
        rotated(&stand, "crm").unwrap();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("stopped 3 a".into(), vec![]));
    }

    // An apply that was cut short has not seen the end of the start, and neither has this: taken for one
    // that runs, the build would never have an outcome.
    #[test]
    fn an_unfinished_start_stays_one() {
        let stand = with_crm("unfinished");
        let mut state = stand.state();
        state["installs"]["crm"]["status"] = "starting".into();
        for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
            file(&stand.root, &path, &state.to_string());
        }
        rotated(&stand, "crm").unwrap();
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("starting 2 a".into(), vec!["crm 2 up".to_owned()]));
    }

    // Docker may not do it at once. The installation is to run still, and whoever looks next brings it up.
    #[test]
    fn a_container_that_does_not_come_up_is_to_run_still() {
        let stand = with_crm("fails");
        stand.docker.fail("up crm 2", 1, "docker compose up: no space left on device");
        assert_eq!(rotated(&stand, "crm").unwrap_err().to_string(), "docker compose up: no space left on device");
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 2 a".into(), vec!["crm 1 ended".to_owned()]));
        stand.run(raise).unwrap();
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 3 a".into(), vec!["crm 3 up".to_owned()]));
    }

    #[test]
    fn a_stop_during_it_wins() {
        let stand = with_crm("stop");
        let (root, lock, mut kernel) = (stand.root.clone(), stand.lock(), stand.kernel.clone());
        stand.docker.during_up("crm 2", move || stop(&root, &lock, &mut kernel, "crm", "r1", 5));
        rotated(&stand, "crm").unwrap();
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("stopped 2 a".into(), vec!["crm 2 ended".to_owned()]));
    }

    #[test]
    fn there_is_nothing_to_give_tokens_to() {
        let stand = with_crm("none");
        let mut wasm = stand.wanted("b", 1);
        wasm["source_kind"] = "catalog".into();
        let own = stand.wanted_external("e", 1);
        let a = stand.wanted("a", 1);
        stand.want(&[("crm", &a), ("refused", &wasm), ("own-bot", &own)]);
        stand.applied();
        let state = stand.state();
        for iid in ["refused", "nobody", "../crm", "own-bot"] {
            assert_eq!(rotated(&stand, iid).unwrap_err().to_string(), format!("{iid} is not installed on this server"));
        }
        assert_eq!(stand.state(), state);
    }
}
