//! Who confirms that addons stop with the move to v3, and how (§16.4). decide is the one place that tells
//! whether an update may go on. The button of the panel, the timer and an update handed over by another
//! command confirm nothing, and an operator of a support terminal cannot do it for the admin.

use clap::ValueEnum;

use super::plan::{Ack, Holder, Phase, Plan};
use super::survey::{Bot, Survey};
use super::text;

/// Why an operator does not get past the question.
const ADMIN_ONLY: &str = "only the admin confirms that addons stop, in a terminal of their own";

/// What an admin does whose first mikan update of an older command came to this one.
const ONCE_MORE: &str = "The mikan command is of v3 now: run mikan update once more, it asks whether to go on.";

const NO_OFFICIAL_BOT: &str =
    "--bot official: the catalog has no official bot of v3 for this server. With --bot none nobody has the bot meanwhile";

/// What the admin says beforehand of the addons that stop, as the flags of a command.
#[derive(clap::Args, Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Answer {
    /// In the update to addons v3: stop the addons that have no way there, without a question
    #[arg(long)]
    pub stop_addons: bool,
    /// In the update to addons v3: who has the bot if its addon stops
    #[arg(long, value_name = "WHO")]
    pub bot: Option<Meanwhile>,
}

/// Who has the bot while the addon that had it is stopped.
#[derive(ValueEnum, Clone, Copy, Debug, PartialEq, Eq)]
pub enum Meanwhile {
    /// The official bot
    Official,
    /// Nobody
    None,
}

impl From<Meanwhile> for Holder {
    fn from(meanwhile: Meanwhile) -> Self {
        match meanwhile {
            Meanwhile::Official => Self::Official,
            Meanwhile::None => Self::None,
        }
    }
}

impl Answer {
    /// The flags that say this to another command of mikan.
    pub fn flags(self) -> Vec<&'static str> {
        let mut flags = Vec::new();
        if self.stop_addons {
            flags.push("--stop-addons");
        }
        match self.bot {
            Some(Meanwhile::Official) => flags.extend(["--bot", "official"]),
            Some(Meanwhile::None) => flags.extend(["--bot", "none"]),
            None => {}
        }
        flags
    }
}

/// How the update was started.
#[derive(Clone, Copy, Debug, Default)]
pub struct Start {
    /// In a support terminal (terminal::is_support).
    pub support: bool,
    /// With --requested.
    pub requested: bool,
    /// With --auto.
    pub auto: bool,
    /// As a command of its own, not by `mikan install` or the menu.
    pub asks: bool,
    /// By another command of mikan (lock::HELD_ENV).
    pub held: bool,
    /// With a terminal for its stdin and its stdout.
    pub terminal: bool,
}

/// Who runs the update, as far as confirming goes.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Who {
    /// An admin at a terminal, who can be asked.
    Admin,
    /// Another command of mikan that has a terminal. It may be the menu of an older one, which draws on that
    /// terminal, and a question would break its screen.
    Handed,
    Timer,
    /// An operator in a support terminal.
    Support,
    /// Nobody who could be asked: the button of the panel, a script, a command that asks by itself.
    Unasked,
}

impl Who {
    pub fn of(start: Start) -> Self {
        if start.support {
            Self::Support
        } else if start.requested {
            Self::Unasked
        } else if start.auto {
            Self::Timer
        } else if !start.asks || !start.terminal {
            Self::Unasked
        } else if start.held {
            Self::Handed
        } else {
            Self::Admin
        }
    }
}

/// What was confirmed, as the plan has it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Go {
    pub ack: Ack,
    pub holder: Holder,
}

impl Go {
    /// What the admin has answered, for the command that takes the update over.
    pub fn answer(self) -> Answer {
        let bot = match self.holder {
            Holder::Keep => None,
            Holder::Official => Some(Meanwhile::Official),
            Holder::None => Some(Meanwhile::None),
        };
        Answer { stop_addons: true, bot }
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Decision {
    Go(Go),
    /// The admin is to be asked (ask).
    Ask,
    /// The timer leaves the update for later, and here is why.
    Skip(String),
    Refuse(String),
}

/// An update that crosses to v3 and may go on.
pub struct Crossing {
    pub survey: Survey,
    pub go: Go,
    /// What a command that takes the update over is told: it reads the lists again by itself.
    pub answer: Answer,
}

/// Whether the update may go on with what survey says of the addons. earlier is this host's own plan of the
/// try before: one that was cut short after it had begun to change the server was confirmed already.
pub fn decide(survey: &Survey, answer: Answer, who: Who, earlier: Option<&Plan>) -> Decision {
    if survey.stops.is_empty() {
        return Decision::Go(Go { ack: Ack::None, holder: Holder::Keep });
    }
    if answer.stop_addons && who == Who::Support {
        return Decision::Refuse(ADMIN_ONLY.to_owned());
    }
    let Some(holder) = holder(survey, answer.bot) else { return Decision::Refuse(NO_OFFICIAL_BOT.to_owned()) };
    if answer.stop_addons {
        return Decision::Go(Go { ack: Ack::Flag, holder });
    }
    let cut_short = earlier.filter(|plan| plan.phase == Some(Phase::Changing));
    if let Some(go) = cut_short.and_then(|plan| confirmed(plan, survey, answer.bot)) {
        return Decision::Go(go);
    }
    match who {
        Who::Admin => Decision::Ask,
        Who::Timer => Decision::Skip(refusal(survey, who, cut_short.is_some())),
        Who::Handed | Who::Support | Who::Unasked => Decision::Refuse(refusal(survey, who, cut_short.is_some())),
    }
}

/// What an operator is told where the admin would be asked.
pub fn no_further() -> String {
    format!("In a support terminal this goes no further: {ADMIN_ONLY}.")
}

/// Whether there is somebody to choose for the bot: the addon that has it stops, and the official one is there
/// to take it.
pub fn has_choice(survey: &Survey) -> bool {
    matches!(survey.bot, Bot::Stops { official: Some(_), .. })
}

/// Asks the admin who has the bot, where there is a choice they have not made yet, and whether to go on. yes
/// puts a question and takes only a yes for one, so the end of the input confirms nothing. The lists have
/// been shown before.
pub fn ask(survey: &Survey, named: Option<Meanwhile>, say: &mut dyn FnMut(&str), yes: &mut dyn FnMut(&str) -> bool) -> Option<Go> {
    let mut holder = holder(survey, named)?;
    if holder != survey.offer() {
        say(&text::named_holder(holder));
    }
    if named.is_none() && has_choice(survey) && yes(text::other_holder(holder)) {
        holder = if holder == Holder::Official { Holder::None } else { Holder::Official };
    }
    yes(&text::question(survey)).then_some(Go { ack: Ack::Terminal, holder })
}

/// Whether --bot says nothing here.
pub fn ignores_bot(survey: &Survey, answer: Answer) -> bool {
    answer.bot.is_some() && !matches!(survey.bot, Bot::Stops { .. })
}

/// Who has the bot meanwhile: the one the admin named, else the one that is offered. None where that is the
/// official bot and there is none.
fn holder(survey: &Survey, named: Option<Meanwhile>) -> Option<Holder> {
    match (&survey.bot, named) {
        (Bot::Stops { official: None, .. }, Some(Meanwhile::Official)) => None,
        (Bot::Stops { .. }, Some(named)) => Some(named.into()),
        _ => Some(survey.offer()),
    }
}

/// What the admin confirmed with plan, where no other addon stops now and the bot goes to whom it said.
fn confirmed(plan: &Plan, survey: &Survey, named: Option<Meanwhile>) -> Option<Go> {
    let covered = survey.stops.iter().all(|stop| plan.stop.iter().any(|before| before.iid == stop.iid));
    if plan.ack == Ack::None || !covered {
        return None;
    }
    let holder = match &survey.bot {
        Bot::Apart | Bot::Moves(_) => Holder::Keep,
        Bot::Stops { official, .. } => {
            let there = plan.holder == Holder::None || (plan.holder == Holder::Official && official.is_some());
            let same = named.is_none_or(|named| Holder::from(named) == plan.holder);
            (there && same).then_some(plan.holder)?
        }
    };
    Some(Go { ack: plan.ack, holder })
}

/// Why the update has not gone on: a line for the card of the panel, and the lists with what else there is
/// to do for a terminal.
fn refusal(survey: &Survey, who: Who, cut_short: bool) -> String {
    let first = if cut_short { text::first_line_again(survey) } else { text::first_line(survey) };
    let mut lines = vec![first, text::full(survey)];
    match who {
        Who::Handed => lines.push(ONCE_MORE.to_owned()),
        Who::Support => lines.push(no_further()),
        Who::Admin | Who::Timer | Who::Unasked => {}
    }
    lines.join("\n")
}

#[cfg(test)]
mod tests {
    use clap::Parser;

    use super::super::plan::{Basis, Stop};
    use super::super::survey::tests::build;
    use super::super::survey::{Moving, Origin, Stopping};
    use super::*;
    use crate::addon::Installed;
    use crate::addon::v3::catalog::InRegistry;

    fn stopping(iid: &str) -> Stopping {
        Stopping { iid: iid.into(), entry: Installed::default(), version: String::new(), origin: Origin::OwnImage }
    }

    /// A server where these stop, and an official addon goes over.
    fn survey(stops: &[&str], bot: Bot) -> Survey {
        let to = build("getmikan/yookassa", "3.0.0");
        let moves = vec![Moving { iid: "yookassa".into(), from: Installed::default(), to }];
        Survey { moves, stops: stops.iter().map(|iid| stopping(iid)).collect(), bot, catalog: None, schema: 98 }
    }

    /// The bot of shop-bot, which stops.
    fn stops_with(official: bool, auto: bool) -> Bot {
        let official = official.then(|| Box::new(build("getmikan/telegram", "3.0.0")));
        Bot::Stops { iid: "shop-bot".into(), official, auto }
    }

    const NOTHING: Answer = Answer { stop_addons: false, bot: None };
    const FLAG: Answer = Answer { stop_addons: true, bot: None };
    const EVERYBODY: [Who; 5] = [Who::Admin, Who::Handed, Who::Timer, Who::Support, Who::Unasked];

    fn go(ack: Ack, holder: Holder) -> Decision {
        Decision::Go(Go { ack, holder })
    }

    /// The plan of a try before, which had these stop.
    fn plan(phase: Phase, stops: &[&str], holder: Holder) -> Plan {
        let stop = |iid: &&str| Stop {
            iid: (*iid).into(),
            protocol: 2,
            source: String::new(),
            kind: String::new(),
            version: String::new(),
            image: String::new(),
            digest: String::new(),
            listen: String::new(),
        };
        Plan {
            format: super::super::plan::FORMAT,
            id: "0".repeat(32),
            at: 1,
            phase: Some(phase),
            release: "3.0.0-rc.1".into(),
            from_release: "0.5.3.1".into(),
            basis: Basis::Update,
            ack: Ack::Terminal,
            holder,
            host_features: Vec::new(),
            docs: None,
            adopt: Vec::new(),
            install: Vec::new(),
            stop: stops.iter().map(stop).collect(),
            old_bridge: None,
        }
    }

    #[test]
    fn who_runs_an_update_is_told_by_how_it_was_started() {
        let shell = Start { asks: true, terminal: true, ..Start::default() };
        for (what, start, want) in [
            ("mikan update in a terminal", shell, Who::Admin),
            ("in a pipe", Start { terminal: false, ..shell }, Who::Unasked),
            ("mikan install, the menu", Start { asks: false, ..shell }, Who::Unasked),
            ("handed over in a terminal", Start { held: true, ..shell }, Who::Handed),
            ("handed over by the button", Start { held: true, terminal: false, ..shell }, Who::Unasked),
            ("the timer", Start { auto: true, terminal: false, ..shell }, Who::Timer),
            ("the button", Start { requested: true, terminal: false, ..shell }, Who::Unasked),
            ("the line of an old unit of the button", Start { requested: true, auto: true, ..shell }, Who::Unasked),
            ("a support terminal", Start { support: true, ..shell }, Who::Support),
            ("the timer's line in a support terminal", Start { support: true, auto: true, ..shell }, Who::Support),
        ] {
            assert_eq!(Who::of(start), want, "{what}");
        }
    }

    #[test]
    fn an_update_that_stops_nothing_goes_on_whoever_asked_for_it() {
        for who in EVERYBODY {
            for answer in [NOTHING, FLAG, Answer { bot: Some(Meanwhile::None), ..NOTHING }] {
                let survey = survey(&[], Bot::Moves("telegram".into()));
                assert_eq!(decide(&survey, answer, who, None), go(Ack::None, Holder::Keep), "{who:?}");
                assert_eq!(ignores_bot(&survey, answer), answer.bot.is_some());
            }
        }
    }

    #[test]
    fn addons_stop_only_when_the_admin_confirms_it() {
        let survey = survey(&["crm", "shop-bot"], stops_with(true, true));
        assert_eq!(decide(&survey, NOTHING, Who::Admin, None), Decision::Ask);
        for who in [Who::Handed, Who::Timer, Who::Support, Who::Unasked] {
            let (why, skipped) = match decide(&survey, NOTHING, who, None) {
                Decision::Skip(why) => (why, true),
                Decision::Refuse(why) => (why, false),
                other => panic!("{who:?}: {other:?}"),
            };
            assert_eq!(skipped, who == Who::Timer);
            let mut lines = why.lines();
            assert_eq!(lines.next(), Some(text::first_line(&survey).as_str()), "{who:?}: the card shows this line alone");
            assert!(lines.any(|line| line.starts_with("  crm: ")), "{why}");
            assert_eq!(why.ends_with(ONCE_MORE), who == Who::Handed);
            assert_eq!(why.contains(ADMIN_ONLY), who == Who::Support);
        }
        for who in [Who::Admin, Who::Handed, Who::Timer, Who::Unasked] {
            assert_eq!(decide(&survey, FLAG, who, None), go(Ack::Flag, Holder::Official), "{who:?}");
        }
        assert_eq!(decide(&survey, FLAG, Who::Support, None), Decision::Refuse(ADMIN_ONLY.into()));
    }

    #[test]
    fn the_bot_goes_to_whom_the_flag_names() {
        let named = |bot| Answer { bot: Some(bot), ..FLAG };
        for (what, bot, answer, want) in [
            ("as offered", stops_with(true, false), FLAG, Some(Holder::None)),
            ("the official one", stops_with(true, false), named(Meanwhile::Official), Some(Holder::Official)),
            ("nobody", stops_with(true, true), named(Meanwhile::None), Some(Holder::None)),
            ("there is no official one", stops_with(false, true), FLAG, Some(Holder::None)),
            ("and it is named", stops_with(false, true), named(Meanwhile::Official), None),
            ("the bot does not stop", Bot::Moves("telegram".into()), named(Meanwhile::None), Some(Holder::Keep)),
        ] {
            let want = want.map_or(Decision::Refuse(NO_OFFICIAL_BOT.into()), |holder| go(Ack::Flag, holder));
            assert_eq!(decide(&survey(&["shop-bot"], bot), answer, Who::Unasked, None), want, "{what}");
        }
    }

    // A panel that stands is brought up by the timer as well, with what was confirmed before it stopped.
    #[test]
    fn a_try_that_was_cut_short_is_not_confirmed_twice() {
        use Holder::{Keep, None as Nobody, Official};
        let stops = ["crm", "shop-bot"];
        let official = Answer { bot: Some(Meanwhile::Official), ..NOTHING };
        for (what, before, bot, answer, want) in [
            ("the same", plan(Phase::Changing, &stops, Nobody), stops_with(true, true), NOTHING, Some(Nobody)),
            ("the same bot is named", plan(Phase::Changing, &stops, Official), stops_with(true, true), official, Some(Official)),
            ("another is named", plan(Phase::Changing, &stops, Nobody), stops_with(true, true), official, None),
            ("fewer stop now", plan(Phase::Changing, &["a", "crm", "shop-bot"], Keep), Bot::Apart, NOTHING, Some(Keep)),
            ("one more stops", plan(Phase::Changing, &["shop-bot"], Nobody), stops_with(true, true), NOTHING, None),
            ("the bot stops only now", plan(Phase::Changing, &stops, Keep), stops_with(true, true), NOTHING, None),
            ("its official one is gone", plan(Phase::Changing, &stops, Official), stops_with(false, true), NOTHING, None),
            ("nothing was changed", plan(Phase::Ready, &stops, Nobody), stops_with(true, true), NOTHING, None),
            ("the panel came back", plan(Phase::Returned, &stops, Nobody), stops_with(true, true), NOTHING, None),
        ] {
            let cut_short = before.phase == Some(Phase::Changing);
            for who in [Who::Unasked, Who::Support] {
                match (decide(&survey(&stops, bot_of(&bot)), answer, who, Some(&before)), want) {
                    (Decision::Go(go), Some(holder)) => assert_eq!(go, Go { ack: Ack::Terminal, holder }, "{what}"),
                    (Decision::Refuse(why), None) => assert_eq!(!why.contains("nothing was changed"), cut_short, "{what}: {why}"),
                    (other, _) => panic!("{what}: {other:?}"),
                }
            }
        }
    }

    /// Another of the same bot: a build is not one to copy.
    fn bot_of(bot: &Bot) -> Bot {
        match bot {
            Bot::Apart => Bot::Apart,
            Bot::Moves(iid) => Bot::Moves(iid.clone()),
            Bot::Stops { iid, official, auto } => Bot::Stops { iid: iid.clone(), official: official.clone(), auto: *auto },
        }
    }

    // Enter takes what the lists have said of the bot, and stops nothing.
    #[test]
    fn the_admin_is_asked_about_the_bot_and_then_whether_to_go_on() {
        let asked = |bot: Bot, named: Option<Meanwhile>, answers: &[bool]| {
            let mut answers = answers.iter();
            let mut said: Vec<String> = Vec::new();
            let go = ask(&survey(&["shop-bot"], bot), named, &mut |line| said.push(line.to_owned()), &mut |_| *answers.next().unwrap());
            assert_eq!(answers.next(), None, "a question was not put");
            (go.map(|go| (go.ack, go.holder)), said.len())
        };
        let yes = |holder| Some((Ack::Terminal, holder));
        assert_eq!(asked(stops_with(true, true), None, &[false, true]), (yes(Holder::Official), 0));
        assert_eq!(asked(stops_with(true, true), None, &[true, true]), (yes(Holder::None), 0));
        assert_eq!(asked(stops_with(true, false), None, &[true, true]), (yes(Holder::Official), 0));
        assert_eq!(asked(stops_with(true, true), None, &[false, false]), (None, 0), "the end of the input");
        assert_eq!(asked(stops_with(false, true), None, &[true]), (yes(Holder::None), 0));
        assert_eq!(asked(stops_with(true, true), Some(Meanwhile::None), &[true]), (yes(Holder::None), 1), "it is not what the lists said");
        assert_eq!(asked(Bot::Apart, None, &[true]), (yes(Holder::Keep), 0));
    }

    #[test]
    fn the_answer_goes_on_as_flags_that_read_back() {
        #[derive(Parser)]
        struct Cli {
            #[command(flatten)]
            answer: Answer,
        }
        let read = |flags: &[&str]| Cli::try_parse_from(std::iter::once("mikan").chain(flags.iter().copied())).map(|cli| cli.answer);
        for (holder, flags) in [
            (Holder::Keep, &["--stop-addons"][..]),
            (Holder::Official, &["--stop-addons", "--bot", "official"][..]),
            (Holder::None, &["--stop-addons", "--bot", "none"][..]),
        ] {
            let answer = Go { ack: Ack::Terminal, holder }.answer();
            assert_eq!(answer.flags(), flags);
            assert_eq!(read(flags).unwrap(), answer);
        }
        assert!(NOTHING.flags().is_empty());
        assert!(read(&["--bot", "shop-bot"]).is_err() && read(&["--bot"]).is_err());
    }

    // The lists are for the terminal and the journal; status.json has room for all the addons of a server.
    #[test]
    fn sixty_four_addons_fit_what_the_panel_reads() {
        let mut survey = survey(&[], Bot::Apart);
        survey.stops = (0..64)
            .map(|i| Stopping {
                iid: format!("an-addon-of-a-server-{i}"),
                entry: Installed::default(),
                version: "10.20.30.40".into(),
                origin: Origin::Registry { repo: format!("github.com/an-organisation/an-addon-of-a-server-{i}"), v3: InRegistry::No },
            })
            .collect();
        let why = refusal(&survey, Who::Handed, false);
        assert_eq!(why.lines().count(), 1 + 2 + 1 + 64 + 1, "the reason, the lists and what to do");
        assert!(why.len() < 15 << 10, "{} bytes", why.len());
    }
}
