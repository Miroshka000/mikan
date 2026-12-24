//! The plan of a move (plan.rs) as the survey and the word of the admin make it, with the documents that
//! prove it.

use std::path::Path;
use std::time::SystemTime;

use anyhow::Result;

use super::confirm::Go;
use super::form::{self, is_v2_version};
use super::plan::{self, Basis, Bridge, Docs, Entry, Item, Phase, Plan, Stop, is_kind, is_source};
use super::survey::{Stopping, Survey};
use crate::addon::v3::catalog::{Build, Catalog};
use crate::addon::{Installed, loopback, valid_digest, valid_id, valid_reference};
use crate::release::{sha256_hex, valid_version};
use crate::{clock, setup};

/// What a plan tells besides the addons.
pub struct Making<'a> {
    pub basis: Basis,
    pub phase: Phase,
    pub release: &'a str,
    /// The version of the panel before; one that is no version of a release is left out.
    pub from_release: &'a str,
    /// The network of protocol 2, where there is one.
    pub old_subnet: Option<String>,
}

pub struct Draft<'a> {
    pub plan: Plan,
    /// The bytes of all the plan names.
    documents: Vec<&'a [u8]>,
}

impl<'a> Draft<'a> {
    /// host_features stays empty: what this host can do is known once addons v3 are on, and the panel's copy
    /// tells it (plan::publish).
    pub fn of(survey: &'a Survey, go: Go, making: Making) -> Result<Self> {
        let plan = Plan {
            format: form::FORMAT,
            id: setup::token(32, b"0123456789abcdef")?,
            at: clock::unix_ms(SystemTime::now()).cast_signed(),
            phase: Some(making.phase),
            release: making.release.to_owned(),
            from_release: fitting(making.from_release, valid_version),
            basis: making.basis,
            ack: go.ack,
            holder: go.holder,
            host_features: Vec::new(),
            docs: survey.catalog.as_ref().map(docs),
            adopt: survey.moves.iter().map(|moving| item(&moving.iid, &moving.to, Some(entry(&moving.from)))).collect(),
            install: survey.bot_to_install(go.holder).into_iter().map(|build| item(&build.iid, build, None)).collect(),
            // One without a sound id is shown to the admin and stops with the others; no file can name it.
            stop: survey.stops.iter().filter(|stop| valid_id(&stop.iid)).map(stop).collect(),
            old_bridge: making.old_subnet.map(|subnet| Bridge { subnet }),
        };
        let roots = survey.catalog.iter().flat_map(|catalog| [&catalog.index, &catalog.timestamp]);
        let mut documents: Vec<&[u8]> = roots.flat_map(|doc| [doc.bytes.as_slice(), doc.sig.as_bytes()]).collect();
        for build in survey.brings(go.holder) {
            documents.extend([build.manifest.as_slice(), build.doc.as_slice()]);
            documents.extend(build.publisher_doc.as_deref());
        }
        Ok(Self { plan, documents })
    }

    /// Keeps the plan as this host's own (plan::write).
    pub fn write(&self, root: &Path) -> Result<()> {
        plan::write(root, &self.plan, &self.documents)
    }
}

fn docs(catalog: &Catalog) -> Docs {
    Docs {
        index: sha256_hex(&catalog.index.bytes),
        index_sig: sha256_hex(catalog.index.sig.as_bytes()),
        timestamp: sha256_hex(&catalog.timestamp.bytes),
        timestamp_sig: sha256_hex(catalog.timestamp.sig.as_bytes()),
    }
}

fn item(iid: &str, build: &Build, from: Option<Entry>) -> Item {
    Item {
        iid: iid.to_owned(),
        r#ref: build.r#ref.clone(),
        version: build.version.clone(),
        digest: build.digest.clone(),
        manifest_sha256: build.manifest_sha256.clone(),
        doc_sha256: build.doc_sha256.clone(),
        publisher_doc_sha256: build.publisher_doc.as_deref().map(sha256_hex).unwrap_or_default(),
        from,
    }
}

fn entry(of: &Installed) -> Entry {
    Entry {
        // An entry that names none is of protocol 1, and one with a number nobody knows of the later one.
        protocol: of.protocol.clamp(1, 2),
        source: fitting(&of.source, is_source),
        image: fitting(&of.image, valid_reference),
        version: fitting(&of.version, is_v2_version),
        digest: fitting(&of.digest, valid_digest),
    }
}

fn stop(stopping: &Stopping) -> Stop {
    let Entry { protocol, source, image, digest, .. } = entry(&stopping.entry);
    Stop {
        iid: stopping.iid.clone(),
        protocol,
        source,
        kind: fitting(&stopping.entry.kind, is_kind),
        version: stopping.version.clone(),
        image,
        digest,
        listen: fitting(&stopping.entry.listen, loopback),
    }
}

/// value where it has its form, else nothing: an odd record keeps nobody from the move.
fn fitting(value: &str, form: impl Fn(&str) -> bool) -> String {
    if form(value) { value.to_owned() } else { String::new() }
}

#[cfg(test)]
pub(super) mod tests {
    use serde_json::json;

    use super::super::plan::tests::{BYTES, plan as example};
    use super::super::plan::{Ack, Holder};
    use super::super::survey::tests::{build, held_by, state, take_with};
    use super::super::survey::{Bot, Origin};
    use super::*;
    use crate::addon::v3::trust::chain::Doc;
    use crate::testdir::tmpdir;

    /// A catalog with the versions of the example, whose documents are those of BYTES.
    pub fn catalog() -> Catalog {
        let [index, index_sig, timestamp, timestamp_sig, manifest, doc] = BYTES;
        let builds = example().adopt.into_iter().map(|item| Build {
            digest: item.digest,
            manifest_sha256: sha256_hex(manifest),
            manifest: manifest.to_vec(),
            doc_sha256: sha256_hex(doc),
            doc: doc.to_vec(),
            ..build(&item.r#ref, &item.version)
        });
        let signed = |name: &str, bytes: &[u8], sig: &[u8]| Doc {
            doc: name.into(),
            bytes: bytes.to_vec(),
            sig: String::from_utf8(sig.to_vec()).unwrap(),
        };
        let mut catalog = Catalog::of(builds.collect());
        catalog.index = signed("catalog_index", index, index_sig);
        catalog.timestamp = signed("catalog_timestamp", timestamp, timestamp_sig);
        catalog
    }

    fn making() -> Making<'static> {
        let old_subnet = Some("172.18.0.0/16".into());
        Making { basis: Basis::Update, phase: Phase::Ready, release: "3.0.0-rc.1", from_release: "0.5.3.1", old_subnet }
    }

    // The panel's tests read the same example.
    #[test]
    fn a_plan_is_that_of_the_shared_example() {
        let root = tmpdir("draft");
        let survey = take_with(&state(), held_by("telegram"), catalog());
        let draft = Draft::of(&survey, Go { ack: Ack::Terminal, holder: Holder::Keep }, making()).unwrap();
        draft.write(&root).unwrap();
        let mut plan = plan::read(&root).unwrap().unwrap();
        assert_eq!(plan, draft.plan);
        plan.adopt.sort_by(|a, b| a.iid.cmp(&b.iid));
        plan.stop.sort_by(|a, b| a.iid.cmp(&b.iid));
        let want = Plan { id: plan.id.clone(), at: plan.at, host_features: Vec::new(), ..example() };
        assert_eq!(plan, want);
        let text = std::fs::read_to_string(root.join("addons/v3/plan.json")).unwrap();
        assert!(
            !["aaaaaaaa", "cccccccc", "eeeeeeee"].iter().any(|token| text.contains(token)),
            "a token of protocol 1 or 2 is in the plan"
        );
        let again = Draft::of(&survey, Go { ack: Ack::Terminal, holder: Holder::Keep }, making()).unwrap();
        assert_ne!(again.plan.id, plan.id);
        std::fs::remove_dir_all(&root).unwrap();
    }

    // The bot of the admin's own stops under the official one's id, which is installed beside it.
    #[test]
    fn the_official_bot_is_installed_where_the_admin_has_chosen_it() {
        let left = [("telegram".to_owned(), state()["shop-bot"].clone())].into();
        let survey = take_with(&left, held_by("telegram"), catalog());
        assert!(matches!(&survey.bot, Bot::Stops { official: Some(_), .. }));
        for (holder, installed) in [(Holder::Official, 1), (Holder::None, 0)] {
            let root = tmpdir("draft-bot");
            let draft = Draft::of(&survey, Go { ack: Ack::Flag, holder }, making()).unwrap();
            assert_eq!((draft.plan.install.len(), draft.plan.stop.len(), draft.plan.adopt.len()), (installed, 1, 0));
            assert!(draft.plan.install.iter().all(|item| item.iid == "telegram" && item.from.is_none()));
            draft.write(&root).unwrap();
            std::fs::remove_dir_all(&root).unwrap();
        }
    }

    // Whatever the state of before holds, the update is not kept from its plan by it.
    #[test]
    fn a_record_out_of_its_form_is_left_out_of_the_plan() {
        let mut odd = state()["shop-bot"].clone();
        for (key, value) in [
            ("source", json!("elsewhere")),
            ("kind", json!("\u{1b}[2J")),
            ("image", json!("Acme/bot:latest")),
            ("digest", json!("sha256:1")),
            ("listen", json!("0.0.0.0:80")),
            ("protocol", json!(9)),
        ] {
            odd[key] = value;
        }
        let left = [("odd".to_owned(), odd), ("../x".to_owned(), state()["crm"].clone()), ("none".to_owned(), json!("?"))].into();
        let survey = take_with(&left, held_by("gone"), catalog());
        assert!(survey.stops.len() == 3 && survey.stops.iter().all(|stop| stop.origin == Origin::Unreadable));
        let root = tmpdir("draft-odd");
        let making = Making { from_release: "unknown", old_subnet: None, ..making() };
        let draft = Draft::of(&survey, Go { ack: Ack::Flag, holder: Holder::Keep }, making).unwrap();
        draft.write(&root).unwrap();
        let nothing = Stop {
            iid: String::new(),
            protocol: 1,
            source: String::new(),
            kind: String::new(),
            version: String::new(),
            image: String::new(),
            digest: String::new(),
            listen: String::new(),
        };
        let want = [Stop { iid: "none".into(), ..nothing.clone() }, Stop { iid: "odd".into(), protocol: 2, ..nothing }];
        assert_eq!(draft.plan.stop, want);
        assert_eq!((draft.plan.from_release.as_str(), &draft.plan.docs, &draft.plan.old_bridge), ("", &None, &None));
        std::fs::remove_dir_all(&root).unwrap();
    }
}
