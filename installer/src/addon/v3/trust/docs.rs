//! The documents of a chain of trust (§2.4) as the host reads them: the roots, the freshness of the
//! catalog, the doc of an addon and that of its publisher. Each is held to its schema in
//! spec/addons/trust and to the rules no schema has, as internal/panel/addons/v3trust does: a document the
//! panel refuses is none for the host either.

use std::collections::{BTreeMap, BTreeSet};

use serde::Deserialize;
use serde::de::DeserializeOwned;

use super::fault::{Check, Fault, Refused, Result, malformed_json, need};
use super::form::{
    is_commit, is_fingerprint, is_iid, is_language, is_namespace, is_ref, is_repo, is_scope, is_seq, is_text, is_version, namespace_of,
    time,
};
use super::key::Key;
use super::rotate::{self, Rotation, RotationForm};
use super::sig;
use super::strict::{Raw, decode};
use crate::addon::r#gen::{
    CLOCK_SKEW_SECS, SourceKind, TRUST_ADDON_DOC, TRUST_CATALOG_INDEX, TRUST_CATALOG_TIMESTAMP, TRUST_COMMUNITY_INDEX, TRUST_PUBLISHER_DOC,
    TRUST_SOURCE_INDEX, TrustDocument,
};
use crate::addon::validate::valid_digest;
use crate::clock::Utc;
use crate::release::{is_sha256_hex, sha256_hex};

/// The format of every document but the manifest. A new shape comes with a new format.
const FORMAT: &str = "3";

pub const SKEW: i64 = CLOCK_SKEW_SECS.cast_signed();
const DAY: i64 = 24 * 60 * 60;

/// The counts and lengths of the schemas.
const FRESH_KEYS_MAX: usize = 4;
const REASON_MAX: usize = 500;
const LANGUAGES_MAX: usize = 32;
const SUMMARY_MAX: usize = 2000;
const ROTATIONS_MAX: usize = 64;

/// What a scope of auto_install may say besides its name.
const AUTO_OBJECTS: [&str; 6] = ["subject", "contacts", "own", "segment", "all", "event"];
const AUTO_FIELDS: [&str; 2] = ["pii", "credential"];

/// Reads a document into its form. The format comes first: a document of another one is told as that,
/// whatever fields it has. No field of these documents is null.
pub fn read<T: DeserializeOwned>(kind: &TrustDocument, doc: &[u8]) -> Result<T> {
    let limit = kind.max_bytes as usize;
    let fields: BTreeMap<String, Raw> = decode(doc, limit).map_err(malformed_json(kind))?;
    if fields.get("format").map(Raw::text) != Some(FORMAT) {
        return Err(Refused::document(kind, Fault::Format, format_args!("this mikan reads format {FORMAT} alone")));
    }
    if has_null(doc) {
        return Err(Refused::malformed(kind, "a null stands in it, and no field of it takes one"));
    }
    decode(doc, limit).map_err(malformed_json(kind))
}

/// Whether doc, which is JSON, has a null in it: of the words outside of strings no other has an n.
fn has_null(doc: &[u8]) -> bool {
    let (mut in_string, mut escaped) = (false, false);
    for byte in doc {
        match byte {
            _ if escaped => escaped = false,
            b'\\' if in_string => escaped = true,
            b'"' => in_string = !in_string,
            b'n' if !in_string => return true,
            _ => {}
        }
    }
    false
}

/// Refuses a document that ends further ahead than its kind may: a signature that would hold for years is
/// a mistake or a leaked key's.
pub fn within_term(kind: &TrustDocument, expires: i64, now: i64) -> Result<()> {
    let days = i64::from(kind.expires_max_days);
    if expires > now + days * DAY + SKEW {
        let at = Utc::from_unix(expires).rfc3339();
        return Err(Refused::document(kind, Fault::Term, format_args!("it ends at {at}, over {days} days from now")));
    }
    Ok(())
}

/// Refuses a document of a time ahead of now.
pub fn not_ahead(kind: &TrustDocument, at: i64, now: i64) -> Result<()> {
    if at > now + SKEW {
        return Err(Refused::document(kind, Fault::Term, format_args!("it is of a time ahead of now, {} s", at - now)));
    }
    Ok(())
}

/// A text at the pointer at of a document that has not its form.
fn form(ok: bool, at: &str, text: &str) -> Check {
    if ok { Ok(()) } else { Err(format!("{at}: {text:?} is not in its form")) }
}

fn key_at(at: &str, key: &str) -> Check {
    Key::parse(key).map(drop).map_err(|e| format!("{at}: {e:#}"))
}

/// Refuses a field that documents of this origin do not have.
fn only(has: bool, allowed: bool, at: &str) -> Check {
    need(!has || allowed, &format!("{at}: unknown field"))
}

fn repeats<'t>(items: impl Iterator<Item = &'t str>) -> bool {
    let mut met = BTreeSet::new();
    !items.into_iter().all(|item| met.insert(item))
}

#[derive(Deserialize)]
struct RootForm {
    #[serde(rename = "format")]
    _format: u32,
    seq: i64,
    expires: String,
    /// A source's alone.
    key: Option<String>,
    /// The catalog's alone.
    timestamp_keys: Option<Vec<String>>,
    addons: Vec<EntryForm>,
    #[serde(default)]
    revoked_keys: Vec<RevokedKey>,
    #[serde(default)]
    revoked_refs: Vec<RevokedRef>,
}

#[derive(Deserialize)]
struct EntryForm {
    r#ref: String,
    iid: Option<String>,
    tier: Option<String>,
    doc: String,
    doc_sha256: String,
    summary: Summary,
}

#[derive(Deserialize)]
struct Summary {
    name: BTreeMap<String, String>,
    description: BTreeMap<String, String>,
    version: String,
}

#[derive(Deserialize)]
struct RevokedKey {
    fp: String,
    reason: String,
    at: String,
}

#[derive(Deserialize)]
struct RevokedRef {
    r#ref: String,
    reason: String,
    at: String,
}

fn revocation(reason: &str, at: &str) -> Check {
    form(is_text(reason, REASON_MAX), "reason", reason)?;
    form(time(at).is_some(), "at", at)
}

impl RootForm {
    fn check(&self, origin: SourceKind, signer: &Key) -> Check {
        let catalog = origin == SourceKind::Catalog;
        need(is_seq(self.seq), "/seq: want 1 or more, up to 2^53-1")?;
        form(time(&self.expires).is_some(), "/expires", &self.expires)?;
        only(self.key.is_some(), origin == SourceKind::Source, "/key")?;
        if let Some(key) = &self.key {
            key_at("/key", key)?;
            need(Key::parse(key).is_ok_and(|key| key == *signer), "/key: not the key that signed the document")?;
        }
        only(self.timestamp_keys.is_some(), catalog, "/timestamp_keys")?;
        let keys = self.timestamp_keys.as_deref().unwrap_or_default();
        need(!catalog || (1..=FRESH_KEYS_MAX).contains(&keys.len()), "/timestamp_keys: want 1 to 4 keys")?;
        keys.iter().try_for_each(|key| key_at("/timestamp_keys", key))?;
        need(!repeats(keys.iter().map(String::as_str)), "/timestamp_keys: a key repeats")?;
        self.addons.iter().try_for_each(|entry| entry.check(origin))?;
        need(!repeats(self.addons.iter().map(|entry| entry.r#ref.as_str())), "/addons: a ref repeats")?;
        need(!repeats(self.addons.iter().filter_map(|entry| entry.iid.as_deref())), "/addons: an iid repeats")?;
        for revoked in &self.revoked_keys {
            form(is_fingerprint(&revoked.fp), "/revoked_keys", &revoked.fp)?;
            revocation(&revoked.reason, &revoked.at)?;
        }
        for revoked in &self.revoked_refs {
            form(is_ref(&revoked.r#ref), "/revoked_refs", &revoked.r#ref)?;
            revocation(&revoked.reason, &revoked.at)?;
        }
        Ok(())
    }
}

/// The file of the doc of an addon, or of a publisher, next to the root.
pub fn file_of(kind: &TrustDocument, r#ref: &str) -> String {
    let (ns, name) = r#ref.split_once('/').unwrap_or((r#ref, ""));
    kind.file.replace("<ns>", ns).replace("<name>", name)
}

impl EntryForm {
    fn check(&self, origin: SourceKind) -> Check {
        let catalog = origin == SourceKind::Catalog;
        form(is_ref(&self.r#ref), "/addons/ref", &self.r#ref)?;
        need(!catalog || namespace_of(&self.r#ref) == OFFICIAL, "/addons/ref: the catalog holds the addons of getmikan alone")?;
        only(self.iid.is_some(), catalog, "/addons/iid")?;
        need(!catalog || self.iid.as_deref().is_some_and(is_iid), "/addons/iid: want an id")?;
        let tier = match (origin, self.tier.as_deref()) {
            (SourceKind::Catalog, tier) => tier == Some("official"),
            (SourceKind::Registry, tier) => tier == Some("community") || tier == Some(VERIFIED),
            (_, tier) => tier.is_none(),
        };
        need(tier, "/addons/tier: not a tier of this origin")?;
        form(self.doc == file_of(&TRUST_ADDON_DOC, &self.r#ref), "/addons/doc", &self.doc)?;
        form(is_sha256_hex(&self.doc_sha256), "/addons/doc_sha256", &self.doc_sha256)?;
        for text in [&self.summary.name, &self.summary.description] {
            check_i18n(text)?;
        }
        form(is_version(&self.summary.version), "/addons/summary/version", &self.summary.version)
    }
}

/// A text by language, in Russian or English at least.
fn check_i18n(text: &BTreeMap<String, String>) -> Check {
    need(text.len() <= LANGUAGES_MAX, "/addons/summary: want at most 32 languages")?;
    need(
        text.iter().all(|(language, text)| is_language(language) && is_text(text, SUMMARY_MAX)),
        "/addons/summary: a text not in its form",
    )?;
    need(text.contains_key("ru") || text.contains_key("en"), "/addons/summary: want ru or en")
}

/// The namespace of the official addons.
pub const OFFICIAL: &str = "getmikan";
const VERIFIED: &str = "verified";

/// A verified root of the catalog or the registry, or the index of a source.
#[derive(Debug)]
pub struct Root {
    pub origin: SourceKind,
    pub seq: i64,
    pub sha256: String,
    /// Unix seconds.
    pub expires: i64,
    pub entries: Vec<Entry>,
    /// The reasons of what it revokes: publishers' keys by fingerprint, and whole addons by ref.
    pub revoked_keys: BTreeMap<String, String>,
    pub revoked_refs: BTreeMap<String, String>,
    /// The keys of the catalog that may sign its freshness.
    pub freshness: Vec<Key>,
}

#[derive(Debug)]
pub struct Entry {
    pub r#ref: String,
    /// The id it is installed under, of the catalog alone.
    pub iid: Option<String>,
    pub doc_sha256: String,
    /// The registry built it from its source.
    verified: bool,
}

/// The kind of document the root of an origin is; None for local, which has none.
pub fn root_kind(origin: SourceKind) -> Option<&'static TrustDocument> {
    match origin {
        SourceKind::Catalog => Some(&TRUST_CATALOG_INDEX),
        SourceKind::Registry => Some(&TRUST_COMMUNITY_INDEX),
        SourceKind::Source => Some(&TRUST_SOURCE_INDEX),
        SourceKind::Local => None,
    }
}

impl Root {
    /// Reads a root of origin, whose signature by signer holds.
    pub fn read(origin: SourceKind, kind: &TrustDocument, doc: &[u8], signer: &Key) -> Result<Self> {
        let form: RootForm = read(kind, doc)?;
        form.check(origin, signer).map_err(|flaw| Refused::malformed(kind, flaw))?;
        let keys = form.timestamp_keys.unwrap_or_default();
        Ok(Self {
            origin,
            seq: form.seq,
            sha256: sha256_hex(doc),
            expires: time(&form.expires).unwrap_or_default(), // checked
            entries: form.addons.into_iter().map(Entry::from).collect(),
            revoked_keys: reasons(form.revoked_keys.into_iter().map(|revoked| (revoked.fp, revoked.reason))),
            revoked_refs: reasons(form.revoked_refs.into_iter().map(|revoked| (revoked.r#ref, revoked.reason))),
            freshness: keys.iter().filter_map(|key| Key::parse(key).ok()).collect(),
        })
    }

    pub fn entry(&self, r#ref: &str) -> Option<&Entry> {
        self.entries.iter().find(|entry| entry.r#ref == r#ref)
    }
}

impl From<EntryForm> for Entry {
    fn from(form: EntryForm) -> Self {
        Self { r#ref: form.r#ref, iid: form.iid, doc_sha256: form.doc_sha256, verified: form.tier.as_deref() == Some(VERIFIED) }
    }
}

/// The first reason of each: a second revocation of the same takes nothing back.
fn reasons(revoked: impl Iterator<Item = (String, String)>) -> BTreeMap<String, String> {
    let mut reasons = BTreeMap::new();
    for (what, reason) in revoked {
        reasons.entry(what).or_insert(reason);
    }
    reasons
}

#[derive(Deserialize)]
struct StampForm {
    #[serde(rename = "format")]
    _format: u32,
    seq: i64,
    expires: String,
    index_seq: i64,
    index_sha256: String,
}

/// The verified freshness of one root of the catalog.
#[derive(Debug)]
pub struct Stamp {
    /// When it was signed, unix seconds.
    pub seq: i64,
    pub sha256: String,
    pub expires: i64,
}

impl Stamp {
    /// Reads the freshness of root, whose signature by one of the root's keys holds.
    pub fn read(root: &Root, doc: &[u8]) -> Result<Self> {
        let kind = &TRUST_CATALOG_TIMESTAMP;
        let form: StampForm = read(kind, doc)?;
        let sound = is_seq(form.seq) && is_seq(form.index_seq) && is_sha256_hex(&form.index_sha256);
        let expires = time(&form.expires).filter(|_| sound);
        let Some(expires) = expires else { return Err(Refused::malformed(kind, "a field of it is not in its form")) };
        if (form.index_seq, &form.index_sha256) != (root.seq, &root.sha256) {
            let reason = format_args!("it is of root {}, and {} is at hand", form.index_seq, root.seq);
            return Err(Refused::document(kind, Fault::OtherRoot, reason));
        }
        Ok(Self { seq: form.seq, sha256: sha256_hex(doc), expires })
    }
}

#[derive(Deserialize)]
struct AddonForm {
    #[serde(rename = "format")]
    _format: u32,
    r#ref: String,
    publisher: PublisherRef,
    versions: Vec<VersionForm>,
    min_safe_version: Option<String>,
    #[serde(default)]
    revoked: Vec<RevokedVersion>,
    /// The catalog's alone.
    auto_install: Option<AutoInstall>,
    /// The last three are the registry's alone.
    repo: Option<String>,
    repo_id: Option<i64>,
    owner_id: Option<i64>,
}

#[derive(Deserialize)]
struct PublisherRef {
    ns: String,
    key: String,
    doc: Option<String>,
    doc_sha256: Option<String>,
}

#[derive(Deserialize)]
struct VersionForm {
    version: String,
    manifest_sha256: String,
    manifest_sig: String,
    digest: String,
    published_at: String,
    source: Option<BuildSource>,
}

#[derive(Deserialize)]
struct BuildSource {
    repo: String,
    commit: String,
}

#[derive(Deserialize)]
struct RevokedVersion {
    version: String,
    reason: String,
    at: String,
}

#[derive(Deserialize)]
struct AutoInstall {
    /// Each a name or an object with it.
    scopes: Vec<Raw>,
}

#[derive(Deserialize)]
struct AutoScope {
    scope: String,
    objects: Option<String>,
    #[serde(default)]
    fields: Vec<String>,
}

impl AddonForm {
    fn check(&self, entry: &Entry, origin: SourceKind) -> Check {
        let registry = origin == SourceKind::Registry;
        need(self.r#ref == entry.r#ref, "/ref: not the ref of its entry")?;
        self.publisher.check(&entry.r#ref)?;
        need(!self.versions.is_empty(), "/versions: want at least one version")?;
        self.versions.iter().try_for_each(|version| version.check(entry.verified))?;
        need(!repeats(self.versions.iter().map(|version| version.version.as_str())), "/versions: a version repeats")?;
        if let Some(version) = &self.min_safe_version {
            form(is_version(version), "/min_safe_version", version)?;
        }
        for revoked in &self.revoked {
            form(is_version(&revoked.version), "/revoked", &revoked.version)?;
            revocation(&revoked.reason, &revoked.at)?;
        }
        only(self.auto_install.is_some(), origin == SourceKind::Catalog, "/auto_install")?;
        if let Some(auto) = &self.auto_install {
            need(!auto.scopes.is_empty() && auto.scopes.iter().all(is_auto_scope), "/auto_install/scopes: want scopes in their form")?;
        }
        only(self.repo.is_some(), registry, "/repo")?;
        form(self.repo.as_deref().is_none_or(is_repo), "/repo", self.repo.as_deref().unwrap_or_default())?;
        for id in [self.repo_id, self.owner_id] {
            github_id(id, registry)?;
        }
        Ok(())
    }
}

/// An id of GitHub, which the registry's documents alone have.
fn github_id(id: Option<i64>, allowed: bool) -> Check {
    only(id.is_some(), allowed, "an id of GitHub")?;
    need(id.is_none_or(is_seq), "an id of GitHub: want 1 or more, up to 2^53-1")
}

fn is_auto_scope(scope: &Raw) -> bool {
    if scope.text().starts_with('"') {
        return scope.decode::<String>().is_ok_and(|name| is_scope(&name));
    }
    scope.decode::<AutoScope>().is_ok_and(|scope| {
        is_scope(&scope.scope)
            && scope.objects.as_deref().is_none_or(|objects| AUTO_OBJECTS.contains(&objects))
            && scope.fields.iter().all(|field| AUTO_FIELDS.contains(&field.as_str()))
            && !repeats(scope.fields.iter().map(String::as_str))
    })
}

impl PublisherRef {
    fn check(&self, r#ref: &str) -> Check {
        need(self.ns == namespace_of(r#ref), "/publisher/ns: not the namespace of the ref")?;
        key_at("/publisher/key", &self.key)?;
        match (&self.doc, &self.doc_sha256) {
            (None, None) => Ok(()),
            (Some(doc), Some(sha256)) => {
                form(*doc == file_of(&TRUST_PUBLISHER_DOC, r#ref), "/publisher/doc", doc)?;
                form(is_sha256_hex(sha256), "/publisher/doc_sha256", sha256)
            }
            _ => Err("/publisher/doc: doc and doc_sha256 come together".into()),
        }
    }
}

impl VersionForm {
    fn check(&self, verified: bool) -> Check {
        form(is_version(&self.version), "/versions/version", &self.version)?;
        form(is_sha256_hex(&self.manifest_sha256), "/versions/manifest_sha256", &self.manifest_sha256)?;
        form(sig::parse(&self.manifest_sig).is_ok(), "/versions/manifest_sig", &self.manifest_sig)?;
        form(valid_digest(&self.digest), "/versions/digest", &self.digest)?;
        form(time(&self.published_at).is_some(), "/versions/published_at", &self.published_at)?;
        need(!verified || self.source.is_some(), "/versions/source: a verified addon names the source of its build")?;
        let Some(source) = &self.source else { return Ok(()) };
        form(is_repo(&source.repo), "/versions/source/repo", &source.repo)?;
        form(is_commit(&source.commit), "/versions/source/commit", &source.commit)
    }
}

/// The verified doc of an addon: its versions and what is revoked of it.
#[derive(Debug)]
pub struct Document {
    pub r#ref: String,
    /// The publisher's key now.
    pub key: Key,
    /// The sha256 of the publisher's doc; None for a key that never changed.
    pub publisher_sha256: Option<String>,
    pub versions: Vec<Listed>,
    /// The repository it is built from, of the registry alone.
    pub repo: Option<String>,
    /// The oldest version that may run.
    pub min_safe: Option<String>,
    /// The versions it revokes, with the reasons.
    pub revoked: BTreeMap<String, String>,
    /// The changes of the publisher's key, oldest first.
    pub rotations: Vec<Rotation>,
    /// Whether they are all here: the publisher's doc has been read, or there is none.
    pub whole: bool,
}

/// A version a doc lists.
#[derive(Debug)]
pub struct Listed {
    pub version: String,
    pub manifest_sha256: String,
    /// Base64 of the author's signature.
    pub manifest_sig: String,
    pub digest: String,
}

impl Document {
    /// Reads the doc entry of a root of origin names. The changes of its publisher's key are read
    /// apart (read_publisher).
    pub fn read(entry: &Entry, origin: SourceKind, doc: &[u8]) -> Result<Self> {
        let kind = &TRUST_ADDON_DOC;
        held(kind, doc, &entry.doc_sha256)?;
        let form: AddonForm = read(kind, doc)?;
        form.check(entry, origin).map_err(|flaw| Refused::malformed(kind, flaw))?;
        let key = Key::parse(&form.publisher.key).map_err(|e| Refused::malformed(kind, format_args!("{e:#}")))?;
        Ok(Self {
            r#ref: form.r#ref,
            key,
            whole: form.publisher.doc_sha256.is_none(),
            publisher_sha256: form.publisher.doc_sha256,
            versions: form.versions.into_iter().map(Listed::from).collect(),
            repo: form.repo,
            min_safe: form.min_safe_version,
            revoked: reasons(form.revoked.into_iter().map(|revoked| (revoked.version, revoked.reason))),
            rotations: Vec::new(),
        })
    }

    /// Reads the changes of the publisher's key from the publisher's doc, which this one names by
    /// sha256.
    pub fn read_publisher(&mut self, sha256: &str, origin: SourceKind, doc: &[u8], now: i64) -> Result<()> {
        let kind = &TRUST_PUBLISHER_DOC;
        held(kind, doc, sha256)?;
        let form: PublisherForm = read(kind, doc)?;
        let ns = namespace_of(&self.r#ref);
        form.check(ns, &self.key, origin).map_err(|flaw| Refused::malformed(kind, flaw))?;
        let rotations = rotate::read_all(&form.rotations, ns, now)?;
        if rotations.last().is_some_and(|last| last.next != self.key) {
            return Err(Refused::malformed(kind, "the last rotation leads to another key than the doc's"));
        }
        self.rotations = rotations;
        self.whole = true;
        Ok(())
    }
}

impl From<VersionForm> for Listed {
    fn from(form: VersionForm) -> Self {
        Self { version: form.version, manifest_sha256: form.manifest_sha256, manifest_sig: form.manifest_sig, digest: form.digest }
    }
}

/// Holds a document to the sha256 the one above it names it by.
pub fn held(kind: &TrustDocument, doc: &[u8], sha256: &str) -> Result<()> {
    let of_doc = sha256_hex(doc);
    if of_doc != sha256 {
        return Err(Refused::document(kind, Fault::Hash, format_args!("its sha256 is {of_doc}, and {sha256} is named")));
    }
    Ok(())
}

#[derive(Deserialize)]
struct PublisherForm {
    #[serde(rename = "format")]
    _format: u32,
    ns: String,
    key: String,
    rotations: Vec<RotationForm>,
    /// The registry's alone.
    owner_id: Option<i64>,
}

impl PublisherForm {
    fn check(&self, ns: &str, current: &Key, origin: SourceKind) -> Check {
        need(is_namespace(&self.ns) && self.ns == ns, "/ns: not the namespace of the addon")?;
        key_at("/key", &self.key)?;
        need(Key::parse(&self.key).is_ok_and(|key| key == *current), "/key: not the key of the addon's doc")?;
        need(self.rotations.len() <= ROTATIONS_MAX, "/rotations: want at most 64 rotations")?;
        github_id(self.owner_id, origin == SourceKind::Registry)
    }
}
