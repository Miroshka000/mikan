//! The installations this host holds stopped (§4.9, §11.5): a mark of root's for each, the drop on
//! its address in the table of stops (nft) that goes with the mark, and stops.json, where the panel
//! sees the marks.
//!
//! An emergency stop does not wait for the shared lock (crate::lock), which an update may hold for
//! two hours. So it is the mark that keeps an installation stopped: an apply, which holds that
//! lock, starts nothing that has one. It looks for the mark before a start and once more after it
//! (is_stopped). A mark goes with a start the admin has asked for since (lift) or with the
//! installation (clear), and in no other way.
//!
//! The marks and the tables have a lock of their own, a narrow one (LOCK): it is held for
//! milliseconds, and never around a docker command. A stop waits two seconds for it and then goes
//! on without it. It may: each of its steps is whole by itself, the mark comes before its drop,
//! and whoever takes a drop away looks at the marks once more afterwards. What reads a mark and
//! writes it anew holds one more lock for just that (hold_files), a stop too: written over by a
//! note on the mark before it, a stop would be lost.
//!
//!   let mut nft = Nft;
//!   let mut marks = Marks::here(&mut nft);
//!   let cut_off = marks.cut_off(&requests);            // docker stop comes next, whatever it says
//!   let told = marks.publish();                        // and does not wait for the disk
//!   if marks.lift(iid, &want.lift, want_gen, seen)? { .. }   // compose up, and is_stopped after it

use std::collections::{BTreeMap, BTreeSet};
use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::time::Duration;

use anyhow::{Context, Result, bail};

use super::faults::Faults;
use super::nft::{self, Drops};
use super::{report, state};
use crate::addon::r#gen::{FILE_FORMAT, STOPS_FILE, STOPS_MAX_BYTES, Stop, Stops};
use crate::addon::validate::valid_id;
use crate::config;
use crate::lock::{Narrow, acquire_narrow};
use crate::nft::Firewall;

mod mark;
mod request;

pub use request::Request;

/// The narrow lock of the marks and of the tables of addons v3.
pub const LOCK: &str = "/run/mikan-addons-net.lock";

/// The marks below DIR, in no backup: a restore brings no stop back and takes none off.
pub const MARKS: &str = "addons/v3/stops";

/// How long a stop waits for the lock.
const STOP_WAIT: Duration = Duration::from_secs(2);

/// How long everything else does: longer than a hanging nft keeps it from the others.
const WAIT: Duration = Duration::from_secs(60);

/// How many times stops.json is written before a change that goes on is left to who makes it.
const PUBLISH_TRIES: usize = 5;

/// The marks of a server and its firewall.
pub struct Marks<'a> {
    root: &'a Path,
    lock: &'a Path,
    fw: &'a mut dyn Firewall,
    /// The files of marks that have changed and may not be on the disk yet.
    changed: BTreeSet<PathBuf>,
}

impl<'a> Marks<'a> {
    /// The marks of this server.
    pub fn here(fw: &'a mut dyn Firewall) -> Self {
        Self::of(Path::new(crate::DIR), Path::new(LOCK), fw)
    }

    /// Those of the server at root, whose lock is another one: a test's.
    pub fn of(root: &'a Path, lock: &'a Path, fw: &'a mut dyn Firewall) -> Self {
        Self { root, lock, fw, changed: BTreeSet::new() }
    }

    /// Where these marks are: the directory of the server.
    pub fn root(&self) -> &'a Path {
        self.root
    }

    /// Makes the marks of requests and, with one script, the drops of all of them. Each step is done
    /// whatever became of the others, and the error tells of all that failed: the containers are to
    /// be stopped either way. An installation the state has no address of the bridge for, an
    /// external one or one this host does not know, gets the mark alone. The marks are there for every
    /// command, and publish has them on the disk and tells the panel.
    pub fn cut_off(&mut self, requests: &[Request]) -> Result<()> {
        let mut faults = Faults::default();
        let _held = faults.take(acquire_narrow(self.lock, STOP_WAIT));
        let addresses = faults.take(state::addresses(self.root)).unwrap_or_default();
        let latest = request::latest(self.root);
        // Whoever keeps the files, the stops are made.
        let files = faults.take(self.hold_files());
        for request in requests {
            faults.take(self.change(request.iid(), |there| Some(request.mark(there, latest))));
        }
        drop(files);
        let of_request = |request: &Request| Some((request.iid().to_owned(), *addresses.get(request.iid())?));
        let asked: BTreeMap<String, Ipv4Addr> = requests.iter().filter_map(of_request).collect();
        if !asked.is_empty() {
            // Those of the other marks as well: a flush may have taken them away with the table.
            let mut drops = faults.take(self.dropped(&addresses, None)).unwrap_or_default();
            drops.extend(asked);
            if faults.take(self.fw.apply(&nft::stop_table(&Drops::More(&addresses_of(&drops))))).is_some() {
                faults.take(self.note_drops(&drops));
            }
        }
        faults.settle()
    }

    /// cut_off and publish, for who tests what comes after a stop.
    #[cfg(test)]
    pub fn mark_all(&mut self, requests: &[Request]) -> Result<()> {
        let mut faults = Faults::default();
        faults.take(self.cut_off(requests));
        faults.take(self.publish());
        faults.settle()
    }

    /// Notes in the marks that the containers of requests have stopped. A mark that is another
    /// stop's by now, made after a start in between, is left to that one.
    pub fn note_stopped(&mut self, requests: &[Request]) -> Result<()> {
        let mut faults = Faults::default();
        let _held = faults.take(acquire_narrow(self.lock, STOP_WAIT));
        for request in requests {
            faults.take(self.note(request.iid(), |mark| Stop { container: mark.container || request.made(&mark), ..mark }));
        }
        faults.take(self.publish());
        faults.settle()
    }

    /// The stops whose marks do not say that the container has stopped: Docker did not do it in time,
    /// or the command was cut short. That of an external process is always one of them.
    pub fn unfinished(&self) -> Result<Vec<Request>> {
        let marks = self.all()?;
        Ok(marks.iter().filter(|(_, mark)| !mark.container).map(|(iid, mark)| Request::of_mark(iid, mark)).collect())
    }

    /// Takes the mark called id off iid for a start that want.json asks for, and says whether
    /// nothing holds iid now. It stays stopped when its mark is another one, and when the panel
    /// has asked for a stop again since it made that want.json (want_gen): an apply that pulls an
    /// image may have read it long ago. seen is the mark there was when the apply read it, and a request
    /// it does not have has come since, whatever any clock says.
    pub fn lift(&mut self, iid: &str, id: &str, want_gen: u64, seen: Option<&Stop>) -> Result<bool> {
        let file = self.file(iid)?;
        let _held = self.hold()?;
        let Some(there) = mark::read(&file) else { return self.publish().map(|()| true) };
        if there.id != id || there.req_at > want_gen || !is_same_stop(&there, seen) {
            return Ok(false);
        }
        // The drop goes first: when nft does not take it away the mark is still there, and nothing
        // starts.
        self.redraw(Some(iid))?;
        let taken = self.take(&file, &there);
        self.changed.insert(file);
        if !matches!(taken, Ok(true)) {
            self.redraw(None)?;
        }
        self.publish()?;
        taken?;
        // A mark that was not taken is back, and a stop that came right after has made its own.
        Ok(!self.is_stopped(iid))
    }

    /// Takes whatever mark iid has, once it is removed and its container is gone. It comes before
    /// alloc::release: whoever gets the address next would be dropped.
    pub fn clear(&mut self, iid: &str) -> Result<()> {
        let file = self.file(iid)?;
        if !self.is_stopped(iid) {
            return Ok(());
        }
        let _held = self.hold()?;
        // Once more when a stop has come in between: its drop is to go with its mark.
        while let Some(there) = mark::read(&file) {
            self.redraw(Some(iid))?;
            self.take(&file, &there)?;
        }
        self.changed.insert(file);
        self.publish()
    }

    /// Whether a mark holds iid. It takes no lock. One that does not read holds as any other.
    pub fn is_stopped(&self, iid: &str) -> bool {
        held(self.root, iid)
    }

    /// Whether a stop of iid was asked for since its mark was seen, which is None when it had none.
    pub fn is_stopped_since(&self, iid: &str, seen: Option<&Stop>) -> bool {
        self.mark(iid).is_some_and(|there| !is_same_stop(&there, seen))
    }

    /// The mark that holds iid, for who asks which it is. It takes no lock either.
    pub fn mark(&self, iid: &str) -> Option<Stop> {
        mark::read(&self.file(iid).ok()?)
    }

    /// Makes the drops what the marks say, in a new table when there is none, and tells the panel
    /// the marks: at a start of the server, after a flush of the ruleset, and once a minute.
    pub fn reassert(&mut self) -> Result<()> {
        let _held = self.hold()?;
        self.reassert_held()
    }

    /// reassert for who has the lock.
    pub(super) fn reassert_held(&mut self) -> Result<()> {
        let mut faults = Faults::default();
        if let Some(drops) = faults.take(self.redraw(None)) {
            faults.take(self.note_drops(&drops));
        }
        faults.take(self.publish());
        faults.settle()
    }

    /// Writes stops.json from the marks when it is not what they say. What the panel is told is on
    /// the disk by then, or the error says that it is not: such a stop holds until the power is cut.
    pub fn publish(&mut self) -> Result<()> {
        let mut faults = Faults::default();
        for file in std::mem::take(&mut self.changed) {
            if faults.take(config::sync_file(&file)).is_none() {
                self.changed.insert(file); // for the next one
            }
        }
        faults.take(self.tell());
        faults.settle()
    }

    fn tell(&self) -> Result<()> {
        let mut marks = self.all()?;
        for _ in 0..PUBLISH_TRIES {
            self.show(&marks)?;
            // A stop that did not wait for the lock may have told the panel in between, and this
            // have been written over that.
            let now = self.all()?;
            if now == marks {
                break;
            }
            marks = now;
        }
        Ok(())
    }

    /// Holds the lock for a change that can wait.
    pub(super) fn hold(&self) -> Result<Narrow> {
        acquire_narrow(self.lock, WAIT)?.with_context(|| format!("another mikan command keeps {}", self.lock.display()))
    }

    /// Holds the lock of the files of the marks, for the reading and the writing of one: a moment each
    /// time, with no disk and no nft waited for.
    fn hold_files(&self) -> Result<Narrow> {
        let lock = self.lock.with_extension("marks");
        acquire_narrow(&lock, STOP_WAIT)?.with_context(|| format!("another mikan command keeps {}", lock.display()))
    }

    /// Takes the mark there off its file, unless a stop has written another since.
    fn take(&self, file: &Path, there: &Stop) -> Result<bool> {
        let _files = self.hold_files()?;
        mark::take(file, there)
    }

    pub(super) fn firewall(&mut self) -> &mut dyn Firewall {
        self.fw
    }

    /// Leaves the drops of the marks and no others, without that of but, whose mark is about to go.
    /// Gives what is dropped then.
    fn redraw(&mut self, but: Option<&str>) -> Result<BTreeMap<String, Ipv4Addr>> {
        let drops = self.dropped(&state::addresses(self.root)?, but)?;
        self.fw.apply(&nft::stop_table(&Drops::Only(&addresses_of(&drops))))?;
        // A stop that did not wait for the lock may have come after the marks were read, and its drop
        // have gone with this.
        let now = self.dropped(&state::addresses(self.root)?, but)?;
        let late = &addresses_of(&now) - &addresses_of(&drops);
        if !late.is_empty() {
            self.fw.apply(&nft::stop_table(&Drops::More(&late)))?;
        }
        Ok(now)
    }

    /// The installations that have a mark and an address, without but, each with that.
    fn dropped(&self, addresses: &BTreeMap<String, Ipv4Addr>, but: Option<&str>) -> Result<BTreeMap<String, Ipv4Addr>> {
        let held = self.all()?.into_keys().filter(|iid| Some(iid.as_str()) != but);
        Ok(held.filter_map(|iid| addresses.get(&iid).copied().map(|addr| (iid, addr))).collect())
    }

    /// Notes in the marks which drops are in place, once the kernel has taken those of drops. A mark that
    /// has come since is left to the stop that makes it; one without an address has no drop.
    fn note_drops(&mut self, drops: &BTreeMap<String, Ipv4Addr>) -> Result<()> {
        let addresses = state::addresses(self.root)?;
        for iid in self.all()?.keys().filter(|iid| drops.contains_key(*iid) || !addresses.contains_key(*iid)) {
            self.note(iid, |mark| Stop { nft: drops.contains_key(iid), ..mark })?;
        }
        Ok(())
    }

    /// Notes something in the mark of iid, when it has one.
    fn note(&mut self, iid: &str, note: impl FnOnce(Stop) -> Stop) -> Result<()> {
        let _files = self.hold_files()?;
        self.change(iid, |there| there.map(note))
    }

    /// Writes the mark of iid that change makes of the one there is, when it is another. The caller holds
    /// the files.
    fn change(&mut self, iid: &str, change: impl FnOnce(Option<Stop>) -> Option<Stop>) -> Result<()> {
        let file = self.file(iid)?;
        let there = mark::read(&file);
        let Some(mark) = change(there.clone()).filter(|mark| Some(mark) != there.as_ref()) else { return Ok(()) };
        mark::write(&file, &mark)?;
        self.changed.insert(file);
        Ok(())
    }

    fn all(&self) -> Result<BTreeMap<String, Stop>> {
        mark::read_all(&self.root.join(MARKS))
    }

    fn file(&self, iid: &str) -> Result<PathBuf> {
        file_of(self.root, iid)
    }

    /// Writes the marks where the panel reads them, unless they are there already.
    fn show(&self, marks: &BTreeMap<String, Stop>) -> Result<()> {
        let stops = Stops { format: FILE_FORMAT, stops: marks.clone() };
        report::write(self.root, STOPS_FILE, STOPS_MAX_BYTES, &serde_json::to_vec_pretty(&stops)?)
    }
}

fn addresses_of(drops: &BTreeMap<String, Ipv4Addr>) -> BTreeSet<Ipv4Addr> {
    drops.values().copied().collect()
}

/// Whether there is the mark that was seen, with no other request to stop since.
fn is_same_stop(there: &Stop, seen: Option<&Stop>) -> bool {
    seen.is_some_and(|seen| (&seen.id, &seen.req) == (&there.id, &there.req))
}

/// Marks::is_stopped for the server at root, for who has no Marks: a thread that waits for Docker.
pub fn held(root: &Path, iid: &str) -> bool {
    file_of(root, iid).map_or(true, |file| mark::read(&file).is_some())
}

/// The file of iid's mark on the server at root.
fn file_of(root: &Path, iid: &str) -> Result<PathBuf> {
    if !valid_id(iid) {
        bail!("{iid:?} is no addon's id");
    }
    Ok(root.join(MARKS).join(format!("{iid}.json")))
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::{MetadataExt, symlink};
    use std::time::Instant;
    use std::{fs, thread};

    use serde_json::json;

    use super::*;
    use crate::addon::r#gen::{StopRequest, StoppedBy};
    use crate::addon::v3::fixture;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::nft::fake::Kernel;
    use crate::testdir::file;

    /// A server with addons v3: two containers, crm at .4 and mailer at .5, an external bot, and
    /// the entry of a newer mikan's at .9.
    struct Server {
        root: PathBuf,
        lock: PathBuf,
        kernel: Kernel,
    }

    impl Server {
        #[track_caller]
        fn new(name: &str) -> Self {
            let (root, _) = fixture::server(name, "172.30.0.0/24");
            let state = json!({"bridge": {"subnet": "172.30.0.0/24"}, "installs": {
                "crm": {"addr": "172.30.0.4"},
                "mailer": {"addr": "172.30.0.5"},
                "own-bot": {"addr": "127.0.0.1"},
                "future": {"addr": "172.30.0.9", "nap": 1.5},
            }});
            file(&root, ROOT_STATE, &state.to_string());
            Self { lock: root.join("net.lock"), root, kernel: Kernel::default() }
        }

        /// Runs a command of the server, with a handle of its own on the kernel.
        fn marks<T>(&self, command: impl FnOnce(&mut Marks) -> T) -> T {
            command(&mut Marks::of(&self.root, &self.lock, &mut self.kernel.clone()))
        }

        fn stop(&self, requests: &[Request]) -> Result<()> {
            self.marks(|marks| marks.mark_all(requests))
        }

        /// The marks as root has them, which are what the panel sees.
        #[track_caller]
        fn stops(&self) -> BTreeMap<String, Stop> {
            let own = mark::read_all(&self.root.join(MARKS)).unwrap();
            let shown: Stops = serde_json::from_slice(&fs::read(self.root.join(PANEL_DIR).join(STOPS_FILE)).unwrap()).unwrap();
            assert_eq!((shown.format, &shown.stops), (1, &own));
            own
        }

        fn stopped(&self) -> Vec<String> {
            self.stops().into_keys().collect()
        }

        /// The panel has written a want.json of this gen.
        fn wants(&self, r#gen: u64) {
            file(&self.root, WANT, &json!({"format": 1, "gen": r#gen, "installs": {}}).to_string());
        }

        fn drops(&self) -> Vec<String> {
            let table = self.kernel.table(nft::STOP).unwrap_or_default();
            table.sets.get("stopped").into_iter().flatten().map(Ipv4Addr::to_string).collect()
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    /// A lift by an apply that has seen the mark as it is now.
    fn lift(marks: &mut Marks, iid: &str, id: &str, want_gen: u64) -> Result<bool> {
        let seen = marks.mark(iid);
        marks.lift(iid, id, want_gen, seen.as_ref())
    }

    fn own(names: &[&str]) -> Vec<String> {
        names.iter().map(|name| (*name).to_owned()).collect()
    }

    fn asked(iid: &str, id: &str, at: u64) -> Request {
        Request::of_panel(iid, &StopRequest { format: 1, id: id.into(), at }).unwrap()
    }

    // All of a run's stops are one script. An external process has no address of its own, and of an
    // installation nobody knows here there is none either: the mark alone.
    #[test]
    fn stops_are_marks_and_one_script_of_drops() {
        let server = Server::new("all");
        let mark = server.root.join(MARKS).join("crm.json");
        // the mark is there before its drop: whoever comes in between sees that it is stopped
        server.kernel.before(move || assert!(!mark::read(&mark).unwrap().nft));
        let admins = Request::of_admin("own-bot").unwrap();
        server.stop(&[asked("crm", "r1", 1000), asked("future", "r2", 1001), admins, asked("nobody", "r3", 1002)]).unwrap();
        assert_eq!(server.drops(), ["172.30.0.4", "172.30.0.9"], "whoever may run at an address is cut off, by a sound entry or not");
        assert_eq!(server.kernel.taken().len(), 1);
        let stops = server.stops();
        assert_eq!(server.stopped(), ["crm", "future", "nobody", "own-bot"]);
        let crm = &stops["crm"];
        assert_eq!((crm.id.as_str(), crm.by, crm.req.as_str(), crm.req_at), ("r1", StoppedBy::Panel, "r1", 1000));
        assert!(crm.nft && !crm.container && crm.at > 1_700_000_000_000);
        assert!(stops["future"].nft && !stops["nobody"].nft);
        let bot = &stops["own-bot"];
        assert_eq!((bot.by, bot.id.len(), bot.req.as_str(), bot.req_at, bot.nft), (StoppedBy::Cli, 32, "", 0, false));
        server.marks(|marks| {
            assert!(marks.is_stopped("crm") && marks.is_stopped("own-bot") && marks.is_stopped("nobody") && !marks.is_stopped("mailer"));
        });
        // a stop of an external one alone asks nft for nothing
        server.stop(&[Request::of_admin("own-bot").unwrap()]).unwrap();
        assert!(server.kernel.taken().is_empty());
    }

    // The panel's second request is done, and the mark stays the first one's; the crashes of an
    // installation that is stopped are no news. The admin's own stop is a new one each time.
    #[test]
    fn a_mark_is_the_first_stops_but_for_the_admins() {
        let server = Server::new("again");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        let first = server.stops()["crm"].clone();
        server.stop(&[asked("crm", "r2", 2000)]).unwrap();
        let again = Stop { req: "r2".into(), req_at: 2000, ..first.clone() };
        assert_eq!(server.stops()["crm"], again);
        let file = server.root.join(MARKS).join("crm.json");
        let inode = || fs::metadata(&file).unwrap().ino();
        let there = inode();
        server.stop(&[Request::of_health("crm").unwrap()]).unwrap();
        assert_eq!((server.stops()["crm"].clone(), inode()), (again, there), "nothing to write");
        server.stop(&[Request::of_admin("crm").unwrap()]).unwrap();
        let admins = server.stops()["crm"].clone();
        assert!(admins.id != first.id && admins.by == StoppedBy::Cli && admins.at >= first.at);
        assert_eq!((admins.req.as_str(), admins.req_at, admins.nft), ("r2", 2000, true), "what the panel asked for is still done");
        server.stop(&[Request::of_admin("crm").unwrap()]).unwrap();
        assert_ne!(server.stops()["crm"].id, admins.id);
        assert_eq!(server.drops(), ["172.30.0.4"]);
    }

    // No clock tells a stop that came while the apply was at it better than the mark itself does.
    #[test]
    fn a_stop_the_start_has_not_seen_holds() {
        let server = Server::new("unseen");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        let seen = server.stops()["crm"].clone();
        server.stop(&[asked("crm", "r2", 1)]).unwrap();
        for seen in [Some(&seen), None] {
            assert!(server.marks(|marks| marks.is_stopped_since("crm", seen)));
            assert!(!server.marks(|marks| marks.lift("crm", "r1", 5000, seen)).unwrap());
        }
        let seen = server.stops()["crm"].clone();
        assert!(server.marks(|marks| !marks.is_stopped_since("crm", Some(&seen)) && !marks.is_stopped_since("mailer", None)));
        assert!(server.marks(|marks| marks.lift("crm", "r1", 5000, Some(&seen))).unwrap());
    }

    const WANT: &str = "data/panel/addons/v3/want.json";

    /// In milliseconds.
    const HOUR: u64 = 60 * 60 * 1000;
    const DAY: u64 = 24 * HOUR;

    fn clock_now() -> u64 {
        crate::clock::unix_ms(std::time::SystemTime::now())
    }

    // Once the clock is set back the panel counts its times on from the last one, those of its stops
    // and those of want.json, and is ahead of the clock until that has caught up. A stop is later than
    // the start before it by these times alone, so an apply by that start leaves its mark: when the
    // want.json of the start is there, and when it is on its way still, over one from the day before.
    #[test]
    fn a_stop_is_later_than_the_start_before_it_when_the_clock_is_set_back() {
        let start = clock_now() + 3 * HOUR;
        for (name, there) in [("set-back", start), ("set-back-early", start - DAY)] {
            let server = Server::new(name);
            server.wants(there);
            server.stop(&[asked("crm", "r1", start - 1)]).unwrap();
            server.stop(&[asked("crm", "r2", start + 1)]).unwrap();
            assert!(!server.marks(|marks| lift(marks, "crm", "r1", start)).unwrap(), "{name}");
            assert_eq!((server.stopped(), server.drops()), (own(&["crm"]), own(&["172.30.0.4"])), "{name}");
            assert_eq!(server.stops()["crm"].req_at, start + 1, "{name}: whatever was asked for by then is done, as the panel sees it");
            assert!(server.marks(|marks| lift(marks, "crm", "r1", start + 2)).unwrap(), "{name}: a start since");
        }
    }

    // No start would ever be later than a stop of a time that neither the clock nor the last want.json
    // comes near, so it is not kept. A want.json that does not read tells no time and keeps no stop back.
    #[test]
    fn a_time_far_ahead_is_not_that_of_a_stop() {
        let server = Server::new("far-ahead");
        let kept = || {
            server.stop(&[asked("crm", "r1", u64::MAX)]).unwrap();
            server.stops()["crm"].req_at
        };
        let by_the_clock = |time: u64| (time..time + HOUR).contains(&(clock_now() + DAY));
        assert!(by_the_clock(kept()), "with no want.json");
        let ahead = clock_now() + 400 * DAY;
        server.wants(ahead);
        assert_eq!(kept(), ahead + DAY);
        server.wants(1000);
        assert!(by_the_clock(kept()), "with one from long ago");
        file(&server.root, WANT, "{");
        assert!(by_the_clock(kept()), "with one that does not read");
    }

    #[test]
    fn a_request_has_sound_names() {
        for (iid, id) in [("../x", "r1"), ("CRM", "r1"), ("", "r1"), ("crm", ""), ("crm", "a b"), ("crm", "<b>"), ("crm", &"a".repeat(65))]
        {
            assert!(Request::of_panel(iid, &StopRequest { format: 1, id: id.into(), at: 1 }).is_err(), "{iid:?} {id:?}");
        }
        assert!(Request::of_admin("../x").is_err());
        let server = Server::new("names");
        server.marks(|marks| {
            assert!(marks.is_stopped("../x"), "nothing runs under such an id");
            assert!(marks.lift("../x", "r1", 1, None).is_err() && marks.clear("../x").is_err());
        });
    }

    // The containers of the stops that are done; one a later stop has taken over is that one's.
    #[test]
    fn stopped_containers_are_noted() {
        let server = Server::new("noted");
        let (crm, mailer, again) = (asked("crm", "r1", 1000), Request::of_admin("mailer").unwrap(), asked("future", "r2", 2000));
        server.stop(&[crm.clone(), mailer.clone(), asked("future", "r1", 1000)]).unwrap();
        server.stop(&[asked("crm", "r2", 2000), again.clone()]).unwrap();
        assert!(server.stops().values().all(|mark| !mark.container));
        server.marks(|marks| marks.note_stopped(&[crm, mailer, again, asked("nobody", "r3", 1)])).unwrap();
        // by the stop that made the mark, whatever was asked for since, and by the last one
        let noted: Vec<(String, bool)> = server.stops().into_iter().map(|(iid, mark)| (iid, mark.container)).collect();
        assert_eq!(noted, ["crm", "future", "mailer"].map(|iid| (iid.to_owned(), true)));
        server.stop(&[Request::of_admin("mailer").unwrap()]).unwrap();
        assert!(server.stops()["mailer"].container, "a second stop does not start it");
        // started again and stopped by another: the first one has nothing to say of that
        server.marks(|marks| marks.clear("crm")).unwrap();
        server.stop(&[asked("crm", "r4", 4000)]).unwrap();
        server.marks(|marks| marks.note_stopped(&[asked("crm", "r1", 1000)])).unwrap();
        assert!(!server.stops()["crm"].container);
    }

    // What the marks do not know to be over is there to be done again, by whatever stop made the mark;
    // it is noted by that then, unless a later one has made the mark its own.
    #[test]
    fn a_stop_is_unfinished_until_its_container_is_noted() {
        let server = Server::new("unfinished");
        let unfinished = || server.marks(|marks| marks.unfinished()).unwrap();
        assert!(unfinished().is_empty(), "no mark is no stop");
        let admins = Request::of_admin("mailer").unwrap();
        server.stop(&[asked("crm", "r1", 1000), admins.clone(), Request::of_admin("own-bot").unwrap()]).unwrap();
        server.stop(&[asked("crm", "r2", 2000)]).unwrap();
        let named = |requests: &[Request]| requests.iter().map(|request| request.iid().to_owned()).collect::<Vec<_>>();
        assert_eq!(named(&unfinished()), ["crm", "mailer", "own-bot"]);
        let again = unfinished();
        server.stop(&[Request::of_admin("mailer").unwrap()]).unwrap();
        server.marks(|marks| marks.note_stopped(&again[..2])).unwrap();
        assert_eq!(named(&unfinished()), ["mailer", "own-bot"], "mailer has another stop since");
        server.marks(|marks| marks.note_stopped(&marks.unfinished().unwrap()[..1])).unwrap();
        assert_eq!(named(&unfinished()), ["own-bot"]);
        // a mark that does not read is that of a stop nobody knows the end of
        file(&server.root, &format!("{MARKS}/future.json"), "{");
        assert_eq!(named(&unfinished()), ["future", "own-bot"]);
        server.marks(|marks| marks.note_stopped(&marks.unfinished().unwrap())).unwrap();
        assert!(server.stops()["future"].container);
    }

    // Without nft, or with a state that does not read, the marks are made all the same, and the
    // drops come as soon as they can.
    #[test]
    fn an_error_of_nft_costs_no_mark() {
        let server = Server::new("no-nft");
        server.kernel.refuse(Some(nft::STOP));
        let e = server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r2", 1001)]).unwrap_err().to_string();
        assert_eq!(e, "nft: the kernel does not take it");
        assert!(server.stops().values().all(|mark| !mark.nft) && server.stops().len() == 2);
        assert!(server.marks(|marks| marks.reassert()).is_err());
        assert_eq!(server.stops().len(), 2);
        assert!(server.marks(|marks| lift(marks, "crm", "r1", 5000)).is_err() && server.marks(|marks| marks.is_stopped("crm")));
        server.kernel.refuse(None);
        server.marks(|marks| marks.reassert()).unwrap();
        assert_eq!(server.drops(), ["172.30.0.4", "172.30.0.5"]);
        assert!(server.stops().values().all(|mark| mark.nft));
        let state = fs::read(server.root.join(ROOT_STATE)).unwrap();
        fs::write(server.root.join(ROOT_STATE), "{").unwrap();
        let e = server.stop(&[asked("own-bot", "r3", 1002)]).unwrap_err().to_string();
        assert!(e.contains("addons/state.json is malformed"), "{e}");
        assert!(server.stops().contains_key("own-bot"));
        // whose drops they are nobody can tell now, so none is taken away
        assert!(server.marks(|marks| marks.reassert()).is_err());
        assert!(server.marks(|marks| lift(marks, "crm", "r1", 5000)).is_err());
        assert_eq!((server.drops().len(), server.stops().len()), (2, 3));
        fs::write(server.root.join(ROOT_STATE), state).unwrap();
        assert!(server.marks(|marks| lift(marks, "crm", "r1", 5000)).unwrap());
    }

    // The other way round: a disk that takes no mark still lets the network of the addon go.
    #[test]
    fn a_mark_that_cannot_be_written_costs_no_drop() {
        let server = Server::new("no-disk");
        file(&server.root, MARKS, "a file where the directory belongs");
        assert!(server.stop(&[asked("crm", "r1", 1000)]).is_err());
        assert_eq!(server.drops(), ["172.30.0.4"]);
        assert!(server.marks(|marks| marks.is_stopped("crm")), "nor does anything start while nobody can tell");
    }

    #[test]
    fn a_start_takes_off_the_mark_it_names() {
        let server = Server::new("lift");
        server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r2", 1000)]).unwrap();
        server.kernel.taken();
        let before = server.stops();
        for (id, want_gen) in [("r2", 5000), ("", 5000), ("r1", 999)] {
            assert!(!server.marks(|marks| lift(marks, "crm", id, want_gen)).unwrap(), "{id:?} of {want_gen}");
        }
        assert_eq!((server.stops(), server.drops().len(), server.kernel.taken().len()), (before, 2, 0), "nothing has changed");
        assert!(server.marks(|marks| lift(marks, "crm", "r1", 1000)).unwrap());
        assert_eq!((server.stopped(), server.drops()), (own(&["mailer"]), own(&["172.30.0.5"])));
        assert!(
            server.marks(|marks| !marks.is_stopped("crm") && marks.lift("crm", "", 0, None).unwrap()),
            "without a mark nothing holds it"
        );
        // a stop in between: the panel asked once more, after the want.json this start is by
        server.stop(&[asked("mailer", "r3", 3000)]).unwrap();
        assert!(!server.marks(|marks| lift(marks, "mailer", "r2", 2999)).unwrap());
        assert!(server.marks(|marks| lift(marks, "mailer", "r2", 3000)).unwrap());
        assert!(server.stops().is_empty() && server.drops().is_empty());
    }

    // The emergency stop does not wait for a start that has the lock. It comes when the start has
    // looked at the mark and has not taken it yet, before the drop is gone or after: the start gives
    // way, and the drop is there.
    #[test]
    fn a_stop_during_a_lift_wins() {
        let server = Server::new("cross");
        type When = fn(&Kernel, Box<dyn FnOnce() + Send>);
        let cases: [(&str, Request, When); 2] = [
            ("the panel's, before", asked("crm", "r2", 2000), |kernel, stop| kernel.before(stop)),
            ("the admin's, after", Request::of_admin("crm").unwrap(), |kernel, stop| kernel.after(stop)),
        ];
        for (name, stop, when) in cases {
            server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r9", 1000)]).unwrap();
            let id = server.stops()["crm"].id.clone();
            let (root, lock, mut kernel, second) = (server.root.clone(), server.lock.clone(), server.kernel.clone(), stop.clone());
            let command = move || {
                let started = Instant::now();
                Marks::of(&root, &lock, &mut kernel).mark_all(&[second]).unwrap();
                assert!((STOP_WAIT..WAIT).contains(&started.elapsed()), "{:?}", started.elapsed());
            };
            when(&server.kernel, Box::new(command));
            assert!(!server.marks(|marks| lift(marks, "crm", &id, 1500)).unwrap(), "{name}");
            assert_eq!(server.drops(), ["172.30.0.4", "172.30.0.5"], "{name}");
            let mark = &server.stops()["crm"];
            assert!(stop.made(mark) && mark.nft, "{name}: {mark:?}");
            assert!(server.marks(|marks| marks.is_stopped("crm")));
            assert_eq!(fs::read_dir(server.root.join(MARKS)).unwrap().count(), 2, "nothing else is left there");
        }
    }

    // Another installation is stopped without the lock while a lift draws the table: its drop was
    // not among those of the marks the lift had read.
    #[test]
    fn a_lift_loses_nobody_elses_drop() {
        let server = Server::new("late");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        let (root, lock, mut kernel) = (server.root.clone(), server.lock.clone(), server.kernel.clone());
        server.kernel.before(move || Marks::of(&root, &lock, &mut kernel).mark_all(&[asked("mailer", "r2", 1000)]).unwrap());
        assert!(server.marks(|marks| lift(marks, "crm", "r1", 1000)).unwrap());
        assert_eq!((server.stopped(), server.drops()), (own(&["mailer"]), own(&["172.30.0.5"])));
    }

    // The mark is read, and a stop comes before it is written with its note: the stop waits for the
    // files alone, whoever has the lock.
    #[test]
    fn a_note_loses_no_stop_that_comes_meanwhile() {
        let server = Server::new("note");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        thread::scope(|scope| {
            let note = |mark| {
                scope.spawn(|| server.stop(&[asked("crm", "r2", 2000)]).unwrap());
                thread::sleep(Duration::from_millis(300));
                Stop { container: true, ..mark }
            };
            server.marks(|marks| marks.note("crm", note)).unwrap();
        });
        let mark = &server.stops()["crm"];
        assert_eq!((mark.req.as_str(), mark.req_at, mark.container), ("r2", 2000, true));
    }

    // Who frees an address leaves no drop on it: a stop that comes at that moment goes with its mark.
    #[test]
    fn a_stop_during_a_clear_leaves_no_drop() {
        let server = Server::new("clear-late");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        let (root, lock, mut kernel) = (server.root.clone(), server.lock.clone(), server.kernel.clone());
        server.kernel.after(move || Marks::of(&root, &lock, &mut kernel).mark_all(&[asked("crm", "r2", 2000)]).unwrap());
        server.marks(|marks| marks.clear("crm")).unwrap();
        assert!(server.stops().is_empty() && server.drops().is_empty(), "{:?} {:?}", server.stops(), server.drops());
        assert_eq!(fs::read_dir(server.root.join(MARKS)).unwrap().count(), 0, "nothing else is left there");
    }

    // The panel is told of a cut network once it is cut, not of every mark there is.
    #[test]
    fn a_drop_is_noted_for_the_marks_it_is_of() {
        let server = Server::new("noted-drops");
        for (iid, id) in [("crm", "r1"), ("mailer", "r2")] {
            let mark = asked(iid, id, 1000).mark(None, 1000);
            mark::write(&server.root.join(MARKS).join(format!("{iid}.json")), &mark).unwrap();
        }
        server
            .marks(|marks| marks.note_drops(&[("crm".to_owned(), Ipv4Addr::new(172, 30, 0, 4))].into()).and_then(|()| marks.publish()))
            .unwrap();
        let flags: Vec<bool> = server.stops().values().map(|mark| mark.nft).collect();
        assert_eq!(flags, [true, false], "crm, mailer");
    }

    // Nor does a stop lose that of another one: neither of the two has the lock.
    #[test]
    fn two_stops_at_once_are_both_made() {
        let server = Server::new("two");
        let _held = acquire_narrow(&server.lock, STOP_WAIT).unwrap().unwrap();
        let (root, lock, mut kernel) = (server.root.clone(), server.lock.clone(), server.kernel.clone());
        server.kernel.before(move || Marks::of(&root, &lock, &mut kernel).mark_all(&[asked("mailer", "r2", 1000)]).unwrap());
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        assert_eq!((server.stopped(), server.drops()), (own(&["crm", "mailer"]), own(&["172.30.0.4", "172.30.0.5"])));
        assert!(server.stops().values().all(|mark| mark.nft));
    }

    // What can wait for the lock does nothing before it has it.
    #[test]
    fn all_but_a_stop_waits_for_the_lock() {
        let server = Server::new("wait");
        server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r2", 1000)]).unwrap();
        let commands: [fn(&mut Marks) -> Result<()>; 3] =
            [|marks| marks.reassert(), |marks| lift(marks, "crm", "r1", 1000).map(drop), |marks| marks.clear("mailer")];
        for command in commands {
            let (before, held) = (server.stopped(), acquire_narrow(&server.lock, STOP_WAIT).unwrap().unwrap());
            server.kernel.taken();
            thread::scope(|scope| {
                let waiting = scope.spawn(|| server.marks(command));
                thread::sleep(Duration::from_millis(300));
                assert!(!waiting.is_finished() && server.kernel.taken().is_empty() && server.stopped() == before);
                drop(held);
                waiting.join().unwrap().unwrap();
            });
            assert_eq!(server.kernel.taken().len(), 1);
        }
        assert!(server.stopped().is_empty());
    }

    #[test]
    fn a_removed_installation_has_no_mark() {
        let server = Server::new("clear");
        server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r2", 1000)]).unwrap();
        server.kernel.taken();
        server.marks(|marks| marks.clear("crm")).unwrap();
        assert_eq!((server.stopped(), server.drops()), (own(&["mailer"]), own(&["172.30.0.5"])));
        assert_eq!(server.kernel.taken().len(), 1);
        server.marks(|marks| marks.clear("crm")).unwrap();
        assert!(server.kernel.taken().is_empty(), "the thirty days it is named as removed cost nothing");
        server.kernel.refuse(Some(nft::STOP));
        assert!(server.marks(|marks| marks.clear("mailer")).is_err());
        assert!(server.marks(|marks| marks.is_stopped("mailer")), "its address is not free yet");
    }

    // The drops follow the marks and the state: they come back after a flush, an address that has
    // changed is dropped where it is now, and one nobody is stopped at is free.
    #[test]
    fn the_drops_are_put_back_by_the_marks() {
        let server = Server::new("reassert");
        server.marks(|marks| marks.reassert()).unwrap();
        assert!(server.stops().is_empty() && server.drops().is_empty() && server.kernel.table(nft::STOP).is_some());
        server.stop(&[asked("crm", "r1", 1000), asked("mailer", "r2", 1000)]).unwrap();
        let table = server.kernel.table(nft::STOP).unwrap();
        for _ in 0..2 {
            server.kernel.flush();
            server.marks(|marks| marks.reassert()).unwrap();
            assert_eq!(server.kernel.table(nft::STOP).unwrap(), table);
            server.marks(|marks| marks.reassert()).unwrap();
            assert_eq!(server.kernel.table(nft::STOP).unwrap(), table, "every rule is there once");
        }
        // a flush, and a stop before anybody has put the table back: it brings all the drops
        server.kernel.flush();
        server.stop(&[asked("future", "r3", 1000)]).unwrap();
        assert_eq!(server.drops(), ["172.30.0.4", "172.30.0.5", "172.30.0.9"]);
        file(&server.root, ROOT_STATE, r#"{"bridge":{"subnet":"172.30.0.0/24"},"installs":{"crm":{"addr":"172.30.0.7"},"mailer":{}}}"#);
        server.marks(|marks| marks.reassert()).unwrap();
        assert_eq!(server.drops(), ["172.30.0.7"]);
        let flags: Vec<bool> = server.stops().values().map(|mark| mark.nft).collect();
        assert_eq!(flags, [true, false, false], "crm, future, mailer");
    }

    #[test]
    fn the_panel_sees_the_marks_and_cannot_change_them() {
        let server = Server::new("publish");
        server.stop(&[asked("crm", "r1", 1000)]).unwrap();
        let shown = server.root.join(PANEL_DIR).join(STOPS_FILE);
        let file = || fs::metadata(&shown).unwrap();
        assert_eq!(file().mode() & 0o777, 0o600);
        let first = file().ino();
        server.marks(|marks| marks.publish()).unwrap();
        assert_eq!(file().ino(), first, "what says so already is not written again");
        // a start of another one, which nothing holds, does not leave the panel with an old story
        let commands: [fn(&mut Marks) -> Result<()>; 2] =
            [|marks| marks.publish(), |marks| marks.lift("mailer", "", 0, None).map(|free| assert!(free))];
        for command in commands {
            fs::write(&shown, r#"{"format":1,"stops":{}}"#).unwrap();
            server.marks(command).unwrap();
            assert!(server.stops().contains_key("crm"));
        }
        // a link the panel leaves there is replaced, what it leads to stays
        let secret = server.root.join("secret");
        fs::write(&secret, "root only").unwrap();
        fs::remove_file(&shown).unwrap();
        symlink(&secret, &shown).unwrap();
        server.marks(|marks| marks.publish()).unwrap();
        assert!(server.stops().contains_key("crm"));
        assert_eq!(fs::read_to_string(&secret).unwrap(), "root only");
        // without the panel's directory there is nobody to tell, and the stop is made all the same
        fs::remove_dir_all(server.root.join("data")).unwrap();
        let e = server.stop(&[asked("mailer", "r2", 1000)]).unwrap_err().to_string();
        assert!(e.contains("the panel's directory for the addons is not there"), "{e}");
        assert_eq!(server.drops().len(), 2);
    }

    #[test]
    fn a_mark_that_does_not_read_holds_and_can_be_taken_off() {
        let server = Server::new("unreadable");
        file(&server.root, &format!("{MARKS}/crm.json"), "{");
        server.marks(|marks| marks.reassert()).unwrap();
        assert!(server.marks(|marks| marks.is_stopped("crm")));
        assert_eq!(server.drops(), ["172.30.0.4"]);
        // written anew with its flag, it is a mark like any other from here on
        assert_eq!(server.stops()["crm"].id, "unreadable");
        assert!(server.marks(|marks| lift(marks, "crm", "unreadable", 1)).unwrap());
        assert!(server.drops().is_empty() && server.stops().is_empty());
    }

    // The example the panel's tests read is one of marks this host keeps.
    #[test]
    fn the_example_is_of_marks_like_these() {
        let server = Server::new("example");
        let example: Stops = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/stops.json")).unwrap();
        for (iid, mark) in &example.stops {
            mark::write(&server.root.join(MARKS).join(format!("{iid}.json")), mark).unwrap();
        }
        server.marks(|marks| marks.publish()).unwrap();
        assert_eq!(server.stops(), example.stops);
    }
}
