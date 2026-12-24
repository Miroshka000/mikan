//! What the documents of the catalog, the registry and a source say against a build (§2.7): the twin of
//! verdict.go and CheckPin of v3trust.

use std::cmp::Ordering;
use std::collections::BTreeMap;

use super::docs::{Document, Root, SKEW, Stamp, root_kind};
use super::fault::{Fault, Refused, Result};
use super::form::namespace_of;
use super::key::Key;
use crate::addon::r#gen::{SourceKind, TRUST_ADDON_DOC, TRUST_CATALOG_TIMESTAMP, TrustDocument};
use crate::clock::Utc;

/// The codes of errors.yaml a version is refused with.
pub const PUBLISHER_REVOKED: &str = "publisher_revoked";
pub const PUBLISHER_MISMATCH: &str = "publisher_mismatch";
pub const ADDON_REVOKED: &str = "addon_revoked";
pub const VERSION_UNSAFE: &str = "version_unsafe";
const CATALOG_STALE: &str = "catalog_stale";

/// A root with what goes along with it: the freshness of the catalog, and the docs of its addons at
/// hand, by ref.
#[derive(Debug)]
pub struct Index {
    pub root: Root,
    pub stamp: Option<Stamp>,
    pub docs: BTreeMap<String, Document>,
}

/// A build as the documents judge it.
#[derive(Debug, Clone, Copy)]
pub struct Build<'b> {
    pub kind: SourceKind,
    pub r#ref: &'b str,
    pub version: &'b str,
    /// The fingerprint of the key that signed its manifest, "" for none.
    pub signer: &'b str,
}

impl Index {
    /// Refuses an index that is out of date: nothing is installed by it, and what runs it does not stop.
    pub fn check_fresh(&self, now: i64) -> Result<()> {
        let kind = root_kind(self.root.origin).map_or("", |kind| kind.name);
        fresh(kind, self.root.expires, now)?;
        if self.root.origin != SourceKind::Catalog {
            return Ok(());
        }
        let kind = TRUST_CATALOG_TIMESTAMP.name;
        let stamp = self.stamp.as_ref().ok_or_else(|| Refused::build(CATALOG_STALE, kind, "the catalog has no freshness with it"))?;
        fresh(kind, stamp.expires, now)
    }

    /// Whether it has a say on what came from an origin: the catalog on everything, the registry on what
    /// came from it and from sources, a source on its own alone.
    fn rules(&self, of: SourceKind) -> bool {
        match self.root.origin {
            SourceKind::Catalog => true,
            SourceKind::Registry => matches!(of, SourceKind::Registry | SourceKind::Source),
            origin => origin == of,
        }
    }

    /// What it says against build, the weightiest first.
    fn judge(&self, build: &Build) -> std::result::Result<Option<Against>, Refused> {
        let by = root_kind(self.root.origin).map_or("", |kind| kind.name);
        let against = |weight, code, value: &str, why: String| Some(Against { weight, refused: Refused::build(code, value, why) });
        if let Some(reason) = self.root.revoked_keys.get(build.signer) {
            return Ok(against(3, PUBLISHER_REVOKED, "", format!("the {by} revoked the key that signed it: {reason:?}")));
        }
        if let Some(reason) = self.root.revoked_refs.get(build.r#ref) {
            return Ok(against(2, ADDON_REVOKED, "", format!("the {by} revoked the addon: {reason:?}")));
        }
        if self.root.entry(build.r#ref).is_none() {
            let gone = self.root.origin == build.kind;
            return Ok(if gone { against(2, ADDON_REVOKED, "", format!("the {by} no longer has the addon")) } else { None });
        }
        let doc = self.docs.get(build.r#ref).ok_or_else(|| missing(&TRUST_ADDON_DOC, build.r#ref))?;
        if let Some(reason) = doc.revoked.get(build.version) {
            return Ok(against(2, ADDON_REVOKED, "", format!("the {by} revoked the version: {reason:?}")));
        }
        let safe = doc.min_safe.as_deref().filter(|safe| compare_versions(build.version, safe) == Ordering::Less);
        Ok(safe.and_then(|safe| against(1, VERSION_UNSAFE, safe, format!("the {by} lets no version below {safe} run"))))
    }
}

/// A document of a chain that nobody has given.
pub fn missing(kind: &TrustDocument, of: &str) -> Refused {
    Refused::document(kind, Fault::Incomplete, format_args!("the panel gave none for {of}"))
}

fn fresh(document: &'static str, expires: i64, now: i64) -> Result<()> {
    if now <= expires + SKEW {
        return Ok(());
    }
    let (at, now) = (Utc::from_unix(expires).rfc3339(), Utc::from_unix(now).rfc3339());
    Err(Refused::build(CATALOG_STALE, document, format_args!("the {document} ended at {at}, and by the server's clock it is {now}")))
}

/// What an index says against a build. Of several the one hardest to lift counts.
struct Against {
    weight: u8,
    refused: Refused,
}

/// Refuses a build that runs already and that a document in force speaks against. An index out of date
/// says nothing.
pub fn verdict(build: &Build, now: i64, indexes: &[Index]) -> Result<()> {
    weigh(build, indexes.iter().filter(|index| index.check_fresh(now).is_ok()))
}

/// Refuses a build that is about to be installed and that a document speaks against, one out of date as
/// well: what it revoked stays revoked until a newer one takes it back. While an index that has a say on
/// the build is out of date nothing is installed; the build's own is the first of indexes and is named
/// before another.
pub fn install_verdict(build: &Build, now: i64, indexes: &[Index]) -> Result<()> {
    weigh(build, indexes.iter())?;
    indexes.iter().filter(|index| index.rules(build.kind)).try_for_each(|index| index.check_fresh(now))
}

/// Refuses a build for the weightiest that one of indexes says against it. One whose doc of the addon is
/// not at hand is an error of its own, unless what is known already speaks against the build.
fn weigh<'a>(build: &Build, indexes: impl Iterator<Item = &'a Index>) -> Result<()> {
    let mut worst: Option<Against> = None;
    let mut unknown = Ok(());
    for index in indexes.filter(|index| index.rules(build.kind)) {
        match index.judge(build) {
            Ok(Some(against)) if worst.as_ref().is_none_or(|worst| worst.weight < against.weight) => worst = Some(against),
            Ok(_) => {}
            Err(e) => unknown = Err(e),
        }
    }
    worst.map_or(unknown, |against| Err(against.refused))
}

/// Refuses a version of a source in a namespace the registry has given to another key (§2.1). signer has
/// signed it and doc is the source's doc of it. A key on the way from the registry's to signer that the
/// registry or one of others, the source's own index and the catalog's, revokes hands its place to
/// nobody. An index out of date holds its namespaces and revokes as well.
pub fn check_pin(registry: &Index, others: &[Index], signer: &Key, doc: &Document) -> Result<()> {
    let ns = namespace_of(&doc.r#ref);
    let mut listed = registry.root.entries.iter().filter(|entry| namespace_of(&entry.r#ref) == ns).peekable();
    if listed.peek().is_none() {
        return Ok(());
    }
    let pinned = listed.find_map(|entry| registry.docs.get(&entry.r#ref)).ok_or_else(|| missing(&TRUST_ADDON_DOC, ns))?;
    let fp = signer.fingerprint();
    if pinned.key == *signer {
        return Ok(());
    }
    let Err(former) = pinned.rotation_of(signer) else { return Ok(()) };
    // The source may know of a change the registry has not taken yet.
    let revoked = |fp: &str| others.iter().chain([registry]).any(|index| index.root.revoked_keys.contains_key(fp));
    match doc.successors(&pinned.key, revoked) {
        Ok(later) if later.contains(&fp) => return Ok(()),
        Err(ahead) if ahead.is_missing() || ahead.is_code(PUBLISHER_REVOKED) => return Err(ahead),
        _ if former.is_missing() => return Err(former),
        _ => {}
    }
    let reason = format_args!("the registry gives {ns} to {}, and {fp} signed this version", pinned.key.fingerprint());
    Err(Refused::build(PUBLISHER_MISMATCH, "", reason))
}

/// The order of two versions by the precedence of SemVer 2.0 (§11). Both have the form of the schemas.
/// Numbers are compared as text, however long; zeros in front of one count for nothing.
pub fn compare_versions(a: &str, b: &str) -> Ordering {
    let ((core_a, pre_a), (core_b, pre_b)) = (split_version(a), split_version(b));
    compare_lists(core_a, core_b).then_with(|| match (pre_a, pre_b) {
        (None, None) => Ordering::Equal,
        (None, Some(_)) => Ordering::Greater,
        (Some(_), None) => Ordering::Less,
        (Some(a), Some(b)) => compare_lists(a, b),
    })
}

pub fn is_prerelease(version: &str) -> bool {
    split_version(version).1.is_some()
}

/// The numbers of a version and its pre-release. The build after + has no say in the order.
fn split_version(version: &str) -> (&str, Option<&str>) {
    let version = version.split_once('+').map_or(version, |(version, _)| version);
    version.split_once('-').map_or((version, None), |(core, pre)| (core, Some(pre)))
}

fn compare_lists(a: &str, b: &str) -> Ordering {
    let pairs = a.split('.').zip(b.split('.')).map(|(a, b)| compare_parts(a, b));
    pairs.fold(Ordering::Equal, Ordering::then).then_with(|| a.split('.').count().cmp(&b.split('.').count()))
}

/// Two numbers by value, any two others by their ASCII; a number comes before what is none.
fn compare_parts(a: &str, b: &str) -> Ordering {
    let number = |part: &str| part.bytes().all(|b| b.is_ascii_digit());
    match (number(a), number(b)) {
        (true, true) => {
            let (a, b) = (a.trim_start_matches('0'), b.trim_start_matches('0'));
            a.len().cmp(&b.len()).then_with(|| a.cmp(b))
        }
        (true, false) => Ordering::Less,
        (false, true) => Ordering::Greater,
        (false, false) => a.cmp(b),
    }
}
