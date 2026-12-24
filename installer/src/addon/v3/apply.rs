//! Makes this server run what the panel wants (v3/want.json), and tells the panel how each build went
//! (last in the state).
//!
//! An apply goes by one snapshot. What is removed goes first, and what is not to run stops. Then
//! everything a start needs is looked at, while what runs goes on running; and then all builds whose
//! images are here are started and waited for together (trial). The other images are pulled after that,
//! each for a start of its own: a registry is an author's, and holds up nobody but him. A build that
//! does not shake hands makes way for the fallback of want.json, or stays stopped without one, and is
//! not tried again under the same approval (step).
//!
//! What goes wrong is told in one of two ways. A build that does not come up, or that this host does
//! not run, is an outcome, and the panel gives the build up. What the server is to blame for is an
//! error of the apply: want_gen stays as it was, and by that the panel wakes the host again.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;

use anyhow::Result;

use super::build::{Build, Runtime};
use super::engine::Container;
use super::failure::{Failure, IID_TAKEN, RUNTIME_UNSUPPORTED};
use super::faults::Faults;
use super::resume::raise_again;
use super::runner::{self, Launch, Runner, Trouble, at_once};
use super::sound::{WANT_INVALID, one_line, refusal};
use super::want::{Invalid, Want};
use super::{Net, enabled, state};
use crate::DIR;
use crate::addon::r#gen::{Last, Outcome, RuntimeType, Status, Stop, Tier, WantInstall};
use crate::addon::validate::valid_id;
use crate::addon::{ROOT_STATE, load_from, save_in};
use crate::config::Config;

mod step;
#[cfg(test)]
mod tests;
mod trial;
mod trusted;

use step::{Found, Step, failed_before, step};
use trial::{Trial, WayBack};
use trusted::{Ledger, Named};

pub use step::at_rest;

/// One apply.
struct Round<'r, 'a> {
    runner: &'r mut Runner<'a>,
    say: &'r mut dyn FnMut(&str),
    /// gen of the want.json it goes by.
    r#gen: u64,
    /// The addons of protocols 1 and 2 that run, whose ids are taken.
    others: BTreeSet<String>,
    /// The containers there were at its start.
    containers: BTreeMap<String, Container>,
    /// What was seen of the chains of trust; None until one is looked at.
    ledger: Option<Ledger>,
    /// What a later apply has to do again.
    faults: Faults,
}

/// An installation that is not to run.
struct Rest {
    iid: String,
    status: Status,
    /// want.json asks not to run it: a build that did not come up may be tried again after that.
    forget: bool,
}

/// An installation whose build is to be started.
struct Start {
    iid: String,
    wanted: WantInstall,
    /// The mark it had when want.json was looked at.
    seen: Option<Stop>,
}

/// Applies want.json on this server, whose shared lock the caller holds.
pub fn here(say: &mut dyn FnMut(&str)) -> Result<()> {
    runner::here(|runner| apply(runner, say))
}

/// Whether the panel wants something of this server that is not done yet: its want.json is newer than
/// the last one applied. When nobody can tell, it is time for an apply, which says why.
pub fn pending() -> bool {
    is_newer(Path::new(DIR)).unwrap_or(true)
}

fn is_newer(root: &Path) -> Result<bool> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        return Ok(false);
    }
    let applied = state::load(root, &Net::from_config(&config)?)?.v3.want_gen;
    Ok(Want::load(root)?.is_some_and(|want| want.r#gen > applied))
}

/// Makes this server run what want.json asks for. Without one, and with one that does not read, it changes
/// nothing: only a snapshot that says so stops or removes anything.
pub fn apply(runner: &mut Runner, say: &mut dyn FnMut(&str)) -> Result<()> {
    let Some(want) = Want::load(runner.root)? else { return Ok(()) };
    if want.r#gen < runner.host.v3.want_gen {
        say("The panel's want.json is older than the one this server runs by already: it changes nothing");
        return Ok(());
    }
    let others = load_from(&runner.root.join(ROOT_STATE))?.adapters.into_iter().filter(|(_, old)| !old.is_stopped());
    let others = others.map(|(iid, _)| iid).collect();
    let containers = runner.containers()?;
    Round { runner, say, r#gen: want.r#gen, others, containers, ledger: None, faults: Faults::default() }.run(&want)
}

/// Takes the records of addons the move to v3 has stopped out of the state once want.json has something to say
/// of their ids: another addon has the place of one, or the admin has removed it.
fn forget_stopped(root: &Path, want: &Want) -> Result<()> {
    let mut state = load_from(&root.join(ROOT_STATE))?;
    let before = state.adapters.len();
    state.adapters.retain(|iid, old| !old.is_stopped() || !(want.names(iid) || want.removed.contains(iid)));
    if state.adapters.len() == before { Ok(()) } else { save_in(root, &mut state) }
}

impl Round<'_, '_> {
    fn run(mut self, want: &Want) -> Result<()> {
        self.take_away(want);
        let starts = self.sort_out(want);
        if !starts.is_empty() {
            // A disk that takes no state is to be found out before what runs is stopped for another build.
            self.runner.save_anyway();
        }
        self.runner.save()?;
        forget_stopped(self.runner.root, want)?;
        let (here, to_pull) = self.prepare(starts);
        self.try_all(here);
        for trial in to_pull {
            if self.fetch(&trial) {
                self.try_all(vec![trial]);
            }
        }
        let undone = self.faults.settle();
        if undone.is_ok() {
            self.runner.host.v3.want_gen = want.r#gen;
        }
        self.runner.save()?;
        undone
    }

    /// Takes away the installations the admin removed. One that is named as wanted too stays: what is
    /// gone does not come back.
    fn take_away(&mut self, want: &Want) {
        for iid in want.removed.iter().filter(|iid| valid_id(iid) && !want.names(iid)) {
            let there = self.runner.entry(iid).is_some() || self.containers.contains_key(iid);
            let gone = self.runner.remove(iid, self.containers.remove(iid).is_some());
            if self.faults.take(gone.map_err(|e| e.context(format!("remove {iid}")))).is_some() && there {
                (self.say)(&format!("{iid} is removed."));
            }
        }
    }

    /// Stops what is not to run and refuses what does not read. Gives the builds to start.
    fn sort_out(&mut self, want: &Want) -> Vec<Start> {
        let (mut rests, mut raises, mut starts) = (self.unnamed(want), Vec::new(), Vec::new());
        for (iid, wanted) in want.installs() {
            if !valid_id(iid) {
                (self.say)(&format!("want.json has an installation {iid:?}, which is no addon's id: it is passed over"));
                continue;
            }
            let wanted = match wanted {
                Ok(wanted) => wanted,
                Err(invalid) => {
                    self.refuse_unread(iid, invalid);
                    continue;
                }
            };
            let mark = self.runner.tools.marks.mark(iid);
            let found = Found { entry: self.runner.entry(iid), container: self.containers.get(iid), mark: mark.as_ref() };
            match step(&wanted, found) {
                Step::Keep => self.keep(iid, &wanted),
                Step::Rest(status) => rests.push(Rest { iid: iid.to_owned(), status, forget: !wanted.run }),
                Step::Start => starts.push(Start { iid: iid.to_owned(), wanted, seen: mark }),
                Step::Raise => raises.push(iid.to_owned()),
            }
        }
        self.rest(rests);
        for iid in raises {
            (self.say)(&format!("{iid} is brought up again, with the build it went back to"));
            let raised = raise_again(self.runner, &iid, self.containers.get(&iid), self.say);
            self.faults.take(raised);
        }
        starts
    }

    /// What is here and want.json does not name, neither as wanted nor as removed: it stops, and stays.
    fn unnamed(&self, want: &Want) -> Vec<Rest> {
        let here: BTreeSet<&String> = self.runner.host.v3.installs.keys().chain(self.containers.keys()).collect();
        let unnamed = here.into_iter().filter(|iid| !want.names(iid) && !want.removed.contains(iid));
        unnamed.map(|iid| Rest { iid: iid.clone(), status: at_rest(self.runner.tools.marks.mark(iid).as_ref()), forget: true }).collect()
    }

    /// Stops the containers of rests that run, and notes what they all are from now on.
    fn rest(&mut self, rests: Vec<Rest>) {
        let running = |iid: &str| self.containers.get(iid).is_some_and(|container| container.running);
        let to_stop: Vec<&str> = rests.iter().map(|rest| rest.iid.as_str()).filter(|iid| running(iid)).collect();
        let mut undone = at_once(&to_stop, |iid| runner::halt(self.runner.tools.engine, iid));
        for Rest { iid, status, forget } in &rests {
            if let Some(e) = undone.remove(iid.as_str()) {
                self.faults.take::<()>(Err(e.context(format!("stop {iid}"))));
                continue;
            }
            if to_stop.contains(&iid.as_str()) {
                (self.say)(&format!("{iid} is stopped."));
            }
            self.put_to_rest(iid, *status, *forget);
        }
    }

    fn put_to_rest(&mut self, iid: &str, status: Status, forget: bool) {
        let installs = &mut self.runner.host.v3.installs;
        let Some(entry) = installs.get_mut(iid) else { return };
        if forget {
            entry.last.take_if(|last| last.state != Outcome::Done);
        }
        if !entry.addr.is_empty() {
            entry.status = status;
        } else if entry.last.is_none() {
            // It was refused before it had anything here, and that was all there was to say of it.
            installs.remove(iid);
        }
    }

    /// Leaves iid as it is. That another build did not come up is forgotten, as want.json asks for this one
    /// now.
    fn keep(&mut self, iid: &str, wanted: &WantInstall) {
        let Some(entry) = self.runner.host.v3.installs.get_mut(iid) else { return };
        if !failed_before(wanted, entry.last.as_ref()) {
            entry.last.take_if(|last| last.state != Outcome::Done);
        }
    }

    /// Everything a start needs, before anything that runs is touched for one. Gives the builds that can be
    /// started, and those whose images are to be pulled first.
    fn prepare(&mut self, starts: Vec<Start>) -> (Vec<Trial>, Vec<Trial>) {
        let (mut here, mut to_pull) = (Vec::new(), Vec::new());
        for start in starts {
            let looked_at = self.look_at(&start);
            let Some((build, back, has_image)) = self.passed(&start.iid, &start.wanted, looked_at) else { continue };
            let trial = Trial::new(start, build, back, self.runner.tools.clock.now());
            if !has_image {
                to_pull.push(trial);
            } else if self.fetch(&trial) {
                here.push(trial);
            }
        }
        (here, to_pull)
    }

    /// Has here what the build of trial needs, and says whether it can be started.
    fn fetch(&mut self, trial: &Trial) -> bool {
        let (iid, wanted, seen) = (trial.iid.as_str(), &trial.wanted, trial.seen.as_ref());
        let launch = Launch { iid, build: &trial.build, holder: wanted.holder, status: Status::Starting, last: None };
        let fetched = self.runner.fetch(&launch, seen, self.say);
        if fetched.is_err() && self.runner.tools.marks.is_stopped_since(iid, seen) {
            let stopped = self.give_way(iid).map_err(|e| e.context(format!("stop {iid}")));
            self.faults.take(stopped);
            return false;
        }
        self.passed(iid, wanted, fetched).is_some()
    }

    /// What a step before the start of iid gave. A build that is refused is noted, and on the disk before
    /// the next one is looked at: an apply that is killed over a pull does not begin with this one again.
    fn passed<T>(&mut self, iid: &str, wanted: &WantInstall, step: Result<T, Trouble>) -> Option<T> {
        match step {
            Ok(given) => return Some(given),
            Err(Trouble::Build(failure)) => {
                (self.say)(&format!("{} is not started: {}", shown(iid, wanted), failure.error));
                self.note(iid, failure.last(self.r#gen, wanted));
                self.faults.take(self.runner.save());
            }
            Err(Trouble::Server(e)) => {
                self.faults.take::<()>(Err(e.context(format!("start {iid}"))));
            }
        }
        None
    }

    /// The build of a start, the one to go back to, and whether the image is here.
    fn look_at(&mut self, start: &Start) -> Result<(Build, Option<WayBack>, bool), Trouble> {
        let Start { iid, wanted, .. } = start;
        if self.others.contains(iid) {
            return Err(Failure::new(IID_TAKEN, format_args!("an addon of protocol 1 or 2 has the id {iid} on this server")).into());
        }
        let named = Named { digest: &wanted.digest, manifest_sha256: &wanted.manifest_sha256, version: Some(&wanted.version) };
        self.trusted(iid, wanted, &named)?;
        let build = Build::read(self.runner.root, &wanted.digest, &wanted.manifest_sha256)?;
        if build.runtime == Runtime::External && wanted.tier != Tier::Local {
            return Err(
                Failure::new(RUNTIME_UNSUPPORTED, "only an addon of the admin's own (local) is a process outside of a container").into()
            );
        }
        let back = self.way_back(iid, wanted)?;
        let has_image = self.runner.has_image(&build)?;
        Ok((build, back, has_image))
    }

    /// The build to go back to and whether it holds the bot. want.json says that of the build it asks for
    /// alone, and this host knows it of those that ran here.
    fn way_back(&mut self, iid: &str, wanted: &WantInstall) -> Result<Option<WayBack>, Trouble> {
        let Some(fallback) = &wanted.fallback else { return Ok(None) };
        let of_it = |failure: Failure| Failure::new(failure.code, format_args!("the build to go back to: {}", failure.error));
        let build = Build::read(self.runner.root, &fallback.digest, &fallback.manifest_sha256).map_err(of_it)?;
        let named = Named { digest: &fallback.digest, manifest_sha256: &fallback.manifest_sha256, version: None };
        match self.trusted(iid, wanted, &named) {
            Ok(()) => {}
            // The update may be what takes the place of a revoked build: it is started all the same.
            Err(Trouble::Build(failure)) => {
                (self.say)(&format!("{iid} has no build to go back to: {}", failure.error));
                return Ok(None);
            }
            Err(server) => return Err(server),
        }
        let held_bot = self.runner.ran(iid, &build.digest, &build.manifest_sha256);
        Ok(Some(WayBack { build, holder: held_bot.unwrap_or(wanted.holder) }))
    }

    /// Refuses an entry of want.json that is not in its form. The same entry in the next want.json is no
    /// news.
    fn refuse_unread(&mut self, iid: &str, invalid: Invalid) {
        let Invalid { error, rev, digest, manifest_sha256 } = invalid;
        let told = self.runner.entry(iid).and_then(|entry| entry.last.as_ref());
        let r#gen = told.map_or(self.r#gen, |told| told.r#gen);
        let last = Last { r#gen, rev, digest, manifest_sha256, state: Outcome::Refused, code: WANT_INVALID.to_owned(), error };
        if told != Some(&last) {
            (self.say)(&format!("{iid} is left as it is: its entry in want.json is not in its form: {}", last.error));
            self.note(iid, Last { r#gen: self.r#gen, ..last });
        }
    }

    /// Notes how a build went that does not run. What runs of the installation is what ran before, and goes
    /// on.
    fn note(&mut self, iid: &str, last: Last) {
        let runs = self.containers.get(iid).is_some_and(|container| container.running);
        let entry = self.runner.host.v3.installs.entry(iid.to_owned()).or_insert_with(|| refusal(None));
        entry.last = Some(last);
        if !runs && entry.runtime != Some(RuntimeType::External) {
            entry.status = Status::Failed;
        }
    }
}

/// An installation and the version of the build for the admin's terminal; the version is the panel's
/// text.
fn shown(iid: &str, wanted: &WantInstall) -> String {
    format!("{iid} {}", one_line(&wanted.version))
}
