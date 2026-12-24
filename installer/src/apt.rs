//! apt-get, for the packages mikan installs on Ubuntu and Debian: Docker's and nft's. It waits for a
//! package manager that is at work, as a server just made mostly has one.

use std::process::Command;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Result, bail};

use crate::{docker, system};

/// apt that prints nothing for this long has lost its connection.
const IDLE: Duration = Duration::from_secs(15 * 60);

/// How long another package manager may be at work.
const BUSY: Duration = Duration::from_secs(10 * 60);

/// How often it is looked whether it has finished.
const LOOK: Duration = Duration::from_secs(5);

/// Waits until no package manager runs, and finishes what one left half done.
pub fn wait(say: &mut dyn FnMut(&str)) -> Result<()> {
    let start = Instant::now();
    let mut shown = String::new();
    while let Some(who) = system::dpkg_holder() {
        if start.elapsed() > BUSY {
            bail!("the package manager has been busy for {} minutes, {who}: wait for it to finish and run this again", BUSY.as_secs() / 60);
        }
        if who != shown {
            say(&format!("busy, {who}: waiting for it"));
            shown = who;
        }
        thread::sleep(LOOK);
    }
    if system::dpkg_unfinished() {
        say("finishing the hoster's half-done package setup");
        let _ = Command::new("dpkg")
            .args(["--configure", "-a", "--force-confdef", "--force-confold"])
            .env("DEBIAN_FRONTEND", "noninteractive")
            .output();
    }
    Ok(())
}

/// Runs apt-get, which asks nothing; line gets its output.
pub fn get(args: &[&str], line: &mut dyn FnMut(&str)) -> Result<()> {
    let mut cmd = Command::new("apt-get");
    cmd.args(args).env("DEBIAN_FRONTEND", "noninteractive");
    docker::stream_with(cmd, None, Some(IDLE), line)
}
