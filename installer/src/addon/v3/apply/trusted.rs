//! The chain of trust of what an apply starts (§2.4). The documents are the panel's to bring (docs of
//! want.json) and this host's to check: by the keys of its build, by what it has seen before and by the
//! clock of the server.
//!
//! A build that has run here already passed the chain then. It is started again whatever the panel can
//! bring of its documents and however old they are, as long as none in force speaks against it (§2.7).

use anyhow::Result;

use super::Round;
use crate::addon::r#gen::{DOC_DIR, DOC_MAX_BYTES, MANIFEST_DIR, MANIFEST_MAX_BYTES, SourceKind, WantDoc, WantInstall, WantSource};
use crate::addon::v3::failure::{CHAIN_UNCHECKED, Failure, MANIFEST_MISMATCH, SOURCE_KEY_CHANGED};
use crate::addon::v3::runner::Trouble;
use crate::addon::v3::trust::chain::{Doc, Origin, Raw, judge, verify};
use crate::addon::v3::trust::fault::Refused;
use crate::addon::v3::trust::key::Key;
use crate::addon::v3::trust::link::Manifest;
use crate::addon::v3::trust::pins::{self, Pinned, Pins};
use crate::addon::v3::trust::seen::Seen;
use crate::addon::v3::trust::verdict::ADDON_REVOKED;
use crate::addon::v3::want::document;

/// The most documents of one installation: its own chain, that of the catalog and that of the registry.
const DOCS_MAX: usize = 32;

/// The longest address of a source.
const URL_MAX: usize = 2048;

/// What this host remembers of the chains it has verified.
pub struct Ledger {
    seen: Seen,
    pins: Pins,
}

/// A build as want.json names it, the wanted one or the one to go back to.
pub struct Named<'b> {
    pub digest: &'b str,
    pub manifest_sha256: &'b str,
    /// None for the one to go back to: want.json does not say, and its manifest does.
    pub version: Option<&'b str>,
}

impl From<Refused> for Failure {
    fn from(refused: Refused) -> Self {
        let code = match &refused {
            Refused::Document { .. } => CHAIN_UNCHECKED,
            Refused::Unlisted(_) => ADDON_REVOKED,
            Refused::Build { code, .. } => code,
        };
        Self::new(code, refused)
    }
}

impl Round<'_, '_> {
    /// Holds a build that is not the admin's own to its chain of trust. What was seen and the key of a
    /// source are on the disk before the build is started.
    pub fn trusted(&mut self, iid: &str, wanted: &WantInstall, build: &Named) -> Result<(), Trouble> {
        if wanted.source_kind == SourceKind::Local {
            return Ok(());
        }
        let mut ledger = match self.ledger.take() {
            Some(ledger) => ledger,
            None => Ledger { seen: Seen::load(self.runner.root)?, pins: Pins::load(self.runner.root)? },
        };
        let runs = self.runner.entry(iid);
        let ran =
            runs.is_some_and(|entry| (entry.digest.as_str(), entry.manifest_sha256.as_str()) == (build.digest, build.manifest_sha256));
        let verdict = if ran { self.look_again(wanted, build, &mut ledger) } else { self.check(wanted, build, &mut ledger) };
        let saved = ledger.pins.save(self.runner.root).and_then(|()| ledger.seen.save(self.runner.root));
        self.ledger = Some(ledger);
        saved?;
        Ok(verdict?)
    }

    /// Checks a build that is new to this server.
    fn check(&self, wanted: &WantInstall, build: &Named, ledger: &mut Ledger) -> Result<(), Failure> {
        let unchecked = |why: String| Failure::new(CHAIN_UNCHECKED, why);
        if wanted.docs.len() > DOCS_MAX {
            return Err(unchecked(format!("want.json names {} documents for it, over the limit of {DOCS_MAX}", wanted.docs.len())));
        }
        let docs = wanted.docs.iter().map(|doc| self.doc(doc)).collect::<Result<Vec<_>>>().map_err(|e| unchecked(format!("{e:#}")))?;
        let manifest = self.manifest(build)?;
        let version = match build.version {
            Some(version) => version.to_owned(),
            None => Manifest::read(&manifest)?.version,
        };
        let source = match (wanted.source_kind, &wanted.source) {
            (SourceKind::Source, Some(source)) => Some((source, source_origin(source, &ledger.pins)?)),
            (SourceKind::Source, None) => return Err(unchecked("want.json does not name the source it comes from".into())),
            _ => None,
        };
        let raw = Raw {
            origins: self.runner.tools.origins,
            source: source.as_ref().map(|(_, origin)| origin),
            kind: wanted.source_kind,
            r#ref: &wanted.r#ref,
            version: &version,
            manifest: &manifest,
            docs: &docs,
        };
        let verdict = verify(&raw, self.runner.tools.clock.unix(), &mut ledger.seen);
        if let Some((source, origin)) = &source
            && ledger.pins.look(&source.url, &source.key) != Pinned::Same
        {
            // The source is nobody to this host until an installation of it has passed.
            match &verdict {
                Ok(_) => ledger.pins.pin(&source.url, &source.key),
                Err(_) => ledger.seen.forget_new(&origin.place),
            }
        }
        verdict.map(drop).map_err(Failure::from)
    }

    /// Looks whether a build that has run here has been revoked since.
    fn look_again(&self, wanted: &WantInstall, build: &Named, ledger: &mut Ledger) -> Result<(), Failure> {
        let manifest = self.manifest(build)?;
        let docs: Vec<Doc> = wanted.docs.iter().take(DOCS_MAX).filter_map(|doc| self.doc(doc).ok()).collect();
        let pinned = wanted.source.as_ref().filter(|source| ledger.pins.look(&source.url, &source.key) == Pinned::Same);
        let source = pinned.and_then(|source| source_origin(source, &ledger.pins).ok());
        let version = Manifest::read(&manifest).map(|manifest| manifest.version);
        let raw = Raw {
            origins: self.runner.tools.origins,
            source: source.as_ref(),
            kind: wanted.source_kind,
            r#ref: &wanted.r#ref,
            version: version.as_deref().unwrap_or(&wanted.version),
            manifest: &manifest,
            docs: &docs,
        };
        judge(&raw, self.runner.tools.clock.unix(), &mut ledger.seen).map_err(Failure::from)
    }

    fn doc(&self, named: &WantDoc) -> Result<Doc> {
        let bytes = document(self.runner.root, DOC_DIR, &named.sha256, DOC_MAX_BYTES)?;
        Ok(Doc { doc: named.doc.clone(), bytes, sig: named.sig.clone() })
    }

    fn manifest(&self, build: &Named) -> Result<Vec<u8>, Failure> {
        let manifest = document(self.runner.root, MANIFEST_DIR, build.manifest_sha256, MANIFEST_MAX_BYTES);
        manifest.map_err(|e| Failure::new(MANIFEST_MISMATCH, format_args!("{e:#}")))
    }
}

/// The origin of a source by the key the panel names for it, which is the one this host has pinned or the
/// first it hears of.
fn source_origin(source: &WantSource, pins: &Pins) -> Result<Origin, Failure> {
    let unchecked = |why: String| Failure::new(CHAIN_UNCHECKED, why);
    let WantSource { url, key } = source;
    if url.is_empty() || url.len() > URL_MAX || url.chars().any(char::is_control) {
        return Err(unchecked("the address of its source is not in its form".into()));
    }
    match pins.look(url, key) {
        Pinned::Same | Pinned::New => {}
        Pinned::Other => {
            // The key comes first: a long address may take up what the state has room for.
            let what = format_args!(
                "the source has another key than the one in /opt/mikan/{}; if its owner has changed it, take the line of {url} out there",
                pins::FILE
            );
            return Err(Failure::new(SOURCE_KEY_CHANGED, what));
        }
        Pinned::Full => return Err(unchecked(format!("there is no room for the key of one more source in {}", pins::FILE))),
    }
    let key = Key::parse(key).map_err(|e| unchecked(format!("the key of its source: {e:#}")))?;
    Ok(Origin { place: format!("source {url}"), key, seq_floor: 0, publisher: None })
}
