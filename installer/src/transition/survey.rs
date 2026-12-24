//! What the move to addons v3 would do with each addon of protocols 1 and 2 on this server (§16.4): the
//! official ones the catalog has a version of v3 for go over by themselves, and every other stops, with its
//! data kept. If the one that answers in the bot stops, somebody else may have the bot meanwhile.
//!
//! Nothing changes here, and whatever cannot be read is an error: a list with a hole in it would have the
//! admin confirm less than what happens.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;
use std::time::SystemTime;

use anyhow::{Context, Result};
use serde_json::Value;

use super::facts::{self, Facts};
use super::form::is_v2_version;
use super::official::is_official;
use super::plan::Holder;
use super::stage;
use crate::DIR;
use crate::addon::v3::catalog::{self, Ask, Build, Catalog, InRegistry, Wanted};
use crate::addon::v3::trust::form::is_repo;
use crate::addon::{CUSTOM, EXTERNAL, Installed};
use crate::ops::Install;
use crate::release::Channel;
use crate::{clock, net, update};

/// The namespace of the official addons: the ref of one is this and its id from before v3.
const OFFICIAL_NAMESPACE: &str = "getmikan";

/// The official bot in the catalog of v3.
const OFFICIAL_BOT: &str = "getmikan/telegram";

#[derive(Debug)]
pub struct Survey {
    /// The payment adapters first, then the bot.
    pub moves: Vec<Moving>,
    /// By where they are from (Origin), as the admin reads them.
    pub stops: Vec<Stopping>,
    pub bot: Bot,
    /// What the versions are from; None where nothing asked for one.
    pub catalog: Option<Catalog>,
    /// The version of the schema of the panel from before v3.
    pub schema: u64,
}

/// An official addon that goes over with its data.
#[derive(Debug)]
pub struct Moving {
    pub iid: String,
    pub from: Installed,
    pub to: Build,
}

/// An addon that stops.
#[derive(Debug)]
pub struct Stopping {
    /// Its key in the state, which is no sound id where the record is not.
    pub iid: String,
    /// Its record, as far as it reads: only one that is not Origin::Unreadable is held to its form.
    pub entry: Installed,
    /// Its version, in the form of one; empty when none is known.
    pub version: String,
    pub origin: Origin,
}

/// Where an addon that stops is from, which tells whether there is a version of v3 to install over it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Origin {
    /// The registry of community addons. repo is empty when the database has none in its form.
    Registry { repo: String, v3: InRegistry },
    /// A source the admin added.
    Source,
    /// The catalog, which has no version of v3 this server may install.
    Catalog,
    /// An image the admin named.
    OwnImage,
    /// A process of the admin's.
    OwnProcess,
    /// Its record is not one this mikan takes. The addon may run all the same.
    Unreadable,
}

/// Who has the bot now, and what the move does about it.
#[derive(Debug)]
pub enum Bot {
    /// It is off, or no addon of protocol 1 or 2 has it: the move leaves it alone.
    Apart,
    /// This one, which goes over.
    Moves(String),
    /// This one, which stops.
    Stops {
        iid: String,
        /// The version of the official bot that may have it meanwhile; None when there is none.
        official: Option<Box<Build>>,
        /// The admin has not removed the official bot.
        auto: bool,
    },
}

impl Survey {
    /// Who has the bot meanwhile unless the admin says otherwise.
    pub fn offer(&self) -> Holder {
        match &self.bot {
            Bot::Apart | Bot::Moves(_) => Holder::Keep,
            Bot::Stops { official: Some(_), auto: true, .. } => Holder::Official,
            Bot::Stops { .. } => Holder::None,
        }
    }

    /// The versions of v3 the move brings where the bot goes to holder.
    pub fn brings(&self, holder: Holder) -> Vec<&Build> {
        self.moves.iter().map(|moving| &moving.to).chain(self.bot_to_install(holder)).collect()
    }

    /// The official bot, where holder needs it installed: it is not among the addons that go over.
    pub fn bot_to_install(&self, holder: Holder) -> Option<&Build> {
        match &self.bot {
            Bot::Stops { official: Some(build), .. } if holder == Holder::Official => {
                Some(build.as_ref()).filter(|build| self.moves.iter().all(|moving| moving.to.r#ref != build.r#ref))
            }
            _ => None,
        }
    }
}

/// take for this server. note only under crate::lock (Ask).
pub fn here(install: &Install, note: bool) -> Result<Survey> {
    let ask = Ask { root: Path::new(DIR), fetch: &net::get_opt, now: clock::unix(SystemTime::now()), note };
    take(&ask, update::channel(install) == Channel::Beta).context("what becomes of the addons is not known")
}

/// Reads the state, the database and the catalog of the server of ask, whose panel is from before v3
/// (stage::moves). beta tells whether it takes pre-releases. PostgreSQL has to run (facts::read).
pub fn take(ask: &Ask, beta: bool) -> Result<Survey> {
    let left = stage::left(ask.root)?;
    let load = |refs: &[&str]| catalog::load(ask, Wanted::Newest(refs));
    take_by(&left, facts::read()?, beta, load, |repos| catalog::in_registry(ask, repos))
}

/// An entry of the state, and whether it is one mikan takes.
struct Entry {
    iid: String,
    installed: Installed,
    sound: bool,
}

impl Entry {
    fn is_official(&self) -> bool {
        self.sound && is_official(&self.iid, &self.installed)
    }

    fn r#ref(&self) -> String {
        format!("{OFFICIAL_NAMESPACE}/{}", self.iid)
    }
}

/// The lists by what was read; load and registry are the marketplace.
fn take_by(
    left: &BTreeMap<String, Value>,
    facts: Facts,
    beta: bool,
    load: impl FnOnce(&[&str]) -> Result<Catalog>,
    registry: impl FnOnce(&[&str]) -> Vec<InRegistry>,
) -> Result<Survey> {
    let entries = left.iter().map(|(iid, entry)| {
        let (installed, sound) = Installed::read(iid, entry);
        Entry { iid: iid.clone(), installed, sound }
    });
    let entries: Vec<Entry> = entries.collect();
    let holder = facts.holder.clone().filter(|id| facts.bot_on && left.contains_key(id));
    let refs = refs_of(&entries, holder.as_deref());
    let refs: Vec<&str> = refs.iter().map(String::as_str).collect();
    // Without one the marketplace is not asked at all: its trouble is none of a server without addons.
    let catalog = if refs.is_empty() { None } else { Some(load(&refs)?) };
    let newest = |r#ref: &str| catalog.as_ref().and_then(|catalog| catalog.newest(r#ref, beta)).cloned();

    let (mut moves, mut stops) = (Vec::new(), Vec::new());
    for entry in entries {
        match newest(&entry.r#ref()).filter(|_| entry.is_official()) {
            Some(to) => moves.push(Moving { iid: entry.iid, from: entry.installed, to }),
            None => stops.push(stopping(entry, &facts)),
        }
    }
    moves.sort_by_key(|moving| moving.from.protocol);
    stops.sort_by_key(|stop| stop.origin.rank());
    look_up(&mut stops, registry);
    let bot = match holder {
        None => Bot::Apart,
        Some(iid) if moves.iter().any(|moving| moving.iid == iid) => Bot::Moves(iid),
        Some(iid) => Bot::Stops { iid, official: newest(OFFICIAL_BOT).map(Box::new), auto: facts.bot_auto },
    };
    Ok(Survey { moves, stops, bot, catalog, schema: facts.schema })
}

/// The addons of the catalog the lists need: the official ones that are here, and the official bot where the
/// one that has the bot stops.
fn refs_of(entries: &[Entry], holder: Option<&str>) -> BTreeSet<String> {
    let mut refs: BTreeSet<String> = entries.iter().filter(|entry| entry.is_official()).map(Entry::r#ref).collect();
    if entries.iter().any(|entry| Some(entry.iid.as_str()) == holder && !entry.is_official()) {
        refs.insert(OFFICIAL_BOT.to_owned());
    }
    refs
}

fn stopping(entry: Entry, facts: &Facts) -> Stopping {
    let Entry { iid, installed: entry, sound } = entry;
    let origin = match entry.source.as_str() {
        _ if !sound => Origin::Unreadable,
        EXTERNAL => Origin::OwnProcess,
        CUSTOM => match facts.repos.get(&iid) {
            Some(repo) => {
                let repo = if is_repo(repo) { repo.clone() } else { String::new() };
                Origin::Registry { repo, v3: InRegistry::Unknown }
            }
            None if facts.sourced.contains(&iid) => Origin::Source,
            None => Origin::OwnImage,
        },
        _ => Origin::Catalog,
    };
    // The state has the versions of the catalog alone. That of a process in its grant is a word.
    let granted = facts.versions.get(&iid).filter(|_| matches!(origin, Origin::Registry { .. } | Origin::Source));
    let mut versions = std::iter::once(&entry.version).chain(granted);
    let version = versions.find(|version| is_v2_version(version)).cloned().unwrap_or_default();
    Stopping { iid, entry, version, origin }
}

impl Origin {
    fn rank(&self) -> u8 {
        match self {
            Self::Registry { .. } => 0,
            Self::Source => 1,
            Self::Catalog => 2,
            Self::OwnImage => 3,
            Self::OwnProcess => 4,
            Self::Unreadable => 5,
        }
    }
}

/// Fills in what the registry has for the addons that are its own, all at one reading of it.
fn look_up(stops: &mut [Stopping], registry: impl FnOnce(&[&str]) -> Vec<InRegistry>) {
    let of_registry = stops.iter_mut().filter_map(|stop| match &mut stop.origin {
        Origin::Registry { repo, v3 } if !repo.is_empty() => Some((repo.as_str(), v3)),
        _ => None,
    });
    let (repos, found): (Vec<&str>, Vec<&mut InRegistry>) = of_registry.unzip();
    if repos.is_empty() {
        return;
    }
    for (found, known) in found.into_iter().zip(registry(&repos)) {
        *found = known;
    }
}

#[cfg(test)]
pub(super) mod tests {
    use std::cell::RefCell;

    use anyhow::bail;
    use serde_json::json;

    use super::*;
    use crate::addon::ROOT_STATE;
    use crate::testdir::{file, tmpdir};

    const STATE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json");

    pub fn build(r#ref: &str, version: &str) -> Build {
        Build {
            r#ref: r#ref.into(),
            iid: r#ref.split('/').next_back().unwrap().into(),
            version: version.into(),
            image: String::new(),
            digest: String::new(),
            manifest_sha256: String::new(),
            manifest: Vec::new(),
            manifest_sig: String::new(),
            doc_sha256: String::new(),
            doc: Vec::new(),
            publisher_doc: None,
        }
    }

    pub fn state() -> BTreeMap<String, Value> {
        serde_json::from_value(serde_json::from_str::<Value>(STATE).unwrap()["adapters"].take()).unwrap()
    }

    /// Those of state-v2.json with these ids.
    pub fn only(ids: &[&str]) -> BTreeMap<String, Value> {
        state().into_iter().filter(|(iid, _)| ids.contains(&iid.as_str())).collect()
    }

    pub fn held_by(iid: &str) -> Facts {
        Facts { schema: 98, bot_on: true, bot_auto: true, holder: Some(iid.into()), ..Facts::default() }
    }

    fn catalog() -> Catalog {
        Catalog::of(["cryptobot", "telegram", "yookassa"].map(|id| build(&format!("getmikan/{id}"), "3.0.0")).into())
    }

    fn unasked(_: &[&str]) -> Vec<InRegistry> {
        panic!("the registry is asked for nothing")
    }

    fn survey(left: &BTreeMap<String, Value>, facts: Facts) -> Survey {
        take_with(left, facts, catalog())
    }

    /// The lists of a server with these entries, by this catalog; none of them is of the registry.
    pub fn take_with(left: &BTreeMap<String, Value>, facts: Facts, catalog: Catalog) -> Survey {
        take_by(left, facts, false, |_| Ok(catalog), unasked).unwrap()
    }

    fn stops(survey: &Survey) -> Vec<(&str, &str, &Origin)> {
        survey.stops.iter().map(|stop| (stop.iid.as_str(), stop.version.as_str(), &stop.origin)).collect()
    }

    // Adapters first, then the bot; the registry's before the admin's own.
    #[test]
    fn the_official_addons_go_over_and_the_others_stop() {
        let survey = survey(&state(), held_by("telegram"));
        let moves: Vec<_> = survey.moves.iter().map(|m| (m.iid.as_str(), m.from.version.as_str(), m.to.version.as_str())).collect();
        assert_eq!(moves, [("cryptobot", "1.2.1", "3.0.0"), ("yookassa", "1.4.0", "3.0.0"), ("telegram", "2.6.0", "3.0.0")]);
        assert_eq!(stops(&survey), [("shop-bot", "", &Origin::OwnImage), ("crm", "", &Origin::OwnProcess)]);
        assert_eq!(survey.stops[1].entry.listen, "127.0.0.1:8099");
        assert!(matches!(&survey.bot, Bot::Moves(iid) if iid == "telegram"));
        assert_eq!((survey.offer(), survey.schema), (Holder::Keep, 98));
    }

    #[test]
    fn the_database_tells_where_an_addon_is_from() {
        let mut left = BTreeMap::new();
        for iid in ["a-out", "b-none", "c-odd", "d-source", "e-image"] {
            left.insert(iid.to_owned(), state()["shop-bot"].clone());
        }
        let map = |of: &[(&str, &str)]| of.iter().map(|(iid, value)| ((*iid).to_owned(), (*value).to_owned())).collect();
        let facts = Facts {
            repos: map(&[("a-out", "github.com/acme/a"), ("b-none", "github.com/acme/b"), ("c-odd", "github.com/acme/\u{1b}[2J")]),
            versions: map(&[
                ("a-out", "2.0.2"),
                ("b-none", "1\n2"),
                ("c-odd", "9".repeat(300).as_str()),
                ("d-source", "0.1"),
                ("e-image", "own"),
            ]),
            sourced: BTreeSet::from(["d-source".to_owned()]),
            ..Facts::default()
        };
        let asked: RefCell<Vec<String>> = RefCell::default();
        let registry = |repos: &[&str]| {
            *asked.borrow_mut() = repos.iter().map(|repo| (*repo).to_owned()).collect();
            vec![InRegistry::Known("3.0.1".into()), InRegistry::No]
        };
        let survey = take_by(&left, facts, false, |_| bail!("no official addon is here"), registry).unwrap();
        let of = |repo: &str, v3| Origin::Registry { repo: repo.into(), v3 };
        let want = [
            ("a-out", "2.0.2", &of("github.com/acme/a", InRegistry::Known("3.0.1".into()))),
            ("b-none", "", &of("github.com/acme/b", InRegistry::No)),
            ("c-odd", "", &of("", InRegistry::Unknown)),
            ("d-source", "0.1", &Origin::Source),
            ("e-image", "", &Origin::OwnImage),
        ];
        assert_eq!(stops(&survey), want);
        assert_eq!(asked.into_inner(), ["github.com/acme/a", "github.com/acme/b"]);
    }

    // Nobody could tell what would stop, so nothing is asked any more.
    #[test]
    fn a_state_nobody_can_read_is_an_error() {
        let root = tmpdir("survey");
        file(&root, ROOT_STATE, "{");
        let fetch = |_: &str, _: u64| -> Result<Option<Vec<u8>>> { panic!("the marketplace is asked") };
        let e = take(&Ask { root: &root, fetch: &fetch, now: 0, note: false }, false).unwrap_err().to_string();
        assert!(e.contains("is malformed"), "{e}");
        std::fs::remove_dir_all(&root).unwrap();
    }

    // An id that became official later, a record nobody can read, an official addon that is not on v3 yet.
    #[test]
    fn what_is_not_sure_to_be_ours_stops() {
        let mut left = state();
        left.retain(|iid, _| iid == "yookassa");
        left.get_mut("yookassa").unwrap()["image"] = json!("ghcr.io/getmikan/adapter-other");
        left.insert("telegram".into(), state()["shop-bot"].clone());
        let mut bad = state()["cryptobot"].clone();
        bad["token"] = json!("a b");
        left.insert("cryptobot".into(), bad);
        left.insert("odd".into(), json!("?"));
        left.insert("platega".into(), {
            let mut entry = state()["cryptobot"].clone();
            entry["image"] = json!("ghcr.io/getmikan/adapter-platega");
            entry
        });
        let survey = survey(&left, Facts::default());
        assert!(survey.moves.is_empty());
        let want = [
            ("platega", "1.2.1", &Origin::Catalog),
            ("yookassa", "1.4.0", &Origin::Catalog),
            ("telegram", "", &Origin::OwnImage),
            ("cryptobot", "1.2.1", &Origin::Unreadable),
            ("odd", "", &Origin::Unreadable),
        ];
        assert_eq!(stops(&survey), want);
    }

    #[test]
    fn the_bot_goes_with_its_addon_or_to_whom_the_admin_lets_have_it() {
        let own = only(&["shop-bot", "yookassa"]);
        let both = only(&["shop-bot", "telegram"]);
        let without = |auto| Facts { bot_auto: auto, ..held_by("shop-bot") };
        for (what, left, facts, offer, installs) in [
            ("the official bot was never removed", &own, without(true), Holder::Official, true),
            ("the admin removed it", &own, without(false), Holder::None, true),
            ("it is here already", &both, without(true), Holder::Official, false),
            ("the bot is off", &own, Facts { bot_on: false, ..without(true) }, Holder::Keep, false),
            ("nobody has it", &own, Facts { holder: None, ..without(true) }, Holder::Keep, false),
            ("its addon is long gone", &own, held_by("gone"), Holder::Keep, false),
        ] {
            let survey = survey(left, facts);
            assert_eq!(survey.offer(), offer, "{what}");
            let build = survey.bot_to_install(Holder::Official);
            assert_eq!(build.map(|build| build.r#ref.as_str()), installs.then_some(OFFICIAL_BOT), "{what}");
            assert!(survey.bot_to_install(Holder::None).is_none(), "{what}");
        }
    }

    #[test]
    fn a_bot_the_catalog_does_not_have_is_not_offered() {
        for iid in ["shop-bot", "telegram"] {
            let survey = take_by(&only(&[iid]), held_by(iid), false, |_| Ok(Catalog::of(Vec::new())), unasked).unwrap();
            assert!(matches!(&survey.bot, Bot::Stops { iid: held, official: None, .. } if held == iid), "{iid}");
            assert_eq!(survey.offer(), Holder::None);
        }
    }

    // A pre-release is for the beta channel alone.
    #[test]
    fn a_version_is_by_the_channel() {
        for (beta, moves) in [(true, 1), (false, 0)] {
            let load = |_: &[&str]| Ok(Catalog::of(vec![build("getmikan/yookassa", "3.0.0-rc.1")]));
            let survey = take_by(&only(&["yookassa"]), Facts::default(), beta, load, unasked).unwrap();
            assert_eq!((survey.moves.len(), survey.stops.len()), (moves, 1 - moves));
        }
    }

    // A marketplace in trouble keeps no server without an official addon from its update, and any other it does.
    #[test]
    fn the_catalog_is_read_only_for_what_needs_it() {
        let asked = RefCell::new(Vec::new());
        let take = |left: &BTreeMap<String, Value>, facts| {
            let load = |refs: &[&str]| {
                asked.borrow_mut().push(refs.join(" "));
                bail!("the marketplace is down")
            };
            take_by(left, facts, false, load, unasked)
        };
        assert!(take(&BTreeMap::new(), held_by("gone")).unwrap().catalog.is_none());
        assert_eq!(take(&only(&["shop-bot", "crm"]), Facts::default()).unwrap().stops.len(), 2);
        assert!(asked.borrow().is_empty());
        for (ids, facts, refs) in [
            (&["yookassa", "crm"][..], Facts::default(), "getmikan/yookassa"),
            (&["shop-bot"][..], held_by("shop-bot"), "getmikan/telegram"),
        ] {
            assert_eq!(take(&only(ids), facts).unwrap_err().to_string(), "the marketplace is down");
            assert_eq!(asked.borrow_mut().pop().unwrap(), refs);
        }
    }
}
