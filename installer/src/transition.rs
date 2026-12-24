//! The move from addons of protocols 1 and 2 to addons v3 (spec §16.4 to §16.8), in the update that
//! crosses release::FIRST_V3. All of it is of one use: this directory goes in the first release no server
//! from before v3 updates to (.github/upgrade-from), and internal/panel/addons/v3migrate, the panel's
//! side, goes with it.
//!
//! The host decides before anything has changed what becomes of each addon and has the admin confirm it.
//! The panel of v3 carries that out in its database, says so, and only then does the host take the old
//! containers away and start the new ones. The two talk through files, written by hand on both sides and
//! held together by the examples and the cases of testdata/addons-v3/migrate/transition:
//!
//!   plan      what becomes of each addon, with the documents that prove it. The host writes it twice, and
//!             believes only the copy the panel cannot touch
//!   status    the panel's mark that it is done, or that it needs a plan
//!   official  the addons that go over by themselves
//!   stage     how far the move has come on this server, and what is refused before it
//!   facts     what only the database of the panel from before v3 knows of its addons
//!   survey    what the move would do with each addon and with the bot
//!   text      the survey as the admin reads it
//!   confirm   who confirms that addons stop, and what they are asked
//!   images    all that can fail and leave the server as it is: what addons v3 need of it, the images of
//!             the addons and what they say is in them, and the plan
//!   room      whether the disks have the room for it
//!   draft     the plan as the survey and the word of the admin make it
//!   legacy    what there is of protocols 1 and 2 on the server: the entries, the containers, their network
//!   adopt     the host's part once the panel has made its mark: the old addons go, those of v3 start
//!   outcome   what the admin is told of it
//!   requests  the queue of the panel from before v3, whose requests are refused as well
//!   processes the commands of the mikan from before that still run when the panel stops
//!   before    what the server goes back to where a try is cut short
//!   prepare   addons v3 switched on and the plan given to the panel, while that is stopped
//!   ports     the ports addons v3 get, the same in every try
//!   form      the rules both files are held to
#![cfg_attr(not(test), expect(dead_code, reason = "the update calls the parts of the move one by one (§19, step 11)"))]

pub mod adopt;
pub mod before;
pub mod confirm;
pub mod draft;
pub mod facts;
mod form;
pub mod images;
mod legacy;
pub mod official;
pub mod outcome;
pub mod plan;
mod ports;
pub mod prepare;
pub mod processes;
pub mod requests;
mod room;
pub mod stage;
pub mod status;
pub mod survey;
pub mod text;

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use serde::Deserialize;
    use serde_json::Value;

    use super::{plan, status};

    /// testdata/addons-v3/migrate/transition/cases.json, which the panel's tests run too.
    #[derive(Deserialize)]
    struct Table {
        empty: Value,
        taken: Vec<Case>,
        refused: Vec<Case>,
    }

    #[derive(Deserialize)]
    struct Case {
        name: String,
        file: String,
        #[serde(default)]
        at: String,
        #[serde(default)]
        edits: Vec<(String, String)>,
        #[serde(default)]
        size: usize,
    }

    const EXAMPLES: [(&str, &str); 3] = [
        ("plan.json", include_str!("../../testdata/addons-v3/migrate/transition/plan.json")),
        ("status.json", include_str!("../../testdata/addons-v3/migrate/transition/status.json")),
        ("need-plan.json", include_str!("../../testdata/addons-v3/migrate/transition/need-plan.json")),
    ];

    /// What the panel would read of a document, as JSON again: of the plan it reads the copy without a
    /// phase alone.
    fn read(file: &str, text: &str) -> Result<Value, String> {
        if file != "plan.json" {
            return status::parse(text.as_bytes()).map(|status| serde_json::to_value(status).unwrap()).map_err(|e| format!("{e:#}"));
        }
        let plan = plan::parse(text.as_bytes()).map_err(|e| format!("{e:#}"))?;
        if plan.phase.is_some() {
            return Err(r#"at "/phase": not in the panel's copy"#.into());
        }
        Ok(serde_json::to_value(plan).unwrap())
    }

    impl Case {
        fn read(&self) -> Result<Value, String> {
            let mut text = BTreeMap::from(EXAMPLES)[self.file.as_str()].to_owned();
            for (from, to) in &self.edits {
                assert_eq!(text.matches(from).count(), 1, "{}: {from}", self.name);
                text = text.replacen(from, to, 1);
            }
            text.push_str(&" ".repeat(self.size.saturating_sub(text.len())));
            read(&self.file, &text)
        }
    }

    // Every field of the examples has its place in the types, and nothing else is written.
    #[test]
    fn the_examples_are_read_whole() {
        for (file, text) in EXAMPLES {
            assert_eq!(read(file, text).unwrap(), serde_json::from_str::<Value>(text).unwrap(), "{file}");
        }
    }

    #[test]
    fn the_panel_and_the_host_take_and_refuse_the_same() {
        let table: Table = serde_json::from_str(include_str!("../../testdata/addons-v3/migrate/transition/cases.json")).unwrap();
        assert!(!table.taken.is_empty() && !table.refused.is_empty());
        read("plan.json", &table.empty.to_string()).unwrap();
        for case in &table.taken {
            case.read().unwrap_or_else(|e| panic!("{}: {}: {e}", case.file, case.name));
        }
        for case in &table.refused {
            let e = case.read().err().unwrap_or_else(|| panic!("{}: {} is taken", case.file, case.name));
            assert!(case.at.is_empty() || e.contains(&format!("at {:?}", case.at)), "{}: {}: {e}", case.file, case.name);
        }
    }
}
