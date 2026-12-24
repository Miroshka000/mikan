//! The host's part of the move once the panel of v3 runs (§16.5, steps 10 to 14). The panel carries the plan
//! out in its database and makes its mark; not before that does the host change anything of the addons:
//!
//!   the requests the panel from before v3 has left go, unanswered by the mikan of that release; so do, at
//!   the end, those the panel of v3 has made meanwhile
//!   the mark is waited for
//!   the state: what went over leaves it, and the rest stays as stopped, without a token
//!   the containers of before go, and with them the file that has their tokens
//!   want.json is applied: the addons of v3 start, all at once
//!   the network of before and ufw's door to it go
//!
//! Every step finds what is done already, and the plan says that the host is in the middle of it
//! (Phase::Changing) until the last one is. So whatever cuts this short, the next advance ends it: that of
//! the next mikan addon apply, which the panel asks for, or of mikan update.

use std::collections::BTreeMap;
use std::path::Path;
use std::thread;
use std::time::Duration;

use anyhow::{Result, anyhow};

use super::plan::{self, Phase, Plan};
use super::stage::{self, Stage};
use super::status::{self, Install, Outcome, State};
use super::{legacy, outcome, requests};
use crate::DIR;
use crate::addon::r#gen::{StateInstall, WantInstall};
use crate::addon::v3::want::Want;
use crate::addon::v3::{self, Net, enabled, features};
use crate::addon::{save_moved, valid_id};
use crate::config::Config;
use crate::lock::{self, Wait};
use crate::ops::Install as Server;

/// How long an update waits for the mark of the panel. The move goes on without it as well.
const MARK_WAIT: Duration = Duration::from_secs(10 * 60);

/// How often it is looked for.
const LOOK_EVERY: Duration = Duration::from_secs(1);

/// How far the host's part has come.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Stand {
    /// Nothing is left to do.
    Over,
    /// The panel has not made its mark.
    Waits,
    /// The panel has no plan, or no use for the one there is, for this code; it may be empty.
    NeedsPlan(String),
    /// Something of the addons of before v3 could not be taken away.
    LeftBehind,
}

#[derive(Debug)]
pub struct Progress {
    pub stand: Stand,
    /// How want.json was applied; None where it was not.
    pub applied: Option<Result<()>>,
    /// What the admin is to know, a sentence each.
    pub warnings: Vec<String>,
    /// The addons that did not go over, which the panel tries again.
    failed: usize,
}

/// What an update ends with.
#[derive(Debug)]
pub struct Settled {
    /// For the terminal, where they have been said, and for the card of the panel (outcome::one_line).
    pub warnings: Vec<String>,
    /// The move is over. Until it is, no further release is gone on to: it may not know of the move.
    pub complete: bool,
}

/// Ends the update of server, whose panel runs: goes on with the move, where there is one, and waits for the
/// panel to do its part. The caller holds the shared lock.
pub fn settle(server: &Server, say: &mut dyn FnMut(&str)) -> Settled {
    if server.node {
        return Settled { warnings: Vec::new(), complete: true };
    }
    let settled = Settled::of(advance(say, MARK_WAIT));
    settled.warnings.iter().for_each(|warning| say(warning));
    settled
}

impl Settled {
    fn of(progress: Result<Progress>) -> Self {
        let progress = match progress {
            Ok(progress) => progress,
            Err(e) => return Self { warnings: vec![outcome::undone(&e)], complete: false },
        };
        let mut warnings = progress.warnings;
        let failed_start = progress.applied.and_then(Result::err);
        warnings.extend(failed_start.as_ref().map(outcome::undone));
        Self { warnings, complete: progress.stand == Stand::Over && progress.failed == 0 && failed_start.is_none() }
    }
}

impl Progress {
    fn at(stand: Stand, warnings: Vec<String>) -> Self {
        Self { stand, applied: None, warnings, failed: 0 }
    }
}

/// Goes on with the move of this server as far as it goes, and waits for the mark of the panel up to wait.
/// Where there is no move it does nothing. After an error the next one takes it up again.
pub fn advance(say: &mut dyn FnMut(&str), wait: Duration) -> Result<Progress> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let root = Path::new(DIR);
    let config = Config::load(root)?;
    if stage::here(root, &config)? != Stage::Moving {
        return Ok(Progress::at(Stand::Over, Vec::new()));
    }
    go_on(&mut Here { config }, root, wait, say)
}

/// What the steps ask of a server; a test has one of its own.
trait Site {
    fn rest(&mut self, pause: Duration);
    /// What the host can do of addons v3; None where they are off.
    fn features(&mut self, say: &mut dyn FnMut(&str)) -> Result<Option<Vec<String>>>;
    fn take_down(&mut self) -> Result<()>;
    fn apply(&mut self, say: &mut dyn FnMut(&str)) -> Result<()>;
    /// Gives the containers that keep the network, none when it is gone.
    fn drop_network(&mut self) -> Result<Vec<String>>;
    fn close_door(&mut self, say: &mut dyn FnMut(&str));
}

struct Here {
    config: Config,
}

impl Site for Here {
    fn rest(&mut self, pause: Duration) {
        thread::sleep(pause);
    }

    fn features(&mut self, say: &mut dyn FnMut(&str)) -> Result<Option<Vec<String>>> {
        enabled(&self.config).then(|| features::seen(&self.config, say)).transpose()
    }

    fn take_down(&mut self) -> Result<()> {
        legacy::take_down(Path::new(DIR))
    }

    fn apply(&mut self, say: &mut dyn FnMut(&str)) -> Result<()> {
        v3::apply::here(say)
    }

    fn drop_network(&mut self) -> Result<Vec<String>> {
        legacy::drop_network()
    }

    fn close_door(&mut self, say: &mut dyn FnMut(&str)) {
        legacy::close_door(say);
    }
}

fn go_on(site: &mut dyn Site, root: &Path, wait: Duration, say: &mut dyn FnMut(&str)) -> Result<Progress> {
    // The panel from before may come back to its addons still.
    if let Some(why) = stage::cut_short(root)? {
        return Ok(Progress::at(Stand::Waits, vec![why]));
    }
    let Some(plan) = plan::read(root)?.filter(|plan| plan.phase == Some(Phase::Changing)) else {
        let code = status::read(root).ok().flatten().map(|mark| mark.code).unwrap_or_default();
        return Ok(needs_plan(code));
    };
    empty_queue(root, say);
    // A panel without addons v3 carries no plan out and makes no mark: on such a server every addon stops,
    // which the admin has confirmed.
    let heard = if enabled(&Config::load(root)?) {
        listen(site, root, &plan, wait, say)
    } else if plan.adopt.is_empty() && plan.install.is_empty() {
        Heard::Word(Word { installs: Ok(BTreeMap::new()), want: None })
    } else {
        Heard::Nothing(Some(anyhow!("addons v3 are off on this server")))
    };
    let progress = match heard {
        Heard::Word(word) => carry_out(site, root, &word, say),
        Heard::Refusal(code) => Ok(needs_plan(code)),
        Heard::Nothing(why) => Ok(Progress::at(Stand::Waits, vec![outcome::no_mark(why.as_ref())])),
    };
    // Until it hears that this host runs addons v3, the panel may ask for one of before by itself.
    empty_queue(root, say);
    progress
}

fn needs_plan(code: String) -> Progress {
    let warning = outcome::needs_plan(&code);
    Progress::at(Stand::NeedsPlan(code), vec![warning])
}

/// Takes the requests of the panel from before v3 out of its queue. The mikan that handed the update over
/// looks there once this one ends, and would write its own state over that of v3.
fn empty_queue(root: &Path, say: &mut dyn FnMut(&str)) {
    if let Err(e) = requests::refuse_all(root, say) {
        say(&format!("A request of the panel of before was not read: {e:#}"));
    }
}

/// What the panel has done by the plan.
struct Word {
    /// What became of each addon; Err when the mark does not say it any more: one of them needs another plan,
    /// for this code, and the panel asks for it in the same place.
    installs: Result<BTreeMap<String, Install>, String>,
    /// A want.json with all that went over; None where addons v3 are off.
    want: Option<Want>,
}

impl Word {
    fn went_over(&self, iid: &str) -> bool {
        match &self.installs {
            Ok(installs) => installs.get(iid).is_some_and(|install| matches!(install.outcome, Outcome::Moved | Outcome::PendingConsent)),
            Err(_) => self.want.as_ref().is_some_and(|want| want.names(iid)),
        }
    }

    fn warnings(&self) -> Vec<String> {
        match &self.installs {
            Ok(installs) => outcome::of_installs(installs),
            Err(code) => vec![outcome::needs_plan(code)],
        }
    }

    /// Where the move stands once this host has done its part of it.
    fn stand(&self) -> Stand {
        self.installs.as_ref().err().map_or(Stand::Over, |code| Stand::NeedsPlan(code.clone()))
    }

    /// The addons that are to run now that they went over.
    fn brought(&self) -> impl Iterator<Item = &str> {
        let to_run = |wanted: &WantInstall| wanted.run;
        let wanted = self.want.iter().flat_map(Want::installs).filter(move |(_, wanted)| wanted.as_ref().is_ok_and(to_run));
        wanted.map(|(iid, _)| iid).filter(|iid| valid_id(iid) && self.went_over(iid))
    }
}

enum Heard {
    Word(Word),
    /// The panel has carried nothing out, for this code.
    Refusal(String),
    /// Nothing so far; why what is there does not read, if it does not.
    Nothing(Option<anyhow::Error>),
}

/// Waits for the panel to answer to plan.
fn listen(site: &mut dyn Site, root: &Path, plan: &Plan, wait: Duration, say: &mut dyn FnMut(&str)) -> Heard {
    let mut waited = Duration::ZERO;
    loop {
        let heard = look(root, plan).unwrap_or_else(|e| Heard::Nothing(Some(e)));
        if !matches!(heard, Heard::Nothing(_)) || waited >= wait {
            return heard;
        }
        if waited.is_zero() {
            say("The panel moves the addons to v3: waiting for it.");
        }
        site.rest(LOOK_EVERY);
        waited += LOOK_EVERY;
    }
}

/// A mark that names another plan is of an earlier try, or of nobody's.
fn look(root: &Path, plan: &Plan) -> Result<Heard> {
    let Some(mark) = status::read(root)?.filter(|mark| mark.plan_id == plan.id) else { return Ok(Heard::Nothing(None)) };
    let want = Want::load(root)?;
    let is_since = |want: &Want, at: i64| i64::try_from(want.r#gen).is_ok_and(|r#gen| r#gen >= at);
    match (mark.state, want) {
        (State::Done, Some(want)) if is_since(&want, mark.want_gen) => {
            Ok(Heard::Word(Word { installs: Ok(mark.installs), want: Some(want) }))
        }
        (State::Done, _) => Err(anyhow!("the panel has marked the move as done without a want.json for it")),
        // The panel writes no want.json before every addon of the plan is settled, so there is one that is
        // younger than the plan when it was carried out.
        (State::NeedPlan, Some(want)) if is_since(&want, plan.at) => Ok(Heard::Word(Word { installs: Err(mark.code), want: Some(want) })),
        (State::NeedPlan, _) => Ok(Heard::Refusal(mark.code)),
    }
}

fn carry_out(site: &mut dyn Site, root: &Path, word: &Word, say: &mut dyn FnMut(&str)) -> Result<Progress> {
    let features = site.features(say)?;
    let entries = legacy::entries(root)?;
    save_moved(root, legacy::stopped(entries, |iid| word.went_over(iid)), features)?;
    let failed = word.installs.iter().flatten().filter(|(_, install)| install.outcome == Outcome::Failed).count();
    let mut warnings = word.warnings();

    // A small server has no room for both, so those of before go first. When they do not, payments are not to
    // wait for that.
    let down = site.take_down();
    let applied = site.apply(say);
    if applied.is_ok() {
        warnings.extend(outcome::not_up(word.brought(), &installed(root)?));
    }
    let gone = down.and_then(|()| site.drop_network());
    site.close_door(say);
    let stand = match gone {
        Ok(others) => {
            if !others.is_empty() {
                say(&format!("The network mikan-addons stays, as others are on it: {}", others.join(", ")));
            }
            plan::set_phase(root, Phase::Moved)?;
            word.stand()
        }
        Err(e) => {
            warnings.push(outcome::left_behind(&e));
            Stand::LeftBehind
        }
    };
    Ok(Progress { stand, applied: Some(applied), warnings, failed })
}

/// The installations of protocol 3 the state has; none where addons v3 are off.
fn installed(root: &Path) -> Result<BTreeMap<String, StateInstall>> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        return Ok(BTreeMap::new());
    }
    Ok(v3::state::load(root, &Net::from_config(&config)?)?.v3.installs)
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::panic::{AssertUnwindSafe, catch_unwind};
    use std::path::PathBuf;

    use anyhow::bail;
    use serde_json::{Value, json};

    use super::*;
    use crate::addon::v3::fixture;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::panelfs;
    use crate::testdir::file;

    const PLAN: &str = include_str!("../../../testdata/addons-v3/migrate/transition/plan.json");
    const DONE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/status.json");
    const NEED_PLAN: &str = include_str!("../../../testdata/addons-v3/migrate/transition/need-plan.json");
    const BEFORE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json");
    const AFTER: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-moved.json");

    fn read(text: &str) -> Value {
        serde_json::from_str(text).unwrap()
    }

    /// A server whose panel of v3 has just come up, with the addons of state-v2.json and the plan of the
    /// examples, and what Docker does there.
    struct Server {
        root: PathBuf,
        calls: Vec<&'static str>,
        /// The step that fails, and the one the command is killed at.
        fails: &'static str,
        killed: &'static str,
        /// Containers of others on the network.
        others: Vec<String>,
        /// The panel is done after so many looks at its mark; 0: it was, or never is.
        done_after: usize,
        /// The panel asks for an addon of before while its mark is waited for.
        asks: bool,
        looks: usize,
        said: Vec<String>,
    }

    impl Server {
        #[track_caller]
        fn new(name: &str) -> Self {
            let (root, _) = fixture::server(&format!("adopt-{name}"), "172.30.0.0/24");
            for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
                file(&root, &path, BEFORE);
            }
            put_plan(&root, read(PLAN));
            let (calls, others, said) = (Vec::new(), Vec::new(), Vec::new());
            Self { root, calls, fails: "", killed: "", others, done_after: 0, asks: false, looks: 0, said }
        }

        fn step(&mut self, step: &'static str) -> Result<()> {
            assert_ne!(self.killed, step, "killed");
            self.calls.push(step);
            if self.fails == step {
                bail!("{step} hangs");
            }
            Ok(())
        }

        fn go_on(&mut self, wait: u64) -> Result<Progress> {
            let (root, mut said) = (self.root.clone(), Vec::new());
            let progress = go_on(self, &root, Duration::from_secs(wait), &mut |line| said.push(line.to_owned()));
            self.said = said;
            progress
        }

        /// Both copies of the state, which are one text.
        #[track_caller]
        fn state(&self) -> String {
            let text = fs::read_to_string(self.root.join(ROOT_STATE)).unwrap();
            assert_eq!(fs::read_to_string(self.root.join(PANEL_DIR).join("state.json")).unwrap(), text);
            text
        }

        fn phase(&self) -> Option<Phase> {
            plan::read(&self.root).unwrap().unwrap().phase
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    impl Site for Server {
        fn rest(&mut self, _: Duration) {
            self.looks += 1;
            if self.asks {
                request(&self.root);
            }
            if self.looks == self.done_after {
                done(&self.root);
            }
        }

        fn features(&mut self, _: &mut dyn FnMut(&str)) -> Result<Option<Vec<String>>> {
            self.step("features")?;
            let on = enabled(&Config::load(&self.root)?);
            Ok(on.then(|| vec!["addons-v3".into(), "bridge-subnet".into()]))
        }

        fn take_down(&mut self) -> Result<()> {
            assert!(!self.state().contains("token"), "what calls the addons has let go of them first");
            self.step("down")
        }

        /// The addon that went over starts.
        fn apply(&mut self, _: &mut dyn FnMut(&str)) -> Result<()> {
            self.step("apply")?;
            let mut state = read(&self.state());
            state["installs"] = read(AFTER)["installs"].clone();
            for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
                file(&self.root, &path, &state.to_string());
            }
            Ok(())
        }

        fn drop_network(&mut self) -> Result<Vec<String>> {
            self.step("network")?;
            Ok(self.others.clone())
        }

        fn close_door(&mut self, _: &mut dyn FnMut(&str)) {
            let _ = self.step("door");
        }
    }

    const QUEUE: &str = "data/panel/addons/requests";

    /// A request of the panel's for an addon of before v3.
    fn request(root: &Path) {
        file(root, &format!("{QUEUE}/0000000001-crm.json"), r#"{"action":"remove","id":"crm","at":"x"}"#);
    }

    /// The host's own plan, in the middle of the move.
    fn put_plan(root: &Path, mut plan: Value) {
        plan["phase"] = json!("changing");
        let path = root.join("addons/v3/plan.json");
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        panelfs::write_root(&path, plan.to_string().as_bytes()).unwrap();
    }

    fn mark(root: &Path, text: &str) {
        file(root, &format!("{PANEL_DIR}/v3/status.json"), text);
    }

    /// The panel's want.json with yookassa, made at this moment.
    fn want(root: &Path, r#gen: u64) {
        let yookassa = json!({"ref": "getmikan/yookassa", "version": "3.0.0", "tier": "official", "source_kind": "catalog",
            "digest": format!("sha256:{}", "5".repeat(64)), "manifest_sha256": "4".repeat(64), "rev": 1, "holder": false, "run": true});
        let want = json!({"format": 1, "gen": r#gen, "installs": {"yookassa": yookassa}});
        file(root, &format!("{PANEL_DIR}/v3/want.json"), &want.to_string());
    }

    /// The panel has carried the plan out, as in the examples.
    fn done(root: &Path) {
        want(root, read(DONE)["want_gen"].as_u64().unwrap());
        mark(root, DONE);
    }

    const STEPS: [&str; 5] = ["features", "down", "apply", "network", "door"];

    #[test]
    fn nothing_changes_before_the_mark_of_the_panel() {
        let with = |text: &str, key: &str, value: Value| {
            let mut doc = read(text);
            doc[key] = value;
            doc.to_string()
        };
        let foreign = json!("0".repeat(32));
        let waits = Stand::Waits;
        let refused = |code: &str| Stand::NeedsPlan(code.into());
        for (name, marked, stand) in [
            ("none", None, &waits),
            ("of another plan", Some(with(DONE, "plan_id", foreign.clone())), &waits),
            ("another plan is refused", Some(with(NEED_PLAN, "plan_id", foreign)), &waits),
            ("does not read", Some("{".into()), &waits),
            ("no want.json for it", Some(DONE.into()), &waits),
            ("the plan is refused", Some(NEED_PLAN.into()), &refused("catalog_stale")),
        ] {
            let mut server = Server::new("no-mark");
            if let Some(text) = marked {
                mark(&server.root, &text);
                want(&server.root, 1_000);
            }
            let progress = server.go_on(3).unwrap();
            assert_eq!((&progress.stand, server.calls.as_slice(), server.phase()), (stand, &[][..], Some(Phase::Changing)), "{name}");
            assert!(progress.applied.is_none() && progress.warnings.len() == 1, "{name}: {:?}", progress.warnings);
            assert_eq!(server.looks, if stand == &Stand::Waits { 3 } else { 0 }, "{name}");
            assert_eq!(server.state(), BEFORE, "{name}");
        }
    }

    #[test]
    fn the_mark_is_acted_on_when_it_comes() {
        let mut server = Server::new("late");
        server.done_after = 4;
        let progress = server.go_on(600).unwrap();
        assert_eq!((progress.stand, server.looks, server.calls.as_slice()), (Stand::Over, 4, &STEPS[..]));
        assert_eq!(server.said.len(), 1, "{:?}", server.said);
        assert_eq!(server.phase(), Some(Phase::Moved));
        let (state, after) = (read(&server.state()), read(AFTER));
        assert_eq!(state["adapters"].as_object().unwrap().keys().collect::<Vec<_>>(), ["crm", "cryptobot", "shop-bot"]);
        assert_eq!((&state["host_features"], &state["bridge"]), (&json!(["addons-v3", "bridge-subnet"]), &after["bridge"]));
        for gone in ["token", "listen\"", "panel_api", "\"request\""] {
            assert!(!server.state().contains(gone), "{gone}");
        }
        let told = progress.warnings.join("\n");
        assert_eq!(progress.warnings.len(), 2, "{told}");
        assert!(told.contains("cryptobot has not moved") && told.contains("telegram has moved to v3 and waits"), "{told}");

        // and again: Docker is not asked
        server.calls.clear();
        server.go_on(0).unwrap();
        assert!(server.calls.is_empty() && stage::left(&server.root).unwrap().is_empty());
    }

    // The mark was written over with the wish for another plan before this host has seen it: what went over
    // is in want.json, and it is told from a want.json of before the plan by its age.
    #[test]
    fn what_went_over_is_known_without_its_mark() {
        let mut server = Server::new("asked");
        mark(&server.root, NEED_PLAN);
        let at = read(PLAN)["at"].as_u64().unwrap();
        want(&server.root, at - 1);
        assert_eq!(server.go_on(0).unwrap().stand, Stand::NeedsPlan("catalog_stale".into()));
        assert_eq!(server.state(), BEFORE);
        want(&server.root, at + 1);
        let progress = server.go_on(0).unwrap();
        assert_eq!((progress.stand, server.phase()), (Stand::NeedsPlan("catalog_stale".into()), Some(Phase::Moved)));
        let state = read(&server.state());
        assert_eq!(state["adapters"].as_object().unwrap().keys().collect::<Vec<_>>(), ["crm", "cryptobot", "shop-bot", "telegram"]);
    }

    // The kernel may have nothing addons v3 could run on. Its panel makes no mark, and what the admin has
    // confirmed is done without it; what was to go over waits for addons v3.
    #[test]
    fn without_addons_v3_the_addons_stop_by_the_plan() {
        let mut server = Server::new("off");
        file(&server.root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        assert_eq!((server.go_on(600).unwrap().stand, server.looks, server.state().as_str()), (Stand::Waits, 0, BEFORE));
        let mut plan = read(PLAN);
        (plan["adopt"], plan["install"]) = (json!([]), json!([]));
        put_plan(&server.root, plan);
        let progress = server.go_on(600).unwrap();
        assert_eq!((progress.stand, server.looks, server.phase()), (Stand::Over, 0, Some(Phase::Moved)));
        assert!(progress.warnings.is_empty() && stage::left(&server.root).unwrap().is_empty(), "{:?}", progress.warnings);
    }

    // Docker hangs over the old containers: the addons of v3 start all the same, and the next time the rest
    // is done. Containers of others on the network are no reason to come back for it.
    #[test]
    fn what_could_not_be_taken_away_is_taken_later() {
        for fails in ["down", "network"] {
            let mut server = Server::new("left-behind");
            done(&server.root);
            server.fails = fails;
            let progress = server.go_on(0).unwrap();
            assert_eq!((&progress.stand, server.phase()), (&Stand::LeftBehind, Some(Phase::Changing)), "{fails}");
            assert!(server.calls.contains(&"apply"), "{fails}");
            assert!(progress.warnings.iter().any(|warning| warning.contains(&format!("{fails} hangs"))), "{:?}", progress.warnings);
            assert!(!Settled::of(Ok(progress)).complete);
            server.fails = "";
            server.others = vec!["somebody".into()];
            assert_eq!((server.go_on(0).unwrap().stand, server.phase()), (Stand::Over, Some(Phase::Moved)), "{fails}");
            assert!(server.said.iter().any(|line| line.contains("somebody")), "{:?}", server.said);
        }
    }

    // Killed before any of the steps, the host ends up where it does when nothing is in its way.
    #[test]
    fn a_move_that_was_cut_short_is_taken_up_again() {
        let mut whole = Server::new("whole");
        done(&whole.root);
        whole.go_on(0).unwrap();
        for killed in STEPS {
            let mut server = Server::new("killed");
            done(&server.root);
            server.killed = killed;
            catch_unwind(AssertUnwindSafe(|| server.go_on(0))).unwrap_err();
            assert_eq!(server.phase(), Some(Phase::Changing), "{killed}");
            server.killed = "";
            assert_eq!(server.go_on(0).unwrap().stand, Stand::Over, "{killed}");
            assert_eq!((server.state(), server.phase()), (whole.state(), whole.phase()), "{killed}");
        }
    }

    // The mikan that handed the update over looks into the queue once this one ends. The panel of v3 may put
    // something there too before it hears that this host runs addons v3: it has the official bot of v2 installed
    // where the bot is on and nobody answers in it.
    #[test]
    fn no_request_is_left_for_the_mikan_of_before() {
        for (asks, done_after, stand) in [(false, 0, Stand::Waits), (true, 0, Stand::Waits), (true, 2, Stand::Over)] {
            let mut server = Server::new("queue");
            request(&server.root);
            (server.asks, server.done_after) = (asks, done_after);
            assert_eq!(server.go_on(3).unwrap().stand, stand);
            assert_eq!(fs::read_dir(server.root.join(QUEUE)).unwrap().count(), 0, "asks: {asks}, done after {done_after}");
            let ids = |state: &str| read(state)["adapters"].as_object().unwrap().keys().cloned().collect::<Vec<_>>();
            assert_eq!(ids(&server.state()), ids(if done_after == 0 { BEFORE } else { AFTER }));
        }
    }

    // The update was killed before the database has moved, and the next one puts the panel from before back: its
    // addons run until then, also where the move only stops them.
    #[test]
    fn nothing_changes_while_there_is_a_way_back() {
        let mut server = Server::new("way-back");
        file(&server.root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        let mut plan = read(PLAN);
        (plan["adopt"], plan["install"]) = (json!([]), json!([]));
        put_plan(&server.root, plan);
        let before = json!({"format": 1, "settings": "", "compose": "", "schema": 98, "release": "3.0.0-rc.1", "image": "x"});
        panelfs::write_root(&server.root.join("addons/v3/before.json"), before.to_string().as_bytes()).unwrap();
        let progress = server.go_on(600).unwrap();
        assert_eq!((progress.stand, server.phase()), (Stand::Waits, Some(Phase::Changing)));
        assert!(server.calls.is_empty() && server.state() == BEFORE);
        assert!(progress.warnings[0].contains("run mikan update"), "{:?}", progress.warnings);
    }

    #[test]
    fn an_update_goes_on_to_another_release_only_after_a_whole_move() {
        let progress = |stand, applied, failed| Progress { stand, applied, warnings: vec!["w".into()], failed };
        for (progress, complete, warnings) in [
            (Ok(progress(Stand::Over, Some(Ok(())), 0)), true, 1),
            (Ok(progress(Stand::Over, None, 0)), true, 1),
            (Ok(progress(Stand::Over, Some(Ok(())), 1)), false, 1),
            (Ok(progress(Stand::Over, Some(Err(anyhow!("no registry"))), 0)), false, 2),
            (Ok(progress(Stand::Waits, None, 0)), false, 1),
            (Ok(progress(Stand::NeedsPlan(String::new()), None, 0)), false, 1),
            (Err(anyhow!("no plan reads")), false, 1),
        ] {
            let what = format!("{progress:?}");
            let settled = Settled::of(progress);
            assert_eq!((settled.complete, settled.warnings.len()), (complete, warnings), "{what}");
        }
    }
}
