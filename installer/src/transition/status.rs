//! The panel's mark of the move, status.json in its directory: the twin of status.go of v3migrate. This host
//! waits for it before it takes the containers of protocols 1 and 2 away. The panel writes it, so it says
//! what the panel did and nothing else: what the admin confirmed is in this host's own plan.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

use super::form;
use crate::addon::{PANEL_DIR, valid_id};
use crate::panelfs::Dir;

const FILE: &str = "status.json";
const MAX_BYTES: u64 = 64 << 10;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum State {
    /// The panel waits for a plan: it has traces of protocols 1 and 2 and no plan, or the one there was is of
    /// no use.
    NeedPlan,
    /// want.json has every addon that went over.
    Done,
}

/// What became of an addon.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Outcome {
    Moved,
    /// It went over and does not run before the admin approves it.
    PendingConsent,
    Stopped,
    /// The next try of the panel, or the next plan, may bring it over.
    Failed,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Status {
    format: u32,
    pub state: State,
    /// The plan that was carried out. With NeedPlan it is the one of no use, empty when there was none or it
    /// did not read.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub plan_id: String,
    /// When the mark was made, in unix milliseconds.
    pub at: i64,
    /// The gen of the first want.json with all that went over; 0 before the move is done.
    #[serde(default, skip_serializing_if = "is_zero")]
    pub want_gen: i64,
    /// Why the plan is of no use.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub code: String,
    /// The addons of the plan and those only the database of the panel knew, by iid.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub installs: BTreeMap<String, Install>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Install {
    pub outcome: Outcome,
    /// Why it failed.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub code: String,
}

#[expect(clippy::trivially_copy_pass_by_ref, reason = "serde hands a reference")]
fn is_zero(n: &i64) -> bool {
    *n == 0
}

/// The mark as it is there now; None when the panel has made none.
pub fn read(root: &Path) -> Result<Option<Status>> {
    let Some(dir) = Dir::open(root, &format!("{PANEL_DIR}/v3"), false)? else { return Ok(None) };
    let Some(text) = dir.read(FILE, MAX_BYTES)? else { return Ok(None) };
    parse(&text).with_context(|| format!("v3/{FILE} of the panel")).map(Some)
}

pub(super) fn parse(text: &[u8]) -> Result<Status> {
    let status: Status = form::read(text, MAX_BYTES)?;
    status.check()?;
    Ok(status)
}

impl Status {
    fn check(&self) -> Result<()> {
        let done = self.state == State::Done;
        form::hold(self.format == form::FORMAT, "/format", "1")?;
        form::hold(form::is_plan_id(&self.plan_id) || !done && self.plan_id.is_empty(), "/plan_id", "the id of a plan")?;
        form::hold(self.at > 0, "/at", "a time in unix milliseconds")?;
        form::hold(if done { self.want_gen > 0 } else { self.want_gen == 0 }, "/want_gen", "the gen of a want.json, with done alone")?;
        form::hold(self.code.is_empty() || !done && form::is_code(&self.code), "/code", "a code, with need_plan alone")?;
        form::hold(done || self.installs.is_empty(), "/installs", "none before the move is done")?;
        self.installs.iter().try_for_each(|(iid, install)| install.check(iid))
    }
}

impl Install {
    fn check(&self, iid: &str) -> Result<()> {
        form::hold(valid_id(iid), &format!("/installs/{iid}"), "the id of an addon")?;
        let code = if self.outcome == Outcome::Failed { form::is_code(&self.code) } else { self.code.is_empty() };
        form::hold(code, &format!("/installs/{iid}/code"), "a code, with failed alone")
    }
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::testdir::{file, tmpdir};

    const EXAMPLE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/status.json");

    // The directory is the panel's to write to: a link does not lead root elsewhere, and a FIFO holds nobody
    // up.
    #[test]
    fn a_mark_is_a_file_of_the_panels() {
        let root = tmpdir("mark");
        assert!(read(&root).unwrap().is_none(), "no directory of the panel's");
        file(&root, "elsewhere.json", EXAMPLE);
        let at = root.join(PANEL_DIR).join("v3").join(FILE);
        file(&root, &format!("{PANEL_DIR}/v3/x"), "");
        assert!(read(&root).unwrap().is_none());
        symlink(root.join("elsewhere.json"), &at).unwrap();
        let refusal = || format!("{:#}", read(&root).unwrap_err());
        assert!(refusal().ends_with("is a link"), "{}", refusal());
        fs::remove_file(&at).unwrap();
        rustix::fs::mknodat(rustix::fs::CWD, &at, rustix::fs::FileType::Fifo, rustix::fs::Mode::from_raw_mode(0o600), 0).unwrap();
        assert!(refusal().ends_with("is not a regular file"), "{}", refusal());
        fs::remove_file(&at).unwrap();
        fs::write(&at, EXAMPLE).unwrap();
        let mark = read(&root).unwrap().unwrap();
        assert_eq!((mark.state, mark.installs["cryptobot"].code.as_str()), (State::Done, "secret_not_declared"));
        // what goes to root's terminal is one short line, whatever the panel has written
        fs::write(&at, format!("{{\"{}\\u001b[2J\":1}}", "x".repeat(5000))).unwrap();
        assert!(refusal().len() < 400 && !refusal().contains('\u{1b}'), "{}", refusal());
        fs::remove_dir_all(&root).unwrap();
    }
}
