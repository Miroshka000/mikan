//! One reading of the catalog or of the registry: its root first, then the documents the root holds, each
//! taken for what the one above it names.

use std::collections::BTreeMap;
use std::{fmt, slice};

use anyhow::{Context, bail};

use super::{Ask, Build};
use crate::addon::r#gen::{
    SIGNATURE_SUFFIX, SourceKind, TRUST_ADDON_DOC, TRUST_CATALOG_INDEX, TRUST_CATALOG_TIMESTAMP, TRUST_COMMUNITY_INDEX, TRUST_MANIFEST,
    TRUST_PUBLISHER_DOC, TrustDocument,
};
use crate::addon::v3::api_range;
use crate::addon::v3::trust::chain::{Doc, Origins, Raw as Chain, verify};
use crate::addon::v3::trust::docs::{Document, Listed, file_of};
use crate::addon::v3::trust::fault::{self, Fault, Refused};
use crate::addon::v3::trust::form::namespace_of;
use crate::addon::v3::trust::pins::{CATALOG_RELEASE, REGISTRY_RELEASE};
use crate::addon::v3::trust::seen::Seen;
use crate::addon::v3::trust::strict::{Raw, decode};
use crate::addon::v3::trust::verdict::{
    ADDON_REVOKED, Build as Judged, Index, PUBLISHER_REVOKED, VERSION_UNSAFE, compare_versions, is_prerelease, missing, verdict,
};
use crate::addon::validate::{IMAGE_PREFIX, valid_image};
use crate::release::sha256_hex;

/// The largest file of a signature: base64 of 64 bytes and a line end, and room for a page in its place.
const SIG_MAX: u64 = 4096;

/// Where addons are published.
pub struct Site {
    pub name: &'static str,
    kind: SourceKind,
    root: &'static TrustDocument,
    /// The address its files lie under.
    release: &'static str,
}

pub const CATALOG: Site =
    Site { name: "the catalog of v3 addons", kind: SourceKind::Catalog, root: &TRUST_CATALOG_INDEX, release: CATALOG_RELEASE };

pub const REGISTRY: Site =
    Site { name: "the registry of v3 addons", kind: SourceKind::Registry, root: &TRUST_COMMUNITY_INDEX, release: REGISTRY_RELEASE };

/// Why a site has not been read.
#[derive(Debug)]
pub enum Unread {
    /// It publishes nothing of protocol 3, and never has as far as this server knows.
    Absent,
    /// It has no file at this address.
    Gone(String),
    /// The chain does not hold, of a version when one is named.
    Refused { version: String, why: Refused },
    /// The network, or a manifest no official addon has.
    Failed(anyhow::Error),
}

impl Unread {
    /// Whether it is how a release looks that changes between two requests: files that do not go together, or
    /// one that is not there.
    pub fn is_torn(&self) -> bool {
        match self {
            Self::Gone(_) => true,
            Self::Refused { why: Refused::Document { fault, .. }, .. } => {
                matches!(fault, Fault::Signature | Fault::Hash | Fault::OtherRoot)
            }
            Self::Absent | Self::Refused { .. } | Self::Failed(_) => false,
        }
    }
}

impl From<Refused> for Unread {
    fn from(why: Refused) -> Self {
        Self::Refused { version: String::new(), why }
    }
}

impl From<anyhow::Error> for Unread {
    fn from(e: anyhow::Error) -> Self {
        Self::Failed(e)
    }
}

impl fmt::Display for Unread {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Absent => f.write_str("nothing is published yet"),
            Self::Gone(url) => write!(f, "{url} is not there"),
            Self::Refused { version, why } if version.is_empty() => write!(f, "{why}"),
            Self::Refused { version, why } => write!(f, "{version}: {why}"),
            Self::Failed(e) => write!(f, "{e:#}"),
        }
    }
}

type Result<T> = std::result::Result<T, Unread>;

pub struct Reading<'a> {
    site: &'a Site,
    origins: &'a Origins,
    ask: &'a Ask<'a>,
    /// The root and, of the catalog, its freshness; then the docs of the addons and their publishers.
    docs: Vec<Doc>,
    index: Index,
}

impl<'a> Reading<'a> {
    /// Reads the root of a site, which has to be in force.
    pub fn open(site: &'a Site, origins: &'a Origins, ask: &'a Ask<'a>, seen: &mut Seen) -> Result<Self> {
        let origin = if site.kind == SourceKind::Catalog { &origins.catalog } else { &origins.registry };
        let never = origin.seq_floor == 0 && !seen.knows(&origin.place);
        let root = signed(site, ask, site.root).map_err(|e| match e {
            Unread::Gone(url) if never && url.ends_with(site.root.file) => Unread::Absent,
            e => e,
        })?;
        let mut docs = vec![root];
        if site.kind == SourceKind::Catalog {
            docs.push(signed(site, ask, &TRUST_CATALOG_TIMESTAMP)?);
        }
        let index = chain(site, origins, &docs).open(site.kind, ask.now, seen)?.ok_or_else(|| missing(site.root, site.name))?;
        index.check_fresh(ask.now)?;
        Ok(Self { site, origins, ask, docs, index })
    }

    /// The root of the catalog and its freshness.
    pub fn into_roots(self) -> (Doc, Doc) {
        let mut docs = self.docs;
        let timestamp = docs.swap_remove(1);
        (docs.swap_remove(0), timestamp)
    }

    /// The newest version of each of refs, and the newest pre-release when that is newer still.
    pub fn newest(&mut self, refs: &[&str], seen: &mut Seen) -> Result<Vec<Build>> {
        let mut builds: Vec<Build> = Vec::new();
        for r#ref in refs {
            self.document(r#ref)?;
            let Some(doc) = self.index.docs.get(*r#ref) else { continue };
            let mut pre = false;
            for listed in newest_first(doc) {
                if pre && is_prerelease(&listed.version) {
                    continue;
                }
                let Some(build) = self.build(doc, listed, seen)? else { continue };
                pre = is_prerelease(&build.version);
                builds.push(build);
                if !pre {
                    break;
                }
            }
        }
        Ok(builds)
    }

    /// The newest version whose image has this digest.
    pub fn of_digest(&mut self, digest: &str, seen: &mut Seen) -> Result<Vec<Build>> {
        let refs: Vec<String> = self.index.root.entries.iter().map(|entry| entry.r#ref.clone()).collect();
        for r#ref in refs {
            self.document(&r#ref)?;
            let Some(doc) = self.index.docs.get(&r#ref) else { continue };
            for listed in newest_first(doc).into_iter().filter(|listed| listed.digest == digest) {
                if let Some(build) = self.build(doc, listed, seen)? {
                    return Ok(vec![build]);
                }
            }
        }
        Ok(Vec::new())
    }

    /// The newest version the registry has of the addon of a repository, github.com/<owner>/<name>. The
    /// namespace of an author is the owner of the repository (§2.1), so no other doc is read.
    pub fn version_of(&mut self, repo: &str) -> Result<Option<String>> {
        let owner = repo.split('/').nth(1).unwrap_or_default().to_ascii_lowercase();
        let entries = self.index.root.entries.iter().filter(|entry| namespace_of(&entry.r#ref) == owner);
        let refs: Vec<String> = entries.map(|entry| entry.r#ref.clone()).collect();
        for r#ref in refs {
            self.document(&r#ref)?;
            let Some(doc) = self.index.docs.get(&r#ref) else { continue };
            if !doc.repo.as_deref().is_some_and(|of| of.eq_ignore_ascii_case(repo)) {
                continue;
            }
            let signer = doc.key.fingerprint();
            for listed in newest_first(doc) {
                if !is_prerelease(&listed.version) && !self.barred(&r#ref, listed, &signer)? {
                    return Ok(Some(listed.version.clone()));
                }
            }
        }
        Ok(None)
    }

    /// Reads the doc of an addon of the root with that of its publisher into the index, by which the verdicts
    /// go. An addon the root does not have gets none.
    fn document(&mut self, r#ref: &str) -> Result<()> {
        if self.index.root.entry(r#ref).is_none() || self.index.docs.contains_key(r#ref) {
            return Ok(());
        }
        self.bring(&TRUST_ADDON_DOC, r#ref)?;
        if let Some(sha256) = &self.read(r#ref)?.0.publisher_sha256
            && self.held(&TRUST_PUBLISHER_DOC, sha256).is_none()
        {
            self.bring(&TRUST_PUBLISHER_DOC, r#ref)?;
        }
        let (doc, publisher) = self.read(r#ref)?;
        publisher?;
        self.index.docs.insert(r#ref.to_owned(), doc);
        Ok(())
    }

    fn read(&self, r#ref: &str) -> fault::Result<(Document, fault::Result<()>)> {
        chain(self.site, self.origins, &self.docs).document(&self.index.root, r#ref, self.ask.now)
    }

    fn bring(&mut self, kind: &TrustDocument, r#ref: &str) -> Result<()> {
        let bytes = file(self.site, self.ask, &file_of(kind, r#ref), kind.max_bytes.into())?;
        self.docs.push(Doc { doc: kind.name.to_owned(), bytes, sig: String::new() });
        Ok(())
    }

    fn held(&self, kind: &TrustDocument, sha256: &str) -> Option<&Doc> {
        self.docs.iter().find(|doc| doc.doc == kind.name && sha256_hex(&doc.bytes) == sha256)
    }

    /// A version with all it is installed by; None for one that is revoked or is for another addon API.
    fn build(&self, doc: &Document, listed: &Listed, seen: &mut Seen) -> Result<Option<Build>> {
        if self.barred(&doc.r#ref, listed, "")? {
            return Ok(None);
        }
        let version = format!("{} {}", doc.r#ref, listed.version);
        let name = TRUST_MANIFEST.file.replace("<sha256>", &listed.manifest_sha256);
        let manifest = file(self.site, self.ask, &name, TRUST_MANIFEST.max_bytes.into())?;
        let raw = Chain { r#ref: &doc.r#ref, version: &listed.version, manifest: &manifest, ..chain(self.site, self.origins, &self.docs) };
        let verified = verify(&raw, self.ask.now, seen).map(drop);
        if is_revoked(verified).map_err(|why| Unread::Refused { version: version.clone(), why })? {
            return Ok(None);
        }
        let Some(image) = image_of(&manifest).context(version)? else { return Ok(None) };
        let Some(entry) = self.index.root.entry(&doc.r#ref) else { return Ok(None) };
        let publisher = doc.publisher_sha256.as_ref().and_then(|sha256| self.held(&TRUST_PUBLISHER_DOC, sha256));
        Ok(Some(Build {
            r#ref: doc.r#ref.clone(),
            iid: entry.iid.clone().unwrap_or_default(), // the schema of the catalog wants one
            version: listed.version.clone(),
            image,
            digest: listed.digest.clone(),
            manifest_sha256: listed.manifest_sha256.clone(),
            manifest,
            manifest_sig: listed.manifest_sig.clone(),
            doc_sha256: entry.doc_sha256.clone(),
            doc: self.held(&TRUST_ADDON_DOC, &entry.doc_sha256).map(|doc| doc.bytes.clone()).unwrap_or_default(),
            publisher_doc: publisher.map(|doc| doc.bytes.clone()),
        }))
    }

    /// Whether the site revokes a version, by the fingerprint of the key that signed it when that is known.
    fn barred(&self, r#ref: &str, listed: &Listed, signer: &str) -> Result<bool> {
        let judged = Judged { kind: self.site.kind, r#ref, version: &listed.version, signer };
        Ok(is_revoked(verdict(&judged, self.ask.now, slice::from_ref(&self.index)))?)
    }
}

/// Whether a verdict is that the version is revoked, by itself, with its addon or its key, or as one below the
/// safe one: an older one may do then. Any other refusal is of a chain that does not hold.
fn is_revoked(said: fault::Result<()>) -> fault::Result<bool> {
    match said {
        Ok(()) => Ok(false),
        Err(why) if [ADDON_REVOKED, PUBLISHER_REVOKED, VERSION_UNSAFE].iter().any(|code| why.is_code(code)) => Ok(true),
        Err(why) => Err(why),
    }
}

fn newest_first(doc: &Document) -> Vec<&Listed> {
    let mut versions: Vec<&Listed> = doc.versions.iter().collect();
    versions.sort_by(|a, b| compare_versions(&b.version, &a.version));
    versions
}

/// The documents of a site as a chain is read from, of no version yet.
fn chain<'c>(site: &Site, origins: &'c Origins, docs: &'c [Doc]) -> Chain<'c> {
    Chain { origins, source: None, kind: site.kind, r#ref: "", version: "", manifest: &[], docs }
}

/// The image an official addon runs, None for one made for a later addon API. Its manifest has passed the
/// chain.
fn image_of(manifest: &[u8]) -> anyhow::Result<Option<String>> {
    if !api_range::takes(&addon_api_of(manifest)?)? {
        return Ok(None);
    }
    let image = text_of(manifest, "runtime", "image")?;
    if !valid_image(&image) {
        bail!("its image {image:?} is outside {IMAGE_PREFIX}");
    }
    Ok(Some(image))
}

/// The range of the addon API a manifest is made for.
pub fn addon_api_of(manifest: &[u8]) -> anyhow::Result<String> {
    text_of(manifest, "engines", "addon-api")
}

fn text_of(manifest: &[u8], object: &str, key: &str) -> anyhow::Result<String> {
    let fields: BTreeMap<String, Raw> = decode(manifest, manifest.len())?;
    let of: BTreeMap<String, Raw> = fields.get(object).with_context(|| format!("the manifest has no {object}"))?.decode()?;
    Ok(of.get(key).with_context(|| format!("the manifest has no {object}.{key}"))?.decode()?)
}

/// A document of a site with its signature.
fn signed(site: &Site, ask: &Ask, kind: &TrustDocument) -> Result<Doc> {
    let bytes = file(site, ask, kind.file, kind.max_bytes.into())?;
    let sig = file(site, ask, &format!("{}{SIGNATURE_SUFFIX}", kind.file), SIG_MAX)?;
    Ok(Doc { doc: kind.name.to_owned(), bytes, sig: String::from_utf8_lossy(&sig).into_owned() })
}

fn file(site: &Site, ask: &Ask, name: &str, limit: u64) -> Result<Vec<u8>> {
    let url = format!("{}{name}", site.release);
    (ask.fetch)(&url, limit)?.ok_or(Unread::Gone(url))
}
