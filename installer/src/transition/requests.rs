//! What a panel from before v3 asks of its addons while the server waits for the move: none of it is done,
//! and the panel is told so, or its page would wait for an answer for ever.

use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use anyhow::{Context, Result, anyhow};
use serde_json::{Map, Value, json};

use super::stage::ADDONS_WAIT;
use crate::addon::{LastRequest, ROOT_STATE, Request, take_all, write_state};

/// Takes every request out of the queue of the panel at root, each with the answer that it failed and why.
/// The caller holds the shared lock.
pub fn refuse_all(root: &Path, say: &mut dyn FnMut(&str)) -> Result<()> {
    take_all(root, say, &mut |req: &Request, say: &mut dyn FnMut(&str)| -> Result<()> {
        say(&format!("The panel asked to {:?} {}: not done", req.action, req.id));
        patch(root, &LastRequest::of(req, &Err(anyhow!(ADDONS_WAIT))))
    })
}

/// Writes request into the state at root, in both copies, and leaves every other key as it is, those this
/// mikan does not know among them: until the move the state is that of the mikan from before v3.
fn patch(root: &Path, request: &LastRequest) -> Result<()> {
    let mut state: Map<String, Value> = match fs::read(root.join(ROOT_STATE)) {
        Ok(text) => serde_json::from_slice(&text).with_context(|| format!("{ROOT_STATE} is malformed"))?,
        Err(e) if e.kind() == ErrorKind::NotFound => Map::from_iter([("adapters".to_owned(), json!({}))]),
        Err(e) => return Err(e).with_context(|| format!("read {ROOT_STATE}")),
    };
    state.insert("request".to_owned(), serde_json::to_value(request)?);
    write_state(root, &serde_json::to_string_pretty(&state)?)
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::testdir::{file, tmpdir};

    const BEFORE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json");

    /// Both copies of the state, which are one text.
    fn state(root: &Path) -> Value {
        let text = fs::read_to_string(root.join(ROOT_STATE)).unwrap();
        assert_eq!(fs::read_to_string(root.join(PANEL_DIR).join("state.json")).unwrap(), text);
        serde_json::from_str(&text).unwrap()
    }

    fn queued(root: &Path, name: &str, id: &str) {
        file(root, &format!("{PANEL_DIR}/requests/{name}"), &format!(r#"{{"action":"install","id":"{id}","at":"x"}}"#));
    }

    fn refuse(root: &Path) -> (Result<()>, Vec<String>) {
        let mut said = Vec::new();
        let done = refuse_all(root, &mut |line| said.push(line.to_owned()));
        (done, said)
    }

    // An entry sound() would drop and keys of nobody's stay: the panel from before v3 runs on.
    #[test]
    fn a_refused_request_changes_its_key_alone() {
        let root = tmpdir("refused");
        let mut before: Value = serde_json::from_str(BEFORE).unwrap();
        before["adapters"]["odd one"] = json!({"status": "running", "since": 18_446_744_073_709_551_615_u64});
        before["from_tomorrow"] = json!({"a": [1, 2.5, null]});
        for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
            file(&root, &path, &before.to_string());
        }
        queued(&root, "0000000001-yookassa.json", "yookassa");
        queued(&root, "0000000002-crm.json", "crm");
        let (done, said) = refuse(&root);
        done.unwrap();
        assert!(said.len() == 2 && said[0].contains("yookassa"), "{said:?}");
        let mut after = state(&root);
        let request = after["request"].take();
        assert_eq!((&request["id"], &request["action"], &request["state"]), (&json!("crm"), &json!("install"), &json!("failed")));
        assert_eq!(request["error"], ADDONS_WAIT);
        before["request"] = Value::Null;
        assert_eq!(after, before);
        assert_eq!(fs::read_dir(root.join(PANEL_DIR).join("requests")).unwrap().count(), 0, "a request is taken once");
        fs::remove_dir_all(&root).unwrap();
    }

    // The panel may put anything there: it goes, nothing is read through a link, and the requests beside it
    // have their answer. A server that never had an addon has no state yet.
    #[test]
    fn what_is_no_request_goes_as_well() {
        let root = tmpdir("junk");
        assert!(refuse(&root).0.is_ok(), "no directory of the panel's");
        file(&root, "secret", "root only");
        queued(&root, "0000000002-crm.json", "crm");
        file(&root, &format!("{PANEL_DIR}/requests/junk"), "x");
        let queue = root.join(PANEL_DIR).join("requests");
        symlink(root.join("secret"), queue.join("0000000001-link.json")).unwrap();
        let (done, said) = refuse(&root);
        assert!(done.unwrap_err().to_string().ends_with("is a link"), "{said:?}");
        assert_eq!((fs::read_dir(&queue).unwrap().count(), state(&root)["request"]["id"].as_str()), (0, Some("crm")));
        assert_eq!(state(&root)["adapters"], json!({}));

        fs::remove_dir(&queue).unwrap();
        symlink(&root, &queue).unwrap();
        refuse(&root).0.unwrap();
        assert!(fs::symlink_metadata(&queue).is_err() && root.join("secret").exists());
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_state_that_does_not_read_is_not_written_over() {
        let root = tmpdir("malformed");
        file(&root, ROOT_STATE, "{");
        queued(&root, "0000000001-crm.json", "crm");
        assert!(refuse(&root).0.unwrap_err().to_string().contains("is malformed"));
        assert_eq!(fs::read_to_string(root.join(ROOT_STATE)).unwrap(), "{");
        fs::remove_dir_all(&root).unwrap();
    }
}
