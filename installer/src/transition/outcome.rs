//! What the admin is told of the move once the panel of v3 runs: in the terminal, and in one line on the card
//! of the update, which has gone well all the same.

use std::collections::BTreeMap;

use super::status::{Install, Outcome};
use crate::addon::r#gen::{StateInstall, Status};
use crate::text::{head, plain};

/// The most warnings the card has.
const TOLD_MAX: usize = 8;

/// The longest reason from Docker or from the panel, in bytes.
const REASON_MAX: usize = 300;

/// The addons the admin has something to do for, or that are not over yet.
pub fn of_installs(installs: &BTreeMap<String, Install>) -> Vec<String> {
    let told = installs.iter().filter_map(|(iid, install)| match install.outcome {
        Outcome::Moved | Outcome::Stopped => None,
        Outcome::PendingConsent => {
            Some(format!("{iid} has moved to v3 and waits for you to approve it, on its page in the panel: /addons/installed/{iid}"))
        }
        Outcome::Failed => {
            Some(format!("{iid} has not moved to v3 yet ({}); the panel tries it again: /addons/installed/{iid}", install.code))
        }
    });
    told.collect()
}

/// Those of iids that want.json asks to run and that do not.
pub fn not_up<'a>(iids: impl Iterator<Item = &'a str>, installs: &BTreeMap<String, StateInstall>) -> Vec<String> {
    let down = iids.filter_map(|iid| {
        let entry = installs.get(iid);
        if entry.is_some_and(|entry| entry.status == Status::Running) {
            return None;
        }
        let why = entry.and_then(|entry| entry.last.as_ref()).map(|last| reason(&last.error)).filter(|why| !why.is_empty());
        let why = why.map(|why| format!(": {why}")).unwrap_or_default();
        Some(format!("{iid} has moved to v3 and has not started{why}; the panel tries it again"))
    });
    down.collect()
}

/// The panel has made no mark in the time it had; why its mark does not read, if it does not.
pub fn no_mark(why: Option<&anyhow::Error>) -> String {
    let why = why.map(|e| format!(" ({})", reason(&format!("{e:#}")))).unwrap_or_default();
    format!("the panel has not finished the move of the addons to v3{why}: they stay stopped until it has, and then start by themselves")
}

/// The panel has no use for the plan there is.
pub fn needs_plan(code: &str) -> String {
    let why = if code.is_empty() { String::new() } else { format!(" ({code})") };
    format!("the panel asks for another plan of the move of the addons to v3{why}: run mikan update on the server")
}

/// Something of the addons of before could not be taken away.
pub fn left_behind(e: &anyhow::Error) -> String {
    format!(
        "what is left of the addons of before v3 could not be taken away ({}): run mikan addon apply once Docker answers",
        reason(&format!("{e:#}"))
    )
}

/// This host's part of the move, or a start in it, has failed.
pub fn undone(e: &anyhow::Error) -> String {
    format!("the addons have not all started: {}. mikan addon apply tries it again", reason(&format!("{e:#}")))
}

/// The warnings in the one line the card of the panel has for them.
pub fn one_line(warnings: &[String]) -> String {
    let mut told: Vec<String> = warnings.iter().take(TOLD_MAX).map(|warning| plain(warning)).collect();
    if warnings.len() > TOLD_MAX {
        told.push(format!("and {} more", warnings.len() - TOLD_MAX));
    }
    told.join("; ")
}

fn reason(why: &str) -> String {
    head(&plain(why), REASON_MAX).to_owned()
}

#[cfg(test)]
mod tests {
    use anyhow::anyhow;

    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::testdir::{file, tmpdir};

    #[test]
    fn only_what_is_open_is_told() {
        let root = tmpdir("outcomes");
        file(&root, &format!("{PANEL_DIR}/v3/status.json"), include_str!("../../../testdata/addons-v3/migrate/transition/status.json"));
        let told = of_installs(&super::super::status::read(&root).unwrap().unwrap().installs);
        assert_eq!(told.len(), 2, "{told:?}");
        assert!(told[0].starts_with("cryptobot has not moved") && told[0].contains("(secret_not_declared)"), "{told:?}");
        assert!(told[1].starts_with("telegram has moved") && told[1].ends_with("/addons/installed/telegram"), "{told:?}");
        std::fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn the_card_has_one_line_of_a_few() {
        let e = anyhow!("line one\nline \u{1b}[2J two {}", "x".repeat(5000));
        for warning in [left_behind(&e), undone(&e), no_mark(Some(&e))] {
            assert!(warning.len() < 600 && !warning.contains(['\n', '\u{1b}']), "{warning}");
        }
        assert!(left_behind(&e).contains("run mikan addon apply"), "an update that finds nothing newer does not come so far");
        assert_eq!(one_line(&[]), "");
        assert_eq!(one_line(&["a\nb".into(), "c".into()]), "a b; c");
        let many: Vec<String> = (0..11).map(|n| n.to_string()).collect();
        assert_eq!(one_line(&many), "0; 1; 2; 3; 4; 5; 6; 7; and 3 more");
    }
}
