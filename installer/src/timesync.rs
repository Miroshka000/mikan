//! The server's clock kept right (#374). TLS, REALITY and Let's Encrypt refuse a clock that is
//! off by more than a little, and a fresh VPS sometimes comes with its synchronization off: the
//! installer turns it on, where the system lets it, rather than only advise it. A clock that is
//! synchronized, or that a time service already keeps, is left alone; a container's clock is
//! its host's. Nothing here stops the install: what could not be done is said, with the
//! command that does it.

use std::process::Command;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use crate::system;

/// The time services an admin may have put in, which systemd does not hand to timedatectl
/// (CanNTP=no), in the order they are tried.
const SERVICES: [&str; 6] = ["chrony", "chronyd", "ntpsec", "ntp", "ntpd", "openntpd"];

/// systemd's own time service: the one put in where there is none.
const TIMESYNCD: &str = "systemd-timesyncd";

/// How long the install waits for a clock just set going to be synchronized.
const SETTLE: Duration = Duration::from_secs(15);

/// What timedatectl says of the clock.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
struct State {
    /// NTP: the synchronization is on.
    on: bool,
    /// NTPSynchronized: the clock is synchronized now.
    synced: bool,
    /// CanNTP: systemd has a time service to turn on.
    can: bool,
}

/// The State in the lines of `timedatectl show` (NTP=yes, …).
fn parse(text: &str) -> State {
    let mut s = State::default();
    for line in text.lines() {
        let Some((key, value)) = line.split_once('=') else { continue };
        let yes = value.trim() == "yes";
        match key.trim() {
            "NTP" => s.on = yes,
            "NTPSynchronized" => s.synced = yes,
            "CanNTP" => s.can = yes,
            _ => {}
        }
    }
    s
}

/// The clock as timedatectl tells it; None without timedatectl (no systemd).
fn state() -> Option<State> {
    system::output("timedatectl", &["show"]).map(|t| parse(&t))
}

/// What the install did about the clock.
#[derive(Debug, PartialEq, Eq)]
enum Done {
    /// Synchronized already: left alone.
    Synced,
    /// The system does not say: no timedatectl.
    Unknown,
    /// A container, of this kind: its host keeps the clock.
    Container(String),
    /// The synchronization was on and the clock is still catching up.
    Catching,
    /// Turned on by this (a command, a service), and whether the clock got synchronized
    /// while the install waited.
    TurnedOn(String, bool),
    /// Could not be turned on, for this reason.
    Failed(String),
}

/// The step's note: what became of the clock, and what to do where nothing could be done.
fn note(done: &Done) -> String {
    match done {
        Done::Synced => "synchronized".into(),
        Done::Unknown => "no timedatectl: keep the clock synchronized, TLS and REALITY need the right time".into(),
        Done::Container(kind) => format!("{kind} container: its host keeps the clock"),
        Done::Catching => "synchronization is on, the clock is catching up".into(),
        Done::TurnedOn(how, true) => format!("synchronization turned on ({how}), synchronized"),
        Done::TurnedOn(how, false) => format!("synchronization turned on ({how}), the clock is catching up"),
        Done::Failed(why) => format!("not synchronized and could not be turned on ({why}): timedatectl set-ntp true"),
    }
}

/// Turns the clock's synchronization on where it is off, and says what became of it.
pub fn ensure(log: &mut dyn FnMut(&str)) -> String {
    note(&settle(log))
}

fn settle(log: &mut dyn FnMut(&str)) -> Done {
    let Some(now) = state() else { return Done::Unknown };
    if now.synced {
        return Done::Synced;
    }
    // A container cannot set the clock (no CAP_SYS_TIME); its host keeps it.
    if let Some(kind) = system::output("systemd-detect-virt", &["--container"]).map(|k| k.trim().to_owned()).filter(|k| !k.is_empty()) {
        return Done::Container(kind);
    }
    if now.on {
        return if wait_synced() { Done::Synced } else { Done::Catching };
    }
    let how = if now.can {
        system::run_quiet("timedatectl", &["set-ntp", "true"]).map(|()| "timedatectl set-ntp true".to_owned())
    } else {
        start_service(log)
    };
    match how {
        Ok(how) => Done::TurnedOn(how, wait_synced()),
        Err(e) => Done::Failed(format!("{e:#}")),
    }
}

/// Waits a little for the clock to be synchronized: whether it is.
fn wait_synced() -> bool {
    let start = Instant::now();
    loop {
        if state().is_some_and(|s| s.synced) {
            return true;
        }
        if start.elapsed() >= SETTLE {
            return false;
        }
        thread::sleep(Duration::from_secs(1));
    }
}

/// A time service where systemd offers none to timedatectl: one the admin put in is started,
/// and with none systemd's own is put in from the package manager. Its name.
fn start_service(log: &mut dyn FnMut(&str)) -> Result<String> {
    if let Some(unit) = SERVICES.into_iter().find(|u| unit_exists(u)) {
        system::run_quiet("systemctl", &["enable", "--now", unit])?;
        return Ok(unit.to_owned());
    }
    if !system::succeeds("apt-get", &["--version"]) {
        bail!("no time service, and no apt-get to put one in");
    }
    // The lists of a fresh image may not have it yet.
    if apt(&["install", "-y", "--no-install-recommends", TIMESYNCD], log).is_err() {
        apt(&["update"], log).context("apt-get update")?;
        apt(&["install", "-y", "--no-install-recommends", TIMESYNCD], log)?;
    }
    system::run_quiet("timedatectl", &["set-ntp", "true"])?;
    Ok(TIMESYNCD.to_owned())
}

/// Whether systemd has a unit of this name (or an alias of one).
fn unit_exists(unit: &str) -> bool {
    system::succeeds("systemctl", &["cat", &format!("{unit}.service")])
}

fn apt(args: &[&str], log: &mut dyn FnMut(&str)) -> Result<()> {
    let mut cmd = Command::new("apt-get");
    cmd.args(args).env("DEBIAN_FRONTEND", "noninteractive");
    crate::docker::stream_with(cmd, None, Some(Duration::from_secs(10 * 60)), log)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn what_timedatectl_says() {
        let text = "Timezone=Etc/UTC\nLocalRTC=no\nCanNTP=yes\nNTP=no\nNTPSynchronized=no\nTimeUSec=Sun 2026-12-13 12:00:00 UTC\n";
        assert_eq!(parse(text), State { on: false, synced: false, can: true });
        assert_eq!(parse("NTP=yes\nNTPSynchronized=yes\n"), State { on: true, synced: true, can: false });
        assert_eq!(parse(""), State::default());
        assert_eq!(parse("NTP = yes \n garbage"), State { on: true, ..State::default() });
    }

    // What the admin reads beside the step: a clock left alone, turned on, or the command to
    // turn it on where the installer could not.
    #[test]
    fn the_notes() {
        assert_eq!(note(&Done::Synced), "synchronized");
        assert_eq!(note(&Done::Container("lxc".into())), "lxc container: its host keeps the clock");
        assert_eq!(
            note(&Done::TurnedOn("timedatectl set-ntp true".into(), true)),
            "synchronization turned on (timedatectl set-ntp true), synchronized"
        );
        assert!(note(&Done::TurnedOn(TIMESYNCD.into(), false)).ends_with("catching up"));
        assert!(note(&Done::Failed("no apt-get".into())).ends_with("timedatectl set-ntp true"));
        assert!(note(&Done::Unknown).contains("keep the clock synchronized"));
    }
}
