//! A server for the tests of what runs the installations: the files of a panel and of root, a Docker, a
//! firewall and a clock that are not there, and a panel that takes the handshake of the builds it is
//! told to. The Docker holds every start to the order of runner.rs.

use std::cell::{Cell, RefCell};
use std::collections::{BTreeMap, BTreeSet};
use std::fs::{self, File};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use anyhow::{Result, anyhow};
use serde_json::{Value, json};

use super::{Runner, Tools};
use crate::addon::r#gen::{Last, StateInstall, StopRequest};
use crate::addon::v3::apply::apply;
use crate::addon::v3::creds::Files;
use crate::addon::v3::engine::{Container, Engine};
use crate::addon::v3::fixture;
use crate::addon::v3::handshake::Clock;
use crate::addon::v3::image::RunRef;
use crate::addon::v3::stops::{Marks, Request};
use crate::addon::v3::{Net, compose};
use crate::addon::{PANEL_DIR, ROOT_STATE};
use crate::nft::fake::Kernel;
use crate::release::sha256_hex;
use crate::testdir::file;

pub struct Stand {
    pub root: PathBuf,
    pub net: Cell<Net>,
    pub kernel: Kernel,
    pub docker: Dock,
    pub time: Time,
    /// Why the bridge cannot be had, when it cannot.
    pub no_bridge: Cell<Option<&'static str>>,
    said: RefCell<Vec<String>>,
    r#gen: Cell<u64>,
}

impl Drop for Stand {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.root);
    }
}

impl Stand {
    #[track_caller]
    pub fn new(name: &str) -> Self {
        let (root, net) = fixture::server(&format!("stand-{name}"), "172.30.0.0/24");
        fs::create_dir_all(root.join("run")).unwrap();
        Self {
            docker: Dock { root: root.clone(), there: Arc::default() },
            time: Time {
                root: root.clone(),
                began: Instant::now(),
                passed: Cell::default(),
                events: RefCell::default(),
                answers: RefCell::default(),
            },
            root,
            net: Cell::new(net),
            kernel: Kernel::default(),
            no_bridge: Cell::default(),
            said: RefCell::default(),
            r#gen: Cell::new(1_000_000),
        }
    }

    /// Runs a command of the server, with the state as it is on the disk now.
    pub fn run<T>(&self, command: impl FnOnce(&mut Runner, &mut dyn FnMut(&str)) -> T) -> T {
        let (mut kernel, credentials, lock) = (self.kernel.clone(), self.credentials(), self.lock());
        let give = |_: &File, _: u32| Ok(());
        let bridge = |_: &Net| self.no_bridge.get().map_or(Ok(()), |why| Err(anyhow!(why)));
        let tools = Tools {
            engine: &self.docker,
            files: Files::of(&credentials, &give),
            marks: Marks::of(&self.root, &lock, &mut kernel),
            clock: &self.time,
            bridge: &bridge,
        };
        let mut runner = Runner::new(&self.root, self.net.get(), tools).unwrap();
        command(&mut runner, &mut |line| self.said.borrow_mut().push(line.to_owned()))
    }

    pub fn apply(&self) -> Result<()> {
        self.run(|runner, say| apply(runner, say))
    }

    /// Applies want.json, and it has to be done whole.
    #[track_caller]
    pub fn applied(&self) {
        self.apply().unwrap();
        assert_eq!(self.state()["want_gen"], self.r#gen.get());
    }

    /// What the commands have said since the last time it was asked.
    pub fn said(&self) -> Vec<String> {
        self.said.take()
    }

    pub fn credentials(&self) -> PathBuf {
        self.root.join("run/mikan-addons")
    }

    pub fn lock(&self) -> PathBuf {
        self.root.join("net.lock")
    }

    /// The manifest of a build, where the panel puts it; and the sha256 of it.
    pub fn manifest(&self, manifest: &Value) -> String {
        let text = manifest.to_string();
        let sha256 = sha256_hex(text.as_bytes());
        file(&self.root, &format!("{PANEL_DIR}/v3/manifests/{sha256}"), &text);
        sha256
    }

    /// What want.json asks of an installation that is to run this build: a container of the image with the
    /// digest of one letter, a to f.
    pub fn wanted(&self, letter: &str, rev: u64) -> Value {
        let digest = format!("sha256:{}", letter.repeat(64));
        let runtime = json!({"type": "container", "image": format!("ghcr.io/acme/{letter}"), "digest": digest});
        self.wanted_as(letter, rev, &digest, &runtime)
    }

    /// The same of a process of the admin's; the letter tells one manifest from another.
    pub fn wanted_external(&self, letter: &str, rev: u64) -> Value {
        let mut wanted = self.wanted_as(letter, rev, "", &json!({"type": "external"}));
        wanted["digest"] = format!("sha256:{}", wanted["manifest_sha256"].as_str().unwrap()).into();
        wanted
    }

    pub fn wanted_as(&self, letter: &str, rev: u64, digest: &str, runtime: &Value) -> Value {
        let version = format!("1.0.0-{letter}");
        let sha256 = self.manifest(&json!({"manifest": 3, "ref": "local/x", "version": version, "runtime": runtime}));
        json!({"ref": "local/x", "version": version, "tier": "local", "source_kind": "local", "digest": digest,
            "manifest_sha256": sha256, "rev": rev, "holder": false, "run": true})
    }

    /// Writes want.json of these installations, later than the one before. Gives its gen.
    pub fn want(&self, installs: &[(&str, &Value)]) -> u64 {
        self.want_with(installs, &[])
    }

    pub fn want_with(&self, installs: &[(&str, &Value)], removed: &[&str]) -> u64 {
        let r#gen = self.r#gen.get() + 1000;
        self.r#gen.set(r#gen);
        let installs: BTreeMap<_, _> = installs.iter().copied().collect();
        self.want_text(&json!({"format": 1, "gen": r#gen, "installs": installs, "removed": removed}).to_string());
        r#gen
    }

    pub fn want_text(&self, text: &str) {
        file(&self.root, &format!("{PANEL_DIR}/v3/want.json"), text);
    }

    /// The panel takes the handshake of the build of wanted, as long as its container runs.
    pub fn answers(&self, wanted: &Value) {
        self.time.answers.borrow_mut().insert(wanted["manifest_sha256"].as_str().unwrap().to_owned());
    }

    /// Both copies of the state, which are one text; with no token in it.
    #[track_caller]
    pub fn state(&self) -> Value {
        let text = fs::read_to_string(self.root.join(ROOT_STATE)).unwrap();
        assert_eq!(fs::read_to_string(self.root.join(PANEL_DIR).join("state.json")).unwrap(), text);
        for token in ["mab_", "mbt_", "mat_"] {
            assert!(!text.contains(token), "{token}");
        }
        serde_json::from_str(&text).unwrap()
    }

    /// What the state has of iid; None when it has nothing.
    #[track_caller]
    pub fn entry(&self, iid: &str) -> Option<StateInstall> {
        self.state()["installs"].get(iid).map(|entry| serde_json::from_value(entry.clone()).unwrap())
    }

    #[track_caller]
    pub fn last(&self, iid: &str) -> Last {
        self.entry(iid).and_then(|entry| entry.last).unwrap_or_else(|| panic!("no outcome of {iid}"))
    }

    /// What is there of iid in a word: its status, its epoch and the letter of its build.
    #[track_caller]
    pub fn is(&self, iid: &str) -> String {
        let entry = self.entry(iid).unwrap_or_else(|| panic!("the state has no {iid}"));
        let status = serde_json::to_value(entry.status).unwrap();
        format!("{} {} {}", status.as_str().unwrap(), entry.epoch, entry.digest.chars().nth(7).unwrap_or('-'))
    }

    /// An emergency stop, as another command makes it.
    pub fn stop(&self, iid: &str, id: &str, at: u64) {
        stop(&self.root, &self.lock(), &mut self.kernel.clone(), iid, id, at);
    }

    /// The marks as the panel sees them, by installation: their ids.
    pub fn marks(&self) -> BTreeMap<String, String> {
        let Ok(text) = fs::read(self.root.join(PANEL_DIR).join("v3/stops.json")) else { return BTreeMap::new() };
        let stops: Value = serde_json::from_slice(&text).unwrap();
        let marks = stops["stops"].as_object().unwrap().iter();
        marks.map(|(iid, mark)| (iid.clone(), mark["id"].as_str().unwrap().to_owned())).collect()
    }
}

pub fn stop(root: &Path, lock: &Path, kernel: &mut Kernel, iid: &str, id: &str, at: u64) {
    let request = Request::of_panel(iid, &StopRequest { format: 1, id: id.into(), at }).unwrap();
    Marks::of(root, lock, kernel).mark_all(&[request]).unwrap();
}

/// What happens on the server once so much time has passed.
type Event = (Duration, Box<dyn FnOnce()>);

/// A clock whose time passes only when somebody sleeps, and the panel that looks at the server then.
pub struct Time {
    root: PathBuf,
    began: Instant,
    passed: Cell<Duration>,
    events: RefCell<Vec<Event>>,
    /// The manifests of the builds that shake hands.
    answers: RefCell<BTreeSet<String>>,
}

impl Time {
    pub fn passed(&self) -> Duration {
        self.passed.get()
    }

    /// Has something happen so many seconds from now.
    pub fn after(&self, seconds: u64, event: impl FnOnce() + 'static) {
        self.events.borrow_mut().push((self.passed() + Duration::from_secs(seconds), Box::new(event)));
    }

    /// Writes the handshakes of the builds that are being started, as the panel does by what it reads.
    fn shake_hands(&self) {
        let state: Value = serde_json::from_slice(&fs::read(self.root.join(PANEL_DIR).join("state.json")).unwrap()).unwrap();
        for (iid, entry) in state["installs"].as_object().unwrap() {
            let sha256 = entry["manifest_sha256"].as_str().unwrap_or_default();
            if entry["status"] == "starting" && self.answers.borrow().contains(sha256) {
                let word = json!({"format": 1, "epoch": entry["epoch"], "digest": entry["digest"], "manifest_sha256": sha256, "at": 5});
                file(&self.root, &format!("{PANEL_DIR}/v3/handshakes/{iid}.json"), &word.to_string());
            }
        }
    }
}

impl Clock for Time {
    fn now(&self) -> Instant {
        self.began + self.passed()
    }

    fn sleep(&self, time: Duration) {
        self.passed.set(self.passed() + time);
        let (due, later): (Vec<Event>, _) = self.events.take().into_iter().partition(|(at, _)| *at <= self.passed());
        *self.events.borrow_mut() = later;
        due.into_iter().for_each(|(_, event)| event());
        self.shake_hands();
    }
}

/// A Docker that has every image but those it is told not to. A clone is the same one.
#[derive(Clone)]
pub struct Dock {
    root: PathBuf,
    there: Arc<Mutex<There>>,
}

#[derive(Default)]
struct There {
    containers: BTreeMap<String, Container>,
    calls: Vec<String>,
    /// What a call says when it fails, and how many times more it does.
    failures: BTreeMap<String, (usize, String)>,
    /// The images that are not here, with the size their registry says; None: it has none such.
    absent: BTreeMap<String, Option<u64>>,
    /// What another command of the server does while a container is made, by the epoch of it: "crm 2".
    during_up: BTreeMap<String, Box<dyn FnOnce() + Send>>,
}

impl Dock {
    fn there(&self) -> MutexGuard<'_, There> {
        self.there.lock().unwrap()
    }

    /// The calls that change or start something, since the last time it was asked.
    pub fn calls(&self) -> Vec<String> {
        std::mem::take(&mut self.there().calls)
    }

    /// Has a call, such as "up crm", fail so many times.
    pub fn fail(&self, call: &str, times: usize, error: &str) {
        self.there().failures.insert(call.to_owned(), (times, error.to_owned()));
    }

    /// The image of a letter is not here, and its registry says it has so many bytes, or none.
    pub fn lose(&self, letter: &str, bytes: Option<u64>) {
        self.there().absent.insert(image(letter), bytes);
    }

    /// Has another command come while a container is made, such as "crm 2".
    pub fn during_up(&self, container: &str, other: impl FnOnce() + Send + 'static) {
        self.there().during_up.insert(container.to_owned(), Box::new(other));
    }

    /// The containers there are: "crm 3 up", with the epoch of each.
    pub fn containers(&self) -> Vec<String> {
        let line = |c: &Container| format!("{} {} {}", c.iid, c.epoch, if c.running { "up" } else { "ended" });
        self.there().containers.values().map(line).collect()
    }

    pub fn change(&self, iid: &str, change: impl FnOnce(&mut Container)) {
        change(self.there().containers.get_mut(iid).unwrap());
    }

    /// Every container goes, as with compose down.
    pub fn clear(&self) {
        self.there().containers.clear();
    }

    fn call(&self, call: String) -> Result<()> {
        let mut there = self.there();
        let failure = there.failures.get_mut(&call).filter(|(times, _)| *times > 0).map(|(times, error)| {
            *times -= 1;
            anyhow!(error.clone())
        });
        there.calls.push(call);
        failure.map_or(Ok(()), Err)
    }

    /// The container the compose file has for iid, as the state and the files have to be by then.
    fn made(&self, iid: &str) -> Container {
        let read = |path: &str| fs::read(self.root.join(path)).unwrap_or_else(|e| panic!("{path}: {e}"));
        let json = |path: &str| -> Value { serde_json::from_slice(&read(path)).unwrap() };
        let (service, state) = (json(compose::FILE)["services"][iid].clone(), json(ROOT_STATE));
        let entry = &state["installs"][iid];
        let epoch = service["labels"]["mikan.epoch"].as_str().unwrap();
        assert_eq!(
            (entry["status"].as_str(), entry["epoch"].to_string().as_str()),
            (Some("starting"), epoch),
            "the state comes before the container"
        );
        assert_eq!(service["user"], format!("{0}:{0}", entry["uid"]));
        assert_eq!(service["networks"]["mikan-addons-v3"]["ipv4_address"], entry["addr"]);
        assert!(service["image"].as_str().unwrap().ends_with(&format!("@{}", entry["digest"].as_str().unwrap())));
        let tokens = [("bootstrap", "bootstrap_sha256"), ("bot_token", "bot_token_sha256")];
        for (name, key) in tokens {
            let file = fs::read(self.root.join("run/mikan-addons").join(iid).join(name)).ok();
            assert_eq!(file.map(|token| sha256_hex(&token)).as_deref(), entry.get(key).and_then(Value::as_str), "{name} of {iid}");
        }
        assert_eq!(service["environment"].get("MIKAN_BOT_API").is_some(), entry.get("bot_token_sha256").is_some());
        let epoch = epoch.parse().unwrap();
        Container {
            iid: iid.into(),
            epoch,
            id: format!("{iid}-{epoch}"),
            running: true,
            restarting: false,
            restarts: 0,
            oom_killed: false,
            started_at: 1,
        }
    }
}

fn image(letter: &str) -> String {
    format!("ghcr.io/acme/{letter}@sha256:{}", letter.repeat(64))
}

impl Engine for Dock {
    fn up(&self, iid: &str) -> Result<()> {
        let container = self.made(iid);
        let name = format!("{iid} {}", container.epoch);
        self.call(format!("up {name}"))?;
        let other = {
            let mut there = self.there();
            let before = there.containers.insert(iid.to_owned(), container);
            assert!(before.is_none_or(|before| !before.running), "the container before has not ended when the new tokens are there");
            there.during_up.remove(&name)
        };
        if let Some(other) = other {
            other();
        }
        Ok(())
    }

    fn stop(&self, iid: &str, _: Duration) -> Result<()> {
        if self.there().containers.get(iid).is_some_and(|container| container.running) {
            self.call(format!("stop {iid}"))?;
            self.change(iid, |container| container.running = false);
        }
        Ok(())
    }

    fn kill(&self, iid: &str) -> Result<()> {
        panic!("nothing here kills {iid}");
    }

    fn rm(&self, iid: &str) -> Result<()> {
        if self.there().containers.contains_key(iid) {
            self.call(format!("rm {iid}"))?;
            self.there().containers.remove(iid);
        }
        Ok(())
    }

    fn update_restart_no(&self, iid: &str) -> Result<()> {
        if self.there().containers.contains_key(iid) {
            self.call(format!("restart=no {iid}"))?;
        }
        Ok(())
    }

    fn inspect(&self) -> Result<Vec<Container>> {
        if let Some((times, error)) = self.there().failures.get("inspect")
            && *times > 0
        {
            return Err(anyhow!(error.clone()));
        }
        Ok(self.there().containers.values().cloned().collect())
    }

    fn image_present(&self, image: &RunRef) -> bool {
        !self.there().absent.contains_key(&image.to_string())
    }

    fn image_volumes(&self, _: &RunRef) -> Result<Vec<String>> {
        Ok(Vec::new())
    }

    fn manifest_size(&self, image: &RunRef) -> Result<u64> {
        self.there().absent.get(&image.to_string()).copied().flatten().ok_or_else(|| anyhow!("manifest unknown"))
    }

    fn disk_free(&self) -> Result<u64> {
        Ok(1 << 40)
    }

    fn pull(&self, image: &RunRef, _: &mut dyn FnMut() -> bool) -> Result<()> {
        self.call(format!("pull {image}"))?;
        self.there().absent.remove(&image.to_string());
        Ok(())
    }
}
