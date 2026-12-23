//! The start of a build, until it is up or given up. All that an apply starts are waited for together:
//! each has its own time for the handshake.

use std::time::{Duration, Instant};

use anyhow::Result;

use super::step::at_rest;
use super::{Round, Start, shown};
use crate::addon::r#gen::{HANDSHAKE_WAIT_SECS, Last, START_ATTEMPTS, Status, Stop, WantInstall};
use crate::addon::v3::build::{Build, Runtime};
use crate::addon::v3::engine::container_name;
use crate::addon::v3::failure::{Failure, NO_HANDSHAKE, START_FAILED, done};
use crate::addon::v3::handshake::shaken;
use crate::addon::v3::runner::{Launch, Trouble};

/// How long a build has for its handshake after each start.
const WAIT: Duration = Duration::from_secs(HANDSHAKE_WAIT_SECS);

/// How often the host looks for it.
const POLL: Duration = Duration::from_millis(500);

pub struct Trial {
    pub iid: String,
    pub wanted: WantInstall,
    /// The mark of iid when want.json was looked at: any other is of a stop since.
    pub seen: Option<Stop>,
    pub build: Build,
    back: Option<WayBack>,
    /// How often the build was started.
    starts: u32,
    /// When the time for the handshake is over.
    until: Instant,
}

/// The build to go back to.
pub struct WayBack {
    pub build: Build,
    /// It holds the bot.
    pub holder: bool,
}

impl Trial {
    pub fn new(start: Start, build: Build, back: Option<WayBack>, now: Instant) -> Self {
        let Start { iid, wanted, seen } = start;
        Self { iid, wanted, seen, build, back, starts: 0, until: now }
    }
}

impl Round<'_, '_> {
    /// Starts every one of trials and waits until each is over. What the server is to blame for ends its
    /// trial alone, and a later apply begins that anew.
    pub fn try_all(&mut self, trials: Vec<Trial>) {
        let mut waiting = self.each(trials, Self::begin);
        while !waiting.is_empty() {
            self.runner.tools.clock.sleep(POLL);
            waiting = self.each(waiting, Self::look);
        }
    }

    /// Takes every trial one step on. Gives those that are not over.
    fn each(&mut self, trials: Vec<Trial>, step: fn(&mut Self, Trial) -> Result<Option<Trial>>) -> Vec<Trial> {
        let mut going = Vec::new();
        for trial in trials {
            let what = format!("start {}", trial.iid);
            let next = step(self, trial).map_err(|e| e.context(what));
            going.extend(self.faults.take(next).flatten());
        }
        going
    }

    /// Takes off the mark the admin's Start names, and starts the build. Any other mark holds, and
    /// Runner::start sees it.
    fn begin(&mut self, trial: Trial) -> Result<Option<Trial>> {
        let (iid, marks) = (&trial.iid, &mut self.runner.tools.marks);
        let free = !marks.is_stopped(iid) || marks.lift(iid, &trial.wanted.lift, self.r#gen, trial.seen.as_ref())?;
        if free && trial.build.runtime != Runtime::External {
            (self.say)(&format!("Starting {}", shown(&trial.iid, &trial.wanted)));
        }
        self.start(trial)
    }

    /// Starts the build once more, or as many times as it has left while its container does not even start.
    fn start(&mut self, mut trial: Trial) -> Result<Option<Trial>> {
        loop {
            trial.starts += 1;
            let launch = Launch { iid: &trial.iid, build: &trial.build, holder: trial.wanted.holder, status: Status::Starting, last: None };
            let failure = match self.runner.start(&launch, self.say) {
                Ok(true) if trial.build.runtime == Runtime::External => return self.is_up(&trial),
                Ok(true) => {
                    trial.until = self.runner.tools.clock.now() + WAIT;
                    return Ok(Some(trial));
                }
                Ok(false) => return self.rest_held(&trial.iid),
                Err(Trouble::Server(e)) => return Err(e),
                Err(Trouble::Build(failure)) => failure,
            };
            if failure.code != START_FAILED || trial.starts >= START_ATTEMPTS {
                return self.give_up(&trial, &failure);
            }
            self.say_again(&trial, &failure);
        }
    }

    /// Looks whether the build has shaken hands, or its time is over.
    fn look(&mut self, trial: Trial) -> Result<Option<Trial>> {
        if self.runner.held(&trial.iid) {
            return self.give_way(&trial.iid);
        }
        let word = self.runner.entry(&trial.iid).map_or(Ok(false), |entry| shaken(self.runner.root, &trial.iid, entry));
        if matches!(word, Ok(true)) {
            return self.is_up(&trial);
        }
        if self.runner.tools.clock.now() < trial.until {
            return Ok(Some(trial));
        }
        let failure = self.silence(&trial, word.err());
        if trial.starts >= START_ATTEMPTS {
            return self.give_up(&trial, &failure);
        }
        self.say_again(&trial, &failure);
        self.start(trial)
    }

    fn say_again(&mut self, trial: &Trial, failure: &Failure) {
        (self.say)(&format!("{} did not come up: {}. It is started once more", shown(&trial.iid, &trial.wanted), failure.error));
    }

    /// Why no handshake came, as far as this server can tell. The container goes with the next start, and
    /// all that Docker knows of it.
    fn silence(&self, trial: &Trial, unread: Option<anyhow::Error>) -> Failure {
        let mut error = format!("no handshake in {HANDSHAKE_WAIT_SECS} s");
        if trial.starts > 1 {
            error += &format!(", {} times", trial.starts);
        }
        if let Some(container) = self.runner.containers().ok().and_then(|mut all| all.remove(&trial.iid)) {
            if container.restarts > 0 {
                error += &format!("; its container restarted {} times", container.restarts);
            }
            if container.oom_killed {
                error += "; it ran out of memory";
            }
        }
        if let Some(e) = unread {
            error += &format!("; {e:#}");
        }
        Failure::new(NO_HANDSHAKE, error)
    }

    fn is_up(&mut self, trial: &Trial) -> Result<Option<Trial>> {
        let how = if trial.build.runtime == Runtime::External { "is installed, its process is yours to start" } else { "runs" };
        (self.say)(&format!("{} {how}.", shown(&trial.iid, &trial.wanted)));
        self.end(&trial.iid, Status::Running, done(self.r#gen, &trial.wanted))
    }

    /// The build did not come up: the one to go back to runs in its place, or nothing does.
    fn give_up(&mut self, trial: &Trial, failure: &Failure) -> Result<Option<Trial>> {
        let (iid, what) = (trial.iid.as_str(), shown(&trial.iid, &trial.wanted));
        let mut last = failure.last(self.r#gen, &trial.wanted);
        let Some(WayBack { build, holder }) = &trial.back else {
            let logs = container_name(iid);
            (self.say)(&format!("{what} did not come up: {}. It is left stopped, see docker logs {logs}", failure.error));
            return self.leave(iid, last);
        };
        (self.say)(&format!("{what} did not come up: {}. Going back to the build before", failure.error));
        // Nobody waits for its handshake: there is no other build to go back to.
        let launch = Launch { iid, build, holder: *holder, status: Status::Running, last: Some(last.clone()) };
        match self.runner.start(&launch, self.say) {
            Ok(true) => self.end(iid, Status::Running, last),
            Ok(false) => {
                self.note(iid, last);
                self.rest_held(iid)
            }
            Err(Trouble::Server(e)) => Err(e),
            Err(Trouble::Build(back)) => {
                (self.say)(&format!("{iid} is left stopped: the build before did not start again: {}", back.error));
                last.error =
                    Failure::new(START_FAILED, format_args!("{}; the build before did not start again: {}", last.error, back.error)).error;
                self.leave(iid, last)
            }
        }
    }

    /// Stops what was started of iid. The container stays, for the admin to look into.
    fn leave(&mut self, iid: &str, last: Last) -> Result<Option<Trial>> {
        self.faults.take(self.runner.halt(iid).map_err(|e| e.context(format!("stop {iid}"))));
        self.containers.remove(iid);
        self.note(iid, last);
        self.runner.save()?;
        Ok(None)
    }

    /// A stop of iid has come since: whatever of it runs ends.
    pub fn give_way(&mut self, iid: &str) -> Result<Option<Trial>> {
        self.runner.halt(iid)?;
        self.rest_held(iid)
    }

    /// A stop holds iid, so its trial is over, and there is nothing to say of the build.
    fn rest_held(&mut self, iid: &str) -> Result<Option<Trial>> {
        (self.say)(&format!("{iid} is held stopped: it is not started"));
        let status = at_rest(self.runner.tools.marks.mark(iid).as_ref());
        self.put_to_rest(iid, status, false);
        self.runner.save()?;
        Ok(None)
    }

    /// Notes what the installation is after its trial, and how the build of want.json went.
    fn end(&mut self, iid: &str, status: Status, last: Last) -> Result<Option<Trial>> {
        if let Some(entry) = self.runner.host.v3.installs.get_mut(iid) {
            entry.status = status;
            entry.last = Some(last);
        }
        self.runner.save()?;
        self.runner.forget_before(iid)?;
        Ok(None)
    }
}
