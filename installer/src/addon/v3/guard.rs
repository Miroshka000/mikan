//! The isolation of the bridge, as the watch and the health check of every minute look after it. A
//! table that is gone, or that somebody has flushed, is put back. Where it cannot be, no container
//! runs: they are all stopped, and come up again once the tables do.

use std::path::Path;
use std::thread;
use std::time::Duration;

use anyhow::{Error, Result, anyhow};

use super::engine::Engine;
use super::faults::Faults;
use super::nft::{self, Tables};
use super::runner::{STOP_GRACE, at_once};
use super::sound::one_line;
use super::stops::Marks;
use super::{Net, enabled};
use crate::config::Config;

/// How long after a failure the tables are put in once more, before the containers are stopped for it.
const AGAIN: Duration = Duration::from_millis(500);

/// What a look has found, and left behind.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Isolation {
    /// Addons v3 are off: there is nothing to look after.
    Off,
    Sound,
    /// These tables were gone and are back.
    Restored(Vec<&'static str>),
    /// Every table is in place, but not as the settings and this server have it now, for this reason.
    Stale(String),
    /// A table is missing and does not come back, for this reason. The containers are stopped.
    Lost(String),
}

pub struct Guard<'a> {
    engine: &'a dyn Engine,
    /// Has the installations brought up again when that can be.
    bring_back: &'a dyn Fn() -> Result<()>,
    /// Whether it puts in the tables anew when they are to be others than those it put in last.
    renews: bool,
    put: Option<Tables>,
    /// Containers were stopped, and systemd has not heard that they are to come up again.
    owed: bool,
}

impl<'a> Guard<'a> {
    /// One that only puts back what is gone.
    pub fn new(engine: &'a dyn Engine, bring_back: &'a dyn Fn() -> Result<()>) -> Self {
        Self { engine, bring_back, renews: false, put: None, owed: false }
    }

    /// One that also follows the settings and the name servers of this server. Its first look puts in
    /// every table, as those that are there may be of the mikan before an update.
    pub fn renewing(engine: &'a dyn Engine, bring_back: &'a dyn Fn() -> Result<()>) -> Self {
        Self { renews: true, ..Self::new(engine, bring_back) }
    }

    /// Looks at the tables and has them in place, or else no container running.
    pub fn look(&mut self, marks: &mut Marks) -> Isolation {
        if self.owed {
            self.owed = (self.bring_back)().is_err();
        }
        let first = self.hold(marks);
        let held = if first.is_err() {
            thread::sleep(AGAIN);
            self.hold(marks)
        } else {
            first
        };
        let error = match held {
            Ok(None) => return Isolation::Off,
            Ok(Some(gone)) if gone.is_empty() => return Isolation::Sound,
            Ok(Some(gone)) => return Isolation::Restored(gone),
            Err(e) => e,
        };
        // A stops.json that is not written, for one, opens nothing.
        if nft::missing(marks.firewall()).is_ok_and(|missing| missing.is_empty()) {
            return Isolation::Stale(one_line(&format!("{error:#}")));
        }
        Isolation::Lost(self.stop_all(error))
    }

    /// Has the tables in place and gives those that were gone; None where addons v3 are off.
    fn hold(&mut self, marks: &mut Marks) -> Result<Option<Vec<&'static str>>> {
        let Some(tables) = self.tables(marks.root())? else { return Ok(None) };
        let gone = tables.reconcile(marks)?;
        if self.renews && self.put.as_ref() != Some(&tables) {
            tables.ensure(marks)?;
            self.put = Some(tables);
        }
        Ok(Some(gone))
    }

    /// The tables this server is to have. While its settings do not read they are those of before.
    fn tables(&self, root: &Path) -> Result<Option<Tables>> {
        let read = || -> Result<Option<Tables>> {
            let config = Config::load(root)?;
            if !enabled(&config) {
                return Ok(None);
            }
            Ok(Some(Tables::here(&Net::from_config(&config)?)))
        };
        read().or_else(|e| self.put.clone().map(Some).ok_or(e))
    }

    /// Stops every container that runs. They keep their state, by which they are to run. Gives why,
    /// with all that failed.
    fn stop_all(&mut self, why: Error) -> String {
        let mut faults = Faults::default();
        faults.take::<()>(Err(why));
        let containers = faults.take(self.engine.inspect()).unwrap_or_default();
        let up: Vec<&str> = containers.iter().filter(|container| container.running).map(|container| container.iid.as_str()).collect();
        let engine = self.engine;
        let stop = |iid: &str| engine.stop(iid, STOP_GRACE).or_else(|_| engine.kill(iid));
        for (iid, e) in at_once(&up, stop) {
            faults.take::<()>(Err(e.context(format!("stop {iid}"))));
        }
        if !up.is_empty() {
            let told = (self.bring_back)();
            self.owed = told.is_err();
            faults.take(told.map_err(|e| anyhow!("nothing brings the addons up again but mikan addon net up: {e:#}")));
        }
        faults.settle().map_or_else(|e| one_line(&e.to_string()), |()| String::new())
    }
}

#[cfg(test)]
mod tests {
    use std::cell::Cell;
    use std::fs;

    use super::*;
    use crate::addon::v3::nft::{ADDONS, BRIDGE, EGRESS, STOP, TABLES};
    use crate::addon::v3::runner::stand::Stand;
    use crate::config;
    use crate::nft::Firewall;
    use crate::testdir::file;

    fn with_marks<T>(stand: &Stand, work: impl FnOnce(&mut Marks) -> T) -> T {
        work(&mut Marks::of(&stand.root, &stand.lock(), &mut stand.kernel.clone()))
    }

    fn look(stand: &Stand, guard: &mut Guard) -> Isolation {
        with_marks(stand, |marks| guard.look(marks))
    }

    /// A stand where crm and mailer run.
    #[track_caller]
    fn with_two(name: &str) -> Stand {
        let stand = Stand::new(name);
        let (a, b) = (stand.wanted("a", 1), stand.wanted("b", 1));
        stand.answers(&a);
        stand.answers(&b);
        stand.want(&[("crm", &a), ("mailer", &b)]);
        stand.applied();
        stand.docker.calls();
        stand.kernel.taken();
        stand
    }

    #[test]
    fn what_is_gone_or_empty_comes_back() {
        let stand = with_two("guard-back");
        let nobody = || panic!("nothing was stopped");
        let mut guard = Guard::new(&stand.docker, &nobody);
        assert_eq!(look(&stand, &mut guard), Isolation::Sound);
        assert!(stand.kernel.taken().is_empty(), "tables that are there are left alone");
        stand.kernel.flush();
        assert_eq!(look(&stand, &mut guard), Isolation::Restored(TABLES.to_vec()));
        for table in TABLES {
            let whole = stand.kernel.table(table);
            for script in [format!("flush table {table}\n"), format!("delete table {table}\n")] {
                stand.kernel.clone().apply(&script).unwrap();
                assert_eq!(look(&stand, &mut guard), Isolation::Restored(vec![table]), "{script}");
                assert_eq!(stand.kernel.table(table), whole, "{script}");
            }
        }
        assert!(stand.docker.calls().is_empty());
    }

    // The mark of a stop is what a flush does not take: the drop is back with its table.
    #[test]
    fn the_drops_of_stops_come_back() {
        let stand = with_two("guard-drops");
        stand.stop("crm", "r1", 5);
        let before = stand.kernel.table(STOP);
        stand.kernel.flush();
        look(&stand, &mut Guard::new(&stand.docker, &|| Ok(())));
        assert_eq!(stand.kernel.table(STOP), before);
        assert_eq!(before.unwrap().sets["stopped"].len(), 1);
    }

    #[test]
    fn without_a_table_no_container_runs() {
        for (text, table) in [("ibrname", BRIDGE), ("fib daddr", EGRESS), ("ct count", ADDONS), ("@stopped", STOP)] {
            let stand = with_two("guard-lost");
            let asked = Cell::new(0);
            let bring_back = || {
                asked.set(asked.get() + 1);
                Ok(())
            };
            let mut guard = Guard::new(&stand.docker, &bring_back);
            stand.kernel.flush();
            stand.kernel.refuse(Some(text));
            let lost = Isolation::Lost(format!("the table {table}: nft: the kernel does not take it"));
            assert_eq!(look(&stand, &mut guard), lost);
            assert_eq!(stand.docker.containers(), ["crm 1 ended", "mailer 1 ended"]);
            assert_eq!((stand.is("crm"), asked.get()), ("running 1 a".into(), 1), "it is to run still");
            assert_eq!((look(&stand, &mut guard), asked.get()), (lost, 1), "nothing was left to stop");
            stand.kernel.refuse(None);
            assert_eq!(look(&stand, &mut guard), Isolation::Restored(vec![table]));
        }
    }

    // systemd may not answer at the moment the containers are stopped. Nobody else would bring them up, so
    // it is told at the next look, also when the tables are back by then.
    #[test]
    fn systemd_is_told_again_until_it_hears() {
        let stand = with_two("guard-owed");
        let (told, deaf) = (Cell::new(0), Cell::new(true));
        let bring_back = || {
            told.set(told.get() + 1);
            if deaf.get() { Err(anyhow!("Failed to connect to bus")) } else { Ok(()) }
        };
        let mut guard = Guard::new(&stand.docker, &bring_back);
        stand.kernel.flush();
        stand.kernel.refuse(Some("ct count"));
        let Isolation::Lost(why) = look(&stand, &mut guard) else { panic!("the tables are gone") };
        assert!(why.contains("Failed to connect to bus") && told.get() == 1, "{why}");
        assert!(matches!(look(&stand, &mut guard), Isolation::Lost(_)) && told.get() == 2);
        deaf.set(false);
        stand.kernel.refuse(None);
        assert!(matches!(look(&stand, &mut guard), Isolation::Restored(_)) && told.get() == 3);
        assert!(look(&stand, &mut guard) == Isolation::Sound && told.get() == 3, "once it has heard it knows");
    }

    // What fails while the tables are in place opens nothing, so it stops nobody.
    #[test]
    fn a_fault_that_opens_nothing_stops_nobody() {
        let stand = with_two("guard-stale");
        let nobody = || panic!("nothing was stopped");
        let settings = fs::read_to_string(stand.root.join(config::FILE)).unwrap();
        file(&stand.root, config::FILE, "{");
        assert!(matches!(look(&stand, &mut Guard::new(&stand.docker, &nobody)), Isolation::Stale(_)));
        file(&stand.root, config::FILE, &settings);
        stand.kernel.refuse(Some("ct count"));
        let mut guard = Guard::renewing(&stand.docker, &nobody);
        assert_eq!(look(&stand, &mut guard), Isolation::Stale(format!("the table {ADDONS}: nft: the kernel does not take it")));
        assert_eq!(stand.docker.containers(), ["crm 1 up", "mailer 1 up"]);
    }

    #[test]
    fn other_settings_give_other_tables() {
        let stand = with_two("guard-renews");
        let nobody = || panic!("nothing was stopped");
        let mut guard = Guard::renewing(&stand.docker, &nobody);
        look(&stand, &mut guard);
        assert_eq!(stand.kernel.taken().len(), TABLES.len(), "the first look puts in all");
        assert_eq!(look(&stand, &mut guard), Isolation::Sound);
        assert!(stand.kernel.taken().is_empty());
        let settings = fs::read_to_string(stand.root.join(config::FILE)).unwrap();
        file(&stand.root, config::FILE, &settings.replace("41991", "2001"));
        assert_eq!(look(&stand, &mut guard), Isolation::Sound);
        assert!(stand.kernel.table(ADDONS).unwrap().chains["input"].iter().any(|rule| rule.contains("2001")));
        // settings that do not read are no reason to go without the tables
        stand.kernel.flush();
        file(&stand.root, config::FILE, "{");
        assert_eq!(look(&stand, &mut guard), Isolation::Restored(TABLES.to_vec()));
        file(&stand.root, config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        stand.kernel.flush();
        assert_eq!(look(&stand, &mut guard), Isolation::Off);
        assert!(stand.kernel.names().is_empty(), "nothing is put back where addons v3 are off");
    }
}
