//! What follows a failed step of an update: the policy in one place (decide_recovery), and
//! putting things right as it says, back to the configuration from before when it is safe. An update to
//! v3 that was cut short is put right by the next one (bring_back).

use std::fs;
use std::path::{Path, PathBuf};
use std::time::Duration;

use anyhow::{Context, Result, anyhow};

use super::exchange::{Phase, report};
use super::start;
use crate::addon::both;
use crate::addon::v3::{enable, enabled};
use crate::config::{ADDON_MASTER_KEY, Config};
use crate::ops::Install;
use crate::release::is_v3;
use crate::transition::prepare::clear_panel;
use crate::transition::{before, facts};
use crate::{DIR, docker, setup, signals};

/// What an update goes back to, owned: the files as they were and the archive of the data.
pub(super) struct Snapshot {
    /// The settings (as .env lines) and compose.yaml as they were.
    pub(super) env: String,
    pub(super) compose: String,
    /// The newest archive of the data from before: the stopped panel's once that was made,
    /// the backup before the update stopped anything until then.
    pub(super) saved: PathBuf,
}

/// The steps of an update after which a failure has a policy of its own.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Failed {
    /// Not enough room for the move from SQLite to PostgreSQL: nothing was touched.
    Room,
    /// The panel could not be stopped, or its data could not be archived once it was (only a
    /// panel stops to archive).
    Archive,
    /// The .env, the compose file or the database service could not be made ready.
    Prepare,
    /// `database migrate` failed (only a panel has a database to migrate).
    Migrate,
    /// The new containers did not come up and answer.
    Start,
}

/// What follows a failed step.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Recovery {
    /// The daily check leaves the update for a later night, and tells the panel why.
    Skip,
    /// The admin is told there is not enough room, and nothing was changed.
    Refuse,
    /// The panel, stopped for its archive, runs again as it was.
    RestartPanel,
    /// The error is returned as it is and nothing of the update is undone (a node's .env
    /// and compose file stay at the new release).
    Keep,
    /// The .env and compose file from before come back and the previous version starts.
    RestorePrevious,
    /// The configuration from before comes back and the previous version starts on what the
    /// update left in the database (roll_back); if it does not start, a panel stays stopped.
    RollBack,
    /// The panel is stopped already and stays so: the database may have changed in a way
    /// nothing can undo, and the admin retries the update.
    LeaveStopped,
    /// The panel is stopped, with its data preserved: no automatic rollback is safe.
    StopPanel,
}

/// What decide_recovery needs to know besides the step: plain values, no files or commands.
#[derive(Clone, Copy, Debug)]
pub(super) struct Footing {
    /// This server is a node.
    pub(super) node: bool,
    /// The panel ran on PostgreSQL before the update.
    pub(super) was_postgres: bool,
    /// The daily timer runs this (the admin and the panel's button do not).
    pub(super) daily: bool,
    /// The schema versions `database migrate` reported, before and after, when it did.
    pub(super) schema: Option<(u64, u64)>,
    /// The update moves the panel to v3 from a release before it (transition).
    pub(super) crosses: bool,
}

/// What to do about a failed step: the policy of the whole update in one place.
///
/// - No room for the move from SQLite: the daily check waits for a later night, the admin
///   is refused at once.
/// - The panel could not be archived: it runs again.
/// - The environment could not be prepared: a node leaves it, a panel puts the previous
///   configuration back.
/// - The database could not migrate: a panel on PostgreSQL already tries the previous
///   version on what the migration left (each of its steps commits whole or not at all);
///   the move from SQLite never goes back, because the import may have committed before
///   losing its response.
/// - The new version did not start: a node always goes back. A panel goes back only when it
///   was on PostgreSQL already and the migration left the schema where it was: going back
///   from SQLite would lose every write since the import, and an older binary refuses a
///   newer schema. Otherwise it stays stopped.
///
/// The daily timer matters for the room alone. A step a node or a panel never takes (a
/// node has no database to migrate or archive) is answered as a panel's would be.
pub(super) fn decide_recovery(failed: Failed, at: &Footing) -> Recovery {
    match failed {
        Failed::Room if at.daily => Recovery::Skip,
        Failed::Room => Recovery::Refuse,
        Failed::Archive => Recovery::RestartPanel,
        Failed::Prepare if at.node => Recovery::Keep,
        Failed::Prepare => Recovery::RestorePrevious,
        Failed::Migrate if at.was_postgres => Recovery::RollBack,
        Failed::Migrate => Recovery::LeaveStopped,
        Failed::Start if !at.node && !(at.was_postgres && at.schema.is_some_and(|(from, to)| from == to)) => Recovery::StopPanel,
        Failed::Start => Recovery::RollBack,
    }
}

/// A step that failed after the update began to change things, with what is needed to
/// undo it as far as decide_recovery says.
pub(super) struct Failure {
    pub(super) step: Failed,
    pub(super) error: anyhow::Error,
    /// The schema versions `database migrate` reported, when it got that far.
    pub(super) schema: Option<(u64, u64)>,
    pub(super) snapshot: Snapshot,
}

/// How the changes went.
pub(super) enum Outcome {
    /// The new version is up.
    Running,
    Failed(Failure),
}

impl Outcome {
    pub(super) fn failed(step: Failed, error: anyhow::Error, schema: Option<(u64, u64)>, snapshot: Snapshot) -> Result<Outcome> {
        Ok(Outcome::Failed(Failure { step, error, schema, snapshot }))
    }
}

/// A panel left at the new release after a failure runs on config.json and secrets/, which
/// the update wrote before it migrated: a .env from before goes (the update's archive keeps
/// it). Left there, it is what the next update reads, and a move from SQLite whose import
/// committed would be taken for one not made and imported again over the newer data.
fn leave_new(install: &mut Install, say: &mut dyn FnMut(&str)) {
    if let Err(e) = install.config.retire_legacy() {
        say(&format!("Remove {} by hand: {e:#}", Path::new(DIR).join(crate::config::LEGACY).display()));
    }
}

/// How the update ends after a failed step.
struct Ended {
    error: anyhow::Error,
    /// The version from before runs.
    back: bool,
}

impl Ended {
    fn back(error: anyhow::Error) -> Self {
        Self { error, back: true }
    }

    fn not_back(error: anyhow::Error) -> Self {
        Self { error, back: false }
    }
}

/// Puts things right after a failed step as decide_recovery says, and returns the error the
/// update ends with. A server that goes back keeps nothing of the addons v3 this update has switched on.
pub(super) fn recover(
    install: &mut Install,
    version: &str,
    current: &str,
    failure: Failure,
    footing: &Footing,
    say: &mut dyn FnMut(&str),
) -> anyhow::Error {
    let recovery = decide_recovery(failure.step, footing);
    let goes_back = matches!(recovery, Recovery::RestorePrevious | Recovery::RollBack);
    let switched_on = goes_back && enabled(&install.config) && !enabled_in(&failure.snapshot.env);
    let Ended { mut error, back } = put_right(recovery, install, version, current, failure, footing, say);
    // After the panel: that one needs none of it, and waits for none of it.
    if goes_back && let Err(left) = undo(&install.config, switched_on, footing.crosses, say) {
        error = anyhow!("{error:#}; what was made for addons v3 is not all taken away: {left:#}");
    }
    if back
        && footing.crosses
        && let Err(e) = before::returned(Path::new(DIR))
    {
        say(&format!("The next update will put mikan {current} back once more: {e:#}"));
    }
    error
}

/// Takes away what an update has made on a server that is back: addons v3 where it has switched them on, and,
/// where it was to move the panel to v3, the plan that one was given.
fn undo(config: &Config, switched_on: bool, crosses: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    let off = if switched_on { enable::take_away(config, say) } else { Ok(()) };
    let taken = if crosses { clear_panel(Path::new(DIR)) } else { Ok(()) };
    both(off, taken)
}

/// Whether settings, as .env lines, have addons v3 on.
fn enabled_in(settings: &str) -> bool {
    Config::from_env_text(DIR, settings).is_ok_and(|config| enabled(&config))
}

/// What the admin does on a server that is back, which nothing but the update can change (transition/stage.rs).
fn waits(crosses: bool) -> &'static str {
    if crosses { "; this server waits for the move to v3: run mikan update" } else { "" }
}

fn put_right(
    recovery: Recovery,
    install: &mut Install,
    version: &str,
    current: &str,
    failure: Failure,
    footing: &Footing,
    say: &mut dyn FnMut(&str),
) -> Ended {
    let root = Path::new(DIR);
    let Failure { step, error: e, snapshot, .. } = failure;
    let (saved, waits) = (snapshot.saved.display(), waits(footing.crosses));
    match recovery {
        Recovery::RestartPanel => match docker::compose_run(&["up", "-d", "panel"]) {
            Ok(_) => Ended::back(
                e.context(format!("the panel could not be stopped and its data saved; the update stopped and the panel runs again{waits}")),
            ),
            Err(e) => Ended::not_back(e),
        },
        Recovery::RestorePrevious => {
            match restore_previous(root, &install.config, &snapshot.env, &snapshot.compose, footing.was_postgres) {
                Ok(()) => Ended::back(e.context(format!("the update could not prepare the database; mikan {current} runs again{waits}"))),
                Err(back) => Ended::not_back(e.context(format!(
                    "the update could not prepare the database, and mikan {current} did not start again ({back:#}); backup: {saved}"
                ))),
            }
        }
        // The previous version is tried on what this update left: on PostgreSQL already
        // (each migration step commits whole or not at all), and for a panel that did not
        // start only when the schema did not move.
        Recovery::RollBack => {
            let what = if step == Failed::Migrate { "could not migrate the database" } else { "did not start" };
            say(&format!("mikan {version} {what}: going back to {current}"));
            let before =
                Before { env: &snapshot.env, compose: &snapshot.compose, saved: &snapshot.saved, current, crosses: footing.crosses };
            roll_back(install, &before, &format!("mikan {version} {what}: {e:#}"))
        }
        // A failed import may have committed before losing its response. Never fall
        // back to stale SQLite or restore a snapshot implicitly after this.
        Recovery::LeaveStopped => {
            leave_new(install, say);
            Ended::not_back(e.context(format!(
                "database migration did not finish; panel stays stopped, original SQLite and PostgreSQL preserved. Run mikan update again; backup: {saved}"
            )))
        }
        // Going back from SQLite would lose every write since the import, and an older
        // binary refuses a newer schema.
        Recovery::StopPanel => {
            let _ = docker::compose_run(&["stop", "panel"]);
            leave_new(install, say);
            let next = if footing.crosses {
                "The database is of v3 now, so there is no way back: run mikan update again"
            } else {
                "No automatic database rollback is safe; retry mikan update after fixing startup"
            };
            Ended::not_back(e.context(format!("PostgreSQL is preserved and the panel is stopped. {next}. Backup: {saved}")))
        }
        // Decided before anything changed (preflight), or nothing to undo.
        Recovery::Keep | Recovery::Skip | Recovery::Refuse => Ended::not_back(e),
    }
}

/// Puts the panel from before v3 back where an update to v3 was cut short while there was a way back: part of
/// the files may be those of v3, which this update would take for what it goes back to. It is not asked about
/// again (transition/confirm.rs). Once the database has moved this update goes on from there.
pub(super) fn bring_back(install: &mut Install, say: &mut dyn FnMut(&str)) -> Result<()> {
    let root = Path::new(DIR);
    let Some(before) = before::cut_short(root)? else { return Ok(()) };
    docker::end_database().context("end what the update that was cut short has left at work on the database")?;
    docker::postgres_ready().context("start the database, which knows how far the update that was cut short has come")?;
    if facts::read()?.schema != before.schema {
        return before::no_way_back(root);
    }
    let _back = signals::steadfast();
    let compose = fs::read_to_string(root.join("compose.yaml")).context("read the current compose file")?;
    if is_v3(install.config.get("MIKAN_VERSION").unwrap_or_default()) || compose.contains(&before.image) {
        install.config = put_back(root, &install.config, &before.settings, &before.compose)?;
    } else if docker::panel_healthy() {
        // It never stopped, or the admin has gone back to it with its own command and may have changed its
        // settings since.
        undo_cut_short(&install.config, say);
        return before::returned(root);
    }
    let current = install.version();
    say(&format!("The update to mikan {} was cut short: putting mikan {current} back first", before.release));
    let what = match start(install, root) {
        Ok(()) => format!("the update was cut short; mikan {current} runs again{}", waits(true)),
        Err(e) => format!("the update was cut short, and mikan {current} did not start again ({e:#}): run mikan update"),
    };
    // Where this update ends at a question, the card of the panel would say "running" for good.
    report(install, Phase::Failed, &before.release, &current, &what);
    undo_cut_short(&install.config, say);
    before::forget(root)
}

/// undo after an update that was cut short, on the settings from before it.
fn undo_cut_short(before: &Config, say: &mut dyn FnMut(&str)) {
    if let Err(left) = undo(before, !enabled(before), true, say) {
        say(&format!("What was made for addons v3 is not all taken away: {left:#}"));
    }
}

/// The settings from before the update, to be written once. A PostgreSQL password made
/// meanwhile stays: its volume may already be initialized with it, and another one on the
/// next attempt would lock the panel out of its own database. So does the key of the addons'
/// secrets, which is made once: another one reads nothing the panel wrote with it.
fn previous_env(root: &Path, now: &Config, old_env: &str) -> Result<Config> {
    let mut env = Config::from_env_text(root, old_env)?;
    for key in ["MIKAN_POSTGRES_PASSWORD", ADDON_MASTER_KEY] {
        if let Some(value) = now.get(key) {
            env.set(key, value)?;
        }
    }
    Ok(env)
}

/// Puts the files from before back, and returns the settings. They are those of the new version until all the
/// rest is back: by that bring_back tells how far this has come.
fn put_back(root: &Path, now: &Config, old_env: &str, old_compose: &str) -> Result<Config> {
    let previous = previous_env(root, now, old_env)?;
    docker::put_compose(root, old_compose)?;
    put_previous(&previous, old_compose)?;
    Ok(previous)
}

/// Writes the settings from before back in the form the compose.yaml from before reads:
/// .env for one of a mikan before config.json (its ${...} come from it), the files always.
fn put_previous(config: &Config, old_compose: &str) -> Result<()> {
    config.save()?;
    if old_compose.contains("${") { config.write_legacy() } else { Ok(()) }
}

/// Puts the configuration from before the update back, starts it and waits for it.
fn restore_previous(root: &Path, now: &Config, old_env: &str, old_compose: &str, was_postgres: bool) -> Result<()> {
    if !was_postgres {
        // The compose file from before has no database service to stop it by later.
        let _ = docker::compose_run(&["stop", "postgres"]);
    }
    put_back(root, now, old_env, old_compose)?;
    docker::compose_run(&["up", "-d"])?;
    setup::wait_ready(None, Duration::from_secs(90))
}

/// The configuration from before comes back: a node's always, a panel's when its database
/// is one the previous version may run on. A panel that does not start on it stays
/// stopped. why says what failed.
fn roll_back(install: &mut Install, before: &Before, why: &str) -> Ended {
    let root = Path::new(DIR);
    let (current, saved) = (before.current, before.saved.display());
    let back = (|| -> Result<()> {
        install.config = put_back(root, &install.config, before.env, before.compose)?;
        start(install, root)
    })();
    match back {
        Ok(()) => Ended::back(anyhow!("{why}; mikan {current} runs again (backup: {saved}){}", waits(before.crosses))),
        Err(e) => {
            let stopped = if install.node {
                ""
            } else {
                let _ = docker::compose_run(&["stop", "panel"]);
                ", so the panel is stopped (an older mikan refuses a schema a newer one moved forward)"
            };
            // A restore waits for the move to v3 as well.
            let next = if before.crosses { "run mikan update again".to_owned() } else { format!("mikan restore {saved}") };
            Ended::not_back(anyhow!(
                "{why}; and mikan {current} does not start either ({e:#}){stopped}. The data from before the update are in {saved}: {next}"
            ))
        }
    }
}

/// What an update goes back to.
struct Before<'a> {
    /// The settings (as .env lines) and compose.yaml as they were.
    env: &'a str,
    compose: &'a str,
    /// The archive of the data from before.
    saved: &'a Path,
    current: &'a str,
    /// Footing::crosses.
    crosses: bool,
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;

    fn footing(node: bool, was_postgres: bool, daily: bool, schema: Option<(u64, u64)>) -> Footing {
        Footing { node, was_postgres, daily, schema, crosses: false }
    }

    /// Every combination of the plain values a decision may read.
    fn all_footings() -> Vec<Footing> {
        let mut all = Vec::new();
        for node in [false, true] {
            for was_postgres in [false, true] {
                for daily in [false, true] {
                    for schema in [None, Some((7, 7)), Some((7, 8)), Some((0, 0))] {
                        all.push(footing(node, was_postgres, daily, schema));
                    }
                }
            }
        }
        all
    }

    #[test]
    fn no_room_waits_for_a_night_or_refuses_the_admin() {
        // Only the move from SQLite checks room, and only a panel makes it.
        assert_eq!(decide_recovery(Failed::Room, &footing(false, false, true, None)), Recovery::Skip);
        assert_eq!(decide_recovery(Failed::Room, &footing(false, false, false, None)), Recovery::Refuse);
    }

    #[test]
    fn a_panel_that_could_not_be_archived_runs_again() {
        for f in all_footings().into_iter().filter(|f| !f.node) {
            assert_eq!(decide_recovery(Failed::Archive, &f), Recovery::RestartPanel, "{f:?}");
        }
    }

    #[test]
    fn a_node_that_could_not_prepare_keeps_the_error_a_panel_restores() {
        for f in all_footings() {
            let want = if f.node { Recovery::Keep } else { Recovery::RestorePrevious };
            assert_eq!(decide_recovery(Failed::Prepare, &f), want, "{f:?}");
        }
    }

    #[test]
    fn only_a_panel_on_postgres_goes_back_when_the_migration_fails() {
        // A node never migrates, so only panels are in the table.
        for f in all_footings().into_iter().filter(|f| !f.node) {
            let want = if f.was_postgres { Recovery::RollBack } else { Recovery::LeaveStopped };
            assert_eq!(decide_recovery(Failed::Migrate, &f), want, "{f:?}");
        }
    }

    #[test]
    fn a_node_always_goes_back_when_it_does_not_start() {
        for f in all_footings().into_iter().filter(|f| f.node) {
            assert_eq!(decide_recovery(Failed::Start, &f), Recovery::RollBack, "{f:?}");
        }
    }

    #[test]
    fn a_panel_goes_back_from_a_failed_start_only_on_postgres_with_the_schema_unmoved() {
        for daily in [false, true] {
            // PostgreSQL already, schema where it was: the previous image can run on it.
            assert_eq!(decide_recovery(Failed::Start, &footing(false, true, daily, Some((7, 7)))), Recovery::RollBack);
            assert_eq!(decide_recovery(Failed::Start, &footing(false, true, daily, Some((0, 0)))), Recovery::RollBack);
            // The schema moved forward, or nobody knows whether it did: an older binary
            // would refuse it, the panel stays stopped.
            assert_eq!(decide_recovery(Failed::Start, &footing(false, true, daily, Some((7, 8)))), Recovery::StopPanel);
            assert_eq!(decide_recovery(Failed::Start, &footing(false, true, daily, None)), Recovery::StopPanel);
            // From SQLite never, whatever the migration reported: the import is not undone.
            for schema in [None, Some((7, 7)), Some((7, 8))] {
                assert_eq!(decide_recovery(Failed::Start, &footing(false, false, daily, schema)), Recovery::StopPanel);
            }
        }
    }

    #[test]
    fn the_daily_timer_changes_the_room_and_nothing_else() {
        for f in all_footings() {
            for step in [Failed::Archive, Failed::Prepare, Failed::Migrate, Failed::Start] {
                let other = Footing { daily: !f.daily, ..f };
                assert_eq!(decide_recovery(step, &f), decide_recovery(step, &other), "{step:?} {f:?}");
            }
        }
    }

    // The settings go back in one write, with the password a database volume may already
    // have been initialized with, and without the address of a database it never used.
    #[test]
    fn the_previous_env_keeps_a_new_database_password() {
        let old = "MIKAN_IMAGE=old-image\nMIKAN_VERSION=0.4.4\nPANEL_PORT=21355\n";
        let now = Config::from_env_text(
            "x",
            "MIKAN_IMAGE=new-image\nMIKAN_VERSION=0.5.0.1\nPANEL_PORT=21355\nMIKAN_POSTGRES_PASSWORD=made\nMIKAN_DATABASE_URL=postgresql://mikan:made@localhost/mikan?host=/run/postgresql\n",
        ).unwrap();
        let env = previous_env(Path::new("/opt/mikan"), &now, old).unwrap();
        assert_eq!(
            env.to_env_text().unwrap(),
            "MIKAN_IMAGE=old-image\nMIKAN_POSTGRES_PASSWORD=made\nMIKAN_VERSION=0.4.4\nPANEL_PORT=21355\n"
        );
        let unchanged = previous_env(Path::new("/opt/mikan"), &Config::from_env_text("x", "").unwrap(), old).unwrap();
        assert_eq!(unchanged.to_env_text().unwrap(), old);
        assert_eq!(unchanged.get("MIKAN_DATABASE_URL"), None);
    }

    // The key of the addons' secrets an update made outlives its rollback, whether the update got to
    // write it or not, and in both forms the settings of before come back in: the next update finds
    // it and makes no other.
    #[test]
    fn a_rollback_keeps_the_master_key() {
        let (key, old) = ("5a".repeat(32), "MIKAN_ADDONS_V3=on\nMIKAN_IMAGE=old-image\nPANEL_PORT=21355\n");
        let old_with_key = format!("MIKAN_ADDONS_V3=on\n{ADDON_MASTER_KEY}={key}\nMIKAN_IMAGE=old-image\nPANEL_PORT=21355\n");
        for compose in ["image: x\n", "image: ${MIKAN_IMAGE}\n"] {
            for written in [false, true] {
                let d = tmpdir("master-key");
                let mut now = Config::from_env_text(&d, old).unwrap();
                now.set("MIKAN_IMAGE", "new-image").unwrap();
                now.set(ADDON_MASTER_KEY, &key).unwrap();
                if written {
                    now.save().unwrap();
                }
                let previous = previous_env(&d, &now, old).unwrap();
                assert_eq!(previous.to_env_text().unwrap(), old_with_key);
                put_previous(&previous, compose).unwrap();
                assert_eq!(Config::load(&d).unwrap().to_env_text().unwrap(), old_with_key, "{compose:?}, written: {written}");
                assert_eq!(fs::read_to_string(d.join(crate::config::SECRETS).join("addon_master_key")).unwrap(), key);
                fs::remove_dir_all(&d).unwrap();
            }
        }
    }

    // A rollback to a mikan of before config.json writes .env back for its compose.yaml; one
    // to a mikan that reads the files leaves no .env with secrets on disk.
    #[test]
    fn a_rollback_writes_env_only_for_a_compose_that_reads_it() {
        let d = std::env::temp_dir().join(format!("put-previous-{}", std::process::id()));
        let _ = fs::remove_dir_all(&d);
        fs::create_dir_all(&d).unwrap();
        let config = Config::from_env_text(&d, "MIKAN_IMAGE=old\nPANEL_PORT=21355\nMIKAN_POSTGRES_PASSWORD=pw123456\n").unwrap();
        put_previous(&config, "services:\n  panel:\n    image: x\n").unwrap();
        assert!(!d.join(crate::config::LEGACY).exists() && d.join(crate::config::FILE).exists());
        put_previous(&config, "services:\n  panel:\n    image: ${MIKAN_IMAGE}\n").unwrap();
        assert_eq!(fs::read_to_string(d.join(crate::config::LEGACY)).unwrap(), config.to_env_text().unwrap());
        fs::remove_dir_all(&d).unwrap();
    }
}
