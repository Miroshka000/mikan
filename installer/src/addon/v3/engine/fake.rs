//! An engine for tests: it has the images, the registry and the disk it is given, and writes down
//! what it is asked, in order.

use std::collections::{BTreeMap, VecDeque};
use std::path::Path;
use std::sync::Mutex;
use std::time::Duration;

use anyhow::{Context, Result, anyhow, bail};

use super::{Container, Engine};
use crate::addon::v3::image::RunRef;

/// An image of the registry: the bytes of its layers, and its VOLUMEs.
type Published = (u64, Vec<String>);

pub struct FakeEngine {
    registry: BTreeMap<String, Published>,
    /// The images that are here, with their VOLUMEs.
    images: Mutex<BTreeMap<String, Vec<String>>>,
    /// What disk_free answers, one after another; the last answer stays.
    disk: Mutex<VecDeque<u64>>,
    /// The error of the calls that fail, by the method's name or by the whole line in calls.
    failures: BTreeMap<&'static str, &'static str>,
    calls: Mutex<Vec<String>>,
    /// What goes on while a call is made, by its line in calls.
    during: Box<dyn Fn(&str) + Send + Sync>,
    /// A pull writes to no disk of anybody else's.
    apart: bool,
}

impl Default for FakeEngine {
    /// Nothing in the registry, nothing here, and a terabyte free.
    fn default() -> Self {
        Self {
            registry: BTreeMap::new(),
            images: Mutex::default(),
            disk: Mutex::new([1 << 40].into()),
            failures: BTreeMap::new(),
            calls: Mutex::default(),
            during: Box::new(|_| {}),
            apart: false,
        }
    }
}

impl FakeEngine {
    pub fn with_registry(image: &RunRef, bytes: u64, volumes: &[&str]) -> Self {
        Self::default().publishing(image, bytes, volumes)
    }

    /// The registry has this image as well.
    pub fn publishing(mut self, image: &RunRef, bytes: u64, volumes: &[&str]) -> Self {
        self.registry.insert(image.to_string(), (bytes, volumes.iter().map(|path| (*path).to_owned()).collect()));
        self
    }

    pub fn on_another_disk(self) -> Self {
        Self { apart: true, ..self }
    }

    pub fn with_disk(mut self, free: &[u64]) -> Self {
        self.disk = Mutex::new(free.iter().copied().collect());
        self
    }

    /// call is a method, or one on a container: "stop crm".
    pub fn failing(mut self, call: &'static str, error: &'static str) -> Self {
        self.failures.insert(call, error);
        self
    }

    /// Has the test look at its server in the middle of every call, or keep Docker at it.
    pub fn during(self, look: impl Fn(&str) + Send + Sync + 'static) -> Self {
        Self { during: Box::new(look), ..self }
    }

    /// Every image of the registry is here already.
    pub fn pulled(self) -> Self {
        let here = self.registry.iter().map(|(image, (_, volumes))| (image.clone(), volumes.clone())).collect();
        Self { images: Mutex::new(here), ..self }
    }

    pub fn calls(&self) -> Vec<String> {
        self.calls.lock().unwrap().clone()
    }

    fn call(&self, method: &'static str, of: &dyn std::fmt::Display) -> Result<()> {
        let call = format!("{method} {of}").trim_end().to_owned();
        self.calls.lock().unwrap().push(call.clone());
        (self.during)(&call);
        let failure = self.failures.get(method).or_else(|| self.failures.get(call.as_str()));
        failure.map_or(Ok(()), |error| Err(anyhow!(*error)))
    }
}

impl Engine for FakeEngine {
    fn up(&self, iid: &str) -> Result<()> {
        self.call("up", &iid)
    }

    fn stop(&self, iid: &str, _grace: Duration) -> Result<()> {
        self.call("stop", &iid)
    }

    fn kill(&self, iid: &str) -> Result<()> {
        self.call("kill", &iid)
    }

    fn rm(&self, iid: &str) -> Result<()> {
        self.call("rm", &iid)
    }

    fn update_restart_no(&self, iid: &str) -> Result<()> {
        self.call("update_restart_no", &iid)
    }

    fn inspect(&self) -> Result<Vec<Container>> {
        self.call("inspect", &"").map(|()| Vec::new())
    }

    fn image_present(&self, image: &RunRef) -> Result<bool> {
        self.call("image_present", image)?;
        Ok(self.images.lock().unwrap().contains_key(&image.to_string()))
    }

    fn image_volumes(&self, image: &RunRef) -> Result<Vec<String>> {
        self.call("image_volumes", image)?;
        self.images.lock().unwrap().get(&image.to_string()).cloned().context("No such image")
    }

    fn manifest_size(&self, image: &RunRef) -> Result<u64> {
        self.call("manifest_size", image)?;
        self.registry.get(&image.to_string()).map(|(bytes, _)| *bytes).context("manifest unknown")
    }

    fn disk_free(&self) -> Result<u64> {
        self.call("disk_free", &"")?;
        let mut disk = self.disk.lock().unwrap();
        if disk.len() > 1 { disk.pop_front() } else { disk.front().copied() }.context("no disk")
    }

    fn pulls_onto(&self, _: &Path) -> Result<bool> {
        Ok(!self.apart)
    }

    /// Asks go_on for every answer the disk has left.
    fn pull(&self, image: &RunRef, go_on: &mut dyn FnMut() -> bool) -> Result<()> {
        self.call("pull", image)?;
        let answers = self.disk.lock().unwrap().len();
        for _ in 0..answers {
            if !go_on() {
                bail!("stopped");
            }
        }
        let (_, volumes) = self.registry.get(&image.to_string()).context("manifest unknown")?;
        self.images.lock().unwrap().insert(image.to_string(), volumes.clone());
        Ok(())
    }
}
