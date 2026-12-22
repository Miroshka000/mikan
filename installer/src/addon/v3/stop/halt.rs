//! One container that Docker is to stop.

use std::path::Path;
use std::time::Duration;

use anyhow::Result;

use crate::addon::r#gen::CONTAINER_STOP_GRACE_SECS;
use crate::addon::v3::engine::Engine;
use crate::addon::v3::faults::Faults;
use crate::addon::v3::stops::{self, Request};

/// A stop whose container still runs, for all that is known.
pub struct Halt {
    request: Request,
    /// It has a mark. A stop on a full disk has none, and is one all the same.
    marked: bool,
}

/// What has become of it.
pub struct Halted {
    pub request: Request,
    /// The container does not run.
    pub stopped: bool,
    /// What Docker did not do.
    pub fault: Result<()>,
}

impl Halt {
    /// One that has just been made, on the server at root.
    pub fn new(root: &Path, request: Request) -> Self {
        Self { marked: stops::held(root, request.iid()), request }
    }

    /// One of before, which is known by its mark.
    pub fn of_mark(request: Request) -> Self {
        Self { marked: true, request }
    }

    /// Has Docker end the container's process and not start it again by itself.
    pub fn run(self, root: &Path, engine: &dyn Engine) -> Halted {
        let mut faults = Faults::default();
        let mut stopped = self.holds(root) && self.end(root, engine, &mut faults);
        if self.holds(root) {
            faults.take(engine.update_restart_no(self.request.iid()));
        } else {
            stopped = false;
        }
        Halted { request: self.request, stopped, fault: faults.settle() }
    }

    /// Gives the process its time to end, and kills it when Docker does not say in time that it has.
    fn end(&self, root: &Path, engine: &dyn Engine, faults: &mut Faults) -> bool {
        let iid = self.request.iid();
        let Err(e) = engine.stop(iid, Duration::from_secs(CONTAINER_STOP_GRACE_SECS.into())) else { return true };
        if !self.holds(root) {
            return false;
        }
        crate::warn(&format!("mikan: {iid} did not stop and is killed: {e:#}"));
        faults.take(engine.kill(iid)).is_some()
    }

    /// Whether it is a stop still. A start the admin has asked for since takes the mark off, and the
    /// container there is then is that start's.
    fn holds(&self, root: &Path) -> bool {
        !self.marked || stops::held(root, self.request.iid())
    }
}
