//! How far the move to addons v3 has come on this server. It is worked out each time and kept nowhere: the
//! data of a server may be those of another moment, once a backup is restored.
//!
//! Between a refused update and the move the server waits, for as long as its admin likes: this command is
//! of v3, and the panel, its addons, compose.yaml and the units are those of the release before it, which
//! this command cannot write. So whatever would write them, or the settings or the state of the addons, is
//! refused (refuse), and all else goes on.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Result, anyhow, bail};
use serde_json::Value;

use super::plan::{self, Phase};
use super::status::{self, State};
use super::{before, legacy};
use crate::config::{Config, Kind};
use crate::release::{install_command, is_v3, valid_version};

/// Why nothing changes the addons of protocols 1 and 2 before the move. The panel shows it as well.
pub const ADDONS_WAIT: &str = "addons v1 and v2 do not change until the move to v3: run mikan update on the server";

/// The version of a build that is no release's: neither it nor its server takes part in the move.
const UNRELEASED: &str = "dev";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Stage {
    /// The move is not of this server: a node, or a command or a panel that is no release of v3's time.
    Plain,
    /// The panel is from before v3, and this command is not.
    Waiting,
    /// The panel is of v3, and the move is not over.
    Moving,
    Done,
}

/// What of the move there is still to do on a server whose panel is of v3.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct Facts {
    /// The state has an addon of protocol 1 or 2 that has not been stopped.
    pub left: bool,
    /// A try was cut short after it began to change the server.
    pub changing: bool,
    /// The panel asks for a plan.
    pub asked: bool,
}

impl Facts {
    fn read(root: &Path) -> Result<Self> {
        Ok(Self {
            left: any_left(root)?,
            changing: plan::read(root)?.is_some_and(|plan| plan.phase == Some(Phase::Changing)),
            // The panel's to write: one that does not read asks for nothing, and whoever waits for it says why.
            asked: status::read(root).is_ok_and(|mark| mark.is_some_and(|mark| mark.state == State::NeedPlan)),
        })
    }
}

/// The stage of the server of config, whose files are below root.
pub fn here(root: &Path, config: &Config) -> Result<Stage> {
    match by_versions(crate::version(), config) {
        Stage::Done => Ok(of(crate::version(), panel_of(config), false, Facts::read(root)?)),
        early => Ok(early),
    }
}

/// The stage as far as the versions tell it: Done where only the facts could tell Moving.
fn by_versions(command: &str, config: &Config) -> Stage {
    of(command, panel_of(config), config.kind() == Kind::Node, Facts::default())
}

/// The stage of a server by the versions of its mikan command and of its panel. facts count only where the
/// panel is of v3.
pub fn of(command: &str, panel: &str, node: bool, facts: Facts) -> Stage {
    if node || !is_v3(command) || panel == UNRELEASED {
        Stage::Plain
    } else if moves(panel) {
        Stage::Waiting
    } else if facts.left || facts.changing || facts.asked {
        Stage::Moving
    } else {
        Stage::Done
    }
}

/// Whether an update of v3 moves the addons of a panel of version prior. An update from one release of v3
/// to another is none of the move's, even while the move is not over. A panel that names no version is an
/// old one.
pub fn moves(prior: &str) -> bool {
    prior != UNRELEASED && !is_v3(prior)
}

/// Whether the server of config waits for the move.
pub fn waits(config: &Config) -> bool {
    by_versions(crate::version(), config) == Stage::Waiting
}

/// What there is to say of a server that waits for the move; None of any other.
pub fn waiting(config: &Config) -> Option<String> {
    waiting_by(crate::version(), config)
}

fn waiting_by(command: &str, config: &Config) -> Option<String> {
    (by_versions(command, config) == Stage::Waiting)
        .then(|| format!("the mikan command is {command}, and this server waits for the move to addons v3"))
}

/// What there is to say of a server whose update to v3 was cut short while there was a way back; None of any
/// other. Its files may be those of v3 by now, and its database is not: the panel of v3 would move that by
/// itself if it were started, past the plan and the way back. So nothing but the next update starts it.
pub fn cut_short(root: &Path) -> Result<Option<String>> {
    let before = before::cut_short(root)?;
    Ok(before.map(|before| {
        format!("the update to mikan {} was cut short, and this server is between the two: run mikan update", before.release)
    }))
}

/// Whether an update of the server of config to version makes the move. A server that waits for it goes to
/// nothing from before v3 any more: this command cannot set such a panel up.
pub fn crosses(config: &Config, version: &str) -> Result<bool> {
    crosses_by(crate::version(), config, version)
}

fn crosses_by(command: &str, config: &Config, version: &str) -> Result<bool> {
    if by_versions(command, config) != Stage::Waiting {
        return Ok(false);
    }
    if is_v3(version) {
        return Ok(true);
    }
    let back = if valid_version(version) {
        format!(". To go back to the command of that release: {}", install_command(version))
    } else {
        String::new()
    };
    bail!("nothing was changed: this mikan command is {command}, which installs releases of v3 alone and not mikan {version}{back}")
}

/// The version of the panel by the settings, empty where they are from before they had one. Docker is not
/// asked: this is a question of every command, and of one that has to work without Docker.
fn panel_of(config: &Config) -> &str {
    config.get("MIKAN_VERSION").unwrap_or_default()
}

/// Refuses what (a command, as the admin types it) on a server that waits for the move, and on one whose move
/// was cut short. The caller has read config under the shared lock and has changed nothing yet.
pub fn refuse(config: &Config, what: &str) -> Result<()> {
    refuse_by(crate::version(), config, what)
}

fn refuse_by(command: &str, config: &Config, what: &str) -> Result<()> {
    if by_versions(command, config) != Stage::Waiting {
        return cut_short(config.root())?.map_or(Ok(()), |why| Err(anyhow!("{what} is not done: {why}")));
    }
    let panel = match panel_of(config) {
        "" => "an older mikan".to_owned(),
        version => format!("mikan {version}"),
    };
    bail!(
        "nothing was changed: {what} works again after the move to addons v3. The panel here is {panel} still, which this command of mikan {command} cannot set up. To make the move: mikan update"
    )
}

/// Refuses a change to the addons where their state is not to be written (keeps_state).
pub fn refuse_addons(root: &Path) -> Result<()> {
    if keeps_state(root)? {
        bail!(ADDONS_WAIT);
    }
    Ok(())
}

/// Refuses another addon of protocol 1 or 2 as well where the panel is of v3: it would call none, and its
/// record would keep the state from being written.
pub fn refuse_old_addons(root: &Path) -> Result<()> {
    refuse_old_addons_by(crate::version(), root)
}

fn refuse_old_addons_by(command: &str, root: &Path) -> Result<()> {
    if keeps_state_by(command, root)? {
        bail!(ADDONS_WAIT);
    }
    if by_versions(command, &Config::load(root)?) == Stage::Done {
        bail!("this server runs addons v3 alone: install it in the panel");
    }
    Ok(())
}

/// Whether state.json of the server at root has to stay as the command from before v3 has left it: before
/// the move, and in it for as long as an addon of protocol 1 or 2 is not stopped. What this command does
/// not take for sound it leaves out of a state it writes, and the panel would lose an addon that runs.
pub fn keeps_state(root: &Path) -> Result<bool> {
    keeps_state_by(crate::version(), root)
}

/// keeps_state for a mikan command of this version.
pub fn keeps_state_by(command: &str, root: &Path) -> Result<bool> {
    if !is_v3(command) {
        return Ok(false);
    }
    match by_versions(command, &Config::load(root)?) {
        Stage::Plain => Ok(false),
        Stage::Waiting => Ok(true),
        Stage::Moving | Stage::Done => any_left(root),
    }
}

/// Whether root's state has an entry of protocol 1 or 2 that is not stopped.
fn any_left(root: &Path) -> Result<bool> {
    Ok(!left(root)?.is_empty())
}

/// The entries of protocol 1 or 2 in root's state that are not stopped, by their ids, as the file has them.
pub fn left(root: &Path) -> Result<BTreeMap<String, Value>> {
    let mut entries = legacy::entries(root)?;
    entries.retain(|_, entry| entry.get("status").and_then(Value::as_str) != Some("stopped"));
    Ok(entries)
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::super::before::Before;
    use super::*;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::testdir::{file, tmpdir};

    const COMMAND: &str = "3.0.0-rc.1";
    const BEFORE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json");
    const AFTER: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-moved.json");

    fn panel(version: &str) -> Config {
        Config::from_env_text("x", &format!("MIKAN_VERSION={version}\n")).unwrap()
    }

    #[test]
    fn the_stage_is_told_by_the_versions_and_by_what_is_left() {
        use Stage::*;
        let none = Facts::default();
        let (left, changing, asked) = (Facts { left: true, ..none }, Facts { changing: true, ..none }, Facts { asked: true, ..none });
        for (command, panel, node, facts, want) in [
            (COMMAND, "0.5.3.1", true, none, Plain),
            ("0.5.4.0", "0.5.3.1", false, left, Plain),
            ("dev", "0.5.3.1", false, left, Plain),
            (COMMAND, "dev", false, left, Plain),
            (COMMAND, "0.5.3.1", false, none, Waiting),
            (COMMAND, "0.5.4.0-rc.1", false, left, Waiting),
            ("3.1.0", "", false, none, Waiting),
            (COMMAND, "3.0.0-rc.1", false, left, Moving),
            (COMMAND, "3.0.0-rc.1", false, changing, Moving),
            ("3.0.0", "3.0.0-rc.1", false, asked, Moving),
            (COMMAND, "3.0.0-rc.1", false, none, Done),
        ] {
            assert_eq!(of(command, panel, node, facts), want, "{command} on {panel:?}, node: {node}, {facts:?}");
        }
    }

    // By the version of the panel alone, never by the stage: the addons that went over run by then.
    #[test]
    fn an_update_within_v3_moves_nothing() {
        for (prior, want) in [("0.5.3.1", true), ("", true), ("unknown", true), ("3.0.0-rc.1", false), ("3.1.0", false), ("dev", false)] {
            assert_eq!(moves(prior), want, "{prior:?}");
        }
    }

    // A server just installed has no state; a backup of before v3 brings the entries back.
    #[test]
    fn what_is_left_is_read_from_the_files() {
        let root = tmpdir("facts");
        assert_eq!(Facts::read(&root).unwrap(), Facts::default());
        file(&root, ROOT_STATE, BEFORE);
        assert_eq!(Facts::read(&root).unwrap(), Facts { left: true, ..Facts::default() });
        file(&root, ROOT_STATE, AFTER);
        let mark = format!("{PANEL_DIR}/v3/status.json");
        file(&root, &mark, include_str!("../../../testdata/addons-v3/migrate/transition/need-plan.json"));
        assert_eq!(Facts::read(&root).unwrap(), Facts { asked: true, ..Facts::default() });
        file(&root, &mark, "{");
        assert_eq!(Facts::read(&root).unwrap(), Facts::default(), "what the panel wrote stops no command");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_server_that_waits_refuses_and_says_what_to_do() {
        let e = refuse_by(COMMAND, &panel("0.5.3.1"), "mikan restore").unwrap_err().to_string();
        for part in ["nothing was changed", "mikan restore works again", "mikan 0.5.3.1 still", COMMAND, "mikan update"] {
            assert!(e.contains(part), "{part}: {e}");
        }
        let old = Config::from_env_text("x", "PANEL_PORT=2053\n").unwrap();
        assert!(refuse_by(COMMAND, &old, "mikan move").unwrap_err().to_string().contains("an older mikan"));
        let root = tmpdir("refuses");
        let server = |settings: &str| Config::from_env_text(&root, settings).unwrap();
        let (moved, node) = (server("MIKAN_VERSION=3.0.0-rc.1\n"), server("MIKAN_MODE=node\nMIKAN_VERSION=0.5.3.1\n"));
        assert!(refuse_by(COMMAND, &moved, "mikan restore").is_ok());
        assert!(refuse_by("0.5.4.0", &server("MIKAN_VERSION=0.5.3.1\n"), "mikan restore").is_ok());
        assert!(refuse_by(COMMAND, &node, "mikan cert proxy").is_ok());

        // Killed after the settings were written and before the database has moved.
        plan::write(&root, &plan::tests::plan(), &plan::tests::BYTES).unwrap();
        let kept = Before {
            format: plan::FORMAT,
            settings: String::new(),
            compose: String::new(),
            schema: 98,
            release: "3.0.0-rc.1".into(),
            image: "mikan".into(),
        };
        before::begin(&root, &kept).unwrap();
        let e = refuse_by(COMMAND, &moved, "mikan restart").unwrap_err().to_string();
        assert!(
            e.starts_with("mikan restart is not done: the update to mikan 3.0.0-rc.1 was cut short") && e.ends_with("run mikan update"),
            "{e}"
        );
        before::forget(&root).unwrap();
        assert!(refuse_by(COMMAND, &moved, "mikan restart").is_ok() && cut_short(&root).unwrap().is_none());
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_server_that_waits_says_so() {
        let said = waiting_by(COMMAND, &panel("0.5.3.1")).unwrap();
        assert_eq!(said, format!("the mikan command is {COMMAND}, and this server waits for the move to addons v3"));
        assert_eq!(waiting_by(COMMAND, &panel(COMMAND)), None);
        assert_eq!(waiting_by("0.5.4.0", &panel("0.5.3.1")), None);
    }

    #[test]
    fn a_server_that_waits_goes_to_v3_alone() {
        for (command, now, to, want) in [
            (COMMAND, "0.5.3.1", COMMAND, true),
            ("3.0.0", "0.5.4.0-rc.1", "3.1.0", true),
            (COMMAND, COMMAND, "3.0.0-rc.2", false),
            ("0.5.4.0", "0.5.3.1", COMMAND, false),
            ("dev", "0.5.3.1", "0.5.4.0", false),
            (COMMAND, "dev", "0.5.4.0", false),
        ] {
            assert_eq!(crosses_by(command, &panel(now), to).unwrap(), want, "{command}: {now} to {to}");
        }
        let node = Config::from_env_text("x", "MIKAN_MODE=node\nMIKAN_VERSION=0.5.3.1\n").unwrap();
        assert!(!crosses_by(COMMAND, &node, COMMAND).unwrap() && !crosses_by(COMMAND, &node, "0.5.4.0").unwrap());
        let e = crosses_by(COMMAND, &panel("0.5.3.1"), "0.5.3.2").unwrap_err().to_string();
        assert!(e.contains(COMMAND) && e.ends_with("/download/v0.5.3.2/install.sh | sudo bash -s -- --release 0.5.3.2"), "{e}");
        let e = crosses_by(COMMAND, &panel("0.5.3.1"), "dev").unwrap_err().to_string();
        assert!(e.ends_with("not mikan dev"), "no release has it: {e}");
    }

    // In the move the state is written again once nothing of protocols 1 and 2 is left to lose, also when
    // the panel asks for another plan: the addons that went over need it.
    #[test]
    fn the_state_is_kept_while_there_is_something_to_lose() {
        let root = tmpdir("keeps");
        let unsound = r#"{"adapters":{"mine":{"status":"running","image":"docker.io/me/mine"}}}"#;
        let stopped = r#"{"adapters":{"mine":{"status":"stopped"}}}"#;
        for (panel, state, want) in [
            ("0.5.3.1", None, true),
            ("0.5.3.1", Some(AFTER), true),
            ("3.0.0-rc.1", None, false),
            ("3.0.0-rc.1", Some(BEFORE), true),
            ("3.0.0-rc.1", Some(unsound), true),
            ("3.0.0-rc.1", Some(stopped), false),
            ("3.0.0-rc.1", Some(AFTER), false),
            ("dev", Some(BEFORE), false),
        ] {
            let _ = fs::remove_file(root.join(ROOT_STATE));
            if let Some(state) = state {
                file(&root, ROOT_STATE, state);
            }
            file(&root, crate::config::FILE, &format!(r#"{{"MIKAN_VERSION":"{panel}"}}"#));
            file(
                &root,
                &format!("{PANEL_DIR}/v3/status.json"),
                include_str!("../../../testdata/addons-v3/migrate/transition/need-plan.json"),
            );
            assert_eq!(keeps_state_by(COMMAND, &root).unwrap(), want, "{panel}: {state:?}");
            // where nothing keeps the state, a panel of v3 has no use for another of them either
            assert_eq!(refuse_old_addons_by(COMMAND, &root).is_ok(), panel == "dev", "{panel}: {state:?}");
            assert!(!keeps_state_by("0.5.4.0", &root).unwrap());
        }
        file(&root, crate::config::FILE, r#"{"MIKAN_VERSION":"3.0.0-rc.1"}"#);
        file(&root, ROOT_STATE, "{");
        assert!(keeps_state_by(COMMAND, &root).is_err(), "nobody can tell what there is to lose");
        fs::remove_dir_all(&root).unwrap();
    }
}
