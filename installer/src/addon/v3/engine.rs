//! What the host asks of Docker for the containers of addons v3, as a trait: the docker command on a
//! server (engine/cli.rs), and a stand-in for the tests of what starts and stops them
//! (engine/fake.rs). A container goes by the id of its installation; its name in Docker and its
//! labels are made here alone.

#![cfg_attr(not(test), expect(dead_code, reason = "installations are started by later parts of step 6 (§19)"))]

pub mod cli;
#[cfg(test)]
pub mod fake;
mod inspect;
mod manifest;

use std::path::Path;
use std::time::Duration;

use anyhow::Result;

use super::image::RunRef;

/// The labels of a container: whose it is, and the epoch it was made for.
pub const LABEL_IID: &str = "mikan.iid";
pub const LABEL_EPOCH: &str = "mikan.epoch";

/// The name of an installation's container in Docker.
pub fn container_name(iid: &str) -> String {
    format!("mikan-addon-{iid}")
}

/// How much less is free now than before, on the disk that gave the most (Engine::disks_free).
pub fn taken(before: &[u64], now: &[u64]) -> u64 {
    before.iter().zip(now).map(|(before, now)| before.saturating_sub(*now)).max().unwrap_or_default()
}

/// A container of addons v3 as Docker has it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Container {
    pub iid: String,
    /// The epoch of its label; 0 for one that is no number.
    pub epoch: u64,
    /// Docker's own id: a container made anew has another one, and its restarts count from 0 again.
    pub id: String,
    /// It has a process, or Docker is about to start one again (restarting).
    pub running: bool,
    pub restarting: bool,
    pub restarts: u32,
    /// Its last process was killed for want of memory.
    pub oom_killed: bool,
    /// When it was started last, in unix milliseconds; 0 for never.
    pub started_at: u64,
}

/// Docker, as far as the containers of addons v3 need it. Every call has a time limit, so a Docker
/// that hangs holds nobody up for good: kill, update_restart_no and image_present take no longer than
/// docker::ASK_LIMIT, the others have that of the engine. stop, kill, rm and update_restart_no leave
/// a container as they say, and one that is not there is so already: that is no error.
///
/// The calls may be made from several threads at once.
pub trait Engine: Sync {
    /// Makes the installation's container by the compose file, anew if there was one, and starts it.
    /// One installation a call: a container that does not start is no other's trouble.
    fn up(&self, iid: &str) -> Result<()>;

    /// Asks the container's process to end, and kills it when it has not after grace.
    fn stop(&self, iid: &str, grace: Duration) -> Result<()>;

    fn kill(&self, iid: &str) -> Result<()>;

    /// Takes the container away, running or not, and any volume Docker made for it.
    fn rm(&self, iid: &str) -> Result<()>;

    /// Docker does not start the container by itself any more: not after a crash and not after its own
    /// restart. up makes one that it does.
    fn update_restart_no(&self, iid: &str) -> Result<()>;

    /// Every container of addons v3 there is, running or not.
    fn inspect(&self) -> Result<Vec<Container>>;

    /// Whether the image is here. A Docker that does not say is an error, and no word of the image.
    fn image_present(&self, image: &RunRef) -> Result<bool>;

    /// The VOLUMEs of an image that is here, as its config has them.
    fn image_volumes(&self, image: &RunRef) -> Result<Vec<String>>;

    /// The compressed layers of the image for this server's platform, together, in bytes: what its
    /// registry says of it. Nothing is pulled.
    fn manifest_size(&self, image: &RunRef) -> Result<u64>;

    /// The bytes free where Docker keeps its images: of the fuller disk when it has them on two.
    fn disk_free(&self) -> Result<u64>;

    /// Those of each of its disks, always in one order: a pull may fill the one that has more free.
    fn disks_free(&self) -> Result<Vec<u64>> {
        Ok(vec![self.disk_free()?])
    }

    /// Whether a pull writes to the disk path is on, which then needs the room for both.
    fn pulls_onto(&self, _path: &Path) -> Result<bool> {
        Ok(true)
    }

    /// Pulls the image for as long as go_on, which is asked every second, says so. What a pull that
    /// was stopped wrote is taken off the disk before it returns, or the error says that it is not.
    fn pull(&self, image: &RunRef, go_on: &mut dyn FnMut() -> bool) -> Result<()>;
}
