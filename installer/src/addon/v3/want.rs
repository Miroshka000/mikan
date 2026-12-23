//! What the panel wants this host to run: v3/want.json of its directory (types.want of host.yaml), a
//! snapshot of every installation of protocol 3, and the documents it names, each a file by the
//! sha256 of its bytes. The panel writes them, so they are read by the strict rules
//! (trust::strict) and through panelfs.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result, anyhow, bail};
use serde::Deserialize;
use serde::de::DeserializeOwned;

use super::sound::{NUMBER, one_line};
use super::trust::strict::{Raw, decode};
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{FILE_FORMAT, WANT_FILE, WANT_MAX_BYTES, WantInstall};
use crate::addon::validate::valid_digest;
use crate::panelfs::Dir;
use crate::release::{is_sha256_hex, sha256_hex};

/// The most installations a snapshot may have. An entry of the state takes up to 1.5 KB, and the
/// panel reads no state over STATE_MAX_BYTES.
const INSTALLS_MAX: usize = 512;

/// The file, with every installation as it is written there: one that is not in its form is refused
/// on its own.
#[derive(Deserialize)]
pub struct Want {
    format: u32,
    /// When the panel made the snapshot.
    pub r#gen: u64,
    installs: BTreeMap<String, Raw>,
    /// The installations the admin removed.
    #[serde(default)]
    pub removed: Vec<String>,
}

/// An installation whose entry is not in its form.
#[derive(Debug, PartialEq, Eq)]
pub struct Invalid {
    pub error: String,
    /// The build it names, as far as that much of it reads: for the panel to tell which one was refused.
    pub rev: u64,
    pub digest: String,
    pub manifest_sha256: String,
}

impl Want {
    /// The want.json of the server at root; None when the panel has written none.
    pub fn load(root: &Path) -> Result<Option<Self>> {
        let (dir, name) = WANT_FILE.rsplit_once('/').context("want.json has no directory")?;
        let Some(dir) = Dir::open(root, &format!("{PANEL_DIR}/{dir}"), false)? else { return Ok(None) };
        let Some(text) = dir.read(name, WANT_MAX_BYTES)? else { return Ok(None) };
        let want: Self = decode(&text, text.len())
            .map_err(|fault| anyhow!("{WANT_FILE} of the panel does not read: {}", one_line(&fault.to_string())))?;
        if want.format != FILE_FORMAT {
            bail!("{WANT_FILE} of the panel has format {}, and this mikan reads {FILE_FORMAT}", want.format);
        }
        if !NUMBER.contains(&want.r#gen) {
            bail!("{WANT_FILE} of the panel does not say when it was made: its gen is {}", want.r#gen);
        }
        if want.installs.len() > INSTALLS_MAX {
            bail!("{WANT_FILE} of the panel has {} installations, over the limit of {INSTALLS_MAX}", want.installs.len());
        }
        Ok(Some(want))
    }

    /// Whether it says anything of iid, in its form or not.
    pub fn names(&self, iid: &str) -> bool {
        self.installs.contains_key(iid)
    }

    /// What is wanted of every installation that is not removed, by its id.
    pub fn installs(&self) -> impl Iterator<Item = (&str, Result<WantInstall, Invalid>)> {
        self.installs.iter().map(|(iid, entry)| (iid.as_str(), read(entry)))
    }

    /// What is wanted of iid; None when it is not there.
    pub fn install(&self, iid: &str) -> Result<Option<WantInstall>> {
        let entry = self.installs.get(iid).map(read).transpose();
        entry.map_err(|invalid| anyhow!("{iid} in {WANT_FILE} of the panel is not in its form: {}", invalid.error))
    }
}

fn read(entry: &Raw) -> Result<WantInstall, Invalid> {
    let install = entry.decode::<WantInstall>().map_err(|fault| fault.to_string());
    install.and_then(|install| check(&install).map(|()| install)).map_err(|error| Invalid {
        error: one_line(&error),
        rev: field(entry, "rev", |rev| NUMBER.contains(rev)),
        digest: field(entry, "digest", |digest: &String| valid_digest(digest)),
        manifest_sha256: field(entry, "manifest_sha256", |sha256: &String| is_sha256_hex(sha256)),
    })
}

/// Holds the builds an installation names to their form, as they go into paths and commands.
fn check(install: &WantInstall) -> Result<(), String> {
    if !NUMBER.contains(&install.rev) {
        return Err(format!("its rev is {}", install.rev));
    }
    let back = install.fallback.as_ref().map(|back| (&back.digest, &back.manifest_sha256));
    for (digest, sha256) in [Some((&install.digest, &install.manifest_sha256)), back].into_iter().flatten() {
        if !valid_digest(digest) {
            return Err(format!("{digest:?} is no digest of a build"));
        }
        if !is_sha256_hex(sha256) {
            return Err(format!("{sha256:?} is no sha256 of a manifest"));
        }
    }
    Ok(())
}

/// The value of one key of an entry that is not in its form; its zero value when that is not in its
/// own form either.
fn field<T: DeserializeOwned + Default>(entry: &Raw, key: &str, sound: impl Fn(&T) -> bool) -> T {
    let keys = entry.decode::<BTreeMap<String, Raw>>().unwrap_or_default();
    keys.get(key).and_then(|value| value.decode().ok()).filter(sound).unwrap_or_default()
}

/// The bytes the panel keeps in dir, below PANEL_DIR, under the sha256 of them. A file that is not
/// there, one over limit bytes and other bytes than the hash is of are errors.
pub fn document(root: &Path, dir: &str, sha256: &str, limit: u64) -> Result<Vec<u8>> {
    if !is_sha256_hex(sha256) {
        bail!("{sha256:?} is no sha256");
    }
    let found = Dir::open(root, &format!("{PANEL_DIR}/{dir}"), false)?.map(|dir| dir.read(sha256, limit)).transpose()?.flatten();
    let bytes = found.with_context(|| format!("the panel has put no {dir}/{sha256} there"))?;
    let of_bytes = sha256_hex(&bytes);
    if of_bytes != sha256 {
        bail!("the bytes in {dir}/{sha256} are others, of {of_bytes}");
    }
    Ok(bytes)
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;

    use serde_json::{Value, json};

    use super::*;
    use crate::testdir::{file, tmpdir};

    /// The want.json of the shared example, which the panel's tests write.
    const EXAMPLE: &str = include_str!("../../../../testdata/addons-v3/host/want.json");

    const AT: &str = "data/panel/addons/v3/want.json";

    fn load(name: &str, text: &str) -> Result<Option<Want>> {
        let root = tmpdir(name);
        file(&root, AT, text);
        let want = Want::load(&root);
        fs::remove_dir_all(&root).unwrap();
        want
    }

    fn refusal(name: &str, text: &str) -> String {
        load(name, text).err().unwrap_or_else(|| panic!("{text} is taken")).to_string()
    }

    #[test]
    fn the_example_is_read_whole() {
        let want = load("example", EXAMPLE).unwrap().unwrap();
        let example: Value = serde_json::from_str(EXAMPLE).unwrap();
        assert_eq!((json!(want.r#gen), json!(want.removed)), (example["gen"].clone(), example["removed"].clone()));
        let installs = example["installs"].as_object().unwrap();
        assert_eq!(want.installs.keys().collect::<Vec<_>>(), installs.keys().collect::<Vec<_>>());
        for (iid, entry) in installs {
            assert_eq!(want.install(iid).unwrap().unwrap(), WantInstall::deserialize(entry).unwrap(), "{iid}");
        }
        assert!(want.install("notes").unwrap().is_none());
    }

    #[test]
    fn a_panel_may_have_written_none() {
        let root = tmpdir("none");
        assert!(Want::load(&root).unwrap().is_none(), "no directory of the panel's");
        fs::create_dir_all(root.join(AT).parent().unwrap()).unwrap();
        assert!(Want::load(&root).unwrap().is_none());
        fs::remove_dir_all(&root).unwrap();
    }

    // A file this host does not read as the panel meant it says nothing of any installation.
    #[test]
    fn a_file_out_of_its_form_is_refused_whole() {
        for (text, want) in [
            ("", "does not read"),
            ("{", "does not read"),
            (r#"{"format":1,"gen":5}"#, "installs"),
            (r#"{"format":1,"gen":5,"installs":{},"installs":{}}"#, "the key is repeated"),
            (r#"{"format":1,"gen":5,"installs":{},"extra":1}"#, "extra"),
            (r#"{"format":1,"gen":-5,"installs":{}}"#, "/gen"),
            (r#"{"format":2,"gen":5,"installs":{}}"#, "has format 2, and this mikan reads 1"),
            (r#"{"format":1,"gen":0,"installs":{}}"#, "does not say when it was made: its gen is 0"),
            (r#"{"format":1,"gen":9223372036854775808,"installs":{}}"#, "its gen is 9223372036854775808"),
            (r#"[1,5,{},[]]"#, "want an object"),
        ] {
            let e = refusal("form", text);
            assert!(e.contains("v3/want.json of the panel") && e.contains(want), "{text}: {e}");
        }
        let long = refusal("long", &format!(r#"{{"format":1,"gen":5,"installs":{{}},"{}\u001b[2J":1}}"#, "x".repeat(5000)));
        assert!(long.len() < 400 && !long.contains('\u{1b}'), "{long}");
        let big = refusal("big", &" ".repeat(usize::try_from(WANT_MAX_BYTES).unwrap() + 1));
        assert!(big.contains("larger than 1048576 bytes"), "{big}");
        let of = |count: usize| {
            let installs: serde_json::Map<String, Value> = (0..count).map(|n| (format!("a{n}"), json!({}))).collect();
            json!({"format": 1, "gen": 5, "installs": installs}).to_string()
        };
        assert_eq!(load("most", &of(512)).unwrap().unwrap().installs().count(), 512);
        let many = refusal("many", &of(513));
        assert!(many.ends_with("has 513 installations, over the limit of 512"), "{many}");
    }

    #[test]
    fn a_link_is_not_the_panels_word() {
        let root = tmpdir("link");
        file(&root, "elsewhere.json", EXAMPLE);
        fs::create_dir_all(root.join(AT).parent().unwrap()).unwrap();
        symlink(root.join("elsewhere.json"), root.join(AT)).unwrap();
        assert!(Want::load(&root).err().unwrap().to_string().contains("is a link"));
        fs::remove_dir_all(&root).unwrap();
    }

    // An installation that is not in its form costs the others nothing.
    #[test]
    fn an_installation_out_of_its_form_is_refused_alone() {
        let mut example: Value = serde_json::from_str(EXAMPLE).unwrap();
        example["installs"]["crm"]["region"] = json!("eu");
        example["installs"]["mailer"] = json!(["initech/mailer"]);
        example["installs"]["referrals"]["holder"] = json!("yes");
        let want = load("entry", &example.to_string()).unwrap().unwrap();
        for (iid, fault) in [("crm", "/region"), ("mailer", "want an object"), ("referrals", "/holder")] {
            let e = want.install(iid).unwrap_err().to_string();
            assert!(e.starts_with(&format!("{iid} in v3/want.json of the panel is not in its form: ")) && e.contains(fault), "{e}");
        }
        assert!(want.install("telegram").unwrap().unwrap().holder);
        assert!(!want.install("own-bot").unwrap().unwrap().holder);
    }

    // What was refused the panel tells by the build: whatever of it reads is there.
    #[test]
    fn an_entry_out_of_its_form_names_its_build() {
        let mut example: Value = serde_json::from_str(EXAMPLE).unwrap();
        let build = |iid: &str| {
            let entry = &serde_json::from_str::<Value>(EXAMPLE).unwrap()["installs"][iid];
            let text = |key: &str| entry[key].as_str().unwrap().to_owned();
            (entry["rev"].as_u64().unwrap(), text("digest"), text("manifest_sha256"))
        };
        example["installs"]["crm"]["region"] = json!("eu");
        example["installs"]["mailer"]["digest"] = json!("sha256:../../x");
        example["installs"]["referrals"]["fallback"]["manifest_sha256"] = json!("../want.json");
        example["installs"]["telegram"]["rev"] = json!(0);
        example["installs"]["own-bot"] = json!("local/own-bot");
        let want = load("named", &example.to_string()).unwrap().unwrap();
        let refused: BTreeMap<&str, Invalid> = want.installs().map(|(iid, read)| (iid, read.unwrap_err())).collect();
        let named = |iid: &str| {
            let Invalid { error, rev, digest, manifest_sha256 } = &refused[iid];
            (error.as_str(), (*rev, digest.clone(), manifest_sha256.clone()))
        };
        assert_eq!(named("crm"), ("at \"/region\": unknown field", build("crm")));
        let (rev, _, manifest) = build("mailer");
        assert_eq!(named("mailer"), ("\"sha256:../../x\" is no digest of a build", (rev, String::new(), manifest)));
        assert_eq!(named("referrals"), ("\"../want.json\" is no sha256 of a manifest", build("referrals")));
        let (_, digest, manifest) = build("telegram");
        assert_eq!(named("telegram"), ("its rev is 0", (0, digest, manifest)));
        assert_eq!(named("own-bot"), ("want an object", (0, String::new(), String::new())));
        // what goes into the state is one short line, whatever the entry has in it
        example["installs"]["crm"] = json!({"\u{1b}[2J".repeat(500): 1});
        let want = load("long-entry", &example.to_string()).unwrap().unwrap();
        let error = want.installs().find(|(iid, _)| *iid == "crm").unwrap().1.unwrap_err().error;
        assert!(error.len() <= 300 && !error.contains('\u{1b}'), "{error}");
    }

    const DIR: &str = "v3/manifests";

    /// Puts bytes where the panel keeps the document of sha256.
    fn put(root: &Path, sha256: &str, bytes: &str) {
        file(root, &format!("{PANEL_DIR}/{DIR}/{sha256}"), bytes);
    }

    #[test]
    fn a_document_is_the_bytes_of_its_name() {
        let root = tmpdir("document");
        let sum = sha256_hex(b"{}");
        let read = |sha256: &str| document(&root, DIR, sha256, 4).map_err(|e| format!("{e:#}"));
        assert_eq!(read(&sum), Err(format!("the panel has put no v3/manifests/{sum} there")), "no directory of the panel's");
        put(&root, &sum, "{}");
        assert_eq!(read(&sum), Ok(b"{}".to_vec()));
        let other = "a".repeat(64);
        assert_eq!(read(&other), Err(format!("the panel has put no v3/manifests/{other} there")));
        put(&root, &other, "{}");
        assert_eq!(read(&other), Err(format!("the bytes in v3/manifests/{other} are others, of {sum}")));
        let long = sha256_hex(b"12345");
        put(&root, &long, "12345");
        assert!(read(&long).unwrap_err().ends_with("is larger than 4 bytes"));
        for name in ["", "want.json", "../want.json", &sum.to_uppercase()] {
            assert_eq!(read(name), Err(format!("{name:?} is no sha256")));
        }
        fs::remove_dir_all(&root).unwrap();
    }

    // The directory is the panel's to write to: what is no file of its own is not read, and a FIFO holds
    // nobody up.
    #[test]
    fn a_document_is_a_file() {
        let root = tmpdir("planted");
        let sum = sha256_hex(b"root only");
        let at = root.join(PANEL_DIR).join(DIR).join(&sum);
        put(&root, "x", "");
        file(&root, "secret", "root only");
        symlink(root.join("secret"), &at).unwrap();
        let read = || document(&root, DIR, &sum, 100).unwrap_err().to_string();
        assert!(read().ends_with("is a link"), "{}", read());
        fs::remove_file(&at).unwrap();
        rustix::fs::mknodat(rustix::fs::CWD, &at, rustix::fs::FileType::Fifo, rustix::fs::Mode::from_raw_mode(0o600), 0).unwrap();
        assert!(read().ends_with("is not a regular file"), "{}", read());
        fs::remove_dir_all(&root).unwrap();
    }
}
