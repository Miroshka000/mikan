//! A server for the tests of what runs the installations: the files of a panel and of root, a Docker, a
//! firewall and a clock that are not there, and a panel that takes the handshake of the builds it is
//! told to. The Docker holds every start to the order of runner.rs.

use std::cell::{Cell, RefCell};
use std::collections::BTreeMap;
use std::fs::{self, File};
use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime};

use anyhow::{Result, anyhow};
use serde_json::{Value, json};

use super::{Runner, Tools};
use crate::addon::r#gen::{Last, StateInstall, StopRequest};
use crate::addon::v3::apply::apply;
use crate::addon::v3::creds::Files;
use crate::addon::v3::stops::{Marks, Request};
use crate::addon::v3::trust::chain::Origins;
use crate::addon::v3::{Net, fixture};
use crate::addon::{PANEL_DIR, ROOT_STATE};
use crate::clock;
use crate::nft::fake::Kernel;
use crate::release::sha256_hex;
use crate::testdir::file;

mod dock;
mod time;

use dock::Dock;
use time::Time;

pub struct Stand {
    pub root: PathBuf,
    pub net: Cell<Net>,
    pub kernel: Kernel,
    pub docker: Dock,
    pub time: Time,
    pub origins: Origins,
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
            docker: Dock::new(&root),
            time: Time::new(&root),
            origins: Origins::of_build().unwrap(),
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
            origins: &self.origins,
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

    /// The same of the image with this ID that is of this server's own.
    pub fn wanted_local(&self, id: &str, rev: u64) -> Value {
        self.wanted_as("local", rev, id, &json!({"type": "container", "image": "mikan-local/x", "digest": id}))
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

    /// The clock of the server was ahead by so much when the panel wrote its last want.json, and has been set
    /// right since: the panel's stamps go on from there.
    pub fn stamps_ahead(&self, by: Duration) {
        self.r#gen.set(clock::unix_ms(SystemTime::now() + by));
    }

    pub fn want_text(&self, text: &str) {
        file(&self.root, &format!("{PANEL_DIR}/v3/want.json"), text);
    }

    /// The panel takes the handshake of the build of wanted, as long as its container runs.
    pub fn answers(&self, wanted: &Value) {
        self.time.answer(wanted["manifest_sha256"].as_str().unwrap());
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
