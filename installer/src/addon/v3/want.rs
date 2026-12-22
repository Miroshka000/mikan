//! What the panel wants this host to run: v3/want.json of its directory (types.want of host.yaml), a
//! snapshot of every installation of protocol 3. The panel writes it, so it is read by the strict
//! rules (trust::strict).

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result, anyhow, bail};
use serde::Deserialize;

use super::sound::one_line;
use super::trust::strict::{Raw, decode};
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{FILE_FORMAT, WANT_FILE, WANT_MAX_BYTES, WantInstall};
use crate::panelfs::Dir;

/// The file, with every installation as it is written there: one that is not in its form is refused
/// on its own.
#[derive(Deserialize)]
pub struct Want {
    format: u32,
    /// When the panel made the snapshot.
    #[cfg_attr(not(test), expect(dead_code, reason = "the snapshot is applied by a later part of step 6 (§19)"))]
    pub r#gen: u64,
    installs: BTreeMap<String, Raw>,
    /// The installations the admin removed.
    #[cfg_attr(not(test), expect(dead_code, reason = "the snapshot is applied by a later part of step 6 (§19)"))]
    #[serde(default)]
    pub removed: Vec<String>,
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
        Ok(Some(want))
    }

    /// What is wanted of iid; None when it is not there.
    pub fn install(&self, iid: &str) -> Result<Option<WantInstall>> {
        let entry = self.installs.get(iid).map(Raw::decode).transpose();
        entry.map_err(|fault| anyhow!("{iid} in {WANT_FILE} of the panel is not in its form: {}", one_line(&fault.to_string())))
    }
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
            (r#"[1,5,{},[]]"#, "want an object"),
        ] {
            let e = refusal("form", text);
            assert!(e.contains("v3/want.json of the panel") && e.contains(want), "{text}: {e}");
        }
        let long = refusal("long", &format!(r#"{{"format":1,"gen":5,"installs":{{}},"{}\u001b[2J":1}}"#, "x".repeat(5000)));
        assert!(long.len() < 400 && !long.contains('\u{1b}'), "{long}");
        let big = refusal("big", &" ".repeat(usize::try_from(WANT_MAX_BYTES).unwrap() + 1));
        assert!(big.contains("larger than 1048576 bytes"), "{big}");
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
}
