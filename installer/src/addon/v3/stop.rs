//! The emergency stop of installations (§4.9, §11.5). The panel asks for one with a file
//! (stop/requests), which a unit of this host's sees at once (host/addon_units.rs); the admin on this
//! server with mikan addon stop; and the host's health check has one of its own for an installation
//! that keeps crashing.
//!
//! A stop waits for nothing. An update may hold the shared lock for two hours, and nothing here takes
//! it. Neither the settings nor the rest of the state have to read. First come the marks and the drops
//! (stops), for all that is asked for at once: from then on the addons reach nothing, and nothing
//! starts them. Docker is asked next, and while it is at work the marks go to the disk and the panel
//! is told. It may take its time: ten seconds for a process that does not listen, and forever when it
//! hangs.
//!
//! systemd starts no second run of a unit while the first one lasts, so a run takes what is asked for
//! as long as it lasts: a stop does not wait for the container of the one before it. The marks tell
//! what Docker has not done, and the run of the next minute asks it again.

use std::collections::{BTreeSet, VecDeque};
use std::panic::resume_unwind;
use std::path::Path;
use std::thread::{self, ScopedJoinHandle};
use std::time::{Duration, Instant};

use anyhow::{Context, Result, anyhow, bail};

use super::enabled;
use super::engine::Engine;
use super::engine::cli::Docker;
use super::faults::Faults;
use super::state;
use super::stops::{Marks, Request};
use super::want::Want;
use crate::config::{ADDONS_V3, Config};
use crate::nft::Nft;
use crate::system;

mod halt;
mod requests;

use halt::{Halt, Halted};
use requests::Found;

/// How long docker stop may take: the grace of the process, and what a busy Docker needs besides.
const STOP_LIMIT: Duration = Duration::from_secs(30);

/// How long a run asks Docker for more. What it has asked for by then is over before systemd ends
/// the run (host/addon_units.rs), and the rest is left to the next one.
const BEGINS_FOR: Duration = Duration::from_secs(30);

/// The containers Docker is asked to stop at the same time: each takes a docker command, which is a
/// process of ten megabytes and more.
const DOCKERS: usize = 16;

/// How often a run looks for requests, and for containers that have stopped.
const TICK: Duration = Duration::from_millis(100);

/// mikan addon stop <iid>: the admin's own stop, on this server.
pub fn stop(iid: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    if !system::is_root() {
        bail!("run as root: sudo mikan addon stop {iid}");
    }
    stop_in(&mut Marks::here(&mut Nft), &engine(), iid, say)
}

fn stop_in(marks: &mut Marks, engine: &dyn Engine, iid: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    let request = Request::of_admin(iid)?;
    if switched_off(marks.root()) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\")");
    }
    check_protocol(marks.root(), iid)?;
    carry_out(marks, engine, vec![request], say).with_context(|| format!("the stop of {iid} is not complete"))?;
    say(&format!("{iid} stays stopped until it is started in the panel."));
    Ok(())
}

/// mikan addon stop --requested, which the units run: the stops the panel asks for, and what Docker
/// has not done of those before.
pub fn requested(say: &mut dyn FnMut(&str)) -> Result<()> {
    serve(&mut Marks::here(&mut Nft), &engine(), BEGINS_FOR, say)
}

fn serve(marks: &mut Marks, engine: &dyn Engine, begins_for: Duration, say: &mut dyn FnMut(&str)) -> Result<()> {
    let root = marks.root();
    if switched_off(root) {
        return Ok(());
    }
    let mut run = Run::new(marks, engine, begins_for, say);
    run.resume();
    run.go(&mut || requests::take(root))
}

/// Makes these stops: the marks and the drops of all of them, then Docker. Each step is done whatever
/// became of the others, and the error tells of all that failed.
pub fn carry_out(marks: &mut Marks, engine: &dyn Engine, requests: Vec<Request>, say: &mut dyn FnMut(&str)) -> Result<()> {
    let mut asked = Some(requests);
    let once = &mut || Found { asked: asked.take().unwrap_or_default(), ..Found::default() };
    Run::new(marks, engine, BEGINS_FOR, say).go(once)
}

/// Docker, as a stop asks it.
pub fn engine() -> Docker {
    Docker::within(STOP_LIMIT)
}

/// Whether the settings say that this server has no addons v3. Settings that do not read say nothing,
/// and hold up no stop.
fn switched_off(root: &Path) -> bool {
    Config::load(root).is_ok_and(|config| !enabled(&config))
}

/// Refuses an id under which this server has no addon of protocol 3: the mark would do nothing, and
/// nobody would take it off. A state that does not read refuses none.
fn check_protocol(root: &Path, iid: &str) -> Result<()> {
    let Ok(state) = state::raw(root) else { return Ok(()) };
    let of = |key: &str| state.get(key).and_then(|entries| entries.get(iid));
    let entry = of("installs");
    // One this host has refused has no address: an addon of protocol 1 or 2 may have its id.
    if entry.is_some_and(|entry| entry.get("addr").is_some()) {
        return Ok(());
    }
    if of("adapters").is_some() {
        bail!("{iid} is an addon of protocol 1 or 2, and this stops those of protocol 3: mikan addon remove {iid} takes it away");
    }
    if entry.is_none() && !is_wanted(root, iid) {
        bail!("this server has no addon {iid:?} of protocol 3");
    }
    Ok(())
}

/// Whether the panel wants iid here. This host may not have come to it yet, and the mark keeps it from
/// being started.
fn is_wanted(root: &Path, iid: &str) -> bool {
    Want::load(root).is_ok_and(|want| want.is_some_and(|want| !matches!(want.install(iid), Ok(None))))
}

/// A run: stops on their way.
struct Run<'r, 'm> {
    marks: &'r mut Marks<'m>,
    engine: &'r dyn Engine,
    say: &'r mut dyn FnMut(&str),
    /// When it asks Docker for no more.
    late: Instant,
    /// The containers Docker is to stop and has not been asked for yet.
    waiting: VecDeque<Halt>,
    faults: Faults,
}

impl<'r, 'm> Run<'r, 'm> {
    fn new(marks: &'r mut Marks<'m>, engine: &'r dyn Engine, begins_for: Duration, say: &'r mut dyn FnMut(&str)) -> Self {
        Self { marks, engine, say, late: Instant::now() + begins_for, waiting: VecDeque::new(), faults: Faults::default() }
    }

    /// Makes the stops that look finds, until it finds none and Docker is done with all of them.
    fn go(mut self, look: &mut dyn FnMut() -> Found) -> Result<()> {
        let (root, engine) = (self.marks.root(), self.engine);
        thread::scope(|scope| {
            let mut at_work = Vec::new();
            loop {
                // Of the look, not of Docker: what was asked for in time is stopped however long its drop takes.
                let late = Instant::now() >= self.late;
                let found = look();
                found.notes.iter().for_each(|note| (self.say)(note));
                self.faults.take(found.fault.map_or(Ok(()), |fault| Err(anyhow!(fault))));
                let asked = !found.asked.is_empty();
                self.cut_off(found.asked);
                self.faults.take(requests::done(root, &found.aside));
                while !late
                    && at_work.len() < DOCKERS
                    && let Some(halt) = self.waiting.pop_front()
                {
                    at_work.push(scope.spawn(move || halt.run(root, engine)));
                }
                if asked {
                    self.faults.take(self.marks.publish());
                }
                self.note(over(&mut at_work));
                if at_work.is_empty() && (late || self.waiting.is_empty() && !found.more) {
                    break;
                }
                thread::sleep(TICK);
            }
        });
        if !self.waiting.is_empty() {
            (self.say)(&format!("There is no time left for {} more: the next run stops them, within a minute.", self.waiting.len()));
        }
        self.faults.settle()
    }

    /// Takes up what the marks tell of stops that Docker has not done.
    fn resume(&mut self) {
        let unfinished = self.faults.take(self.marks.unfinished()).unwrap_or_default();
        if unfinished.is_empty() {
            return;
        }
        let externals = self.externals();
        let left: Vec<Request> = unfinished.into_iter().filter(|request| !externals.contains(request.iid())).collect();
        if !left.is_empty() {
            (self.say)(&format!("Docker is asked again to stop {}.", names(&left)));
            self.waiting.extend(left.into_iter().map(Halt::of_mark));
        }
    }

    /// Marks the installations of requests as stopped, cuts them off, and has their containers wait for
    /// Docker.
    fn cut_off(&mut self, requests: Vec<Request>) {
        if requests.is_empty() {
            return;
        }
        (self.say)(&format!("Stopping {}.", names(&requests)));
        self.faults.take(self.marks.cut_off(&requests));
        let (root, externals) = (self.marks.root(), self.externals());
        for request in requests {
            let iid = request.iid();
            if externals.contains(iid) {
                (self.say)(&format!(
                    "{iid} is a process of your own: the panel takes nothing from it any more, and mikan does not end it."
                ));
            } else {
                self.waiting.push_back(Halt::new(root, request));
            }
        }
    }

    /// Notes in the marks which containers have stopped.
    fn note(&mut self, over: Vec<Halted>) {
        let mut stopped = Vec::new();
        for halted in over {
            self.faults.take(halted.fault);
            if halted.stopped {
                (self.say)(&format!("{} has stopped.", halted.request.iid()));
                stopped.push(halted.request);
            }
        }
        if !stopped.is_empty() {
            self.faults.take(self.marks.note_stopped(&stopped));
        }
    }

    /// The installations that have no container. A state that does not read names none, and Docker,
    /// asked for the container of one, says that there is none.
    fn externals(&mut self) -> BTreeSet<String> {
        self.faults.take(state::externals(self.marks.root())).unwrap_or_default()
    }
}

/// Takes those Docker is done with out of at_work.
fn over(at_work: &mut Vec<ScopedJoinHandle<'_, Halted>>) -> Vec<Halted> {
    let done = at_work.extract_if(.., |halt| halt.is_finished());
    done.map(|halt| halt.join().unwrap_or_else(|panic| resume_unwind(panic))).collect()
}

fn names(requests: &[Request]) -> String {
    requests.iter().map(Request::iid).collect::<Vec<_>>().join(", ")
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;
    use std::fs::{self, FileTimes};
    use std::net::Ipv4Addr;
    use std::os::unix::fs::symlink;
    use std::path::{Path, PathBuf};
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::{Arc, Mutex, mpsc};
    use std::thread;
    use std::time::{Instant, SystemTime};

    use serde_json::{Value, json};

    use super::*;
    use crate::addon::r#gen::{STOP_DIR, STOPS_FILE, Stop, StoppedBy, Stops};
    use crate::addon::v3::engine::fake::FakeEngine;
    use crate::addon::v3::stops::MARKS;
    use crate::addon::v3::{fixture, nft};
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::host::addon_units;
    use crate::lock::acquire_narrow;
    use crate::nft::fake::Kernel;
    use crate::testdir::file;
    use crate::{config, docker};

    /// A server with addons v3: two containers, crm at .4 and mailer at .5, an external bot, and an
    /// adapter of protocol 1.
    struct Server {
        root: PathBuf,
        lock: PathBuf,
        kernel: Kernel,
        said: Mutex<Vec<String>>,
    }

    impl Server {
        #[track_caller]
        fn new(name: &str) -> Self {
            let (root, _) = fixture::server(name, "172.30.0.0/24");
            let server = Self { lock: root.join("net.lock"), root, kernel: Kernel::default(), said: Mutex::default() };
            server.state(|_| {});
            fs::create_dir_all(server.asks()).unwrap();
            server
        }

        /// Writes the state of root's with a change to it.
        fn state(&self, change: impl FnOnce(&mut Value)) {
            let mut state = json!({
                "adapters": {"yookassa": {"version": "1.0.1"}},
                "bridge": {"subnet": "172.30.0.0/24"},
                "installs": {
                    "crm": {"runtime": "container", "addr": "172.30.0.4"},
                    "mailer": {"runtime": "container", "addr": "172.30.0.5"},
                    "own-bot": {"runtime": "external", "addr": "127.0.0.1"},
                },
            });
            change(&mut state);
            file(&self.root, ROOT_STATE, &state.to_string());
        }

        /// Where the panel asks for stops.
        fn asks(&self) -> PathBuf {
            self.root.join(PANEL_DIR).join(STOP_DIR)
        }

        fn ask(&self, iid: &str, id: &str, at: u64) {
            // by a rename, as the panel does: a look never finds half of it
            let staged = self.root.join(format!("{iid}.staged"));
            fs::write(&staged, format!(r#"{{"format":1,"id":"{id}","at":{at}}}"#)).unwrap();
            fs::rename(staged, self.asks().join(iid)).unwrap();
        }

        fn run(&self, command: impl FnOnce(&mut Marks, &mut dyn FnMut(&str)) -> Result<()>) -> Result<()> {
            let mut say = |line: &str| self.said.lock().unwrap().push(line.to_owned());
            command(&mut Marks::of(&self.root, &self.lock, &mut self.kernel.clone()), &mut say)
        }

        /// A run of the unit.
        fn requested(&self, engine: &FakeEngine) -> Result<()> {
            self.run(|marks, say| serve(marks, engine, LONG, say))
        }

        /// mikan addon stop <iid>.
        fn stop(&self, engine: &FakeEngine, iid: &str) -> Result<()> {
            self.run(|marks, say| stop_in(marks, engine, iid, say))
        }

        fn said(&self) -> Vec<String> {
            std::mem::take(&mut *self.said.lock().unwrap())
        }

        fn mark(&self, iid: &str) -> Option<Stop> {
            mark(&self.root, iid)
        }

        /// What the marks say of the drop and of the container.
        #[track_caller]
        fn done(&self, iid: &str) -> (bool, bool) {
            let mark = self.mark(iid).unwrap_or_else(|| panic!("{iid} has no mark"));
            assert_eq!(shown(&self.root).get(iid), Some(&mark), "the panel sees the same");
            (mark.nft, mark.container)
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    fn mark(root: &Path, iid: &str) -> Option<Stop> {
        let text = fs::read(root.join(MARKS).join(format!("{iid}.json"))).ok()?;
        Some(serde_json::from_slice(&text).unwrap())
    }

    /// The marks as the panel sees them.
    fn shown(root: &Path) -> BTreeMap<String, Stop> {
        let text = fs::read(root.join(PANEL_DIR).join(STOPS_FILE)).unwrap_or_default();
        serde_json::from_slice::<Stops>(&text).map(|stops| stops.stops).unwrap_or_default()
    }

    fn drops(kernel: &Kernel) -> Vec<String> {
        let table = kernel.table(nft::STOP).unwrap_or_default();
        table.sets.get("stopped").into_iter().flatten().map(Ipv4Addr::to_string).collect()
    }

    /// What was asked of Docker for one container, in order: the others have threads of their own.
    fn calls(engine: &FakeEngine, iid: &str) -> Vec<String> {
        engine.calls().iter().filter_map(|call| call.strip_suffix(iid)).map(|method| method.trim_end().to_owned()).collect()
    }

    /// Keeps whoever calls the second one waiting until the first one is dropped.
    fn gate() -> (mpsc::Sender<()>, impl Fn() + Send + Sync) {
        let (open, closed) = mpsc::channel();
        let closed = Mutex::new(closed);
        let wait = move || {
            let _ = closed.lock().unwrap().recv();
        };
        (open, wait)
    }

    #[track_caller]
    fn wait_until(what: impl Fn() -> bool) {
        let started = Instant::now();
        while !what() {
            assert!(started.elapsed() < Duration::from_secs(120), "it does not come");
            thread::sleep(Duration::from_millis(5));
        }
    }

    /// The time of a run in a test: more than any disk takes for it.
    const LONG: Duration = Duration::from_secs(3600);

    const HUNG: &str = "docker did not finish in 30 s and was stopped";

    // Whatever Docker does then, the addons are off the network and nothing starts them. All that is asked
    // for at once is one script of nft.
    #[test]
    fn the_drops_of_all_come_before_docker() {
        let server = Server::new("order");
        server.ask("crm", "r1", 1000);
        server.ask("mailer", "r2", 1001);
        let (root, kernel) = (server.root.clone(), server.kernel.clone());
        let engine = FakeEngine::default().during(move |call| {
            assert_eq!(drops(&kernel), ["172.30.0.4", "172.30.0.5"], "{call}");
            assert!(["crm", "mailer"].iter().all(|iid| mark(&root, iid).unwrap().nft), "{call}");
        });
        server.requested(&engine).unwrap();
        assert_eq!(server.kernel.taken().len(), 1);
        for iid in ["crm", "mailer"] {
            assert_eq!(calls(&engine, iid), ["stop", "update_restart_no"]);
            assert_eq!(server.done(iid), (true, true));
        }
        let mark = server.mark("crm").unwrap();
        assert_eq!((mark.id.as_str(), mark.by, mark.req.as_str(), mark.req_at), ("r1", StoppedBy::Panel, "r1", 1000));
        assert_eq!(fs::read_dir(server.asks()).unwrap().count(), 0);
        let said = server.said().join("\n");
        assert!(said.contains("crm, mailer") && said.contains("crm has stopped") && said.contains("mailer has stopped"), "{said}");
        // the timer runs the same once a minute, and has nothing to do
        let idle = FakeEngine::default();
        server.requested(&idle).unwrap();
        assert!(idle.calls().is_empty() && server.kernel.taken().is_empty() && server.said().is_empty());
    }

    // A wait for Docker with the narrow lock would keep every start and the watch over the tables waiting.
    #[test]
    fn docker_works_without_the_narrow_lock() {
        let server = Server::new("narrow");
        server.ask("crm", "r1", 1000);
        let lock = server.lock.clone();
        let engine = FakeEngine::default()
            .during(move |call| assert!(acquire_narrow(&lock, Duration::ZERO).unwrap().is_some(), "{call}"))
            .failing("stop", HUNG);
        server.requested(&engine).unwrap();
        assert_eq!(calls(&engine, "crm"), ["stop", "kill", "update_restart_no"]);
    }

    // An update may hold the shared lock for two hours. acquire takes it, and so does all that waits for
    // it; here there is no way to it.
    #[test]
    fn no_stop_takes_the_shared_lock() {
        for (name, text) in [
            ("stop.rs", include_str!("stop.rs")),
            ("stop/halt.rs", include_str!("stop/halt.rs")),
            ("stop/requests.rs", include_str!("stop/requests.rs")),
        ] {
            let code = text.split("#[cfg(test)]").next().unwrap();
            let lines = code.lines().filter(|line| !line.trim_start().starts_with("//"));
            let words: Vec<&str> = lines.flat_map(|line| line.split(|c: char| !c.is_alphanumeric() && c != '_')).collect();
            assert!(words.contains(&"fn") && words.iter().all(|word| *word != "lock" && !word.starts_with("acquire")), "{name}");
        }
    }

    // Docker hangs over one container. That one is off the network all the same, and the panel is told. A
    // stop that comes meanwhile is made as if nothing were the matter.
    #[test]
    fn a_docker_that_hangs_holds_nobody_up() {
        let server = Server::new("hangs");
        let (open, wait) = gate();
        let engine = FakeEngine::default().during(move |call| {
            if call == "stop crm" {
                wait();
            }
        });
        thread::scope(|scope| {
            server.ask("crm", "r1", 1000);
            let run = scope.spawn(|| server.requested(&engine));
            wait_until(|| shown(&server.root).get("crm").is_some_and(|mark| mark.nft));
            assert_eq!(drops(&server.kernel), ["172.30.0.4"]);
            server.ask("mailer", "r2", 2000);
            wait_until(|| shown(&server.root).get("mailer").is_some_and(|mark| mark.nft && mark.container));
            assert!(!run.is_finished() && server.done("crm") == (true, false));
            drop(open);
            run.join().unwrap().unwrap();
        });
        assert_eq!(server.done("crm"), (true, true));
    }

    // docker stop did not do it in time: the process is killed. A container that did end is not.
    #[test]
    fn what_does_not_stop_is_killed() {
        let server = Server::new("kill");
        server.ask("crm", "r1", 1000);
        server.ask("mailer", "r2", 1000);
        let engine = FakeEngine::default().failing("stop crm", HUNG).failing("update_restart_no mailer", "no answer");
        assert_eq!(server.requested(&engine).unwrap_err().to_string(), "no answer", "a kill that did it is no fault");
        assert_eq!(calls(&engine, "crm"), ["stop", "kill", "update_restart_no"]);
        assert_eq!(calls(&engine, "mailer"), ["stop", "update_restart_no"]);
        assert_eq!((server.done("crm"), server.done("mailer")), ((true, true), (true, true)));
    }

    // Docker does nothing at all. The mark and the drop stay, and the run of the next minute asks Docker
    // again, until it has done it.
    #[test]
    fn a_stop_that_docker_has_not_done_is_tried_again() {
        let server = Server::new("again");
        server.ask("crm", "r1", 1000);
        server.ask("mailer", "r2", 1000);
        server.ask("own-bot", "r3", 1000);
        let engine = FakeEngine::default().failing("stop crm", HUNG).failing("kill crm", "Cannot connect to the Docker daemon");
        assert_eq!(server.requested(&engine).unwrap_err().to_string(), "Cannot connect to the Docker daemon");
        assert_eq!(calls(&engine, "crm"), ["stop", "kill"]);
        assert_eq!((server.done("crm"), server.done("mailer")), ((true, false), (true, true)));
        assert_eq!(drops(&server.kernel), ["172.30.0.4", "172.30.0.5"]);
        server.said();
        server.kernel.taken();
        let before = server.mark("crm").unwrap();
        let engine = FakeEngine::default();
        server.requested(&engine).unwrap();
        assert_eq!(engine.calls(), ["stop crm", "update_restart_no crm"], "and nothing of those that are done");
        assert_eq!(server.mark("crm").unwrap(), Stop { container: true, ..before });
        assert!(server.kernel.taken().is_empty(), "the drop is there");
        assert!(server.said().join("\n").contains("crm has stopped"));
        let engine = FakeEngine::default();
        server.requested(&engine).unwrap();
        assert!(engine.calls().is_empty() && server.said().is_empty());
    }

    // The panel asks again before a removal, for one: the mark is that of the first stop, and tells that
    // the last request is done.
    #[test]
    fn a_stop_that_comes_twice_does_no_harm() {
        let server = Server::new("twice");
        server.ask("crm", "r1", 1000);
        server.requested(&FakeEngine::default()).unwrap();
        let first = server.mark("crm").unwrap();
        server.ask("crm", "r2", 2000);
        server.requested(&FakeEngine::default()).unwrap();
        assert_eq!(server.mark("crm").unwrap(), Stop { req: "r2".into(), req_at: 2000, ..first });
        assert_eq!((server.done("crm"), drops(&server.kernel)), ((true, true), vec!["172.30.0.4".to_owned()]));
    }

    // The panel may know of one this host has not started yet. The mark keeps it from being started, and no
    // container is one that has stopped: the panel waits for one of the two.
    #[test]
    fn an_installation_nobody_knows_gets_its_mark() {
        let server = Server::new("nobody");
        server.ask("newcomer", "r1", 1000);
        server.requested(&FakeEngine::default()).unwrap();
        assert_eq!(server.done("newcomer"), (false, true));
        assert!(server.kernel.taken().is_empty(), "it has no address to drop");
    }

    // The process of an admin's is not mikan's to end, nor has it an address of its own.
    #[test]
    fn an_external_process_is_marked_and_left_alone() {
        let server = Server::new("external");
        server.ask("own-bot", "r1", 1000);
        for _ in 0..2 {
            let engine = FakeEngine::default();
            server.requested(&engine).unwrap();
            assert!(engine.calls().is_empty() && server.kernel.taken().is_empty(), "{:?}", engine.calls());
            assert_eq!(server.done("own-bot"), (false, false));
        }
        let said = server.said();
        assert!(said.iter().any(|line| line.contains("own-bot") && line.contains("does not end it")), "{said:?}");
        assert_eq!(said.iter().filter(|line| line.contains("own-bot")).count(), 2, "told once: {said:?}");
    }

    // Each step is done whatever became of the others: without nft, with a state that does not read, and
    // on a disk that takes no mark.
    #[test]
    fn docker_stops_the_container_whatever_failed_before() {
        let server = Server::new("no-nft");
        server.kernel.refuse(Some(nft::STOP));
        server.ask("crm", "r1", 1000);
        let engine = FakeEngine::default();
        assert!(server.requested(&engine).unwrap_err().to_string().contains("the kernel does not take it"));
        assert_eq!((calls(&engine, "crm").len(), server.done("crm")), (2, (false, true)));

        let server = Server::new("no-state");
        file(&server.root, ROOT_STATE, "{");
        server.ask("crm", "r1", 1000);
        let engine = FakeEngine::default();
        let e = server.requested(&engine).unwrap_err().to_string();
        assert_eq!(e.matches("is malformed").count(), 1, "told once: {e}");
        assert_eq!((calls(&engine, "crm").len(), server.done("crm")), (2, (false, true)));

        let server = Server::new("no-disk");
        fs::create_dir_all(server.root.join(MARKS).parent().unwrap()).unwrap();
        symlink("/nowhere/marks", server.root.join(MARKS)).unwrap();
        server.ask("crm", "r1", 1000);
        let engine = FakeEngine::default().failing("stop", HUNG);
        assert!(server.requested(&engine).is_err());
        assert_eq!(calls(&engine, "crm"), ["stop", "kill", "update_restart_no"]);
        assert_eq!((server.mark("crm"), drops(&server.kernel)), (None, vec!["172.30.0.4".to_owned()]));
    }

    // Whoever has the narrow lock may be stuck in nft: a stop gives it two seconds and goes on without it.
    #[test]
    fn a_busy_narrow_lock_does_not_stop_a_stop() {
        let server = Server::new("busy");
        let _held = acquire_narrow(&server.lock, Duration::ZERO).unwrap().unwrap();
        server.ask("crm", "r1", 1000);
        let kernel = server.kernel.clone();
        let engine = FakeEngine::default().during(move |call| assert_eq!(drops(&kernel), ["172.30.0.4"], "{call}"));
        server.requested(&engine).unwrap();
        assert_eq!((engine.calls().len(), server.done("crm")), (2, (true, true)));
    }

    // The admin starts it again while Docker is still at the stop: the start takes the mark off and makes a
    // new container. What is left of the stop is not for that one.
    #[test]
    fn a_start_since_is_left_alone() {
        for (name, failing) in [("lifted", None), ("lifted-hung", Some(HUNG))] {
            let server = Server::new(name);
            server.ask("crm", "r1", 1000);
            let (root, lock, kernel) = (server.root.clone(), server.lock.clone(), server.kernel.clone());
            let mut engine = FakeEngine::default().during(move |_| {
                let mut kernel = kernel.clone();
                let mut marks = Marks::of(&root, &lock, &mut kernel);
                let seen = marks.mark("crm");
                assert!(marks.lift("crm", "r1", 5000, seen.as_ref()).unwrap());
            });
            if let Some(error) = failing {
                engine = engine.failing("stop", error);
            }
            server.requested(&engine).unwrap();
            assert_eq!(engine.calls(), ["stop crm"], "{name}");
            assert!(server.mark("crm").is_none() && shown(&server.root).is_empty() && drops(&server.kernel).is_empty());
        }
    }

    // As many at once as Docker is asked in parallel, the rest right after them; and the marks and the
    // drops of a whole look are one script.
    #[test]
    fn many_stops_are_made_some_at_a_time() {
        let server = Server::new("many");
        let iids: Vec<String> = (0..65).map(|n| format!("addon-{n:02}")).collect();
        server.state(|state| {
            for (n, iid) in iids.iter().enumerate() {
                state["installs"][iid] = json!({"runtime": "container", "addr": format!("172.30.0.{}", n + 100)});
            }
        });
        for iid in &iids {
            server.ask(iid, "r1", 1000);
        }
        let (now, most) = (AtomicUsize::new(0), Arc::new(AtomicUsize::new(0)));
        let seen = most.clone();
        let engine = FakeEngine::default().during(move |_| {
            seen.fetch_max(now.fetch_add(1, Ordering::SeqCst) + 1, Ordering::SeqCst);
            thread::sleep(Duration::from_millis(20));
            now.fetch_sub(1, Ordering::SeqCst);
        });
        server.requested(&engine).unwrap();
        assert_eq!(engine.calls().len(), 2 * 65);
        assert_eq!(server.kernel.taken().len(), 2, "64, and the one that is left");
        assert!(iids.iter().all(|iid| server.done(iid) == (true, true)));
        assert!((2..=DOCKERS).contains(&most.load(Ordering::SeqCst)), "{most:?} at once");
    }

    // Past its time a run cuts off whoever is asked for, and leaves Docker to the next one: systemd would
    // end it in the middle.
    #[test]
    fn a_run_that_has_had_its_time_begins_nothing() {
        let server = Server::new("late");
        server.ask("crm", "r1", 1000);
        let engine = FakeEngine::default();
        server.run(|marks, say| serve(marks, &engine, Duration::ZERO, say)).unwrap();
        assert!(engine.calls().is_empty());
        assert_eq!((server.done("crm"), drops(&server.kernel)), ((true, false), vec!["172.30.0.4".to_owned()]));
        assert!(server.said().last().unwrap().contains("the next run stops them"));
        server.requested(&engine).unwrap();
        assert_eq!((engine.calls().len(), server.done("crm")), (2, (true, true)));
    }

    // nft may take ten seconds, and a wait for the narrow lock two. Docker is asked all the same for what
    // came in time.
    #[test]
    fn a_slow_firewall_costs_no_container() {
        let server = Server::new("slow");
        server.ask("crm", "r1", 1000);
        server.kernel.after(|| thread::sleep(Duration::from_millis(1200)));
        let engine = FakeEngine::default();
        server.run(|marks, say| serve(marks, &engine, Duration::from_secs(1), say)).unwrap();
        assert_eq!((engine.calls().len(), server.done("crm")), (2, (true, true)));
    }

    #[test]
    fn a_run_is_over_before_the_limit_of_its_unit() {
        let units = addon_units::units();
        let (_, unit) = units.iter().find(|(name, _)| *name == "mikan-addon-stop.service").unwrap();
        assert!(unit.lines().any(|line| line == "TimeoutStartSec=2min"));
        // the last container a run begins with: docker stop, kill and update
        let docker = STOP_LIMIT + 2 * docker::ASK_LIMIT;
        // and a stop or a note beside that, each with its wait for the narrow lock, and nft
        let marks = Duration::from_secs(2 + 10 + 2);
        assert!(BEGINS_FOR + docker + marks < Duration::from_secs(120));
    }

    // The unit starts again as long as anything is in the directory, and gives up after thirty times in
    // ten seconds. So a run stays with what it has to leave there for a moment.
    #[test]
    fn a_run_stays_until_the_directory_is_empty() {
        let server = Server::new("stays");
        let path = server.asks().join(".crm.1.tmp");
        fs::write(&path, "{").unwrap();
        let almost = SystemTime::now() - Duration::from_millis(59_500);
        fs::File::options().write(true).open(&path).unwrap().set_times(FileTimes::new().set_modified(almost)).unwrap();
        server.requested(&FakeEngine::default()).unwrap();
        assert_eq!(fs::read_dir(server.asks()).unwrap().count(), 0);
        assert_eq!(server.said().len(), 1);
    }

    #[test]
    fn what_cannot_be_taken_away_is_told_once_and_stops_no_stop() {
        let server = Server::new("stuck");
        fs::create_dir_all(server.asks().join("Not An Id").join(["d"; 40].join("/"))).unwrap();
        server.ask("crm", "r1", 1000);
        let started = Instant::now();
        let e = server.run(|marks, say| serve(marks, &FakeEngine::default(), Duration::from_secs(1), say)).unwrap_err().to_string();
        assert_eq!(e.matches("nested deeper").count(), 1, "{e}");
        assert!(started.elapsed() >= Duration::from_secs(1), "the unit would start again at once");
        assert_eq!(server.done("crm"), (true, true));
    }

    // Without the switch there is nothing of addons v3 on the server, and a stop makes nothing. Settings
    // that do not read say nothing of the switch.
    #[test]
    fn a_server_without_addons_v3_has_no_stops() {
        let server = Server::new("off");
        server.ask("crm", "r1", 1000);
        for settings in ["{}", r#"{"MIKAN_ADDONS_V3":"off"}"#, r#"{"MIKAN_ADDONS_V3":"on","MIKAN_MODE":"node"}"#] {
            file(&server.root, config::FILE, settings);
            let engine = FakeEngine::default();
            server.requested(&engine).unwrap();
            let e = server.stop(&engine, "crm").unwrap_err().to_string();
            assert!(e.contains("addons v3 are off on this server"), "{e}");
            assert!(engine.calls().is_empty() && server.asks().join("crm").exists());
            assert!(!server.root.join("addons/v3").exists() && shown(&server.root).is_empty());
        }
        file(&server.root, config::FILE, "{");
        server.requested(&FakeEngine::default()).unwrap();
        assert_eq!(server.done("crm"), (true, true));
    }

    #[test]
    fn the_admin_stops_an_addon_on_the_server() {
        let server = Server::new("admin");
        let engine = FakeEngine::default();
        server.stop(&engine, "crm").unwrap();
        assert_eq!(engine.calls(), ["stop crm", "update_restart_no crm"]);
        let mark = server.mark("crm").unwrap();
        assert_eq!((mark.by, mark.id.len(), mark.req.as_str(), server.done("crm")), (StoppedBy::Cli, 32, "", (true, true)));
        let said = server.said();
        assert_eq!(said, ["Stopping crm.", "crm has stopped.", "crm stays stopped until it is started in the panel."]);
        // an external one has its mark alone, and the admin is told what is left to them
        let engine = FakeEngine::default();
        server.stop(&engine, "own-bot").unwrap();
        assert!(engine.calls().is_empty() && server.done("own-bot") == (false, false));
        assert!(server.said().iter().any(|line| line.contains("does not end it")));
        // what the panel asks for and what Docker has not done are the unit's
        server.ask("mailer", "r1", 1000);
        server.stop(&FakeEngine::default(), "crm").unwrap();
        assert!(server.mark("mailer").is_none() && server.asks().join("mailer").exists());
        // what is left undone is an error, and the stop holds as far as it has come
        let engine = FakeEngine::default().failing("stop", HUNG).failing("kill", HUNG);
        let e = format!("{:#}", server.stop(&engine, "mailer").unwrap_err());
        assert!(e.contains("the stop of mailer is not complete") && e.contains(HUNG), "{e}");
        assert_eq!(server.done("mailer"), (true, false));
    }

    // A slip of the hand would leave a mark nobody takes off, and an addon of protocol 1 or 2 going on as
    // if nothing had been asked.
    #[test]
    fn the_admin_names_an_addon_of_protocol_3() {
        let server = Server::new("names");
        let refused = |iid: &str| {
            let engine = FakeEngine::default();
            let e = format!("{:#}", server.stop(&engine, iid).unwrap_err());
            assert!(engine.calls().is_empty() && server.mark(iid).is_none(), "{iid}");
            e
        };
        assert_eq!(refused("crn"), "this server has no addon \"crn\" of protocol 3");
        assert!(refused("yookassa").contains("yookassa is an addon of protocol 1 or 2"));
        assert!(refused("../crm").contains("is no addon's id"));
        // the panel has approved one, and an update keeps this host from starting it
        let want = json!({"format": 1, "gen": 5, "installs": {"newcomer": {"not": "in its form"}}, "removed": ["crn"]});
        file(&server.root, &format!("{PANEL_DIR}/v3/want.json"), &want.to_string());
        server.stop(&FakeEngine::default(), "newcomer").unwrap();
        assert_eq!(server.done("newcomer"), (false, true));
        assert!(refused("crn").contains("has no addon"), "it is removed");
        // one id for both: whichever runs
        server.state(|state| {
            state["installs"]["yookassa"] = json!({"status": "failed", "last": {"state": "refused", "code": "iid_taken"}});
        });
        assert!(refused("yookassa").contains("protocol 1 or 2"));
        server.state(|state| state["installs"]["yookassa"] = json!({"runtime": "container", "addr": "172.30.0.7"}));
        server.stop(&FakeEngine::default(), "yookassa").unwrap();
        assert_eq!(server.done("yookassa"), (true, true));
        // refused by this host for another reason: the next start may take it
        server.state(|state| state["installs"]["exporter"] = json!({"status": "failed"}));
        server.stop(&FakeEngine::default(), "exporter").unwrap();
        // nobody can tell when the state does not read
        file(&server.root, ROOT_STATE, "{");
        let engine = FakeEngine::default();
        assert!(server.stop(&engine, "whoever").is_err());
        assert_eq!((engine.calls().len(), server.done("whoever")), (2, (false, true)));
    }

    // The host's own health check stops an installation that keeps crashing.
    #[test]
    fn the_host_stops_one_by_itself() {
        let server = Server::new("health");
        let engine = FakeEngine::default();
        let crashing = ["crm", "mailer"].map(|iid| Request::of_health(iid).unwrap());
        server.run(|marks, say| carry_out(marks, &engine, crashing.to_vec(), say)).unwrap();
        assert_eq!(engine.calls().len(), 4);
        assert_eq!(server.mark("mailer").unwrap().by, StoppedBy::Health);
        assert_eq!((server.done("crm"), server.done("mailer")), ((true, true), (true, true)));
    }
}
