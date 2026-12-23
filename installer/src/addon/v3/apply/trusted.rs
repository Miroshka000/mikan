//! The chain of trust of what an apply starts (§2.4). The documents are the panel's to bring (docs of
//! want.json) and this host's to check: by the keys of its build, by what it has seen before and by the
//! clock of the server.
//!
//! A build that has run here (Runner::ran) already passed the chain then. It is started again whatever the
//! panel can bring of its documents and however old they are, as long as none in force speaks against it
//! (§2.7).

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
        let ran = self.runner.ran(iid, build.digest, build.manifest_sha256).is_some();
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
            // The address comes last: a long one takes up what the state has room for.
            let what = format_args!(
                "the source has another key than the one in /opt/mikan/{}; if its owner has changed it, take its line out there: {url}",
                pins::FILE
            );
            return Err(Failure::new(SOURCE_KEY_CHANGED, what));
        }
        Pinned::Full => return Err(unchecked(format!("there is no room for the key of one more source in {}", pins::FILE))),
    }
    let key = Key::parse(key).map_err(|e| unchecked(format!("the key of its source: {e:#}")))?;
    Ok(Origin { place: format!("source {url}"), key, seq_floor: 0, publisher: None })
}

#[cfg(test)]
mod tests {
    use std::fs;

    use serde_json::{Value, json};

    use crate::addon::PANEL_DIR;
    use crate::addon::r#gen::{Outcome, SourceKind};
    use crate::addon::v3::runner::stand::{Stand, stop};
    use crate::addon::v3::trust::chain::tests::{Case, Vectors};
    use crate::testdir::file;

    const URL: &str = "https://addons.example/index.v3.json";

    /// A server by the keys of the fixtures, on the day they are of.
    fn stand(name: &str, v: &Vectors) -> Stand {
        let mut stand = Stand::new(&format!("trust-{name}"));
        stand.origins = v.origins(&v.cases[0]);
        stand
    }

    /// What want.json asks of an installation of the version of a case, with its files where the panel puts
    /// them. The build shakes hands.
    fn wanted(stand: &Stand, v: &Vectors, case: &Case) -> Value {
        let put = |dir: &str, sha256: &str| file(&stand.root, &format!("{PANEL_DIR}/v3/{dir}/{sha256}"), v.text(sha256));
        put("manifests", &case.manifest);
        case.docs.iter().for_each(|doc| put("docs", &doc.sha256));
        let manifest: Value = serde_json::from_str(v.text(&case.manifest)).unwrap();
        let docs: Vec<Value> = case.docs.iter().map(|doc| json!({"doc": doc.doc, "sha256": doc.sha256, "sig": doc.sig})).collect();
        let mut wanted = json!({"ref": case.r#ref, "version": case.version, "tier": "community", "source_kind": case.kind,
            "digest": manifest["runtime"]["digest"], "manifest_sha256": case.manifest, "rev": 1, "holder": false, "run": true, "docs": docs});
        if case.kind == SourceKind::Source {
            wanted["source"] = json!({"url": URL, "key": v.key("source")});
        }
        stand.answers(&wanted);
        wanted
    }

    /// Applies one installation, another rev than any before, and gives the code of how it went.
    #[track_caller]
    fn code(stand: &Stand, wanted: &Value, rev: u64) -> String {
        let mut wanted = wanted.clone();
        wanted["rev"] = json!(rev);
        stand.want(&[("crm", &wanted)]);
        stand.applied();
        let last = stand.last("crm");
        assert_eq!((last.rev, last.state == Outcome::Refused), (rev, !last.code.is_empty()), "{last:?}");
        last.code
    }

    fn kept(stand: &Stand, name: &str) -> Value {
        fs::read(stand.root.join("addons/v3").join(name)).map_or(Value::Null, |text| serde_json::from_slice(&text).unwrap())
    }

    #[test]
    fn a_build_of_every_origin_is_started_by_its_chain() {
        let v = Vectors::read();
        let stand = stand("good", &v);
        let of = |name: &str| wanted(&stand, &v, v.case(name));
        let (telegram, notes) = (of("the catalog's own"), of("the registry's, by the catalog"));
        let tools = of("a source's, by the catalog and the registry");
        stand.want(&[("telegram", &telegram), ("notes", &notes), ("tools", &tools)]);
        stand.applied();
        assert_eq!(stand.docker.containers(), ["notes 1 up", "telegram 1 up", "tools 1 up"]);
        let seen = kept(&stand, "seen.json");
        assert_eq!(seen.as_object().unwrap().keys().collect::<Vec<_>>(), ["catalog", "registry", &format!("source {URL}"), "timestamp"]);
        assert_eq!(kept(&stand, "sources.json"), json!({URL: v.key("source")}));
    }

    // The code of errors.yaml where the panel has one, and the host's own where a document does not hold.
    #[test]
    fn a_build_whose_chain_does_not_hold_is_refused() {
        let v = Vectors::read();
        let cases = [
            ("registry: signed by another key", "chain_unchecked"),
            ("registry: none", "chain_unchecked"),
            ("doc: other bytes than the root names", "chain_unchecked"),
            ("registry: ended", "catalog_stale"),
            ("doc: the version is not listed", "addon_revoked"),
            ("revoked: the ref, by the catalog", "addon_revoked"),
            ("revoked: the key", "publisher_revoked"),
            ("revoked: below the safe one", "version_unsafe"),
            ("manifest: signed by another publisher", "publisher_mismatch"),
            ("manifest: a signature of another file", "manifest_signature"),
        ];
        for (i, (name, want)) in cases.into_iter().enumerate() {
            let stand = stand(&format!("bad-{i}"), &v);
            assert_eq!(code(&stand, &wanted(&stand, &v, v.case(name)), 1), want, "{name}");
            assert_eq!(stand.docker.calls(), [""; 0], "{name}");
        }
        let stand = stand("bad-docs", &v);
        // files that are not there or are others than want.json says, and more of them than any chain has
        let mut wanted = wanted(&stand, &v, v.case("a publisher of one key"));
        let doc = wanted["docs"][0].clone();
        wanted["docs"] = json!(vec![doc.clone(); 33]);
        assert_eq!(code(&stand, &wanted, 1), "chain_unchecked");
        wanted["docs"] = json!([doc]);
        file(&stand.root, &format!("{PANEL_DIR}/v3/docs/{}", wanted["docs"][0]["sha256"].as_str().unwrap()), "{}");
        assert_eq!(code(&stand, &wanted, 2), "chain_unchecked");
        assert!(stand.last("crm").error.contains("are others"), "{}", stand.last("crm").error);
    }

    // What was seen outlives the command, so an older document is no more taken than another of its seq.
    #[test]
    fn a_root_does_not_come_back() {
        let v = Vectors::read();
        let stand = stand("seen", &v);
        assert_eq!(code(&stand, &wanted(&stand, &v, v.case("a publisher of one key")), 1), "");
        let other = wanted(&stand, &v, v.case("manifest: of another version"));
        assert_eq!(code(&stand, &other, 3), "chain_unchecked");
        assert!(stand.last("crm").error.contains("seq 1077 came before with other bytes"), "{}", stand.last("crm").error);
    }

    #[test]
    fn a_source_keeps_the_key_it_came_with() {
        let v = Vectors::read();
        let stand = stand("pins", &v);
        let tools = wanted(&stand, &v, v.case("a source's"));
        let other_key = |mut wanted: Value| {
            wanted["source"]["key"] = json!(v.key("registry"));
            wanted
        };
        // by the first key alone, which has to be the one the index is signed with
        assert_eq!(code(&stand, &other_key(tools.clone()), 1), "chain_unchecked");
        assert_eq!((kept(&stand, "sources.json"), kept(&stand, "seen.json")), (Value::Null, Value::Null));
        let mut nameless = tools.clone();
        nameless.as_object_mut().unwrap().remove("source");
        assert_eq!(code(&stand, &nameless, 2), "chain_unchecked");
        assert_eq!(code(&stand, &tools, 3), "");
        let next = other_key(wanted(&stand, &v, v.case("a source's in the namespace of the registry")));
        assert_eq!(code(&stand, &next, 4), "source_key_changed");
        assert!(stand.last("crm").error.contains("/opt/mikan/addons/v3/sources.json"), "{}", stand.last("crm").error);
    }

    // What is installed runs on (§2.4): it is started again whatever has become of the documents, but for a
    // revocation in force.
    #[test]
    fn a_build_that_has_run_here_starts_again_unless_it_is_revoked() {
        let v = Vectors::read();
        let stand = stand("again", &v);
        let mut notes = wanted(&stand, &v, v.case("a publisher of one key"));
        assert_eq!(code(&stand, &notes, 1), "");
        let again = |notes: &Value, rev: u64| {
            stand.docker.clear();
            code(&stand, notes, rev)
        };
        stand.time.day.set(stand.time.day.get() + 365 * 24 * 60 * 60);
        assert_eq!(again(&notes, 2), "", "the registry is long out of date");
        stand.time.day.set(stand.time.day.get() - 365 * 24 * 60 * 60);
        notes["docs"] = json!([]);
        assert_eq!(again(&notes, 3), "", "no documents");
        let revoked = wanted(&stand, &v, v.case("revoked: the key, by the catalog"));
        assert_eq!(again(&revoked, 4), "publisher_revoked");
        assert_eq!(stand.docker.containers(), [""; 0]);
    }

    // want.json names the build to go back to by its hashes alone: one that has not run here is held to the
    // chain as well, and is no way back without it.
    #[test]
    fn the_build_to_go_back_to_is_checked_too() {
        let v = Vectors::read();
        let stand = stand("back", &v);
        let mut last = wanted(&stand, &v, v.case("signed by the last of three keys"));
        let fallback = |of: &Value| json!({"digest": of["digest"], "manifest_sha256": of["manifest_sha256"]});
        last["fallback"] = fallback(&stand.wanted("a", 1));
        assert_eq!(code(&stand, &last, 1), "", "the update itself is sound");
        let said = stand.said();
        assert!(
            said.iter().any(|line| line.starts_with("crm has no build to go back to: the doc of acme/referrals no longer lists")),
            "{said:?}"
        );
        stand.want(&[]);
        stand.applied();
        let mut before = wanted(&stand, &v, v.case("signed by the first of three keys"));
        before["fallback"] = fallback(&wanted(&stand, &v, v.case("signed by the second of three keys")));
        stand.said();
        assert_eq!(code(&stand, &before, 2), "");
        assert!(!stand.said().iter().any(|line| line.contains("no build to go back to")));
    }

    // An update that is cut short leaves the state with the new build. The one before has run here all the
    // same: it is the way back still, with what it had, and may be asked for again.
    #[test]
    fn an_update_that_was_cut_short_keeps_the_way_back() {
        let v = Vectors::read();
        let stand = stand("cut-short", &v);
        let mut before = stand.wanted("a", 1);
        stand.answers(&before);
        assert_eq!(code(&stand, &before, 1), "");
        let mut update = wanted(&stand, &v, v.case("signed by the last of three keys"));
        update["fallback"] = json!({"digest": before["digest"], "manifest_sha256": before["manifest_sha256"]});
        update["holder"] = json!(true);
        let cut_short = |update: &Value, epoch: u64, id: &'static str| {
            let (root, lock, mut kernel) = (stand.root.clone(), stand.lock(), stand.kernel.clone());
            let r#gen = stand.want(&[("crm", update)]);
            stand.docker.during_up(&format!("crm {epoch}"), move || stop(&root, &lock, &mut kernel, "crm", id, r#gen + 1));
            stand.applied();
            assert!(stand.is("crm").starts_with(&format!("stopped {epoch} ")), "{}", stand.is("crm"));
        };
        update["rev"] = json!(2);
        cut_short(&update, 2, "r1");
        update["lift"] = json!("r1");
        for epoch in [3, 4] {
            stand.docker.fail(&format!("up crm {epoch}"), 1, "docker compose up: exec format error");
        }
        stand.want(&[("crm", &update)]);
        stand.applied();
        assert_eq!((stand.is("crm"), stand.last("crm").code), ("running 5 a".into(), "start_failed".into()), "{:?}", stand.said());
        assert_eq!(stand.entry("crm").unwrap().bot_token_sha256, "", "the bot is the update's");
        assert_eq!(kept(&stand, "before.json"), json!({}), "it is the one that runs again");

        update["rev"] = json!(3);
        cut_short(&update, 6, "r2");
        before["source_kind"] = update["source_kind"].clone();
        before["lift"] = json!("r2");
        assert_eq!(code(&stand, &before, 4), "", "without a document");
        assert_eq!(stand.is("crm"), "running 7 a");

        // what is removed has run here no more
        before["lift"] = json!("");
        update["rev"] = json!(5);
        update["lift"] = json!("");
        cut_short(&update, 8, "r3");
        assert_ne!(kept(&stand, "before.json"), json!({}));
        stand.want_with(&[], &["crm"]);
        stand.applied();
        assert_eq!(kept(&stand, "before.json"), json!({}));
        assert_eq!(code(&stand, &before, 6), "chain_unchecked");
    }
}
