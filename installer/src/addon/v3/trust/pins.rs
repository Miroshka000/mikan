//! Where the catalog and the registry are published, and the keys of the sources an admin has added (§2.4),
//! by the address of their index: the host takes the one the panel names when it first verifies an
//! installation of the source, and no other later.

use std::collections::BTreeMap;
use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use anyhow::{Context, Result};
use serde::Serialize;
use serde::de::DeserializeOwned;

use crate::panelfs;

/// The releases the catalog and the registry are published in, as the panel reads them (v3index).
pub const CATALOG_RELEASE: &str = "https://github.com/getmikan/marketplace/releases/latest/download/";
pub const REGISTRY_RELEASE: &str = "https://github.com/getmikan/marketplace-community/releases/latest/download/";

/// Where the keys of the sources are below DIR: root's own, and in no backup.
pub const FILE: &str = "addons/v3/sources.json";

/// The most sources a server keeps a key of: the panel names them.
const SOURCES_MAX: usize = 512;

#[derive(Debug, Default)]
pub struct Pins {
    keys: BTreeMap<String, String>,
    changed: bool,
}

/// What the pins say of a key a source is to be verified by.
#[derive(Debug, PartialEq, Eq)]
pub enum Pinned {
    /// It is the source's.
    Same,
    /// The host knows no key of the source yet.
    New,
    /// The source has another.
    Other,
    /// There is no room for one more source.
    Full,
}

impl Pins {
    /// Those of the server at root. A file that does not read is an error: any key would be taken without
    /// it.
    pub fn load(root: &Path) -> Result<Self> {
        Ok(Self { keys: load_json(root, FILE)?, changed: false })
    }

    pub fn save(&mut self, root: &Path) -> Result<()> {
        if self.changed {
            save_json(root, FILE, &self.keys)?;
            self.changed = false;
        }
        Ok(())
    }

    pub fn look(&self, url: &str, key: &str) -> Pinned {
        match self.keys.get(url) {
            Some(pinned) if pinned == key => Pinned::Same,
            Some(_) => Pinned::Other,
            None if self.keys.len() >= SOURCES_MAX => Pinned::Full,
            None => Pinned::New,
        }
    }

    /// Pins the key of a source an installation of which has been verified by it.
    pub fn pin(&mut self, url: &str, key: &str) {
        self.keys.insert(url.to_owned(), key.to_owned());
        self.changed = true;
    }
}

/// A file of root's below DIR; its zero value when there is none.
pub fn load_json<T: DeserializeOwned + Default>(root: &Path, file: &str) -> Result<T> {
    let path = root.join(file);
    match fs::read(&path) {
        Ok(text) => serde_json::from_slice(&text).with_context(|| format!("{} is malformed", path.display())),
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(T::default()),
        Err(e) => Err(e).with_context(|| format!("read {}", path.display())),
    }
}

pub fn save_json(root: &Path, file: &str, value: &impl Serialize) -> Result<()> {
    panelfs::write_root(&root.join(file), serde_json::to_string_pretty(value)?.as_bytes())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_releases_are_those_the_panel_reads() {
        let go = fs::read_to_string("../internal/panel/addons/v3index/index.go").unwrap();
        assert!(go.contains(&format!("catalogRelease  = \"{CATALOG_RELEASE}\"")), "v3index.catalogRelease differs");
        assert!(go.contains(&format!("registryRelease = \"{REGISTRY_RELEASE}\"")), "v3index.registryRelease differs");
    }
}
