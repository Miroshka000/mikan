//! `mikan update`: to the latest release, or to an image the admin names, with a backup
//! first. A panel already on PostgreSQL goes back to its previous image when the new one
//! cannot migrate the database, or does not start on an unchanged schema; otherwise it
//! stays stopped with its data preserved. Nodes always go back. The daily timer, the
//! panel's Update button and the admin's shell all come through here, one at a time
//! (lock.rs).
//!
//! The panel and this command talk through data/panel/update, which the panel owns, so
//! everything read from there is small, plain-file data and everything written goes through
//! panelfs (no link followed, no directory trusted):
//!
//!   update/policy.json  the panel: {"auto": true} when automatic updates are on, and
//!                       "channel": "beta" when it takes pre-releases (only these exact
//!                       words count; anything else is stable)
//!   update/request      the panel: its Update button (a path unit starts `update --requested`)
//!   update/status.json  this: {"state": "running" | "ok" | "failed", "version", "from", "error", "at"}
//!
//! A node talks the same way through data/node/update, which its container owns, with
//! one difference: there is no policy (its .env says), and the request names the release,
//! {"version": "X"}, which the panel asked its node API for. The panel's own version is
//! what it asks, but the node's container is not trusted any more than the panel's: the
//! version is only a name, and the node goes to the signed release of that version in the
//! release index of its channel, never to an image or an address from the request. It
//! never goes back, and never past the version asked for (hop by hop, when that release
//! cannot be reached at once). The daily timer on a node does nothing unless its root-owned
//! .env says MIKAN_AUTO_UPDATE=1: nodes follow their panel.
//!
//! The update of a panel that crosses to addons v3 stops the addons that have no way there, which its
//! admin confirms first: in a terminal, before anything is downloaded, or with --stop-addons
//! (transition/confirm.rs).

use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use anyhow::{Context, Result, bail};

use crate::addon::v3::{enable, enabled, state};
use crate::config::{Config, Kind};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::panelfs;
use crate::transition::before::{self, Before};
use crate::transition::confirm::{self, Answer, Crossing, Decision, Start, Who};
use crate::transition::stage::{self, Stage};
use crate::transition::{adopt, facts, images, outcome, plan, prepare, processes, survey, text};
use crate::{DIR, addon, backup, docker, host, ops, release, setup, signals, terminal, tui};

mod exchange;
mod hops;
mod recovery;

pub use exchange::{channel, channel_here, policy_on};

use exchange::{Asked, Phase, auto_on, clear_update_dir, report, status_ended, take_request, update_dir};
use hops::{INDEX_TRIES, INDEX_WAIT, Step, hand_off, next_hop, retry_refused, self_update, upto_channel, upto_from_env, upto_step};
use recovery::{Failed, Footing, Outcome, Recovery, Snapshot, bring_back, decide_recovery, recover};

/// The page with how a server the release key change left behind updates.
const KEY_CHANGE_GUIDE: &str = "https://miroshka000.github.io/mikan/en/operations/updates/#release-signing-key-change";

/// What `mikan update` was asked for.
#[derive(clap::Args, Clone, Debug, Default)]
pub struct UpdateArgs {
    /// An image (ghcr.io/…@sha256:…) or an image archive (.tar.gz) instead of the latest release
    pub target: Option<String>,
    /// An image instead of the latest release, never taken for a file
    #[arg(long, value_name = "IMAGE", conflicts_with_all = ["target", "image_tar"])]
    pub image: Option<String>,
    /// An image archive (docker save | gzip) instead of the latest release
    #[arg(long, value_name = "FILE", conflicts_with = "target")]
    pub image_tar: Option<String>,
    /// Only when automatic updates are on (the daily timer runs this)
    #[arg(long)]
    pub auto: bool,
    /// The panel's Update button asked for it (a systemd path unit runs this)
    #[arg(long, hide = true)]
    pub requested: bool,
    /// Say what is out, change nothing
    #[arg(long, conflicts_with_all = ["stop_addons", "bot"])]
    pub check: bool,
    #[command(flatten)]
    pub answer: Answer,
    /// Whether the admin of a terminal is asked here what only they can confirm. Who runs an update for its
    /// own purpose asks before it, or lets it refuse.
    #[arg(skip = true)]
    pub asks: bool,
}

/// What the admin named instead of the latest release.
#[derive(Debug, PartialEq, Eq)]
enum Named<'a> {
    Image(&'a str),
    Archive(&'a str),
}

impl UpdateArgs {
    /// The image or archive named, by its flag or by what the target is. A target pinned to
    /// a digest is an image whatever the current directory holds: a file of that name there
    /// (anyone may make one in /tmp, and the digest of a release is public) would be loaded
    /// instead of the image whose signature was checked.
    fn named(&self) -> Option<Named<'_>> {
        if let Some(image) = &self.image {
            return Some(Named::Image(image));
        }
        if let Some(file) = &self.image_tar {
            return Some(Named::Archive(file));
        }
        let target = self.target.as_deref()?;
        Some(if !target.contains("@sha256:") && Path::new(target).is_file() { Named::Archive(target) } else { Named::Image(target) })
    }

    /// Who runs this, for the addons that stop with the move to v3.
    fn who(&self) -> Who {
        Who::of(Start {
            support: terminal::is_support(),
            requested: self.requested,
            auto: self.auto,
            asks: self.asks,
            held: std::env::var_os(lock::HELD_ENV).is_some(),
            terminal: tui::interactive(),
        })
    }
}

/// What an update has told the panel so far.
#[derive(Default)]
struct Attempt {
    version: String,
    from: String,
    started: bool,
    /// The upgraded command finished the update and reported it.
    handed_off: bool,
    /// Why the daily check left the update for later, for the panel to show.
    skipped: Option<String>,
    /// The release a node's panel asked for, which the update goes to and no further.
    upto: Option<String>,
    /// What the admin is to know though the new version runs.
    warnings: Vec<String>,
}

impl Attempt {
    /// Tells the panel, once, that the update runs: from here on it is told how it ends as well.
    fn begin(&mut self, install: &Install) {
        if !self.started {
            self.started = true;
            report(install, Phase::Running, &self.version, &self.from, "");
        }
    }

    /// Leaves the update for a later night, for this reason.
    fn skip(&mut self, why: String, say: &mut dyn FnMut(&str)) {
        say(&format!("No update tonight: {why}"));
        self.skipped = Some(why);
    }
}

/// Updates to the latest release (or target), upgrading the installer first when needed.
/// A panel goes back only from PostgreSQL to PostgreSQL, when the migration fails or the
/// schema did not move; a node always can.
pub fn update(a: &UpdateArgs, say: &mut dyn FnMut(&str), progress: &mut dyn FnMut(f64)) -> Result<()> {
    // `--check` changes nothing, so it waits for no one.
    let _lock = if a.check {
        None
    } else {
        // The daily check comes again tomorrow; the button and the admin wait their turn.
        let wait = if a.auto && !a.requested { Wait::Skip } else { Wait::Block };
        match lock::acquire(wait, say)? {
            Some(g) => Some(g),
            None => {
                say("Another mikan operation is running: this automatic check skips its turn.");
                return Ok(());
            }
        }
    };
    let install = Install::load()?;
    // The daily run sweeps the support recordings that are past their 30 days, so that they
    // go even when no terminal session comes after them.
    if !a.check {
        terminal::sweep(Path::new(DIR));
    }
    let mut at = Attempt { upto: upto_from_env(), ..Attempt::default() };
    if a.requested {
        let dir = match update_dir(install.node, false) {
            Ok(d) => d,
            Err(e) => {
                say(&format!("{e:#}"));
                clear_update_dir(install.node, say);
                None
            }
        };
        let Some(dir) = dir else { return Ok(()) };
        match take_request(&dir, install.node)? {
            Asked::Nothing => return Ok(()),
            // The panel wakes this unit for its payment adapters too.
            Asked::Addons if !install.node => return addon::apply_here(say),
            Asked::Addons => {
                say("update/request is not a request, removed: adapters are the panel's");
                return Ok(());
            }
            Asked::Garbage(why) => {
                say(&format!("update/request is not a request, removed: {why}"));
                // A node's panel waits for an answer; the panel's own page needs none.
                if install.node {
                    report(&install, Phase::Failed, "", &install.version(), &format!("the update request was not valid: {why}"));
                }
                return Ok(());
            }
            Asked::Update => {}
            Asked::Version(v) => at.upto = Some(v),
        }
    }
    let r = update_to(a, say, progress, &mut at);
    // An adapter request that came while an update was asked for waits for it.
    if a.requested
        && addon::pending()
        && let Err(e) = addon::apply_here(say)
    {
        say(&format!("Addons: {e:#}"));
    }
    // The command that runs now says which addons it can run, whatever was asked of it. One
    // that handed the update to the upgraded command leaves that to it: written after it, the
    // older version would take back what the newer one said.
    if !install.node && !at.handed_off {
        addon::touch(say);
    }
    // The admin pressed Update and waits for an answer, and an update that began must end
    // in one: ok, failed, never "running" for good. What the upgraded command said about
    // its own work stays; it is told here only when it ended before telling.
    if (a.requested || at.started) && !(at.handed_off && at.skipped.is_none() && status_ended(install.node)) {
        let now = Install::load().unwrap_or(install);
        match (&r, &at.skipped) {
            (Ok(()), None) => report(&now, Phase::Ok, &at.version, &at.from, &outcome::one_line(&at.warnings)),
            (Ok(()), Some(why)) => report(&now, Phase::Failed, &at.version, &at.from, why),
            (Err(e), _) => report(&now, Phase::Failed, &at.version, &at.from, &format!("{e:#}")),
        }
    }
    r
}

/// Where an update is going: the image to run and the version it says it is, with the
/// signed release it came from when there is one.
struct Target {
    image: String,
    version: String,
    /// The signed release; none for an image or an archive the admin named.
    manifest: Option<release::Manifest>,
    /// The newest release, when this update is a hop on the way to it.
    ahead: Option<String>,
    /// The version of the schema of a panel from before v3, when this update moves it to v3.
    moves_from: Option<u64>,
}

/// What the update has settled before it touches anything: the database it starts from and
/// the first backup, the proof that one can be made.
struct Plan {
    /// The panel runs on PostgreSQL already (a node never does).
    was_postgres: bool,
    /// The kind of archive the update leaves behind (the move from SQLite has its own).
    kind: &'static str,
    /// The backup made before the update stopped anything.
    gate: PathBuf,
}

fn update_to(a: &UpdateArgs, say: &mut dyn FnMut(&str), progress: &mut dyn FnMut(f64), at: &mut Attempt) -> Result<()> {
    let mut install = Install::load()?;
    let daily = a.auto && !a.requested;
    if daily && !auto_on(&install) {
        return Ok(());
    }
    if !a.check
        && let Err(e) = bring_back(&mut install, say)
    {
        // The panel waits for the end of that one.
        at.started = true;
        return Err(e);
    }
    let current = install.version();
    at.from.clone_from(&current);
    at.version.clone_from(&current);
    let Some(mut target) = resolve_target(a, &install, &current, say, progress, at.upto.as_deref())? else { return Ok(()) };
    at.version.clone_from(&target.version);
    let who = a.who();
    // Ctrl+C at a question ends the command: the card of the panel would say "running" for good.
    let asks = who == Who::Admin && !a.answer.stop_addons && stage::waits(&install.config);
    if !asks {
        at.begin(&install);
    }
    refuse_sqlite(&install, &target.version)?;
    let crosses = match stage::crosses(&install.config, &target.version) {
        Err(why) if daily => {
            at.skip(format!("{why:#}"), say);
            return Ok(());
        }
        crosses => crosses?,
    };
    let asked = if asks { cross(&install, a.answer, who, at, say)? } else { None };
    if asks && asked.is_none() {
        return Ok(());
    }
    at.begin(&install);
    pull_release(&target, progress)?;
    let answer = asked.as_ref().map_or(a.answer, |crossing| crossing.answer);
    if hand_off(&target, daily, answer, at, say)? {
        return hop_on(target.ahead.as_deref(), daily, at, say);
    }
    let crossing = if crosses && !asks { cross(&install, a.answer, who, at, say)? } else { asked };
    if crosses && crossing.is_none() {
        return Ok(());
    }
    if let Some(crossing) = &crossing {
        if let Some(told) = text::confirmed(&crossing.survey, crossing.go.holder) {
            say(&told);
        }
        images::ready(&install, &target.version, crossing, say, progress)?;
    } else if release::is_v3(&target.version) && has_addons(&install.config) {
        enable::check(&install.config).context("nothing was changed, as the addons of this server would not run after it")?;
    }
    target.moves_from = crossing.as_ref().map(|crossing| crossing.survey.schema);
    carry_out(install, target, &current, daily, at, say, progress)
}

/// Goes to target once nothing is left to ask, and back when a step of it fails.
fn carry_out(
    mut install: Install,
    target: Target,
    current: &str,
    daily: bool,
    at: &mut Attempt,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
) -> Result<()> {
    let Some(plan) = preflight(&install, target.moves_from.is_some(), daily, at, say, progress)? else { return Ok(()) };
    let was_postgres = plan.was_postgres;
    let outcome = {
        // From here until the new version is up or the old one is back, a signal stops at
        // most the command that runs (its step fails) and never the way back; finish runs
        // after it, so its new command, units and next hop are stopped as any command is.
        let _critical = signals::critical();
        match apply(&mut install, &target, plan, at, say)? {
            Outcome::Running => Ok(()),
            Outcome::Failed(failure) => {
                let _back = signals::steadfast();
                let crosses = target.moves_from.is_some();
                let footing = Footing { node: install.node, was_postgres, daily, schema: failure.schema, crosses };
                Err(recover(&mut install, &target.version, current, failure, &footing, say))
            }
        }
    };
    outcome?;
    finish(&install, target, daily, at, say)
}

/// A server still on SQLite goes through the last release that moves it, where the release index sends it. A
/// release that came another way is refused before anything changes: an image named by hand, or the latest
/// release, which answers when that release's manifest is refused (it is signed with the retired first
/// release key).
fn refuse_sqlite(install: &Install, version: &str) -> Result<()> {
    if install.node || install.config.get("MIKAN_DATABASE_URL").is_some() || release::moves_sqlite(version) {
        return Ok(());
    }
    bail!(
        "mikan {version} no longer moves the database from SQLite: update to mikan {} first, it moves it to PostgreSQL ({KEY_CHANGE_GUIDE} says how since the release key change); nothing was changed",
        release::LAST_SQLITE_MOVE
    )
}

/// Settles whether an update that crosses to v3 may go on with what becomes of the addons, with the admin
/// where one can be asked. None when it may not and has said so.
fn cross(install: &Install, answer: Answer, who: Who, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<Option<Crossing>> {
    // It knows where the addons are from, and the server may be one its admin has stopped.
    docker::postgres_ready().context("start the database, which knows what the addons are")?;
    let survey = survey::here(install, true)?;
    let earlier = plan::read(Path::new(DIR))?;
    if confirm::ignores_bot(&survey, answer) {
        say("--bot is ignored: the addon that has the bot does not stop.");
    }
    let decision = confirm::decide(&survey, answer, who, earlier.as_ref());
    if matches!(decision, Decision::Go(_) | Decision::Ask) && !(survey.moves.is_empty() && survey.stops.is_empty()) {
        say(&text::full(&survey));
    }
    let (go, answer) = match decision {
        Decision::Go(go) => (go, answer),
        Decision::Ask => {
            let Some(go) = confirm::ask(&survey, answer.bot, say, &mut ops::confirm) else {
                say("Nothing was changed.");
                return Ok(None);
            };
            (go, go.answer())
        }
        Decision::Skip(why) => {
            at.skip(why, say);
            return Ok(None);
        }
        Decision::Refuse(why) => bail!(why),
    };
    Ok(Some(Crossing { survey, go, answer }))
}

/// Says what an update to version would do with the addons of a server that waits for the move to v3. Nothing
/// is started or written for it.
fn show_crossing(install: &Install, version: &str, say: &mut dyn FnMut(&str)) {
    let lists = match stage::crosses(&install.config, version) {
        Ok(false) => return,
        Ok(true) => survey::here(install, false).map(|survey| text::full(&survey)),
        Err(why) => Err(why),
    };
    say(&lists.unwrap_or_else(|why| format!("{why:#}")));
}

/// Settles what the update goes to: a signed release found in the index (or the newest one
/// before it, when the server cannot reach it at once), or the image or archive the admin
/// named. none when there is nothing to do, or the question was only `--check`: what there
/// was to say has been said.
fn resolve_target(
    a: &UpdateArgs,
    install: &Install,
    current: &str,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
    upto: Option<&str>,
) -> Result<Option<Target>> {
    // What a node's panel asked for (or an earlier hop of that) is only ever a step up.
    let named = a.named();
    let upto = upto.filter(|_| named.is_none());
    if let Some(upto) = upto {
        match upto_step(current, upto) {
            Step::Refuse(why) => bail!(why),
            Step::Already => {
                say(&format!("mikan {current} is the release asked for."));
                return Ok(None);
            }
            Step::Go => {}
        }
    }
    let target = match named {
        Some(Named::Archive(t)) => {
            say(&format!("Loading {t}"));
            let image = docker::load(t)?;
            let version = setup::image_version(&image)?;
            Target { image, version, manifest: None, ahead: None, moves_from: None }
        }
        Some(Named::Image(t)) => {
            say(&format!("Pulling {t}"));
            docker::pull(t, &mut *progress)?;
            Target { image: t.to_owned(), version: setup::image_version(t)?, manifest: None, ahead: None, moves_from: None }
        }
        None => {
            let found = match upto {
                Some(upto) => {
                    let channel = upto_channel(channel(install), upto);
                    retry_refused(INDEX_TRIES, &mut || std::thread::sleep(INDEX_WAIT), say, upto, || {
                        release::find_upto(current, channel, upto)
                    })?
                }
                None => release::find(Some(current), channel(install))?,
            };
            if let Some(why) = &found.fallback {
                say(&format!("The release index is unavailable ({why}): the latest release on GitHub answers instead."));
            }
            let m = found.manifest;
            if found.unreachable {
                let newest = found.newest.unwrap_or_default();
                if a.check {
                    say(&format!(
                        "mikan {newest} is out, but mikan {current} cannot update to it directly and no release in between is listed."
                    ));
                    return Ok(None);
                }
                bail!("mikan {newest} is out, but mikan {current} cannot update to it directly and no release in between is listed");
            }
            if already_current(&m.version, current, a.check || install.node || docker::panel_healthy()) {
                say(&format!("mikan {current} is the latest release."));
                if !a.check && self_update(&m, say) {
                    follow_new_command(say);
                }
                return Ok(None);
            }
            if a.check {
                match &found.newest {
                    Some(newest) => {
                        say(&format!("mikan {newest} is out, this server runs {current}: it updates through mikan {} first.", m.version))
                    }
                    None => say(&format!("mikan {} is out, this server runs {current}.", m.version)),
                }
                if let Some(notes) = m.notes.get("en") {
                    say(notes);
                }
                show_crossing(install, &m.version, say);
                return Ok(None);
            }
            say(&format!("Updating mikan {current} → {}", m.version));
            Target { image: m.reference(), version: m.version.clone(), manifest: Some(m), ahead: found.newest, moves_from: None }
        }
    };
    if a.check {
        say(&format!("{} is mikan {}; this server runs {current}.", target.image, target.version));
        show_crossing(install, &target.version, say);
        return Ok(None);
    }
    Ok(Some(target))
}

/// Pulls the image of a signed release; one the admin named is here already. The release names its version:
/// an image that says another is not the one that was signed for.
fn pull_release(target: &Target, progress: &mut dyn FnMut(f64)) -> Result<()> {
    let Some(m) = &target.manifest else { return Ok(()) };
    docker::pull(&target.image, progress)?;
    let v = setup::image_version(&target.image)?;
    if v.trim_start_matches('v') != m.version {
        bail!("the image is mikan {v}, the signed release says {}", m.version);
    }
    Ok(())
}

/// Everything that can be refused before anything stops: the room for the move from SQLite
/// (the daily check leaves it for a later night, the admin is told why), the PostgreSQL
/// image and a backup. none when the daily check waits for a later night. crosses: the panel moves to v3.
fn preflight(
    install: &Install,
    crosses: bool,
    daily: bool,
    at: &mut Attempt,
    say: &mut dyn FnMut(&str),
    progress: &mut dyn FnMut(f64),
) -> Result<Option<Plan>> {
    let root = Path::new(DIR);
    let was_postgres = install.config.get("MIKAN_DATABASE_URL").is_some();
    // The move from SQLite cannot be undone once it imported: it starts only with room for
    // it. The daily check leaves it for a later night, the admin is told why.
    let moving = !install.node && !was_postgres;
    if moving && let Err(why) = room_to_move(root) {
        let footing = Footing { node: install.node, was_postgres, daily, schema: None, crosses: false };
        if decide_recovery(Failed::Room, &footing) == Recovery::Skip {
            at.skip(format!("the move to PostgreSQL waits for room: {why}"), say);
            return Ok(None);
        }
        bail!("the move to PostgreSQL needs more room, nothing was changed: {why}");
    }
    if !install.node {
        // Pulled now, not by `compose up` with the panel stopped and no limit on silence.
        say("PostgreSQL 18 image");
        docker::pull_postgres(&mut *progress).context("the PostgreSQL image could not be pulled; nothing was changed")?;
    }

    // A backup that cannot be made stops the update before changing its image or data.
    let kind = match (moving, crosses) {
        (true, _) => backup::PRE_POSTGRES,
        (_, true) => backup::PRE_V3,
        _ => backup::PRE_UPDATE,
    };
    let gate = backup::backup_as(kind, say).context("the backup before the update failed; nothing was changed")?;
    Ok(Some(Plan { was_postgres, kind, gate }))
}

/// Changes things: the data is archived with the panel stopped, the settings and compose file
/// are written for the new image, the database migrates and the containers start. An
/// error that comes out of here is one nothing is to be done about; a step that failed
/// comes out as the outcome, for decide_recovery.
fn apply(install: &mut Install, target: &Target, plan: Plan, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<Outcome> {
    let root = Path::new(DIR);
    let old_compose = fs::read_to_string(root.join("compose.yaml")).context("read the current compose file")?;
    let old_env = install.config.to_env_text()?;
    let mut snapshot = Snapshot { env: old_env, compose: old_compose, saved: plan.gate };
    if let Some(schema) = target.moves_from {
        begin_move(root, &snapshot, schema, target, say)?;
    }
    if !install.node {
        match stop_and_archive(root, plan.kind) {
            Ok(last) => {
                let _ = fs::remove_file(&snapshot.saved);
                snapshot.saved = last;
            }
            Err(e) => return Outcome::failed(Failed::Archive, e, None, snapshot),
        }
    }
    say(&format!("Backup: {}", snapshot.saved.display()));

    // Until the database migrates, the configuration from before can come back as it was.
    match prepare_server(install, target, say) {
        Ok(without) => at.warnings.extend(without),
        Err(e) => return Outcome::failed(Failed::Prepare, e, None, snapshot),
    }
    let mut schema = None;
    if !install.node {
        match migrate(target.moves_from) {
            Ok(change) => schema = change,
            Err(Unanswered { error, moved }) => {
                // The version from before does not run on a database that has moved.
                let step = if moved.is_some() { Failed::Start } else { Failed::Migrate };
                return Outcome::failed(step, error, moved, snapshot);
            }
        }
    }
    if target.moves_from.is_some()
        && let Err(e) = before::no_way_back(root)
    {
        // The next update looks at the schema as well.
        say(&format!("What the server was before is kept still: {e:#}"));
    }
    if let Err(e) = start(install, root) {
        return Outcome::failed(Failed::Start, e, schema, snapshot);
    }
    // The new version runs on config.json and secrets/: a .env from before goes (the
    // update's archive keeps it).
    if let Err(e) = install.config.retire_legacy() {
        say(&format!("Remove {} by hand: {e:#}", root.join(crate::config::LEGACY).display()));
    }
    Ok(Outcome::Running)
}

/// The last that comes before the first change of an update to v3: no command of the mikan from before is left
/// to undo it, and what the server goes back to is on the disk, for the next update should this one be killed.
fn begin_move(root: &Path, now: &Snapshot, schema: u64, target: &Target, say: &mut dyn FnMut(&str)) -> Result<()> {
    processes::end_older(say);
    let before = Before {
        format: plan::FORMAT,
        settings: now.env.clone(),
        compose: now.compose.clone(),
        schema,
        release: target.version.clone(),
        image: target.image.clone(),
    };
    before::begin(root, &before).context("what the server goes back to could not be kept; nothing was changed")
}

/// Stops the panel and archives its data. The archive to go back to holds every payment and bot
/// update accepted until the old process shut down (SQLite with its WAL, PostgreSQL dumped now); the
/// one of preflight proved a backup can be made while nothing had changed yet, and goes. A stop that
/// fails (Ctrl+C ends the command that runs, signals.rs) may have stopped the panel: it is a failed
/// step like the archive, and the panel runs again.
fn stop_and_archive(root: &Path, kind: &'static str) -> Result<PathBuf> {
    docker::compose_run(&["stop", "panel"])?;
    backup::archive_stopped(root, kind, true)
}

/// Has the settings, compose.yaml, the database's service and addons v3 ready for the new version. Where
/// a panel that moves to v3 goes on without them the reason is given back.
fn prepare_server(install: &mut Install, target: &Target, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
    prepare_settings(&mut install.config, target)?;
    let without = if target.moves_from.is_some() {
        prepare::prepare(&mut install.config, say)?
    } else {
        if !install.node && release::is_v3(&target.version) {
            keep_addons(&mut install.config, say)?;
        }
        None
    };
    docker::ensure_compose(Path::new(DIR), &install.config)?;
    if !install.node {
        docker::postgres_ready()?;
    }
    let without = without.map(|why| format!("addons do not run on this server: {why}. Once this is put right: mikan addon v3 on"));
    Ok(without.inspect(|why| say(why)))
}

/// Puts what addons v3 run on back where something of it is gone, or switches them on where the server
/// could not have them before. Those the admin has switched off stay off.
fn keep_addons(config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    let needed = has_addons(config);
    if (enabled(config) || !enable::ever_on(config))
        && let Some(why) = enable::keep_on(config, None, needed, say)?
    {
        say(&format!("Addons do not run on this server: {why}"));
    }
    Ok(())
}

/// Whether this server has an addon of v3. A state that does not read may have some.
fn has_addons(config: &Config) -> bool {
    enabled(config) && state::has_installs(Path::new(DIR)).unwrap_or(true)
}

/// A migration that did not say it is done.
struct Unanswered {
    error: anyhow::Error,
    /// The versions of the schema before and after, where the answer was lost once the database had moved.
    moved: Option<(u64, u64)>,
}

/// Moves the database to the schema of the new version and returns its version before and after, as far
/// as the new version tells it. from is the one before where it is known: after an error the database is
/// asked for the one it has.
fn migrate(from: Option<u64>) -> std::result::Result<Option<(u64, u64)>, Unanswered> {
    docker::database(&["migrate"]).map(|out| schema_change(&String::from_utf8_lossy(&out.stdout))).map_err(|error| {
        // Where to go from here is told by the answers, which a second Ctrl+C is not to take away.
        let _back = signals::steadfast();
        // Until it has ended the migration may commit, and no panel starts beside it.
        let ended = docker::end_database();
        let now = from.filter(|_| ended.is_ok()).and_then(|_| facts::read().ok()).map(|facts| facts.schema);
        Unanswered { error, moved: from.zip(now).filter(|(from, now)| from != now) }
    })
}

/// Puts into config what the new version runs on: its image and version, and what a panel needs
/// and has not yet, the credentials of its database and, with addons v3 on, the key of their
/// secrets.
fn prepare_settings(config: &mut Config, target: &Target) -> Result<()> {
    if config.kind() != Kind::Node {
        setup::postgres_env(config)?;
        setup::addon_master_key_env(config)?;
    }
    config.set("MIKAN_IMAGE", &target.image)?;
    config.set("MIKAN_VERSION", &target.version)
}

/// The new version is up: the data is sealed, the units and the installer follow, the addons of before v3
/// make way for those of v3, and the next hop of the chain starts.
fn finish(install: &Install, target: Target, daily: bool, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<()> {
    seal_when_current(Path::new(DIR), &install.config, say);
    say(&format!("mikan {} is running.", target.version));
    if let Some(m) = &target.manifest
        && self_update(m, say)
    {
        follow_new_command(say);
    } else if let Err(e) = host::install_units(!install.node) {
        say(&format!("No automatic updates: {e:#}"));
    }
    if is_moving(install) {
        // The panel may take minutes for its part. Whoever ends the wait for it leaves its card with the update
        // done and not with one that runs for ever.
        report(install, Phase::Ok, &at.version, &at.from, "");
    }
    // A later release may not know of the move to v3 any more: it waits until that is over.
    let moved = adopt::settle(install, say);
    at.warnings.extend(moved.warnings);
    next_hop(target.ahead.as_deref().filter(|_| moved.complete), daily, at, say)
}

/// next_hop after a command this one has handed the update to, unless the move to v3 is not over.
fn hop_on(ahead: Option<&str>, daily: bool, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<()> {
    let moving = is_moving(&Install::load()?);
    next_hop(ahead.filter(|_| !moving), daily, at, say)
}

/// Whether the panel is of v3 and the move of its addons is not over.
fn is_moving(install: &Install) -> bool {
    stage::here(Path::new(DIR), &install.config).is_ok_and(|stage| stage == Stage::Moving)
}

/// Retry an unhealthy release with the same version, but never turn a stale signed
/// manifest into an automatic downgrade just because the current panel is unhealthy.
fn already_current(latest: &str, current: &str, healthy_or_check: bool) -> bool {
    release::newer(current, latest) || (!release::newer(latest, current) && healthy_or_check)
}

/// Starts the containers on the current settings and waits for them.
fn start(install: &Install, root: &Path) -> Result<()> {
    panelfs::own_dirs(root, install.kind())?;
    docker::up(install.kind())?;
    setup::wait_ready(install.node_port(), Duration::from_secs(90))
}

/// The schema versions `mikan database migrate` reports: before and after it ran.
fn schema_change(out: &str) -> Option<(u64, u64)> {
    let line = out.lines().find_map(|l| l.trim().strip_prefix("PostgreSQL schema version: "))?;
    let (from, to) = line.split_once(" -> ")?;
    Some((from.trim().parse().ok()?, to.trim().parse().ok()?))
}

/// What the move from SQLite to PostgreSQL needs before anything stops: disk for the
/// archives, the dump and the new database (three times the panel's data, at least
/// 1 GiB) where mikan and Docker keep them, and memory for PostgreSQL beside the panel.
fn room_to_move(root: &Path) -> std::result::Result<(), String> {
    let data = crate::system::tree_bytes(&root.join("data/panel"));
    let docker_dir = Path::new("/var/lib/docker");
    let free = [root, docker_dir].into_iter().filter(|p| p.exists()).filter_map(crate::system::disk_free_bytes).min();
    move_fits(free, crate::system::mem_available_mb(), data)
}

fn move_fits(free: Option<u64>, mem_mb: Option<u64>, data: u64) -> std::result::Result<(), String> {
    let need = data.saturating_mul(3).max(1 << 30);
    if let Some(free) = free
        && free < need
    {
        return Err(format!("{} MB of free disk, {} MB needed (three times data/panel, at least 1 GB)", free >> 20, need >> 20));
    }
    if let Some(mb) = mem_mb
        && mb < 512
    {
        return Err(format!("{mb} MB of memory available, 512 MB needed for PostgreSQL beside the panel"));
    }
    Ok(())
}

/// data/ becomes root's once no container can mount all of it: with the current
/// compose.yaml. An older one (the migration failed) would be locked out of its data.
fn seal_when_current(root: &Path, config: &Config, say: &mut dyn FnMut(&str)) {
    let current = docker::compose_text(config).ok();
    if fs::read_to_string(root.join("compose.yaml")).is_ok_and(|c| current.as_deref() == Some(c.as_str()))
        && let Err(e) = panelfs::seal(root)
    {
        say(&format!("data/ stays as it was: {e:#}"));
    }
}

/// Brings the server's own files to what this installer writes: the units, and
/// compose.yaml, whose change recreates the containers (they mount their own data only
/// and have limits since 0.4.4). A server stopped by its admin stays stopped.
pub fn converge(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let install = Install::load()?;
    stage::refuse(&install.config, "mikan post-update")?;
    let root = Path::new(DIR);
    // The pool of ports the panel moves a blocked inbound to may have grown since the
    // install opened it, and a node installed before public node certificates lacks port 80:
    // ufw gets them again (a rule it has is left as it is). A panel alone needs 80 alone.
    if install.ufw()
        && crate::system::ufw_active()
        && let Err(e) = host::rules(install.kind(), None).iter().try_for_each(|r| host::allow(r))
    {
        let (what, them) = if install.kind().runs_node() { ("port 80 and the ports of the pool", "them") } else { ("port 80", "it") };
        say(&format!("ufw did not take {what} ({e:#}): open {them} yourself"));
    }
    if !install.node && install.config.get("MIKAN_DATABASE_URL").is_none() {
        // post-update must never activate the PostgreSQL compose over a live SQLite
        // installation. `update` is the only operation that performs the cutover.
        say("This SQLite installation needs mikan update before its compose file can change.");
        return Ok(());
    }
    // Where systemd is: a server without it has no units to bring up to date.
    if Path::new("/run/systemd/system").exists() && !host::units_current(!install.node) {
        match host::install_units(!install.node) {
            Ok(()) => say("The update units are the current ones."),
            Err(e) => say(&format!("No automatic updates: {e:#}")),
        }
    }
    let running = docker::services().is_ok_and(|s| s.iter().any(|s| s.state == "running"));
    let mut install = install;
    // A server of before config.json moves its settings here: the files first (the new
    // compose.yaml mounts them), .env once the containers run on them.
    let moving = install.config.legacy();
    let Some(old) = docker::ensure_compose(root, &install.config)? else {
        if running {
            // compose.yaml is already the current one: data/ may be sealed, .env may go.
            let _ = panelfs::seal(root);
            if moving {
                install.config.retire_legacy()?;
            }
        }
        return Ok(());
    };
    say("compose.yaml is the current one: each container mounts only its own data (the previous file is compose.yaml.old)");
    if !running {
        return Ok(());
    }
    let _critical = signals::critical();
    let started = start(&install, root);
    if let Err(e) = started {
        let _back = signals::steadfast();
        say(&format!("The containers do not start with the new compose.yaml: {e:#}; putting the previous one back"));
        docker::put_compose(root, &old)?;
        start(&install, root).context("the previous compose.yaml does not start either")?;
        bail!("the new compose.yaml did not start: {e:#}");
    }
    if moving {
        install.config.retire_legacy()?;
        say("The settings are in config.json and the secrets in secrets/ now: .env is gone (the last update's backup keeps it)");
    }
    panelfs::seal(root)
}

/// After the command was replaced by a newer one, the newer one finishes the work with its
/// own idea of the units and compose.yaml: it runs under this command's lock.
fn follow_new_command(say: &mut dyn FnMut(&str)) {
    let done = Command::new(host::BIN).arg("post-update").env(lock::HELD_ENV, "1").status();
    if !done.is_ok_and(|s| s.success()) {
        say("The new mikan command could not finish setting up: run `mikan update` once more.");
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::ADDON_MASTER_KEY;

    #[test]
    fn schema_change_is_read_from_the_migrate_report() {
        let out = "PostgreSQL schema version: 1 -> 1\nSQLite import verified: 31 tables; original SQLite preserved\n";
        assert_eq!(schema_change(out), Some((1, 1)));
        assert_eq!(schema_change("PostgreSQL schema version: 1 -> 2\n"), Some((1, 2)));
        assert_eq!(schema_change("PostgreSQL schema is ready; no legacy SQLite database\n"), None);
        assert_eq!(schema_change("PostgreSQL schema version: one -> 2\n"), None);
    }

    fn target() -> Target {
        Target { image: "new-image".into(), version: "0.5.4.0".into(), manifest: None, ahead: None, moves_from: None }
    }

    // Without addons v3 an update prepares what it always did: the image and the version, and the
    // database's credentials of a panel that has none. A node is no server of addons, whatever its
    // settings say.
    #[test]
    fn without_addons_v3_an_update_prepares_what_it_always_did() {
        for settings in [
            "MIKAN_DATABASE_URL=postgresql://mikan:pw@localhost/mikan\nMIKAN_IMAGE=old-image\nMIKAN_POSTGRES_PASSWORD=pw\nMIKAN_VERSION=0.5.3.1\nPANEL_PORT=2053\n",
            "MIKAN_ADDONS_V3=on\nMIKAN_IMAGE=old-image\nMIKAN_MODE=node\nMIKAN_VERSION=0.5.3.1\nNODE_API_PORT=25305\n",
        ] {
            let mut config = Config::from_env_text("x", settings).unwrap();
            prepare_settings(&mut config, &target()).unwrap();
            let want = settings.replace("old-image", "new-image").replace("0.5.3.1", "0.5.4.0");
            assert_eq!(config.to_env_text().unwrap(), want);
        }
        let mut sqlite = Config::from_env_text("x", "MIKAN_IMAGE=old-image\nMIKAN_VERSION=0.4.4\n").unwrap();
        prepare_settings(&mut sqlite, &target()).unwrap();
        assert!(sqlite.get("MIKAN_POSTGRES_PASSWORD").is_some() && sqlite.get("MIKAN_DATABASE_URL").is_some());
        assert_eq!(sqlite.get(ADDON_MASTER_KEY), None);
    }

    // With addons v3 on an update makes the key of their secrets, and the update after it keeps it.
    #[test]
    fn with_addons_v3_an_update_makes_the_master_key_once() {
        let mut config = Config::from_env_text("x", "MIKAN_ADDONS_V3=on\nMIKAN_IMAGE=old-image\nMIKAN_VERSION=0.5.3.1\n").unwrap();
        prepare_settings(&mut config, &target()).unwrap();
        let key = config.get(ADDON_MASTER_KEY).unwrap().to_owned();
        prepare_settings(&mut config, &target()).unwrap();
        assert_eq!(config.get(ADDON_MASTER_KEY), Some(key.as_str()));
    }

    #[test]
    fn the_move_to_postgres_needs_disk_and_memory() {
        const GIB: u64 = 1 << 30;
        assert!(move_fits(Some(2 * GIB), Some(1024), 100 << 20).is_ok());
        assert!(move_fits(None, None, 100 << 20).is_ok(), "what cannot be read does not stop it");
        let small = move_fits(Some(900 << 20), Some(1024), 1 << 20).unwrap_err();
        assert!(small.contains("1024 MB needed"), "at least 1 GiB: {small}");
        assert!(move_fits(Some(5 * GIB), Some(1024), 2 * GIB).unwrap_err().contains("6144 MB needed"), "three times the data");
        assert!(move_fits(Some(5 * GIB), Some(400), 1 << 20).unwrap_err().contains("400 MB of memory"));
    }

    #[test]
    fn failed_current_release_is_retryable_but_old_manifests_never_downgrade() {
        assert!(!already_current("0.5.0.1", "0.5.0.1", false));
        assert!(already_current("0.5.0.1", "0.5.0.1", true));
        assert!(already_current("0.5.0.0", "0.5.0.1", false));
        assert!(already_current("0.5.0.0", "0.5.0.1", true));
        assert!(!already_current("0.5.0.2", "0.5.0.1", true));
    }
}
