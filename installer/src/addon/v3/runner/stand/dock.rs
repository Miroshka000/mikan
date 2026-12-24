//! A Docker with the containers of one server, which holds every start to the order of runner.rs.
//! engine::fake answers what it is told to, and knows of no container.

use std::collections::BTreeMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::Duration;

use anyhow::{Result, anyhow, bail};
use serde_json::Value;

use crate::addon::ROOT_STATE;
use crate::addon::v3::compose;
use crate::addon::v3::engine::{Container, Engine};
use crate::addon::v3::image::RunRef;
use crate::release::sha256_hex;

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
    /// The images that came in an archive, by the digest of the build: Docker knows them by their ID alone.
    loaded: BTreeMap<String, String>,
    /// What another command of the server does while a container is made, by the epoch of it: "crm 2".
    during_up: BTreeMap<String, Box<dyn FnOnce() + Send>>,
    /// What goes on every second of the pull of an image, until it says that the pull is done.
    during_pull: BTreeMap<String, Box<dyn FnMut() -> bool + Send>>,
}

impl Dock {
    pub fn new(root: &Path) -> Self {
        Self { root: root.to_owned(), there: Arc::default() }
    }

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

    /// The image of a letter came in an archive, and Docker has no digest of it.
    pub fn load(&self, letter: &str, id: &str) {
        self.lose(letter, None);
        self.there().loaded.insert(format!("sha256:{}", letter.repeat(64)), id.to_owned());
    }

    /// Has another command come while a container is made, such as "crm 2".
    pub fn during_up(&self, container: &str, other: impl FnOnce() + Send + 'static) {
        self.there().during_up.insert(container.to_owned(), Box::new(other));
    }

    /// Has the pull of the image of a letter go on until second, called every second of it, says it is done.
    pub fn during_pull(&self, letter: &str, second: impl FnMut() -> bool + Send + 'static) {
        self.there().during_pull.insert(image(letter), Box::new(second));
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
        let answer = self.ask(&call);
        self.there().calls.push(call);
        answer
    }

    /// A call that changes nothing, which may fail all the same.
    fn ask(&self, call: &str) -> Result<()> {
        let mut there = self.there();
        let failure = there.failures.get_mut(call).filter(|(times, _)| *times > 0).map(|(times, error)| {
            *times -= 1;
            anyhow!(error.clone())
        });
        failure.map_or(Ok(()), Err)
    }

    /// The container the compose file has for iid, as the state and the files have to be by then.
    fn made(&self, iid: &str) -> Container {
        let read = |path: &str| fs::read(self.root.join(path)).unwrap_or_else(|e| panic!("{path}: {e}"));
        let json = |path: &str| -> Value { serde_json::from_slice(&read(path)).unwrap() };
        let (service, state) = (json(compose::FILE)["services"][iid].clone(), json(ROOT_STATE));
        let entry = &state["installs"][iid];
        let epoch = service["labels"]["mikan.epoch"].as_str().unwrap();
        assert_eq!(entry["epoch"].to_string(), epoch, "the state comes before the container");
        assert!(["starting", "running"].contains(&entry["status"].as_str().unwrap()), "{entry}");
        assert_eq!(service["user"], format!("{0}:{0}", entry["uid"]));
        assert_eq!(service["networks"]["mikan-addons-v3"]["ipv4_address"], entry["addr"]);
        let digest = entry["digest"].as_str().unwrap();
        // One built on this server goes by its ID alone, which is its digest; a loaded one has another ID.
        let loaded = self.there().loaded.get(digest).cloned();
        assert_eq!(service["image"].as_str().unwrap().split('@').next_back(), Some(loaded.as_deref().unwrap_or(digest)), "{service}");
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
        if self.there().containers.get(iid).is_some_and(|container| container.running) {
            self.call(format!("kill {iid}"))?;
            self.change(iid, |container| container.running = false);
        }
        Ok(())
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

    fn image_present(&self, image: &RunRef) -> Result<bool> {
        self.ask("image_present")?;
        Ok(!self.there().absent.contains_key(&image.to_string()))
    }

    fn image_volumes(&self, _: &RunRef) -> Result<Vec<String>> {
        self.ask("image_volumes").map(|()| Vec::new())
    }

    fn manifest_size(&self, image: &RunRef) -> Result<u64> {
        self.there().absent.get(&image.to_string()).copied().flatten().ok_or_else(|| anyhow!("manifest unknown"))
    }

    fn disk_free(&self) -> Result<u64> {
        Ok(1 << 40)
    }

    fn pull(&self, image: &RunRef, go_on: &mut dyn FnMut() -> bool) -> Result<()> {
        let image = image.to_string();
        // Taken out for the time of the pull: it may ask this Docker for something else.
        let second = self.there().during_pull.remove(&image);
        if let Some(mut second) = second {
            while !second() {
                if !go_on() {
                    self.there().during_pull.insert(image.clone(), second);
                    self.there().calls.push(format!("cut {image}"));
                    bail!("it was stopped");
                }
            }
        }
        self.call(format!("pull {image}"))?;
        self.there().absent.remove(&image);
        Ok(())
    }
}
