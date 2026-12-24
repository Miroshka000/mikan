//! A version of an addon held to its chain of trust (§2.4), from the root its origin signs down to the
//! bytes of its manifest: the panel does the same before the admin approves it (v3trust, v3index), and
//! both give the verdicts of testdata/addons-v3/chains.json. Where the bytes come from is all the same:
//! nothing here reads the network, a file or the clock.
//!
//!   root         signed by the key of its origin, no older than the newest seen nor than the build's floor
//!   freshness    of the catalog: signed by a key the root names, of this very root
//!   doc          of the addon, held by the sha256 of its entry in the root
//!   publisher    its doc, held by the sha256 in the addon's: the changes of its key
//!   manifest     held by the sha256 in the addon's doc, signed by its author (link)
//!   verdict      nothing of the catalog, the registry or the source speaks against it (verdict)

use std::collections::BTreeMap;

use anyhow::Context;

use super::docs::{Document, Root, Stamp, not_ahead, root_kind, within_term};
use super::fault::{Fault, Refused, Result};
use super::form::namespace_of;
use super::key::Key;
use super::link::{Manifest, check_namespace, link};
use super::seen::{Mark, Seen};
use super::sig;
use super::verdict::{Build, Index, check_pin, install_verdict, missing, verdict};
use crate::addon::r#gen::{SourceKind, TRUST_ADDON_DOC, TRUST_CATALOG_TIMESTAMP, TRUST_PUBLISHER_DOC, TrustDocument};
use crate::release::{CATALOG_KEY, CATALOG_SEQ_FLOOR, COMMUNITY_KEY, GETMIKAN_KEY, raw_key, sha256_hex};

/// Where the freshness of the catalog is among what has been seen; a root is under its origin's place.
const STAMP_PLACE: &str = "timestamp";

/// Where a chain begins and the keys it hangs on.
#[derive(Debug, Clone)]
pub struct Origin {
    /// Its name among what has been seen: a source goes by the address of its index.
    pub place: String,
    pub key: Key,
    /// The lowest seq of a root this host takes, whatever it has seen.
    pub seq_floor: i64,
    /// The key of getmikan the build pins, of the catalog alone; None while it pins none, and then no
    /// official addon verifies.
    pub publisher: Option<Key>,
}

/// The origins every host knows.
#[derive(Debug)]
pub struct Origins {
    pub catalog: Origin,
    pub registry: Origin,
}

impl Origins {
    /// Those of this build.
    pub fn of_build() -> anyhow::Result<Self> {
        let publisher = if GETMIKAN_KEY.is_empty() { None } else { Some(Key::parse(GETMIKAN_KEY)?) };
        let key = |text: &str| Key::from_raw(&raw_key(text)?).context("a key of this build of mikan");
        let origin = |place: &str, key, seq_floor, publisher| Origin { place: place.to_owned(), key, seq_floor, publisher };
        Ok(Self {
            catalog: origin("catalog", key(CATALOG_KEY)?, CATALOG_SEQ_FLOOR, publisher),
            registry: origin("registry", key(COMMUNITY_KEY)?, 0, None),
        })
    }
}

/// A document of a chain as somebody has brought it.
#[derive(Debug, Clone)]
pub struct Doc {
    /// The kind of it, by its name in trust.yaml.
    pub doc: String,
    pub bytes: Vec<u8>,
    /// Its .sig file or the base64 alone; "" for a document a hash holds.
    pub sig: String,
}

/// A version and the bytes its chain is made of.
pub struct Raw<'a> {
    pub origins: &'a Origins,
    /// The source, for a version of one.
    pub source: Option<&'a Origin>,
    pub kind: SourceKind,
    pub r#ref: &'a str,
    pub version: &'a str,
    pub manifest: &'a [u8],
    /// The documents of its chain and, besides, those of the catalog and the registry, which have a say on
    /// what came from elsewhere too.
    pub docs: &'a [Doc],
}

/// Holds a version to its chain and gives the key its author signed it with. now is unix seconds. What is
/// verified of the roots is noted in seen, whatever becomes of the rest.
pub fn verify(raw: &Raw, now: i64, seen: &mut Seen) -> Result<Key> {
    let own = raw.origin(raw.kind).ok_or_else(|| Refused::Unlisted("it comes from nowhere that lists addons".into()))?;
    let index = raw.open(raw.kind, now, seen)?.ok_or_else(|| missing(own.kind, raw.r#ref))?;
    index.check_fresh(now)?;
    if index.root.entry(raw.r#ref).is_none() {
        return Err(Refused::Unlisted(format!("the {} has no {}", own.kind.name, raw.r#ref)));
    }
    let (doc, publisher) = raw.document(&index.root, raw.r#ref, now)?;
    publisher?;
    let signer = link(&index.root, &doc, raw.version, raw.manifest, own.origin.publisher.as_ref())?;
    let mut indexes = vec![index];
    for speaker in speakers(raw.kind) {
        let Some(index) = raw.speak(*speaker, now, seen)? else { continue };
        if *speaker == SourceKind::Registry {
            check_pin(&index, &indexes, &signer, &doc)?;
        }
        indexes.push(index);
    }
    indexes[0].docs.insert(raw.r#ref.to_owned(), doc);
    install_verdict(&raw.build(&signer.fingerprint()), now, &indexes)?;
    Ok(signer)
}

/// Refuses a build that has run here already and that a document in force speaks against. What is missing,
/// broken or out of date says nothing: what is installed runs on (§2.4).
pub fn judge(raw: &Raw, now: i64, seen: &mut Seen) -> Result<()> {
    let own = [raw.kind];
    let kinds = own.iter().chain(speakers(raw.kind));
    let indexes: Vec<Index> = kinds.filter_map(|kind| raw.speak(*kind, now, seen).ok().flatten()).collect();
    let signer = Manifest::read(raw.manifest).ok().and_then(|manifest| manifest.signer);
    let signer = signer.map(|key| key.fingerprint()).unwrap_or_default();
    match verdict(&raw.build(&signer), now, &indexes) {
        Err(unknown) if unknown.is_missing() => Ok(()),
        said => said,
    }
}

/// The origins besides kind whose documents have a say on what came from it.
fn speakers(kind: SourceKind) -> &'static [SourceKind] {
    match kind {
        SourceKind::Registry => &[SourceKind::Catalog],
        SourceKind::Source => &[SourceKind::Catalog, SourceKind::Registry],
        SourceKind::Catalog | SourceKind::Local => &[],
    }
}

/// An origin with the kind of document its root is.
struct Hung<'a> {
    origin: &'a Origin,
    kind: &'static TrustDocument,
}

impl<'a> Raw<'a> {
    fn build(&self, signer: &'a str) -> Build<'a> {
        Build { kind: self.kind, r#ref: self.r#ref, version: self.version, signer }
    }

    fn origin(&self, kind: SourceKind) -> Option<Hung<'a>> {
        let origin = match kind {
            SourceKind::Catalog => &self.origins.catalog,
            SourceKind::Registry => &self.origins.registry,
            SourceKind::Source => self.source?,
            SourceKind::Local => return None,
        };
        Some(Hung { origin, kind: root_kind(kind)? })
    }

    fn named(&self, kind: &TrustDocument) -> Option<&Doc> {
        self.docs.iter().find(|doc| doc.doc == kind.name)
    }

    /// The document of a kind another one names by its sha256; another of the kind when that one is not
    /// there.
    fn held(&self, kind: &TrustDocument, sha256: &str) -> Option<&Doc> {
        let same = |doc: &&Doc| doc.doc == kind.name && sha256_hex(&doc.bytes) == sha256;
        self.docs.iter().find(same).or_else(|| self.named(kind))
    }

    /// Reads the root of an origin and, of the catalog, its freshness; None when none is there.
    pub fn open(&self, kind: SourceKind, now: i64, seen: &mut Seen) -> Result<Option<Index>> {
        let Some(Hung { origin, kind: document }) = self.origin(kind) else { return Ok(None) };
        let Some(doc) = self.named(document) else { return Ok(None) };
        let signer = signed(document, doc, [&origin.key])?;
        let root = Root::read(kind, document, &doc.bytes, signer)?;
        if root.seq < origin.seq_floor {
            let reason = format_args!("its seq is {}, and {} is the lowest this mikan takes", root.seq, origin.seq_floor);
            return Err(Refused::document(document, Fault::RolledBack, reason));
        }
        let mark = Mark { key: signer.fingerprint(), seq: root.seq, sha256: root.sha256.clone() };
        seen.check(&origin.place, document, &mark)?;
        within_term(document, root.expires, now)?;
        let mut stamp = None;
        if kind == SourceKind::Catalog {
            let Some(read) = self.stamp(&root, now, seen)? else {
                return Ok(Some(Index { root, stamp, docs: BTreeMap::new() })); // it says nothing, and is not noted
            };
            stamp = Some(read);
        }
        seen.take(&origin.place, mark);
        Ok(Some(Index { root, stamp, docs: BTreeMap::new() }))
    }

    fn stamp(&self, root: &Root, now: i64, seen: &mut Seen) -> Result<Option<Stamp>> {
        let kind = &TRUST_CATALOG_TIMESTAMP;
        let Some(doc) = self.named(kind) else { return Ok(None) };
        let signer = signed(kind, doc, &root.freshness)?;
        let stamp = Stamp::read(root, &doc.bytes)?;
        let mark = Mark { key: signer.fingerprint(), seq: stamp.seq, sha256: stamp.sha256.clone() };
        seen.check(STAMP_PLACE, kind, &mark)?;
        not_ahead(kind, stamp.seq, now)?;
        within_term(kind, stamp.expires, now)?;
        seen.take(STAMP_PLACE, mark);
        Ok(Some(stamp))
    }

    /// Reads the doc of an addon root lists, with the changes of its publisher's key. The author writes
    /// the latter: what is wrong with them comes beside the doc, and what the doc revokes holds.
    pub fn document(&self, root: &Root, r#ref: &str, now: i64) -> Result<(Document, Result<()>)> {
        check_namespace(r#ref, root.origin)?;
        let none = |kind| missing(kind, r#ref);
        let entry = root.entry(r#ref).ok_or_else(|| none(&TRUST_ADDON_DOC))?;
        let doc = self.held(&TRUST_ADDON_DOC, &entry.doc_sha256).ok_or_else(|| none(&TRUST_ADDON_DOC))?;
        let mut document = Document::read(entry, root.origin, &doc.bytes)?;
        let Some(sha256) = document.publisher_sha256.clone() else { return Ok((document, Ok(()))) };
        let publisher = match self.held(&TRUST_PUBLISHER_DOC, &sha256) {
            Some(doc) => document.read_publisher(&sha256, root.origin, &doc.bytes, now),
            None => Err(none(&TRUST_PUBLISHER_DOC)),
        };
        Ok((document, publisher))
    }

    /// Reads what an origin has to say of the version, None when its root is not there. A doc that is
    /// missing is left out: the verdict says so when it needs it, and check_pin when a publisher's is.
    fn speak(&self, kind: SourceKind, now: i64, seen: &mut Seen) -> Result<Option<Index>> {
        let Some(mut index) = self.open(kind, now, seen)? else { return Ok(None) };
        let ns = namespace_of(self.r#ref);
        // Any addon of the namespace tells the key the registry has given it to.
        let wanted = |r#ref: &str| r#ref == self.r#ref || kind == SourceKind::Registry && namespace_of(r#ref) == ns;
        for entry in index.root.entries.iter().filter(|entry| wanted(&entry.r#ref)) {
            match self.document(&index.root, &entry.r#ref, now) {
                Ok((doc, _)) => index.docs.insert(entry.r#ref.clone(), doc),
                Err(missing) if missing.is_missing() => continue,
                Err(e) => return Err(e),
            };
        }
        Ok(Some(index))
    }
}

/// Checks the signature of a document by any of keys, and gives the one that made it.
fn signed<'k>(kind: &TrustDocument, doc: &Doc, keys: impl IntoIterator<Item = &'k Key>) -> Result<&'k Key> {
    let refused = |reason: String| Refused::document(kind, Fault::Signature, reason);
    let sig = sig::parse_file(doc.sig.as_bytes()).map_err(|e| refused(format!("{e:#}")))?;
    let signer = keys.into_iter().find(|key| sig::verify(kind, key, &doc.bytes, &sig).is_ok());
    signer.ok_or_else(|| refused("none of the keys that may sign it has".into()))
}

#[cfg(test)]
pub mod tests {
    use serde::Deserialize;

    use super::*;

    /// testdata/addons-v3/chains.json: the tests of v3trust write it and run it too.
    #[derive(Deserialize)]
    pub struct Vectors {
        origins: BTreeMap<String, OriginCase>,
        documents: BTreeMap<String, String>,
        pub cases: Vec<Case>,
    }

    #[derive(Deserialize, Clone)]
    struct OriginCase {
        key: String,
        #[serde(default)]
        publisher: String,
        #[serde(default)]
        seq_floor: i64,
    }

    #[derive(Deserialize)]
    pub struct Case {
        pub name: String,
        pub kind: SourceKind,
        pub r#ref: String,
        pub version: String,
        pub now: i64,
        #[serde(default)]
        installed: bool,
        #[serde(default)]
        origins: BTreeMap<String, OriginCase>,
        #[serde(default)]
        seen: BTreeMap<String, Mark>,
        pub docs: Vec<DocCase>,
        pub manifest: String,
        verdict: String,
    }

    #[derive(Deserialize)]
    pub struct DocCase {
        pub doc: String,
        pub sha256: String,
        #[serde(default)]
        pub sig: String,
    }

    impl Vectors {
        pub fn read() -> Self {
            Self::parse(include_str!("../../../../../testdata/addons-v3/chains.json"))
        }

        /// Those of what the commands of the marketplace publish (catalog-dist, registry-dist).
        pub fn marketplace() -> Self {
            Self::parse(include_str!("../../../../../testdata/addons-v3/marketplace.json"))
        }

        fn parse(text: &str) -> Self {
            let v: Self = serde_json::from_str(text).unwrap();
            assert!(!v.cases.is_empty(), "the vectors have no cases");
            v
        }

        pub fn case(&self, name: &str) -> &Case {
            self.cases.iter().find(|case| case.name == name).unwrap_or_else(|| panic!("chains.json has no case {name:?}"))
        }

        pub fn text(&self, sha256: &str) -> &str {
            &self.documents[sha256]
        }

        fn origin(&self, case: &Case, place: &str) -> Origin {
            let of = case.origins.get(place).unwrap_or_else(|| &self.origins[place]);
            let publisher = (!of.publisher.is_empty()).then(|| Key::parse(&of.publisher).unwrap());
            Origin { place: place.into(), key: Key::parse(&of.key).unwrap(), seq_floor: of.seq_floor, publisher }
        }

        /// The keys of a case as those of a build.
        pub fn origins(&self, case: &Case) -> Origins {
            Origins { catalog: self.origin(case, "catalog"), registry: self.origin(case, "registry") }
        }

        /// The key of an origin of the fixtures, as want.json names that of a source.
        pub fn key(&self, place: &str) -> &str {
            &self.origins[place].key
        }

        fn verdict(&self, case: &Case) -> String {
            let origins = self.origins(case);
            let source = self.origins.contains_key("source").then(|| self.origin(case, "source"));
            let doc = |doc: &DocCase| Doc { doc: doc.doc.clone(), bytes: self.text(&doc.sha256).into(), sig: doc.sig.clone() };
            let docs: Vec<Doc> = case.docs.iter().map(doc).collect();
            let raw = Raw {
                origins: &origins,
                source: source.as_ref(),
                kind: case.kind,
                r#ref: &case.r#ref,
                version: &case.version,
                manifest: self.text(&case.manifest).as_bytes(),
                docs: &docs,
            };
            let mut seen = Seen::of(case.seen.clone());
            if case.installed {
                return shown(judge(&raw, case.now, &mut seen).map(|()| String::new()));
            }
            shown(verify(&raw, case.now, &mut seen).map(|signer| signer.fingerprint()))
        }

        /// Fails unless this host says of every case what the panel does.
        fn hold(&self) {
            let wrong: Vec<String> = self
                .cases
                .iter()
                .filter_map(|case| {
                    let verdict = self.verdict(case);
                    (verdict != case.verdict).then(|| format!("{}: {verdict}, and the panel says {}", case.name, case.verdict))
                })
                .collect();
            assert!(wrong.is_empty(), "{}", wrong.join("\n"));
        }
    }

    /// A verdict in the words of the file.
    fn shown(verdict: Result<String>) -> String {
        let fault = |fault| match fault {
            Fault::Signature => "signature",
            Fault::Format => "format",
            Fault::Malformed => "malformed",
            Fault::RolledBack => "rolled_back",
            Fault::Term => "term",
            Fault::Hash => "hash",
            Fault::OtherRoot => "other_root",
            Fault::Incomplete => "incomplete",
        };
        let text = match verdict {
            Ok(signer) => format!("ok {signer}"),
            Err(Refused::Document { document, fault: what, .. }) => format!("document {document} {}", fault(what)),
            Err(Refused::Unlisted(_)) => "unlisted".into(),
            Err(Refused::Build { code, value, .. }) => format!("refused {code} {value}"),
        };
        text.trim_end().to_owned()
    }

    // Whatever link of the chain is another one, the host says of it what the panel does.
    #[test]
    fn chain_vectors() {
        Vectors::read().hold();
    }

    // What the commands of the marketplace publish, whole and with any part of it another one: written by
    // TestMarketplaceVectors of v3trust.
    #[test]
    fn marketplace_vectors() {
        Vectors::marketplace().hold();
    }

    #[test]
    fn the_keys_of_the_build_are_keys() {
        let origins = Origins::of_build().unwrap();
        assert_ne!(origins.catalog.key, origins.registry.key);
    }

    // The roots of one want.json are held to what was there before it, and the newest of them stays.
    #[test]
    fn two_roots_of_one_snapshot_are_no_way_back() {
        let kind = root_kind(SourceKind::Registry).unwrap();
        let mark = |key: &str, seq| Mark { key: key.into(), seq, sha256: format!("{seq}") };
        let mut seen = Seen::of(BTreeMap::from([("registry".to_owned(), mark("a", 5))]));
        for seq in [7, 6] {
            seen.check("registry", kind, &mark("a", seq)).unwrap();
            seen.take("registry", mark("a", seq));
        }
        let root = crate::testdir::tmpdir("seen");
        seen.save(&root).unwrap();
        let mut seen = Seen::load(&root).unwrap();
        assert!(seen.check("registry", kind, &mark("a", 6)).is_err());
        seen.check("registry", kind, &mark("a", 7)).unwrap();
        seen.check("registry", kind, &mark("b", 1)).unwrap();
        seen.take("x", mark("a", 1));
        seen.forget_new("x");
        seen.save(&root).unwrap();
        seen.check("x", kind, &mark("a", 0)).unwrap();
        std::fs::write(root.join("addons/v3/seen.json"), "{").unwrap();
        assert!(Seen::load(&root).unwrap_err().to_string().ends_with("seen.json is malformed"));
        std::fs::remove_dir_all(&root).unwrap();
    }
}
