//! The catalog of the official addons, read and checked by the host itself (§16.5): what the move of a
//! server to v3 installs, and what mikan addon load takes an archive for. While the addons run it is the
//! panel that brings the documents (apply::trusted); here there may be no panel of v3 yet, and the one there
//! is may not be asked.
//!
//! The chain is held to the keys of this build and to what the server has seen before (trust). Whatever is
//! wrong with it, the end of its term too, is an error and never an empty catalog: the addons a catalog does
//! not have are stopped by the move.

#![cfg_attr(not(test), expect(dead_code, reason = "the lists of the move to v3 take it up (§19, step 11)"))]

mod reading;
#[cfg(test)]
mod tests;

use std::path::Path;

use anyhow::{Result, anyhow};

use super::trust::chain::{Doc, Origins};
use super::trust::seen::Seen;
use super::trust::verdict::is_prerelease;
use crate::release::Fetch;
use reading::{CATALOG, REGISTRY, Reading, Site, Unread};

/// What the marketplace is asked with.
#[derive(Clone, Copy)]
pub struct Ask<'a> {
    /// The directory of the server, which has what was seen before.
    pub root: &'a Path,
    pub fetch: Fetch<'a>,
    /// Unix seconds.
    pub now: i64,
    /// Whether what is seen now is noted for the next time: by a command that holds crate::lock. The ones
    /// that only show something leave it.
    pub note: bool,
}

/// Which builds of the catalog are wanted.
#[derive(Clone, Copy)]
pub enum Wanted<'a> {
    /// The newest ones of these refs. A ref the catalog does not have has none.
    Newest(&'a [&'a str]),
    /// The one of the image with this digest, whatever addon it is of.
    Digest(&'a str),
}

/// The catalog in force with the builds that were wanted of it.
#[derive(Debug)]
pub struct Catalog {
    pub index: Doc,
    pub timestamp: Doc,
    builds: Vec<Build>,
}

/// A version of an official addon this mikan may install: its chain holds, nothing revokes it, and it is made
/// for the addon API of this release. The bytes are those its chain is made of, as they are published.
#[derive(Debug, Clone)]
pub struct Build {
    pub r#ref: String,
    /// The id the catalog installs it under.
    pub iid: String,
    pub version: String,
    pub image: String,
    pub digest: String,
    pub manifest_sha256: String,
    pub manifest: Vec<u8>,
    /// Base64 of the author's signature.
    pub manifest_sig: String,
    pub doc_sha256: String,
    pub doc: Vec<u8>,
    /// None when the publisher's key has never changed.
    pub publisher_doc: Option<Vec<u8>>,
}

impl Build {
    /// The range of the addon API it is made for, by its manifest.
    pub fn addon_api(&self) -> Result<String> {
        reading::addon_api_of(&self.manifest)
    }
}

impl Catalog {
    /// The newest version of an addon, a pre-release for the beta channel alone (Wanted::Newest).
    pub fn newest(&self, r#ref: &str, beta: bool) -> Option<&Build> {
        self.builds.iter().find(|build| build.r#ref == r#ref && (beta || !is_prerelease(&build.version)))
    }

    /// The version of the image with this digest (Wanted::Digest).
    pub fn by_digest(&self, digest: &str) -> Option<&Build> {
        self.builds.iter().find(|build| build.digest == digest)
    }

    /// A catalog of these builds, for the tests of what goes by one.
    #[cfg(test)]
    pub fn of(builds: Vec<Build>) -> Self {
        let root = Doc { doc: String::new(), bytes: Vec::new(), sig: String::new() };
        Self { index: root.clone(), timestamp: root, builds }
    }
}

/// What the registry of community addons has for an addon of protocol 1 or 2, by its repository.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum InRegistry {
    /// A version of protocol 3.
    Known(String),
    No,
    /// The registry could not be read, or does not hold.
    Unknown,
}

/// Reads the catalog and the builds that are wanted of it.
pub fn load(ask: &Ask, wanted: Wanted) -> Result<Catalog> {
    load_by(&Origins::of_build()?, ask, wanted)
}

fn load_by(origins: &Origins, ask: &Ask, wanted: Wanted) -> Result<Catalog> {
    read(&CATALOG, ask, |seen| {
        let mut reading = Reading::open(&CATALOG, origins, ask, seen)?;
        let builds = match wanted {
            Wanted::Newest(refs) => reading.newest(refs, seen)?,
            Wanted::Digest(digest) => reading.of_digest(digest, seen)?,
        };
        let (index, timestamp) = reading.into_roots();
        Ok(Catalog { index, timestamp, builds })
    })
}

/// What the registry has for each of these repositories, github.com/<owner>/<name>. It is a hint for the
/// admin, so nothing hangs on it and why it is Unknown is not told.
pub fn in_registry(ask: &Ask, repos: &[&str]) -> Vec<InRegistry> {
    Origins::of_build().map_or_else(|_| vec![InRegistry::Unknown; repos.len()], |origins| in_registry_by(&origins, ask, repos))
}

fn in_registry_by(origins: &Origins, ask: &Ask, repos: &[&str]) -> Vec<InRegistry> {
    let known = read(&REGISTRY, ask, |seen| {
        let mut reading = Reading::open(&REGISTRY, origins, ask, seen)?;
        repos.iter().map(|repo| Ok(reading.version_of(repo)?.map_or(InRegistry::No, InRegistry::Known))).collect()
    });
    known.unwrap_or_else(|_| vec![InRegistry::Unknown; repos.len()])
}

/// Reads a site by what the server has seen of it, and once more when what comes looks torn: the files of a
/// release are replaced one by one. What has been verified is noted whatever becomes of the rest, so the
/// second reading gives nothing older than the first has verified: the servers of a site do not all change
/// at once, and this host would refuse the documents it had been given here itself.
fn read<T>(site: &Site, ask: &Ask, mut reading: impl FnMut(&mut Seen) -> Result<T, Unread>) -> Result<T> {
    let mut seen = Seen::load(ask.root)?;
    let mut read = reading(&mut seen);
    if read.as_ref().is_err_and(Unread::is_torn) {
        seen.hold_to_newest();
        read = reading(&mut seen);
    }
    let noted = if ask.note { seen.save(ask.root) } else { Ok(()) };
    let read = read.map_err(|e| match e {
        Unread::Absent => anyhow!("{} is not published yet", site.name),
        e => anyhow!("{}: {e}", site.name),
    })?;
    noted?;
    Ok(read)
}
