//! The survey in words: one line for the card of the update in the panel from before v3, which shows no
//! more, and the lists in full for the terminal (§16.4.1). Nothing goes in that is not in its form: root's
//! terminal would carry out a control character of the database.

use super::plan::Holder;
use super::survey::{Bot, Moving, Origin, Stopping, Survey};
use crate::addon::v3::catalog::InRegistry;
use crate::addon::{ROOT_STATE, valid_id};

/// The most addons a list of the first line names.
const NAMED_MAX: usize = 8;

const GO_ON: &str = "To go on, run mikan update on the server and confirm, or mikan update --stop-addons";

/// Why the update has not gone on, on one line, with what to do.
pub fn first_line(survey: &Survey) -> String {
    format!("nothing was changed: {}. {GO_ON}", summary(survey))
}

/// first_line where the try before was cut short after it had begun to change the server.
pub fn first_line_again(survey: &Survey) -> String {
    format!("the update that was cut short is to be confirmed anew: {}. {GO_ON}", summary(survey))
}

/// The three lists on one line.
pub fn summary(survey: &Survey) -> String {
    let mut parts = Vec::new();
    if !survey.stops.is_empty() {
        let stops = short(&survey.stops, "; ", |stop| format!("{}, {}", named(stop), in_short(&stop.origin)));
        parts.push(format!("{} would stop ({stops})", addons(survey.stops.len())));
    }
    if !survey.moves.is_empty() {
        parts.push(format!("move to v3 on their own: {}", short(&survey.moves, ", ", moving)));
    }
    if let Bot::Stops { .. } = survey.bot {
        parts.push(format!("the bot: {} meanwhile", holds(survey.offer())));
    }
    if parts.is_empty() { "no addon of v1 or v2 is here".to_owned() } else { parts.join("; ") }
}

/// The three lists, an addon a line.
pub fn full(survey: &Survey) -> String {
    let mut lines = Vec::new();
    if !survey.moves.is_empty() {
        lines.push("These addons move to v3 on their own:".to_owned());
        lines.extend(survey.moves.iter().map(|addon| format!("  {}", moving(addon))));
    }
    if !survey.stops.is_empty() {
        lines.push("These addons stop. Their data stay, and a version for v3 can be installed over them:".to_owned());
        lines.extend(survey.stops.iter().map(|stop| format!("  {}: {}", named(stop), in_full(&stop.origin))));
    }
    match &survey.bot {
        Bot::Apart => {}
        Bot::Moves(iid) => lines.push(format!("The bot: {iid} keeps it.")),
        Bot::Stops { iid, .. } => lines.push(format!("The bot: {iid} has it and stops; {} meanwhile.", holds(survey.offer()))),
    }
    if lines.is_empty() { "No addon of v1 or v2 is here.".to_owned() } else { lines.join("\n") }
}

/// What the admin is asked after the lists.
pub fn question(survey: &Survey) -> String {
    format!("Go on? {} will stop", addons(survey.stops.len()))
}

/// The question whether the other one shall have the bot, where the lists have said that this one does.
pub fn other_holder(holder: Holder) -> &'static str {
    if holder == Holder::Official { "Shall nobody hold the bot instead?" } else { "Shall the official bot hold it instead?" }
}

/// Who has the bot where it is not the one the lists have said.
pub fn named_holder(holder: Holder) -> String {
    format!("As --bot has it, {} meanwhile.", holds(holder))
}

/// What the update goes on with; None when nothing stops.
pub fn confirmed(survey: &Survey, holder: Holder) -> Option<String> {
    let bot = if matches!(survey.bot, Bot::Stops { .. }) { format!("; the bot: {} meanwhile", holds(holder)) } else { String::new() };
    (!survey.stops.is_empty()).then(|| format!("Confirmed: {} will stop{bot}.", addons(survey.stops.len())))
}

fn addons(n: usize) -> String {
    if n == 1 { "1 addon".to_owned() } else { format!("{n} addons") }
}

/// The first of a list, and how many more there are.
fn short<T>(list: &[T], between: &str, shown: impl Fn(&T) -> String) -> String {
    let mut named: Vec<String> = list.iter().take(NAMED_MAX).map(shown).collect();
    if list.len() > NAMED_MAX {
        named.push(format!("and {} more", list.len() - NAMED_MAX));
    }
    named.join(between)
}

fn moving(addon: &Moving) -> String {
    let from = [addon.iid.as_str(), addon.from.version.as_str()];
    let from: Vec<&str> = from.into_iter().filter(|word| !word.is_empty()).collect();
    format!("{} → {}", from.join(" "), addon.to.version)
}

fn named(stop: &Stopping) -> String {
    let name = if valid_id(&stop.iid) { stop.iid.as_str() } else { "an addon with no sound id" };
    if stop.version.is_empty() { name.to_owned() } else { format!("{name} {}", stop.version) }
}

fn holds(holder: Holder) -> &'static str {
    match holder {
        Holder::Keep => "its addon holds it",
        Holder::Official => "the official bot holds it",
        Holder::None => "nobody holds it",
    }
}

fn in_short(origin: &Origin) -> String {
    match origin {
        Origin::Registry { v3: InRegistry::Known(version), .. } => format!("v3 is out: {version}"),
        Origin::Registry { v3: InRegistry::No, .. } | Origin::Catalog => "no v3 yet".into(),
        Origin::Registry { v3: InRegistry::Unknown, .. } => "not known whether v3 is out".into(),
        Origin::Source => "from a source of yours".into(),
        Origin::OwnImage => "own image".into(),
        Origin::OwnProcess => "own process".into(),
        Origin::Unreadable => "unreadable record".into(),
    }
}

fn in_full(origin: &Origin) -> String {
    match origin {
        Origin::Registry { repo, v3 } => {
            let from = if repo.is_empty() { "the registry".to_owned() } else { format!("the registry, {repo}") };
            match v3 {
                InRegistry::Known(version) => format!("from {from}, which has {version} for v3"),
                InRegistry::No => format!("from {from}, which has nothing for v3 yet"),
                InRegistry::Unknown => format!("from {from}; whether it has a version for v3 is not known"),
            }
        }
        Origin::Source => "from a source you added".into(),
        Origin::Catalog => "from the catalog, which has nothing for v3 yet".into(),
        Origin::OwnImage => "an image of your own".into(),
        Origin::OwnProcess => "a process of your own".into(),
        Origin::Unreadable => format!("its record in {ROOT_STATE} cannot be read"),
    }
}

#[cfg(test)]
mod tests {
    use super::super::survey::tests::build;
    use super::*;
    use crate::addon::Installed;

    fn moving(iid: &str, version: &str) -> Moving {
        let from = Installed { version: version.into(), ..Installed::default() };
        Moving { iid: iid.into(), from, to: build(&format!("getmikan/{iid}"), "3.0.0") }
    }

    fn stopping(iid: &str, version: &str, origin: Origin) -> Stopping {
        Stopping { iid: iid.into(), entry: Installed::default(), version: version.into(), origin }
    }

    fn registry(repo: &str, v3: InRegistry) -> Origin {
        Origin::Registry { repo: repo.into(), v3 }
    }

    /// The server of the example in §16.4.1.
    fn example() -> Survey {
        Survey {
            moves: vec![moving("yookassa", "1.0.7"), moving("telegram", "0.5.1.0")],
            stops: vec![
                stopping("subs-bot", "2.0.2", registry("github.com/acme/subs-bot", InRegistry::No)),
                stopping("my-bot", "", Origin::OwnProcess),
            ],
            bot: Bot::Stops { iid: "subs-bot".into(), official: Some(Box::new(build("getmikan/telegram", "3.0.0"))), auto: true },
            catalog: None,
            schema: 98,
        }
    }

    #[test]
    fn the_first_line_is_that_of_the_spec() {
        assert_eq!(
            first_line(&example()),
            "nothing was changed: 2 addons would stop (subs-bot 2.0.2, no v3 yet; my-bot, own process); move to v3 on their own: yookassa 1.0.7 → 3.0.0, telegram 0.5.1.0 → 3.0.0; the bot: the official bot holds it meanwhile. To go on, run mikan update on the server and confirm, or mikan update --stop-addons"
        );
        assert_eq!(question(&example()), "Go on? 2 addons will stop");
        let again = first_line_again(&example());
        assert!(again.contains(&summary(&example())) && !again.contains("nothing was changed"), "{again}");
    }

    #[test]
    fn what_was_confirmed_is_told_with_the_one_that_has_the_bot() {
        let told = |holder| confirmed(&example(), holder);
        assert_eq!(told(Holder::None).unwrap(), "Confirmed: 2 addons will stop; the bot: nobody holds it meanwhile.");
        assert_eq!(told(Holder::Official).unwrap(), "Confirmed: 2 addons will stop; the bot: the official bot holds it meanwhile.");
        let moved = Survey { bot: Bot::Moves("telegram".into()), ..example() };
        assert_eq!(confirmed(&moved, Holder::Keep).unwrap(), "Confirmed: 2 addons will stop.");
        assert_eq!(confirmed(&Survey { stops: Vec::new(), ..moved }, Holder::Keep), None);
    }

    #[test]
    fn the_first_line_names_eight_of_a_list() {
        let stops = |n: usize| (0..n).map(|i| stopping(&format!("a{i}"), "", Origin::OwnImage)).collect();
        let survey = Survey { stops: stops(9), moves: Vec::new(), bot: Bot::Apart, ..example() };
        let line = summary(&survey);
        assert!(line.starts_with("9 addons would stop (a0, own image; ") && line.ends_with("a7, own image; and 1 more)"), "{line}");
        assert!(!summary(&Survey { stops: stops(8), ..survey }).contains("more"));
        let one = Survey { stops: stops(1), moves: Vec::new(), bot: Bot::Apart, ..example() };
        assert_eq!(summary(&one), "1 addon would stop (a0, own image)");
        assert_eq!(question(&one), "Go on? 1 addon will stop");
        assert_eq!(summary(&Survey { stops: Vec::new(), ..one }), "no addon of v1 or v2 is here");
    }

    #[test]
    fn the_lists_in_full_have_an_addon_a_line() {
        let mut survey = example();
        survey.stops.extend([
            stopping("out", "1.0", registry("github.com/acme/out", InRegistry::Known("3.0.1".into()))),
            stopping("dark", "", registry("", InRegistry::Unknown)),
            stopping("mine", "0.1", Origin::Source),
            stopping("tribute", "1.1.0", Origin::Catalog),
            stopping("image", "", Origin::OwnImage),
            stopping("\u{1b}[2J\n", "", Origin::Unreadable),
        ]);
        survey.bot = Bot::Stops { iid: "subs-bot".into(), official: None, auto: true };
        let want = "These addons move to v3 on their own:
  yookassa 1.0.7 → 3.0.0
  telegram 0.5.1.0 → 3.0.0
These addons stop. Their data stay, and a version for v3 can be installed over them:
  subs-bot 2.0.2: from the registry, github.com/acme/subs-bot, which has nothing for v3 yet
  my-bot: a process of your own
  out 1.0: from the registry, github.com/acme/out, which has 3.0.1 for v3
  dark: from the registry; whether it has a version for v3 is not known
  mine 0.1: from a source you added
  tribute 1.1.0: from the catalog, which has nothing for v3 yet
  image: an image of your own
  an addon with no sound id: its record in addons/state.json cannot be read
The bot: subs-bot has it and stops; nobody holds it meanwhile.";
        assert_eq!(full(&survey), want);
        assert!(!first_line(&survey).contains(['\u{1b}', '\n']));
        let kept = Survey { bot: Bot::Moves("telegram".into()), ..survey };
        assert!(full(&kept).ends_with("\nThe bot: telegram keeps it.") && !summary(&kept).contains("the bot"));
        assert_eq!(full(&Survey { moves: Vec::new(), stops: Vec::new(), bot: Bot::Apart, ..kept }), "No addon of v1 or v2 is here.");
    }
}
