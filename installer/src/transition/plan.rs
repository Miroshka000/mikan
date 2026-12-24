//! What becomes of the addons of protocols 1 and 2 on this server, as the admin confirmed it: the twin of
//! plan.go of v3migrate.
//!
//! There are two copies. This host's own (write, read, set_phase) is below /opt/mikan/addons, where the
//! panel cannot see or change it: what was confirmed, and how far the last try came, is taken from there
//! alone. The panel's (publish) is in its directory, for it to carry out and to delete afterwards. Beside
//! each lie the documents it names, by the sha256 of their bytes: they are written first, so a plan is
//! never there without them, and what a plan no longer names goes last.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;

use anyhow::{Context, Result, bail};
use serde::{Deserialize, Serialize};

use super::form;
use crate::addon::v3::trust::form::{is_ref, is_version};
use crate::addon::{CUSTOM, EXTERNAL, PANEL_DIR, loopback, valid_digest, valid_reference};
use crate::panelfs::{Dir, Owner};
use crate::release::{is_sha256_hex, is_v3, sha256_hex, valid_version};

pub use super::form::FORMAT;

/// The directory of this host's copy below DIR.
pub(super) const ROOT_DIR: &str = "addons/v3";

/// The plan and the directory of its documents, in ROOT_DIR and in v3/ of the panel's directory.
const FILE: &str = "plan.json";
const DOCUMENTS: &str = "plan";

const PLAN_MAX_BYTES: u64 = 4 << 20;
const DOCUMENT_MAX_BYTES: u64 = 1 << 20;

/// The most files of no use that go with one write: the panel may have put any number there.
const SWEEP_MAX: usize = 4096;

/// What the plan was written for.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Basis {
    /// An update from before v3.
    Update,
    /// An image of v3 an older host started.
    PostUpdate,
    /// Data of before v3 that a restore brought back.
    Restore,
    /// The panel asked (status::State::NeedPlan).
    Request,
}

/// How the admin confirmed that addons stop.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Ack {
    None,
    Terminal,
    Flag,
}

/// Who has the bot once the move is over.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Holder {
    /// Whoever has it now.
    Keep,
    /// The official bot.
    Official,
    None,
}

/// How far a try to carry the plan out has come on this host.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Phase {
    /// Written, and nothing has changed.
    Ready,
    /// The panel is about to stop, or has.
    Changing,
    /// The panel from before runs again.
    Returned,
    /// The mark of the panel has been acted on.
    Moved,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Plan {
    pub format: u32,
    /// 32 hex digits, others in every plan that is written.
    pub id: String,
    /// When it was written, in unix milliseconds.
    pub at: i64,
    /// This host's copy alone has it.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub phase: Option<Phase>,
    /// The version of mikan the server moves to.
    pub release: String,
    /// The version before, empty when it is not known.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub from_release: String,
    pub basis: Basis,
    pub ack: Ack,
    pub holder: Holder,
    /// What this host can do (host_features.yaml), known once addons v3 are on.
    pub host_features: Vec<String>,
    /// The signed documents of the catalog; None only in a plan that brings no official addon.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub docs: Option<Docs>,
    /// The official addons that go over with their data.
    pub adopt: Vec<Item>,
    /// Official addons the server did not have. The iid of one is the catalog's: where a stopped addon has
    /// it, the panel gives another.
    pub install: Vec<Item>,
    /// The addons that stay behind.
    pub stop: Vec<Stop>,
    /// The network the containers of protocol 2 ran in.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub old_bridge: Option<Bridge>,
}

/// The files that prove the catalog, by the sha256 of their bytes; a .sig file is a document as well.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Docs {
    pub index: String,
    pub index_sig: String,
    pub timestamp: String,
    pub timestamp_sig: String,
}

/// A version of an official addon. Its hashes name documents; the signature of the manifest is in the
/// addon's.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Item {
    pub iid: String,
    pub r#ref: String,
    pub version: String,
    /// The image's.
    pub digest: String,
    pub manifest_sha256: String,
    pub doc_sha256: String,
    /// Empty where the addon's document names none.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub publisher_doc_sha256: String,
    /// What the addon was; None for one the server did not have, and for one this host runs as protocol 3
    /// already.
    pub from: Option<Entry>,
}

/// The entry of an addon that goes over in the state from before v3.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Entry {
    /// 1 or 2: an entry that names none is of protocol 1.
    pub protocol: u32,
    pub source: String,
    pub image: String,
    pub version: String,
    pub digest: String,
}

/// An addon that stops, by its entry in the state from before v3. What the entry does not have in its form
/// is left empty.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Stop {
    pub iid: String,
    pub protocol: u32,
    pub source: String,
    pub kind: String,
    pub version: String,
    pub image: String,
    pub digest: String,
    pub listen: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Bridge {
    pub subnet: String,
}

/// Keeps plan as this host's own, with its phase. documents are the bytes of all it names, and may be
/// more. When it fails, the plan from before is there.
pub fn write(root: &Path, plan: &Plan, documents: &[&[u8]]) -> Result<()> {
    let text = own_text(plan)?;
    let given: BTreeMap<String, &[u8]> = documents.iter().map(|bytes| (sha256_hex(bytes), *bytes)).collect();
    Place::own(root)?.put(plan, &text, |sha256| {
        let bytes = given.get(sha256).with_context(|| format!("no document has the sha256 {sha256} of the plan"))?;
        Ok(bytes.to_vec())
    })
}

/// The directory of what this host keeps of the move, made where it is not there.
pub(super) fn own_dir(root: &Path) -> Result<Dir> {
    let mut dir = Dir::open(root, ".", false)?.with_context(|| format!("no {}", root.display()))?;
    for name in ROOT_DIR.split('/') {
        dir = dir.make(name, 0o700, Owner::Root)?;
    }
    Ok(dir)
}

/// This host's own plan; None when it has written none.
pub fn read(root: &Path) -> Result<Option<Plan>> {
    let Some(dir) = Dir::open(root, ROOT_DIR, false)? else { return Ok(None) };
    let Some(text) = dir.read_private(FILE, PLAN_MAX_BYTES)? else { return Ok(None) };
    let plan = parse(&text).with_context(|| format!("{ROOT_DIR}/{FILE}"))?;
    if plan.phase.is_none() {
        bail!("{ROOT_DIR}/{FILE} does not say how far the last try came");
    }
    Ok(Some(plan))
}

/// Notes in this host's own plan how far the try has come.
pub fn set_phase(root: &Path, phase: Phase) -> Result<()> {
    let mut plan = read(root)?.with_context(|| format!("there is no {ROOT_DIR}/{FILE}"))?;
    if plan.phase == Some(phase) {
        return Ok(());
    }
    plan.phase = Some(phase);
    let text = own_text(&plan)?;
    let place = Place::own(root)?;
    (place.write)(&place.dir, FILE, &text)?;
    place.dir.sync()
}

/// Gives the panel plan, which may tell more of this host than its own copy (host_features), with the
/// documents that lie beside this host's own.
pub fn publish(root: &Path, plan: &Plan) -> Result<()> {
    let plan = Plan { phase: None, ..plan.clone() };
    let text = text_of(&plan)?;
    let own = Place::own(root)?;
    Place::of_panel(root)?.put(&plan, &text, |sha256| {
        own.document(sha256)?.with_context(|| format!("{ROOT_DIR}/{DOCUMENTS}/{sha256} is not there or holds other bytes"))
    })
}

pub(super) fn parse(text: &[u8]) -> Result<Plan> {
    let plan: Plan = form::read(text, PLAN_MAX_BYTES)?;
    plan.check()?;
    Ok(plan)
}

fn own_text(plan: &Plan) -> Result<Vec<u8>> {
    if plan.phase.is_none() {
        bail!("the plan does not say how far the try has come");
    }
    text_of(plan)
}

/// The plan as it is written: one that would not read again is not.
fn text_of(plan: &Plan) -> Result<Vec<u8>> {
    plan.check().context("the plan is not in its form")?;
    let text = serde_json::to_vec(plan)?;
    if text.len() as u64 > PLAN_MAX_BYTES {
        bail!("the plan is of {} bytes, over the limit of {PLAN_MAX_BYTES}", text.len());
    }
    Ok(text)
}

/// Where a copy of the plan lies, and how a file is written there.
struct Place {
    dir: Dir,
    documents: Dir,
    write: fn(&Dir, &str, &[u8]) -> Result<()>,
}

impl Place {
    fn own(root: &Path) -> Result<Self> {
        let dir = own_dir(root)?;
        let documents = dir.make(DOCUMENTS, 0o700, Owner::Root)?;
        Ok(Self { dir, documents, write: |dir, name, bytes| dir.write_own(name, bytes, 0o600) })
    }

    fn of_panel(root: &Path) -> Result<Self> {
        let open = |rel: &str| Dir::open(root, rel, true)?.with_context(|| format!("no {rel}"));
        open(PANEL_DIR)?;
        let dir = open(&format!("{PANEL_DIR}/v3"))?;
        let documents = open(&format!("{PANEL_DIR}/v3/{DOCUMENTS}"))?;
        // There is no secret in it, and the panel is not root.
        Ok(Self { dir, documents, write: |dir, name, bytes| dir.write(name, bytes, 0o644) })
    }

    /// Puts plan here, as text, after the documents it names; find has their bytes. All of them are there
    /// before the first is written.
    fn put(&self, plan: &Plan, text: &[u8], find: impl Fn(&str) -> Result<Vec<u8>>) -> Result<()> {
        let named = plan.documents();
        let documents = named.iter().map(|&sha256| Ok((sha256, find(sha256)?))).collect::<Result<Vec<_>>>()?;
        for (sha256, bytes) in documents {
            if bytes.len() as u64 > DOCUMENT_MAX_BYTES {
                bail!("the document {sha256} is of {} bytes, over the limit of {DOCUMENT_MAX_BYTES}", bytes.len());
            }
            if !self.document(sha256).is_ok_and(|there| there.is_some()) {
                (self.write)(&self.documents, sha256, &bytes)?;
            }
        }
        self.documents.sync()?;
        (self.write)(&self.dir, FILE, text)?;
        self.dir.sync()?;
        if let Err(e) = self.sweep(&named) {
            crate::warn(&format!("mikan: documents of an older plan stay in {}: {e:#}", self.documents.path().display()));
        }
        Ok(())
    }

    /// The document here with this sha256; None when there is none, or it has other bytes.
    fn document(&self, sha256: &str) -> Result<Option<Vec<u8>>> {
        Ok(self.documents.read(sha256, DOCUMENT_MAX_BYTES)?.filter(|bytes| sha256_hex(bytes) == sha256))
    }

    /// Takes away what the plan does not name: documents of the one before, and what a write that was cut
    /// short has left.
    fn sweep(&self, named: &BTreeSet<&str>) -> Result<()> {
        for name in self.documents.raw_names(named.len() + SWEEP_MAX)? {
            if !name.to_str().is_ok_and(|name| named.contains(name)) {
                self.documents.discard_raw(&name)?;
            }
        }
        Ok(())
    }
}

const SHA256: &str = "a sha256";
const VERSION: &str = "a version";
const DIGEST: &str = "a digest";

impl Plan {
    /// The names of the documents, each once.
    fn documents(&self) -> BTreeSet<&str> {
        let docs = self.docs.iter().flat_map(|docs| [&docs.index, &docs.index_sig, &docs.timestamp, &docs.timestamp_sig]);
        let items = self.adopt.iter().chain(&self.install);
        let items = items.flat_map(|item| [&item.manifest_sha256, &item.doc_sha256, &item.publisher_doc_sha256]);
        docs.chain(items).map(String::as_str).filter(|sha256| !sha256.is_empty()).collect()
    }

    /// Holds the plan to its form. A plan is taken whole or not at all.
    fn check(&self) -> Result<()> {
        form::hold(self.format == FORMAT, "/format", "1")?;
        form::hold(form::is_plan_id(&self.id), "/id", "32 hex digits")?;
        form::hold(self.at > 0, "/at", "a time in unix milliseconds")?;
        form::hold(is_v3(&self.release), "/release", "a release with addons v3")?;
        form::hold(form::or_none(&self.from_release, valid_version), "/from_release", "a release")?;
        let confirmed = self.basis != Basis::Update || self.stop.is_empty() || self.ack != Ack::None;
        form::hold(confirmed, "/ack", "the word of the admin that addons stop")?;
        let mut met = BTreeSet::new();
        for (i, name) in self.host_features.iter().enumerate() {
            form::hold(form::is_host_feature(name) && met.insert(name), &format!("/host_features/{i}"), "a name once")?;
        }
        self.check_docs()?;
        self.check_addons()?;
        let bridge = self.old_bridge.as_ref().is_none_or(|bridge| form::is_bridge(&bridge.subnet));
        form::hold(bridge, "/old_bridge/subnet", "an IPv4 network")
    }

    fn check_docs(&self) -> Result<()> {
        let Some(docs) = &self.docs else {
            return form::hold(self.adopt.is_empty() && self.install.is_empty(), "/docs", "the documents of the catalog");
        };
        form::hold(is_sha256_hex(&docs.index), "/docs/index", SHA256)?;
        form::hold(is_sha256_hex(&docs.index_sig), "/docs/index_sig", SHA256)?;
        form::hold(is_sha256_hex(&docs.timestamp), "/docs/timestamp", SHA256)?;
        form::hold(is_sha256_hex(&docs.timestamp_sig), "/docs/timestamp_sig", SHA256)
    }

    /// An addon of the server either goes over or stops, and what goes over is not installed.
    fn check_addons(&self) -> Result<()> {
        let (mut had, mut brought) = (BTreeSet::new(), BTreeSet::new());
        for (i, item) in self.adopt.iter().enumerate() {
            let at = format!("/adopt/{i}");
            form::once(&mut had, &item.iid, &format!("{at}/iid"))?;
            brought.insert(item.iid.as_str());
            item.check(&at)?;
        }
        for (i, item) in self.install.iter().enumerate() {
            let at = format!("/install/{i}");
            form::once(&mut brought, &item.iid, &format!("{at}/iid"))?;
            form::hold(item.from.is_none(), &format!("{at}/from"), "null: the server did not have it")?;
            item.check(&at)?;
        }
        for (i, stop) in self.stop.iter().enumerate() {
            let at = format!("/stop/{i}");
            form::once(&mut had, &stop.iid, &format!("{at}/iid"))?;
            stop.check(&at)?;
        }
        Ok(())
    }
}

/// Whether source is one of the state's: the catalog has none.
pub(super) fn is_source(source: &str) -> bool {
    ["", CUSTOM, EXTERNAL].contains(&source)
}

/// Whether kind is one of protocols 1 and 2, or none.
pub(super) fn is_kind(kind: &str) -> bool {
    ["", "payment", "bot", "ui", "generic"].contains(&kind)
}

impl Item {
    fn check(&self, at: &str) -> Result<()> {
        form::hold(is_ref(&self.r#ref), &format!("{at}/ref"), "a ref")?;
        form::hold(is_version(&self.version), &format!("{at}/version"), VERSION)?;
        form::hold(valid_digest(&self.digest), &format!("{at}/digest"), DIGEST)?;
        form::hold(is_sha256_hex(&self.manifest_sha256), &format!("{at}/manifest_sha256"), SHA256)?;
        form::hold(is_sha256_hex(&self.doc_sha256), &format!("{at}/doc_sha256"), SHA256)?;
        form::hold(form::or_none(&self.publisher_doc_sha256, is_sha256_hex), &format!("{at}/publisher_doc_sha256"), SHA256)?;
        self.from.as_ref().map_or(Ok(()), |from| from.check(&format!("{at}/from")))
    }
}

impl Entry {
    /// Holds what the state said of an addon of protocol 1 or 2 to its form.
    fn check(&self, at: &str) -> Result<()> {
        form::hold(matches!(self.protocol, 1 | 2), &format!("{at}/protocol"), "1 or 2")?;
        form::hold(is_source(&self.source), &format!("{at}/source"), "a source")?;
        form::hold(form::or_none(&self.image, valid_reference), &format!("{at}/image"), "an image without a tag")?;
        form::hold(form::or_none(&self.version, form::is_v2_version), &format!("{at}/version"), VERSION)?;
        form::hold(form::or_none(&self.digest, valid_digest), &format!("{at}/digest"), DIGEST)
    }
}

impl Stop {
    fn check(&self, at: &str) -> Result<()> {
        let Self { protocol, source, image, version, digest, .. } = self.clone();
        Entry { protocol, source, image, version, digest }.check(at)?;
        form::hold(is_kind(&self.kind), &format!("{at}/kind"), "a kind of protocol 1 or 2")?;
        form::hold(form::or_none(&self.listen, loopback), &format!("{at}/listen"), "127.0.0.1 and a port")
    }
}

#[cfg(test)]
pub(super) mod tests {
    use std::fs;
    use std::os::unix::fs::{MetadataExt, symlink};
    use std::path::PathBuf;

    use super::*;
    use crate::testdir::{file, tmpdir};

    const PANEL: &str = "data/panel/addons/v3";

    /// A server with a panel, and nothing of a move.
    fn server(name: &str) -> PathBuf {
        let root = tmpdir(name);
        fs::create_dir_all(root.join("data/panel")).unwrap();
        root
    }

    /// The documents of plan.
    pub const BYTES: [&[u8]; 6] = [b"index", b"index.sig", b"timestamp", b"timestamp.sig", b"manifest", b"doc"];

    /// The plan of the shared example, as if all its addons had the documents of BYTES.
    pub fn plan() -> Plan {
        let mut plan = parse(include_bytes!("../../../testdata/addons-v3/migrate/transition/plan.json")).unwrap();
        plan.phase = Some(Phase::Ready);
        let [index, index_sig, timestamp, timestamp_sig, manifest, doc] = BYTES.map(sha256_hex);
        plan.docs = Some(Docs { index, index_sig, timestamp, timestamp_sig });
        for item in &mut plan.adopt {
            item.manifest_sha256.clone_from(&manifest);
            item.doc_sha256.clone_from(&doc);
            item.publisher_doc_sha256.clear();
        }
        plan
    }

    /// The files in a directory of root, and their bytes.
    fn files(root: &Path, dir: &str) -> BTreeMap<String, Vec<u8>> {
        let entries = fs::read_dir(root.join(dir)).unwrap().map(|entry| entry.unwrap());
        let files = entries.filter(|entry| entry.file_type().unwrap().is_file());
        files.map(|entry| (entry.file_name().into_string().unwrap(), fs::read(entry.path()).unwrap())).collect()
    }

    fn of(documents: &[&[u8]]) -> BTreeMap<String, Vec<u8>> {
        documents.iter().map(|bytes| (sha256_hex(bytes), bytes.to_vec())).collect()
    }

    #[test]
    fn the_plan_of_the_host_lies_beside_its_documents() {
        let root = server("own");
        assert_eq!(read(&root).unwrap(), None);
        write(&root, &plan(), &BYTES).unwrap();
        assert_eq!(read(&root).unwrap(), Some(plan()));
        assert_eq!(files(&root, "addons/v3/plan"), of(&BYTES));
        for (path, mode) in [("addons/v3", 0o700), ("addons/v3/plan", 0o700), ("addons/v3/plan.json", 0o600)] {
            assert_eq!(fs::metadata(root.join(path)).unwrap().mode() & 0o777, mode, "{path}");
        }

        // The next one brings one document of its own: the rest is there, and what it does not name goes.
        let mut next = plan();
        next.id = "0".repeat(32);
        next.docs.as_mut().unwrap().timestamp = sha256_hex(b"newer");
        let e = write(&root, &next, &BYTES).unwrap_err().to_string();
        assert!(e.starts_with("no document has the sha256 "), "{e}");
        assert_eq!((read(&root).unwrap(), files(&root, "addons/v3/plan")), (Some(plan()), of(&BYTES)), "the plan from before stays");
        file(&root, "addons/v3/plan/.x.1.2", "cut short");
        let bytes: Vec<&[u8]> = BYTES.into_iter().filter(|bytes| *bytes != b"timestamp").chain([b"newer".as_slice()]).collect();
        write(&root, &next, &bytes).unwrap();
        assert_eq!((read(&root).unwrap(), files(&root, "addons/v3/plan")), (Some(next), of(&bytes)));
        fs::remove_dir_all(&root).unwrap();
    }

    // What would not read again is refused while nothing has changed yet.
    #[test]
    fn a_plan_out_of_its_form_is_not_written() {
        let root = server("form");
        let refused = |change: fn(&mut Plan)| {
            let mut plan = plan();
            change(&mut plan);
            format!("{:#}", write(&root, &plan, &BYTES).unwrap_err())
        };
        assert!(refused(|plan| plan.phase = None).contains("how far"));
        assert!(refused(|plan| plan.stop[0].iid = "../x".into()).contains(r#"at "/stop/0/iid""#));
        assert!(refused(|plan| plan.ack = Ack::None).contains(r#"at "/ack""#));
        let long = vec![b' '; usize::try_from(DOCUMENT_MAX_BYTES).unwrap() + 1];
        let mut plan = plan();
        plan.docs.as_mut().unwrap().index = sha256_hex(&long);
        let bytes: Vec<&[u8]> = BYTES.into_iter().skip(1).chain([long.as_slice()]).collect();
        let e = write(&root, &plan, &bytes).unwrap_err().to_string();
        assert!(e.contains("over the limit of 1048576"), "{e}");
        assert_eq!(read(&root).unwrap(), None);
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn the_phase_is_kept_with_the_plan() {
        let root = server("phase");
        assert!(set_phase(&root, Phase::Changing).unwrap_err().to_string().contains("there is no"));
        write(&root, &plan(), &BYTES).unwrap();
        for phase in [Phase::Changing, Phase::Changing, Phase::Returned, Phase::Moved] {
            set_phase(&root, phase).unwrap();
            assert_eq!(read(&root).unwrap(), Some(Plan { phase: Some(phase), ..plan() }));
        }
        assert_eq!(files(&root, "addons/v3/plan"), of(&BYTES));

        // What the panel could have written does not pass for what the admin confirmed here.
        let own = root.join("addons/v3/plan.json");
        fs::set_permissions(&own, std::os::unix::fs::PermissionsExt::from_mode(0o644)).unwrap();
        assert!(read(&root).unwrap_err().to_string().contains("is not root's alone"));
        fs::remove_file(&own).unwrap();
        publish(&root, &plan()).unwrap();
        replace_own(&root, &fs::read(root.join(PANEL).join(FILE)).unwrap());
        assert!(read(&root).unwrap_err().to_string().contains("how far the last try came"));
        fs::remove_dir_all(&root).unwrap();
    }

    /// Puts text in the place of this host's own plan.
    fn replace_own(root: &Path, text: &[u8]) {
        crate::panelfs::write_root(&root.join(ROOT_DIR).join(FILE), text).unwrap();
    }

    #[test]
    fn the_panel_gets_the_plan_without_its_phase() {
        let root = server("panel");
        write(&root, &plan(), &BYTES).unwrap();
        file(&root, &format!("{PANEL}/plan/{}", "a".repeat(64)), "of an older plan");
        file(&root, &format!("{PANEL}/want.json"), "the panel's");
        file(&root, "secret", "root only");
        symlink(root.join("secret"), root.join(PANEL).join(FILE)).unwrap();
        symlink(root.join("secret"), root.join(PANEL).join("plan").join(sha256_hex(b"doc"))).unwrap();
        let told = Plan { host_features: vec!["addons-v3".into()], ..plan() };
        publish(&root, &told).unwrap();
        let given = files(&root, PANEL);
        assert_eq!(given.keys().collect::<Vec<_>>(), [FILE, "want.json"]);
        assert_eq!(parse(&given[FILE]).unwrap(), Plan { phase: None, ..told });
        assert_eq!(files(&root, &format!("{PANEL}/plan")), of(&BYTES));
        assert_eq!(fs::read_to_string(root.join("secret")).unwrap(), "root only");
        assert_eq!(fs::metadata(root.join(PANEL).join(FILE)).unwrap().mode() & 0o777, 0o644);
        assert_eq!(read(&root).unwrap(), Some(plan()), "this host's own tells what it did");

        // Without its documents a plan is of no use to the panel.
        let doc = root.join("addons/v3/plan").join(sha256_hex(b"doc"));
        fs::write(&doc, "other bytes").unwrap();
        let next = Plan { id: "0".repeat(32), ..plan() };
        assert!(publish(&root, &next).unwrap_err().to_string().ends_with("is not there or holds other bytes"));
        assert_eq!(files(&root, PANEL), given, "the plan from before stays");
        fs::remove_dir_all(&root).unwrap();
    }
}
