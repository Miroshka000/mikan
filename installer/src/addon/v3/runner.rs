//! The steps that start and stop the installations of addons v3, which an apply of want.json, a
//! restore and new tokens share. Whoever has a Runner holds the shared lock (crate::lock).
//!
//! A start is in this order, and every step leaves behind what the next one of any command goes by:
//!
//!   the image is here, the bridge and its tables are in place    nothing that runs is touched before
//!   the container before has ended      its process would find the new tokens in its directory
//!   the state has the new epoch         the panel knows the tokens by the first handshake
//!   the files of the tokens are there   Docker starts no container without them
//!   docker compose up
//!   no stop has come since              else what was started is stopped again (stops)

use std::collections::BTreeMap;
use std::path::Path;
use std::sync::mpsc;
use std::thread;
use std::time::Duration;

use anyhow::Result;

use super::alloc::{self, Place};
use super::build::{Build, Runtime};
use super::compose::{self, ContainerSpec, Limits};
use super::creds::{Files, Tokens, user};
use super::engine::cli::Docker;
use super::engine::{Container, Engine};
use super::failure::Failure;
use super::handshake::{Clock, Uptime};
use super::image::{self, RunRef};
use super::nft::Tables;
use super::sound::refusal;
use super::state::{self, HostState};
use super::stops::Marks;
use super::trust::chain::Origins;
use super::{Net, bridge, enabled};
use crate::DIR;
use crate::addon::r#gen::{CONTAINER_STOP_GRACE_SECS, EXTERNAL_ADDR, Last, RuntimeType, StateInstall, StateV3, Status};
use crate::config::Config;
use crate::nft::Nft;

#[cfg(test)]
pub mod stand;
mod trouble;

pub use trouble::Trouble;

/// How long the process of a container has to end by itself.
pub const STOP_GRACE: Duration = Duration::from_secs(CONTAINER_STOP_GRACE_SECS as u64);

/// How many docker commands run at once.
const AT_ONCE: usize = 8;

/// What the steps are made with: this server's, or a test's.
pub struct Tools<'a> {
    pub engine: &'a dyn Engine,
    pub files: Files<'a>,
    pub marks: Marks<'a>,
    pub clock: &'a dyn Clock,
    /// The keys the chains of trust hang on.
    pub origins: &'a Origins,
    /// Has the bridge in Docker, as mikan makes it (bridge::ensure).
    pub bridge: &'a dyn Fn(&Net) -> Result<()>,
}

/// The installations of a server and what they are run with.
pub struct Runner<'a> {
    pub root: &'a Path,
    pub host: HostState,
    pub tools: Tools<'a>,
    net: Net,
    /// The keys of v3 as they are on the disk; None when they are to be written in any case.
    saved: Option<StateV3>,
}

/// A build to start as an installation.
pub struct Launch<'b> {
    pub iid: &'b str,
    pub build: &'b Build,
    /// It holds the bot, so it gets a token and the address of the Bot API.
    pub holder: bool,
    /// What the state has of it from the start on: Starting where an apply waits for its handshake, and
    /// Running where nobody does. Whoever finds no container where one is to run starts it anew, so a
    /// command that is cut short leaves nothing down for good.
    pub status: Status,
    /// How the last build of want.json went, which may be another one than this.
    pub last: Option<Last>,
}

/// Runs work on this server. Where addons v3 are off there is nothing to work on.
pub fn here(work: impl FnOnce(&mut Runner) -> Result<()>) -> Result<()> {
    let root = Path::new(DIR);
    let config = Config::load(root)?;
    if !enabled(&config) {
        return Ok(());
    }
    let (mut nft, engine, origins) = (Nft, Docker::default(), Origins::of_build()?);
    let tools = Tools {
        engine: &engine,
        files: Files::here(),
        marks: Marks::here(&mut nft),
        clock: &Uptime,
        origins: &origins,
        bridge: &bridge::ensure,
    };
    work(&mut Runner::new(root, Net::from_config(&config)?, tools)?)
}

impl<'a> Runner<'a> {
    pub fn new(root: &'a Path, net: Net, tools: Tools<'a>) -> Result<Self> {
        let host = state::load(root, &net)?;
        let saved = Some(host.v3.clone());
        Ok(Self { root, host, tools, net, saved })
    }

    /// Writes the state, unless the disk has it as it is.
    pub fn save(&mut self) -> Result<()> {
        if self.saved.as_ref() != Some(&self.host.v3) {
            state::save(&mut self.host)?;
            self.saved = Some(self.host.v3.clone());
        }
        Ok(())
    }

    /// Has the next save write the state whatever it says.
    pub fn save_anyway(&mut self) {
        self.saved = None;
    }

    pub fn entry(&self, iid: &str) -> Option<&StateInstall> {
        self.host.v3.installs.get(iid)
    }

    pub fn set_status(&mut self, iid: &str, status: Status) {
        if let Some(entry) = self.host.v3.installs.get_mut(iid) {
            entry.status = status;
        }
    }

    /// Whether a stop holds iid.
    pub fn held(&self, iid: &str) -> bool {
        self.tools.marks.is_stopped(iid)
    }

    /// The containers of addons v3 as Docker has them, by installation.
    pub fn containers(&self) -> Result<BTreeMap<String, Container>> {
        Ok(self.tools.engine.inspect()?.into_iter().map(|container| (container.iid.clone(), container)).collect())
    }

    /// Has the bridge and its tables in place, without which no container may run.
    pub fn ground(&mut self) -> Result<()> {
        (self.tools.bridge)(&self.net)?;
        Tables::here(&self.net).reconcile(&mut self.tools.marks).map(drop)
    }

    /// Has here what the start of build needs, while whatever runs of the installation runs on: its
    /// place on the bridge and its image.
    pub fn fetch(&mut self, launch: &Launch, say: &mut dyn FnMut(&str)) -> Result<(), Trouble> {
        let Runtime::Container { image, .. } = &launch.build.runtime else { return Ok(()) };
        self.ground()?;
        let place = alloc::assign(&mut self.host, launch.iid)?;
        if let Err(fault) = image::ready(self.tools.engine, image, say) {
            self.register(launch, place);
            return Err(fault.into());
        }
        Ok(())
    }

    /// Starts a build in the place of what ran before, a container in an epoch of its own. false when
    /// a stop holds the installation, from before or from since: then nothing of it runs.
    pub fn start(&mut self, launch: &Launch, say: &mut dyn FnMut(&str)) -> Result<bool, Trouble> {
        match &launch.build.runtime {
            Runtime::Container { image, limits } => self.start_container(launch, image, *limits, say),
            Runtime::External => self.admit(launch, say),
        }
    }

    fn start_container(&mut self, launch: &Launch, image: &RunRef, limits: Limits, say: &mut dyn FnMut(&str)) -> Result<bool, Trouble> {
        let (iid, holder) = (launch.iid, launch.holder);
        let volumes = image::ready(self.tools.engine, image, say)?;
        self.ground()?;
        let place = alloc::assign(&mut self.host, iid)?;
        if self.held(iid) {
            self.halt(iid)?;
            return Ok(false);
        }
        self.tools.engine.stop(iid, STOP_GRACE)?;
        let entry = StateInstall { status: launch.status, ..of_container(launch, place) };
        let epoch = self.issue(iid, entry, holder, place.uid)?;
        let spec = ContainerSpec { iid: iid.to_owned(), epoch, place, holder, image: image.clone(), limits, volumes };
        compose::write(self.root, &self.net, &[spec])?;
        self.tools.engine.up(iid).map_err(|e| Failure::of_start(&e))?;
        if self.held(iid) {
            self.halt(iid)?;
            return Ok(false);
        }
        Ok(true)
    }

    /// Takes the admin's own process for the installation. mikan starts nothing, so the process keeps
    /// the epoch and the tokens it has: its next handshake is of this build. One this server had before
    /// addons v3 were switched off gets new tokens, for the user it had.
    fn admit(&mut self, launch: &Launch, say: &mut dyn FnMut(&str)) -> Result<bool, Trouble> {
        let iid = launch.iid;
        if self.held(iid) {
            return Ok(false);
        }
        let there = self.entry(iid).filter(|entry| entry.runtime == Some(RuntimeType::External)).cloned();
        let holder = there.as_ref().map_or(launch.holder, holds_bot);
        let mut remembered = false;
        let before = match there {
            Some(entry) => entry,
            None => {
                // It may have been a container before, whose place and files are none of a process.
                self.tools.engine.stop(iid, STOP_GRACE)?;
                self.tools.engine.rm(iid)?;
                self.tools.files.remove(iid)?;
                let epoch = alloc::next_epoch(&mut self.host, iid);
                let owner = self.host.floor.owner(iid).to_owned();
                remembered = !owner.is_empty();
                StateInstall { runtime: Some(RuntimeType::External), owner, addr: EXTERNAL_ADDR.to_owned(), epoch, ..refusal(None) }
            }
        };
        let entry = StateInstall {
            digest: launch.build.digest.clone(),
            manifest_sha256: launch.build.manifest_sha256.clone(),
            status: Status::Running,
            last: launch.last.clone(),
            ..before
        };
        self.host.v3.installs.insert(iid.to_owned(), entry);
        self.save()?;
        self.reissue(iid, holder, say);
        if let Some(entry) = self.entry(iid).filter(|entry| remembered && !entry.bootstrap_sha256.is_empty()) {
            say(&format!("{iid} has new tokens for {}, as it had before addons v3 were off: restart its process", entry.owner));
        }
        Ok(true)
    }

    /// Gives an external process whose files are gone, as after a reboot, new ones for the same user. One
    /// the admin has asked no credentials for has none to get back. The process is the admin's and runs
    /// or not whatever becomes of its files, so an error is said and no more.
    pub fn reissue(&mut self, iid: &str, holder: bool, say: &mut dyn FnMut(&str)) {
        if let Err(e) = self.renew_lost(iid, holder) {
            say(&format!("{iid} has no tokens until mikan addon credentials gives it new ones: {e:#}"));
        }
    }

    fn renew_lost(&mut self, iid: &str, holder: bool) -> Result<()> {
        let Some(entry) = self.entry(iid).filter(|entry| !entry.owner.is_empty()).cloned() else { return Ok(()) };
        if self.tools.files.current(iid, &entry)?.is_some() {
            return Ok(());
        }
        let reader = user::uid(&entry.owner)?;
        self.issue(iid, entry, holder, reader)?;
        Ok(())
    }

    /// Begins an epoch of iid: entry gets it with the hashes of new tokens, and is on the disk before the
    /// files are in place. Whoever reads a new file finds a panel that knows the token in it.
    pub fn issue(&mut self, iid: &str, mut entry: StateInstall, holder: bool, reader: u32) -> Result<u64> {
        let tokens = Tokens::draw(holder)?;
        let epoch = alloc::next_epoch(&mut self.host, iid);
        entry.epoch = epoch;
        tokens.note(&mut entry);
        let staged = self.tools.files.stage(iid, &tokens, reader)?;
        self.host.v3.installs.insert(iid.to_owned(), entry);
        self.save()?;
        staged.publish()?;
        Ok(epoch)
    }

    /// Notes the place of a container that was not started even once, and the build it was to run: the
    /// panel knows an installation by these.
    fn register(&mut self, launch: &Launch, place: Place) {
        if self.entry(launch.iid).is_some_and(|entry| !entry.addr.is_empty()) {
            return;
        }
        let epoch = alloc::next_epoch(&mut self.host, launch.iid);
        self.host.v3.installs.insert(launch.iid.to_owned(), StateInstall { epoch, ..of_container(launch, place) });
    }

    /// Stops the container of iid, and Docker does not start it again by itself.
    pub fn halt(&self, iid: &str) -> Result<()> {
        halt(self.tools.engine, iid)
    }

    /// Takes away all this server has of iid, for good; what is gone already is no error. Its address is
    /// free for another once no stop is on it, and no sooner.
    pub fn remove(&mut self, iid: &str, container: bool) -> Result<()> {
        if container {
            self.tools.engine.rm(iid)?;
        }
        self.tools.files.remove(iid)?;
        self.tools.marks.clear(iid)?;
        let on_record = !self.host.floor.owner(iid).is_empty();
        if on_record || self.host.v3.installs.contains_key(iid) || self.host.unsound.contains_key(iid) {
            alloc::release(&mut self.host, iid);
            self.save_anyway();
        }
        Ok(())
    }
}

/// The entry of a container at place that has not been started: it has no epoch and no tokens yet.
fn of_container(launch: &Launch, place: Place) -> StateInstall {
    StateInstall {
        runtime: Some(RuntimeType::Container),
        uid: place.uid,
        addr: place.addr.to_string(),
        digest: launch.build.digest.clone(),
        manifest_sha256: launch.build.manifest_sha256.clone(),
        ..refusal(launch.last.clone())
    }
}

/// Whether an installation runs, as the state has it, or a start of it has not been seen to its end.
pub fn is_to_run(entry: &StateInstall) -> bool {
    matches!(entry.status, Status::Running | Status::Starting)
}

/// Whether the tokens of an entry are those of the bot's holder.
pub fn holds_bot(entry: &StateInstall) -> bool {
    !entry.bot_token_sha256.is_empty()
}

/// Runner::halt, for who has no more than an engine.
pub fn halt(engine: &dyn Engine, iid: &str) -> Result<()> {
    engine.stop(iid, STOP_GRACE)?;
    engine.update_restart_no(iid)
}

/// Does work for every one of iids, several at a time, as a stop takes a container up to STOP_GRACE.
/// Gives the errors.
pub fn at_once<'i>(iids: &[&'i str], work: impl Fn(&str) -> Result<()> + Sync) -> BTreeMap<&'i str, anyhow::Error> {
    let mut errors = BTreeMap::new();
    for some in iids.chunks(AT_ONCE) {
        let (tell, told) = mpsc::channel();
        thread::scope(|scope| {
            for &iid in some {
                let (tell, work) = (tell.clone(), &work);
                scope.spawn(move || tell.send((iid, work(iid))));
            }
        });
        drop(tell);
        errors.extend(told.iter().filter_map(|(iid, done)| Some((iid, done.err()?))));
    }
    errors
}
