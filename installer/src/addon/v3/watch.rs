//! mikan addon net watch, which always runs (host/addon_units.rs): it hears of every change of the
//! ruleset from nft monitor and has the tables of addons v3 back in the same moment. What an event
//! says is not read: whatever it was, the watch looks at the tables themselves.

use std::path::Path;
use std::process::Command;
use std::sync::mpsc::{Receiver, RecvTimeoutError};
use std::thread;
use std::time::Duration;

use anyhow::{Result, bail};

use super::guard::{Guard, Isolation};
use super::stops::Marks;
use super::{health, stop};
use crate::nft::Nft;
use crate::{docker, host, system};

/// How often it looks without an event: the settings and the name servers change without one, and
/// nft monitor may miss some.
const IDLE: Duration = Duration::from_secs(10);

/// The least time between two looks. One flush is an event for every rule, and one look is enough for
/// all that has come meanwhile.
const LULL: Duration = Duration::from_millis(100);

/// How long it waits before it starts nft monitor anew. It does not end when nft is not there or does
/// not work: every look says so and holds the containers stopped.
const ANEW: Duration = Duration::from_secs(2);

/// Watches until it is killed.
pub fn watch(say: &mut dyn FnMut(&str)) -> Result<()> {
    if !system::is_root() {
        bail!("run as root: sudo mikan addon net watch");
    }
    let (engine, mut nft) = (stop::engine(), Nft);
    let mut marks = Marks::here(&mut nft);
    let mut watch = Watch { guard: Guard::renewing(&engine, &host::bring_addons_up_later), before: Isolation::Sound, say };
    loop {
        let mut monitor = Command::new("nft");
        monitor.arg("monitor");
        match docker::follow(monitor) {
            Ok((mut child, events)) => {
                watch.follow(&events, &mut marks);
                // It has closed its output, so it ends by itself or never does.
                let _ = child.kill();
                let ended = child.wait()?;
                (watch.say)(&format!("nft monitor has ended ({ended}) and is started anew."));
            }
            Err(e) => {
                (watch.say)(&format!("nft monitor does not start: {e:#}"));
                watch.look(&mut marks);
            }
        }
        thread::sleep(ANEW);
    }
}

struct Watch<'a> {
    guard: Guard<'a>,
    /// What the last look found: what stays as it is, is said once.
    before: Isolation,
    say: &'a mut dyn FnMut(&str),
}

impl Watch<'_> {
    /// Looks at once, and after every event until there are no more to come.
    fn follow(&mut self, events: &Receiver<String>, marks: &mut Marks) {
        loop {
            // Before the look: what comes during it may be of after it.
            while events.try_recv().is_ok() {}
            self.look(marks);
            thread::sleep(LULL);
            if events.recv_timeout(IDLE) == Err(RecvTimeoutError::Disconnected) {
                return;
            }
        }
    }

    fn look(&mut self, marks: &mut Marks) {
        let found = self.guard.look(marks);
        if found != self.before || matches!(found, Isolation::Restored(_)) {
            self.tell(&found, marks.root());
            self.before = found;
        }
    }

    fn tell(&mut self, found: &Isolation, root: &Path) {
        match found {
            Isolation::Off => (self.say)("Addons v3 are off: there is nothing to watch."),
            Isolation::Sound => {}
            Isolation::Restored(tables) => {
                (self.say)(&format!("The firewall tables of the addons were gone and are back: {}.", tables.join(", ")))
            }
            Isolation::Stale(why) => (self.say)(&format!("The firewall tables of the addons are not brought up to date: {why}")),
            Isolation::Lost(why) => {
                (self.say)(&format!("The addons are stopped, as their firewall tables cannot be put back: {why}"));
                if let Err(e) = health::note_lost(root, why) {
                    (self.say)(&format!("The panel is not told of it: {e:#}"));
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::mpsc;
    use std::time::Instant;

    use super::*;
    use crate::addon::v3::nft::{ADDONS, TABLES};
    use crate::addon::v3::runner::stand::Stand;
    use crate::nft::Firewall;

    /// What nft monitor prints of nft delete table, and of nft flush ruleset, as man nft has it.
    const DELETED: &str = "delete table inet mikan_addons\n# new generation 1171 by process 40312 (nft)\n";
    const FLUSHED: &str = "delete chain bridge mikan_addons forward\ndelete table bridge mikan_addons\n\
        delete element inet mikan_addons_stop stopped { 172.30.0.2 }\ndelete table inet mikan_addons_stop\n\
        delete table inet mikan_addons\ndelete table inet mikan_egress\n# new generation 1172 by process 40313 (nft)\n";

    #[track_caller]
    fn soon(what: &str, is: impl Fn() -> bool) {
        let began = Instant::now();
        while !is() {
            assert!(began.elapsed() < Duration::from_secs(5), "not in time: {what}");
            thread::sleep(Duration::from_millis(5));
        }
    }

    fn with_crm(name: &str) -> Stand {
        let stand = Stand::new(name);
        let a = stand.wanted("a", 1);
        stand.answers(&a);
        stand.want(&[("crm", &a)]);
        stand.applied();
        stand.docker.calls();
        stand
    }

    /// Watches the stand while another command does its things, whose events that one sends. Gives what
    /// the watch said.
    fn watched(stand: &Stand, other: impl FnOnce(&dyn Fn(&str)) + Send) -> Vec<String> {
        let (tell, events) = mpsc::channel();
        let mut said = Vec::new();
        let mut say = |line: &str| said.push(line.to_owned());
        thread::scope(|scope| {
            scope.spawn(move || other(&|text| text.lines().for_each(|line| tell.send(line.to_owned()).unwrap())));
            let (mut kernel, lock) = (stand.kernel.clone(), stand.lock());
            let guard = Guard::renewing(&stand.docker, &|| Ok(()));
            let mut watch = Watch { guard, before: Isolation::Sound, say: &mut say };
            watch.follow(&events, &mut Marks::of(&stand.root, &lock, &mut kernel));
        });
        said
    }

    #[test]
    fn what_an_event_takes_away_is_back_at_once() {
        let stand = with_crm("watch-back");
        let kernel = stand.kernel.clone();
        kernel.flush();
        let said = watched(&stand, move |send| {
            soon("the first look", || kernel.names().len() == TABLES.len());
            // past the look that put them in
            thread::sleep(LULL * 2);
            kernel.clone().apply(&format!("delete table {ADDONS}\n")).unwrap();
            send(DELETED);
            soon("one table", || kernel.names().len() == TABLES.len());
            thread::sleep(LULL * 2);
            kernel.flush();
            send(FLUSHED);
            soon("every table", || kernel.names().len() == TABLES.len());
        });
        let back = |tables: &[&str]| format!("The firewall tables of the addons were gone and are back: {}.", tables.join(", "));
        assert_eq!((&said[0], said.contains(&back(&[ADDONS]))), (&back(&TABLES), true), "{said:?}");
        assert!(stand.docker.calls().is_empty(), "nobody is stopped for it");
    }

    #[test]
    fn a_firewall_that_takes_no_table_stops_the_addons_and_the_panel_is_told() {
        let stand = with_crm("watch-lost");
        let (kernel, docker) = (stand.kernel.clone(), stand.docker.clone());
        let said = watched(&stand, move |send| {
            thread::sleep(LULL);
            kernel.refuse(Some("ct count"));
            kernel.flush();
            send(FLUSHED);
            soon("the stop", || docker.containers() == ["crm 1 ended"]);
        });
        let why = format!("the table {ADDONS}: nft: the kernel does not take it");
        assert_eq!(said, [format!("The addons are stopped, as their firewall tables cannot be put back: {why}")], "once");
        let health = health::last(&stand.root).unwrap().unwrap();
        assert_eq!((health.net.ok, health.net.error), (false, why));
    }
}
