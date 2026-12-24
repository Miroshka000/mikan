//! The newest documents this host has taken, of each place by the key that signed them: an older one, or
//! another one under the same seq, is refused after a restart too (§2.4). What another key signs counts
//! anew: whoever got hold of a key could sign the highest number there is, and nothing newer would ever
//! come of the key that takes the place of it.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::Result;
use serde::{Deserialize, Serialize};

use super::fault::{self, Fault, Refused};
use super::pins::{load_json, save_json};
use crate::addon::r#gen::TrustDocument;

/// Where they are below DIR: root's own, and in no backup.
const FILE: &str = "addons/v3/seen.json";

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Mark {
    /// The fingerprint of the key that signed it.
    pub key: String,
    pub seq: i64,
    pub sha256: String,
}

#[derive(Debug, Default)]
pub struct Seen {
    /// By place, as the last command left them: what a document is held to. want.json may name two roots of
    /// one place, when a newer one came while the panel wrote it, and neither is older than these.
    before: BTreeMap<String, Mark>,
    newest: BTreeMap<String, Mark>,
    /// As the disk has them.
    saved: BTreeMap<String, Mark>,
}

impl Seen {
    /// Those of the server at root. A file that does not read is an error, as seq would start over without
    /// it.
    pub fn load(root: &Path) -> Result<Self> {
        Ok(Self::of(load_json(root, FILE)?))
    }

    pub fn of(marks: BTreeMap<String, Mark>) -> Self {
        Self { newest: marks.clone(), saved: marks.clone(), before: marks }
    }

    /// Writes them, unless nothing newer has come.
    pub fn save(&mut self, root: &Path) -> Result<()> {
        if self.newest != self.saved {
            save_json(root, FILE, &self.newest)?;
            self.saved = self.newest.clone();
        }
        Ok(())
    }

    /// Whether a document of place was ever taken here.
    pub fn knows(&self, place: &str) -> bool {
        self.before.contains_key(place)
    }

    /// Refuses a document of place that is older than the one seen of its signer, or another one under its
    /// seq.
    pub fn check(&self, place: &str, kind: &TrustDocument, mark: &Mark) -> fault::Result<()> {
        let Some(seen) = self.before.get(place).filter(|seen| seen.key == mark.key) else { return Ok(()) };
        let reason = if mark.seq < seen.seq {
            format!("its seq is {} after {}", mark.seq, seen.seq)
        } else if mark.seq == seen.seq && mark.sha256 != seen.sha256 {
            format!("seq {} came before with other bytes", mark.seq)
        } else {
            return Ok(());
        };
        Err(Refused::document(kind, Fault::RolledBack, reason))
    }

    /// Takes note of a document that has been verified.
    pub fn take(&mut self, place: &str, mark: Mark) {
        let newer = self.newest.get(place).is_none_or(|seen| seen.key != mark.key || seen.seq < mark.seq);
        if newer {
            self.newest.insert(place.to_owned(), mark);
        }
    }

    /// Holds what comes from now on to what this command has taken as well.
    pub fn hold_to_newest(&mut self) {
        self.before.clone_from(&self.newest);
    }

    /// Lets go of what was seen of place by this command.
    pub fn forget_new(&mut self, place: &str) {
        match self.before.get(place) {
            Some(mark) => self.newest.insert(place.to_owned(), mark.clone()),
            None => self.newest.remove(place),
        };
    }
}
