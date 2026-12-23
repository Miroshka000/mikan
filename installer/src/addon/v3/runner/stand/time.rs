//! A clock whose time passes only when somebody sleeps, with what happens on the server meanwhile.

use std::cell::{Cell, RefCell};
use std::collections::BTreeSet;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant};

use serde_json::{Value, json};

use crate::addon::PANEL_DIR;
use crate::addon::v3::handshake::Clock;
use crate::testdir::file;

/// What happens on the server once so much time has passed.
type Event = (Duration, Box<dyn FnOnce()>);

/// A clock whose time passes only when somebody sleeps, and the panel that looks at the server then.
pub struct Time {
    root: PathBuf,
    began: Instant,
    /// In milliseconds. The Docker of the stand lets it pass too, while a pull goes on.
    passed: Arc<AtomicU64>,
    /// The time of day, which nothing moves by itself.
    pub day: Cell<i64>,
    events: RefCell<Vec<Event>>,
    /// The manifests of the builds that shake hands.
    answers: RefCell<BTreeSet<String>>,
}

impl Time {
    pub fn new(root: &Path) -> Self {
        Self {
            root: root.to_owned(),
            began: Instant::now(),
            passed: Arc::default(),
            day: Cell::new(1_797_336_000), // 2026-12-15, of testdata/addons-v3/chains.json
            events: RefCell::default(),
            answers: RefCell::default(),
        }
    }

    pub fn passed(&self) -> Duration {
        Duration::from_millis(self.passed.load(Ordering::Relaxed))
    }

    /// Lets so much time pass, from wherever it is called.
    pub fn passing(&self) -> impl Fn(Duration) + Send + 'static + use<> {
        let passed = self.passed.clone();
        move |time| {
            passed.fetch_add(u64::try_from(time.as_millis()).unwrap(), Ordering::Relaxed);
        }
    }

    /// Has something happen so many seconds from now.
    pub fn after(&self, seconds: u64, event: impl FnOnce() + 'static) {
        self.events.borrow_mut().push((self.passed() + Duration::from_secs(seconds), Box::new(event)));
    }

    /// The build of this manifest shakes hands from now on.
    pub fn answer(&self, manifest_sha256: &str) {
        self.answers.borrow_mut().insert(manifest_sha256.to_owned());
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
        self.passing()(time);
        let (due, later): (Vec<Event>, _) = self.events.take().into_iter().partition(|(at, _)| *at <= self.passed());
        *self.events.borrow_mut() = later;
        due.into_iter().for_each(|(_, event)| event());
        self.shake_hands();
    }

    fn unix(&self) -> i64 {
        self.day.get()
    }
}
