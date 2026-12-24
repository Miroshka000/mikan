use std::cell::RefCell;
use std::collections::BTreeMap;
use std::fs;
use std::path::PathBuf;

use anyhow::bail;
use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use ed25519_dalek::{Signer, SigningKey};
use serde_json::{Value, json};

use super::*;
use crate::addon::r#gen::{
    KEY_PREFIX, KEY_SPKI_PREFIX, SourceKind, TRUST_CATALOG_INDEX, TRUST_CATALOG_TIMESTAMP, TRUST_COMMUNITY_INDEX, TRUST_MANIFEST,
    TrustDocument,
};
use crate::addon::v3::trust::chain::tests::Vectors;
use crate::addon::v3::trust::chain::{Origin, Raw, verify};
use crate::addon::v3::trust::key::Key;
use crate::addon::v3::trust::pins::{CATALOG_RELEASE, REGISTRY_RELEASE};
use crate::clock::Utc;
use crate::release::sha256_hex;
use crate::testdir::tmpdir;

const DAY: i64 = 24 * 60 * 60;
const NOW: i64 = 1_798_000_000;
const REF: &str = "getmikan/telegram";
const IMAGE: &str = "ghcr.io/getmikan/tool-telegram";

type Files = BTreeMap<String, Vec<u8>>;

/// A server that reads the releases; the later one is what comes when a release changes while it is read.
struct Server {
    root: PathBuf,
    origins: Origins,
    now: i64,
    note: bool,
    asked: RefCell<Vec<String>>,
}

impl Server {
    #[track_caller]
    fn new(name: &str, origins: Origins, now: i64) -> Self {
        Self { root: tmpdir(name), origins, now, note: true, asked: RefCell::default() }
    }

    fn ask<T>(&self, files: &Files, later: Option<&Files>, of: impl FnOnce(&Ask) -> T) -> T {
        self.asked.borrow_mut().clear();
        let fetch = |url: &str, _: u64| -> Result<Option<Vec<u8>>> {
            let mut asked = self.asked.borrow_mut();
            asked.push(url.to_owned());
            let again = asked.iter().filter(|before| before.ends_with("/index.v3.json")).count() > 1;
            let now = if again { later.unwrap_or(files) } else { files };
            Ok(now.get(url).cloned())
        };
        of(&Ask { root: &self.root, fetch: &fetch, now: self.now, note: self.note })
    }

    fn newest(&self, files: &Files) -> Result<Catalog> {
        self.ask(files, None, |ask| load_by(&self.origins, ask, Wanted::Newest(&[REF])))
    }

    #[track_caller]
    fn refused(&self, files: &Files) -> String {
        self.newest(files).map(|got| got.builds).unwrap_err().to_string()
    }

    /// How many times the root was read.
    fn readings(&self) -> usize {
        self.asked.borrow().iter().filter(|url| url.ends_with("/index.v3.json")).count()
    }

    fn seen(&self) -> Option<String> {
        fs::read_to_string(self.root.join("addons/v3/seen.json")).ok()
    }
}

impl Drop for Server {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.root);
    }
}

/// What the commands of the marketplace and of the registry publish, at the addresses they are read at.
fn published() -> Files {
    let mut files = Files::new();
    for (dir, release) in [("catalog-dist", CATALOG_RELEASE), ("registry-dist", REGISTRY_RELEASE)] {
        for entry in fs::read_dir(format!("../testdata/addons-v3/{dir}")).unwrap() {
            let entry = entry.unwrap();
            files.insert(format!("{release}{}", entry.file_name().to_str().unwrap()), fs::read(entry.path()).unwrap());
        }
    }
    files
}

/// A server of the day the published documents are of, by their keys.
#[track_caller]
fn of_the_marketplace(name: &str) -> Server {
    let vectors = Vectors::marketplace();
    Server::new(name, vectors.origins(&vectors.cases[0]), vectors.cases[0].now)
}

fn at(file: &str) -> String {
    format!("{CATALOG_RELEASE}{file}")
}

fn signer(n: u8) -> SigningKey {
    SigningKey::from_bytes(&[n; 32])
}

fn key(n: u8) -> Key {
    Key::from_raw(&signer(n).verifying_key().to_bytes()).unwrap()
}

fn key_text(n: u8) -> String {
    format!("{KEY_PREFIX}{}", STANDARD.encode([KEY_SPKI_PREFIX.as_slice(), &signer(n).verifying_key().to_bytes()].concat()))
}

fn sign(kind: &TrustDocument, by: u8, bytes: &[u8]) -> String {
    STANDARD.encode(signer(by).sign(&[kind.context.as_bytes(), bytes].concat()).to_bytes())
}

const ROOT_KEY: u8 = 1;
const FRESH_KEY: u8 = 2;
const AUTHOR: u8 = 3;
const REGISTRY_KEY: u8 = 4;

fn world(name: &str) -> Server {
    let origin = |place: &str, of, publisher| Origin { place: place.into(), key: key(of), seq_floor: 0, publisher };
    let origins = Origins { catalog: origin("catalog", ROOT_KEY, Some(key(AUTHOR))), registry: origin("registry", REGISTRY_KEY, None) };
    Server::new(name, origins, NOW)
}

/// A catalog of one addon, to be published right or with something wrong in it.
struct Release {
    seq: i64,
    stamp_seq: i64,
    expires: i64,
    /// Each with the range of the addon API and the image it has.
    versions: Vec<(&'static str, &'static str, &'static str)>,
    /// Fields of the addon's doc and of the root besides the usual ones.
    doc: Value,
    root: Value,
    /// Blanks after the root.
    pad: usize,
    root_key: u8,
    root_kind: TrustDocument,
    author: u8,
}

fn release(versions: &[(&'static str, &'static str, &'static str)]) -> Release {
    Release {
        seq: 5,
        stamp_seq: NOW - DAY,
        expires: NOW + 100 * DAY,
        versions: versions.to_vec(),
        doc: json!({}),
        root: json!({}),
        pad: 0,
        root_key: ROOT_KEY,
        root_kind: TRUST_CATALOG_INDEX,
        author: AUTHOR,
    }
}

fn plain() -> Release {
    release(&[("3.0.0", ">=3.0 <4", IMAGE)])
}

fn digest_of(version: &str) -> String {
    format!("sha256:{}", sha256_hex(version.as_bytes()))
}

fn with(mut value: Value, more: &Value) -> Vec<u8> {
    value.as_object_mut().unwrap().extend(more.as_object().unwrap().clone());
    serde_json::to_vec(&value).unwrap()
}

impl Release {
    fn files(&self) -> Files {
        let mut files = Files::new();
        let mut listed = Vec::new();
        for (version, api, image) in &self.versions {
            let runtime = json!({"type": "container", "image": image, "digest": digest_of(version)});
            let publisher = json!({"ns": "getmikan", "key": key_text(AUTHOR)});
            let manifest = json!({"manifest": 3, "ref": REF, "version": version, "publisher": publisher,
                "engines": {"addon-api": api}, "runtime": runtime});
            let manifest = serde_json::to_vec(&manifest).unwrap();
            let sha256 = sha256_hex(&manifest);
            listed.push(json!({"version": version, "manifest_sha256": sha256, "digest": digest_of(version),
                "manifest_sig": sign(&TRUST_MANIFEST, self.author, &manifest), "published_at": Utc::from_unix(NOW - DAY).rfc3339()}));
            files.insert(at(&format!("manifest.{sha256}.json")), manifest);
        }
        let publisher = json!({"ns": "getmikan", "key": key_text(AUTHOR)});
        let doc = with(json!({"format": 3, "ref": REF, "publisher": publisher, "versions": listed}), &self.doc);
        let entry = json!({"ref": REF, "iid": "telegram", "tier": "official", "doc": "addon.getmikan.telegram.json",
            "doc_sha256": sha256_hex(&doc), "summary": {"name": {"en": "Bot"}, "description": {"en": "A bot"}, "version": "3.0.0"}});
        files.insert(at("addon.getmikan.telegram.json"), doc);
        let root = json!({"format": 3, "seq": self.seq, "expires": Utc::from_unix(self.expires).rfc3339(),
            "timestamp_keys": [key_text(FRESH_KEY)], "addons": [entry]});
        let mut root = with(root, &self.root);
        root.resize(root.len() + self.pad, b' ');
        let stamp = json!({"format": 3, "seq": self.stamp_seq, "expires": Utc::from_unix(self.stamp_seq + 7 * DAY).rfc3339(),
            "index_seq": self.seq, "index_sha256": sha256_hex(&root)});
        let stamp = serde_json::to_vec(&stamp).unwrap();
        let sig = |kind, by, bytes: &[u8]| format!("{}\n", sign(kind, by, bytes)).into_bytes();
        files.insert(at("index.v3.json.sig"), sig(&self.root_kind, self.root_key, &root));
        files.insert(at("timestamp.v3.json.sig"), sig(&TRUST_CATALOG_TIMESTAMP, FRESH_KEY, &stamp));
        files.insert(at("index.v3.json"), root);
        files.insert(at("timestamp.v3.json"), stamp);
        files
    }
}

// The bytes a build comes with are all its chain takes: the panel is given them and nothing else.
#[test]
fn the_catalog_the_marketplace_publishes() {
    let (server, files) = (of_the_marketplace("published"), published());
    let refs = [REF, "getmikan/yookassa", "getmikan/rollypay"];
    let got = server.ask(&files, None, |ask| load_by(&server.origins, ask, Wanted::Newest(&refs))).unwrap();
    let telegram = got.newest(REF, false).unwrap();
    assert_eq!((telegram.version.as_str(), telegram.iid.as_str(), telegram.image.as_str()), ("3.0.2", "telegram", IMAGE));
    assert_eq!(got.newest("getmikan/yookassa", true).unwrap().version, "3.0.0");
    assert!(got.newest("getmikan/rollypay", true).is_none(), "the catalog does not have it");
    for build in &got.builds {
        assert_eq!((sha256_hex(&build.manifest), sha256_hex(&build.doc)), (build.manifest_sha256.clone(), build.doc_sha256.clone()));
        let doc = |doc: &str, bytes: &[u8]| Doc { doc: doc.into(), bytes: bytes.to_vec(), sig: String::new() };
        let publisher = doc("publisher_doc", build.publisher_doc.as_ref().unwrap());
        let raw = Raw {
            origins: &server.origins,
            source: None,
            kind: SourceKind::Catalog,
            r#ref: &build.r#ref,
            version: &build.version,
            manifest: &build.manifest,
            docs: &[got.index.clone(), got.timestamp.clone(), doc("addon_doc", &build.doc), publisher],
        };
        verify(&raw, server.now, &mut Seen::load(&server.root).unwrap()).unwrap();
        assert!(String::from_utf8_lossy(&build.doc).contains(&build.manifest_sig));
    }
    let digest = |digest: &str| {
        let got = server.ask(&files, None, |ask| load_by(&server.origins, ask, Wanted::Digest(digest))).unwrap();
        got.by_digest(digest).map(|build| build.version.clone())
    };
    let older = "sha256:1addb8122b3cbceae7f3a3193b2865b01628ec215c39bcba747dd7fd20b0e505";
    assert_eq!(digest(older).as_deref(), Some("3.0.1"), "an older version is taken by its digest");
    assert_eq!(digest("sha256:aa7681c81f7ebc5a4790873ae37203715e65f9fc2cb28b068da2202a5d82cc25"), None, "3.0.0 is revoked");
    assert_eq!(digest(&digest_of("x")), None);
}

#[test]
fn the_newest_version_that_may_be_installed() {
    const API: &str = ">=3.0 <4";
    let server = world("newest");
    let at = Utc::from_unix(NOW - DAY).rfc3339();
    let revoked = |version: &str| json!({"revoked": [{"version": version, "reason": "a leak", "at": at}]});
    let two = [("3.0.0", API, IMAGE), ("3.0.10", API, IMAGE)];
    let cases = [
        ("by number, in any order", release(&[("3.0.9", API, IMAGE), ("3.0.10", API, IMAGE), ("3.0.2", API, IMAGE)]), "3.0.10", "3.0.10"),
        ("the newest is revoked", Release { doc: revoked("3.0.10"), ..release(&two) }, "3.0.0", "3.0.0"),
        ("the safe one is newer", Release { doc: json!({"min_safe_version": "3.0.11"}), ..release(&two) }, "", ""),
        (
            "the addon is revoked",
            Release { root: json!({"revoked_refs": [{"ref": REF, "reason": "closed", "at": at}]}), ..release(&two) },
            "",
            "",
        ),
        (
            "the key is revoked",
            Release { root: json!({"revoked_keys": [{"fp": key(AUTHOR).fingerprint(), "reason": "a leak", "at": at}]}), ..release(&two) },
            "",
            "",
        ),
        ("for a later addon API", release(&[("3.0.0", API, IMAGE), ("3.1.0", ">=3.1 <4", IMAGE)]), "3.0.0", "3.0.0"),
        ("a pre-release", release(&[("3.0.0", API, IMAGE), ("3.1.0-rc.2", API, IMAGE), ("3.1.0-rc.1", API, IMAGE)]), "3.0.0", "3.1.0-rc.2"),
        ("a pre-release alone", release(&[("3.0.0-rc.1", API, IMAGE)]), "", "3.0.0-rc.1"),
        ("a pre-release that is out", release(&[("3.0.0", API, IMAGE), ("3.0.0-rc.1", API, IMAGE)]), "3.0.0", "3.0.0"),
    ];
    for (name, release, stable, beta) in cases {
        let _ = fs::remove_dir_all(server.root.join("addons"));
        let got = server.newest(&release.files()).unwrap_or_else(|e| panic!("{name}: {e:#}"));
        let version = |beta| got.newest(REF, beta).map_or("", |build| build.version.as_str());
        assert_eq!((version(false), version(true)), (stable, beta), "{name}");
    }
}

// No fault of the catalog is taken for a catalog without the addons.
#[test]
fn a_catalog_that_does_not_hold_is_refused() {
    let server = world("refused");
    let without = |file: &str| {
        let mut files = plain().files();
        files.remove(&at(file)).unwrap();
        files
    };
    let other = |file: &str| {
        let mut files = plain().files();
        files.get_mut(&at(file)).unwrap().push(b' ');
        files
    };
    let manifest = plain().files().into_keys().find(|url| url.contains("/manifest.")).unwrap().replace(CATALOG_RELEASE, "");
    let mut other_stamp = plain().files();
    let next = Release { seq: 6, ..plain() }.files();
    for file in ["timestamp.v3.json", "timestamp.v3.json.sig"] {
        other_stamp.insert(at(file), next[&at(file)].clone());
    }
    let cases = [
        ("another key", Release { root_key: AUTHOR, ..plain() }.files(), "catalog_index: its signature does not hold", 2),
        ("a root of the registry", Release { root_kind: TRUST_COMMUNITY_INDEX, ..plain() }.files(), "its signature does not hold", 2),
        ("the root has ended", Release { expires: NOW - DAY, ..plain() }.files(), "the catalog_index ended at", 1),
        ("the freshness has ended", Release { stamp_seq: NOW - 9 * DAY, ..plain() }.files(), "the catalog_timestamp ended at", 1),
        ("the freshness of another root", other_stamp, "it is of another root", 2),
        ("no freshness", without("timestamp.v3.json"), "timestamp.v3.json is not there", 2),
        ("no signature", without("index.v3.json.sig"), "index.v3.json.sig is not there", 2),
        ("another doc", other("addon.getmikan.telegram.json"), "addon_doc: it is not the one the document above names", 2),
        ("another manifest", other(&manifest), "manifest: it is not the one the document above names", 2),
        ("no manifest", without(&manifest), "is not there", 2),
        ("a manifest by another", Release { author: ROOT_KEY, ..plain() }.files(), "getmikan/telegram 3.0.0: the signature of the", 1),
        ("a root over its limit", Release { pad: 1 << 20, ..plain() }.files(), "over its limit of 1048576", 1),
        ("another image", release(&[("3.0.0", ">=3.0 <4", "ghcr.io/other/bot")]).files(), "is outside ghcr.io/getmikan/", 1),
        ("a range no panel takes", release(&[("3.0.0", ">=3.0 <3.2", IMAGE)]).files(), "the only upper bound", 1),
    ];
    for (name, files, want, readings) in cases {
        let _ = fs::remove_dir_all(server.root.join("addons"));
        let said = server.refused(&files);
        assert!(said.starts_with("the catalog of v3 addons: ") && said.contains(want), "{name}: {said}");
        assert_eq!(server.readings(), readings, "{name}");
    }
}

#[test]
fn a_marketplace_out_of_reach() {
    let server = world("down");
    let down = |_: &str, _: u64| -> Result<Option<Vec<u8>>> { bail!("no route to host") };
    let ask = Ask { root: &server.root, fetch: &down, now: NOW, note: true };
    assert_eq!(load(&ask, Wanted::Newest(&[REF])).unwrap_err().to_string(), "the catalog of v3 addons: no route to host");
    assert_eq!(in_registry(&ask, &["github.com/acme/referrals"]), [InRegistry::Unknown]);
}

#[test]
fn a_catalog_that_was_never_published_is_told_apart() {
    let server = world("absent");
    assert_eq!(server.refused(&Files::new()), "the catalog of v3 addons is not published yet");
    assert_eq!(server.readings(), 1);
    server.newest(&plain().files()).unwrap();
    let said = server.refused(&Files::new());
    assert!(said.ends_with("index.v3.json is not there"), "it was here before: {said}");
}

// A release is replaced file by file, so the first reading may find two halves.
#[test]
fn a_release_that_changes_while_it_is_read_is_read_once_more() {
    let server = world("torn");
    let (before, after) = (plain().files(), Release { seq: 6, stamp_seq: NOW, ..plain() }.files());
    let mut torn = before.clone();
    torn.insert(at("index.v3.json"), after[&at("index.v3.json")].clone());
    let got = server.ask(&torn, Some(&after), |ask| load_by(&server.origins, ask, Wanted::Newest(&[REF]))).unwrap();
    assert_eq!((got.index.bytes, server.readings()), (after[&at("index.v3.json")].clone(), 2));
}

// The second reading may come from a server of the site that still has the release before.
#[test]
fn a_second_reading_gives_nothing_older_than_the_first_has_noted() {
    let server = world("behind");
    let (before, mut after) = (plain().files(), Release { seq: 6, stamp_seq: NOW, ..plain() }.files());
    after.get_mut(&at("addon.getmikan.telegram.json")).unwrap().push(b' ');
    let got = server.ask(&after, Some(&before), |ask| load_by(&server.origins, ask, Wanted::Newest(&[REF])));
    let said = got.unwrap_err().to_string();
    assert!(said.contains("catalog_index: it is older than one seen before: its seq is 5 after 6"), "{said}");
    assert_eq!(server.readings(), 2);
}

#[test]
fn an_older_catalog_is_not_taken_again() {
    let mut server = world("seen");
    let next = Release { seq: 6, stamp_seq: NOW, ..plain() };
    server.note = false;
    server.newest(&next.files()).unwrap();
    assert_eq!(server.seen(), None, "a command that only looks leaves nothing");
    server.newest(&plain().files()).unwrap();
    server.note = true;
    server.newest(&next.files()).unwrap();
    let seen = server.seen().unwrap();
    for (name, release, want) in [
        ("an older root", plain(), "catalog_index: it is older than one seen before: its seq is 5 after 6"),
        ("another root of the seq", Release { pad: 1, ..next }, "seq 6 came before with other bytes"),
        ("an older freshness", Release { seq: 7, ..plain() }, "catalog_timestamp: it is older than one seen before"),
    ] {
        let said = server.refused(&release.files());
        assert!(said.contains(want), "{name}: {said}");
        assert_eq!(server.readings(), 1, "{name}");
    }
    assert_eq!(server.seen().unwrap(), seen);
    // what holds of a catalog is noted, whatever is wrong further down
    let image = release(&[("3.0.0", ">=3.0 <4", "ghcr.io/other/bot")]);
    server.refused(&Release { seq: 8, stamp_seq: NOW + 1, ..image }.files());
    assert!(server.refused(&Release { seq: 7, stamp_seq: NOW + 1, ..plain() }.files()).contains("its seq is 7 after 8"));
}

#[test]
fn the_registry_is_a_hint() {
    let server = of_the_marketplace("registry");
    let repos = ["github.com/Acme/Referrals", "github.com/beta/notes", "github.com/acme/other", "github.com/nobody/x", "acme", ""];
    let ask = |files: &Files| server.ask(files, None, |ask| in_registry_by(&server.origins, ask, &repos));
    let known = |version: &str| InRegistry::Known(version.into());
    let mut files = published();
    assert_eq!(ask(&files), [known("1.4.0"), known("2.0.0"), InRegistry::No, InRegistry::No, InRegistry::No, InRegistry::No]);
    let docs = |of: &str| server.asked.borrow().iter().filter(|url| url.contains(of)).count();
    assert_eq!((docs("addon.acme.referrals"), docs("/manifest.")), (1, 0), "a doc is read once, and no manifest");
    let unknown = vec![InRegistry::Unknown; repos.len()];
    files.insert(format!("{REGISTRY_RELEASE}index.v3.json.sig"), files[&at("index.v3.json.sig")].clone());
    assert_eq!(ask(&files), unknown, "signed by another key");
    assert_eq!(ask(&Files::new()), unknown);
}
