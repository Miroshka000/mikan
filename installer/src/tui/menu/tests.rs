use std::sync::mpsc;

use ratatui::Terminal;
use ratatui::backend::TestBackend;

use super::actions::{Act, new_node_text};
use super::crossing::{Lists, Next};
use super::*;
use crate::addon::Installed;
use crate::config::Config;
use crate::transition::confirm::{self, Answer, Meanwhile, Who};
use crate::transition::survey::tests::build;
use crate::transition::survey::{Bot, Moving, Origin, Stopping, Survey};
use crate::tui::clipboard::{self, Mux};

/// A panel's link with a domain, longer than the content of a 100-column menu.
const LINK: &str = "https://panel.a-rather-long-company-domain.example.org:21707/Kq7vN2xTg4mRz8pLw3YbC5dE/";
const _: () = assert!(LINK.len() > 80);

/// The menu of a panel with nothing read, at section.
fn menu_at(section: Section) -> Menu {
    let config = Config::from_env_text("/nonexistent", "MIKAN_VERSION=0.5.2.1\n").unwrap();
    let mut m = Menu::with(Install { config, node: false });
    m.at = m.sections.iter().position(|s| *s == section).expect("a section of a panel");
    m
}

/// What `mikan admin url` prints: the link, then the login.
fn read_link(m: &mut Menu) {
    m.url = Task::Done(Ok(format!("{LINK}\nLogin: admin")));
}

/// Ends a job of the Backups section with result, as the next tick sees it.
fn finish(m: &mut Menu, restoring: bool, result: Result<String, String>) {
    let (tx, rx) = mpsc::channel();
    tx.send(result).unwrap();
    m.job = Task::Running(rx);
    m.job_at = Section::Backups;
    m.restoring = restoring;
    m.tick();
    assert!(m.job.done().is_some());
}

/// The rows of the screen as text.
fn rows(t: &Terminal<TestBackend>) -> Vec<String> {
    let b = t.backend().buffer();
    b.content.chunks(b.area.width as usize).map(|r| r.iter().map(|c| c.symbol()).collect()).collect()
}

// A link longer than its column is drawn under its label, from the edge of the content:
// its pieces start in one column, with no spaces of the label's column between them. In
// GitHub issue #362 the link was copied from the screen without its last 12 characters.
#[test]
fn the_access_link_is_drawn_under_its_label() {
    let mut m = menu_at(Section::Access);
    read_link(&mut m);
    let mut t = Terminal::new(TestBackend::new(100, 30)).unwrap();
    t.draw(|f| m.draw(f)).unwrap();
    let rows = rows(&t);
    let (y, x) = rows
        .iter()
        .enumerate()
        .find_map(|(y, r)| r.find("https://").map(|i| (y, r[..i].chars().count())))
        .expect("the link is on the screen");
    let piece = |y: usize| rows[y].chars().skip(x).take_while(|c| !c.is_whitespace() && *c != '│').collect::<String>();
    assert_eq!(piece(y - 1), "Panel", "the label is alone on the line above");
    assert_eq!(piece(y) + &piece(y + 1), LINK, "{rows:#?}");
    assert!(rows.iter().any(|r| r.contains("Copy / print link")), "{rows:#?}");
}

// A panel alone has no camouflage sites and no node's logs; its Nodes section can put the
// panel's own node on this server, after a question, and a panel with its node can take it
// off the same way.
#[test]
fn the_menu_puts_the_panels_own_node_here_and_takes_it_off() {
    let config = Config::from_env_text("/nonexistent", "MIKAN_VERSION=0.5.3.0\nMIKAN_LOCAL_NODE=off\n").unwrap();
    let mut m = Menu::with(Install { config, node: false });
    assert!(!m.sections.contains(&Section::Sites) && m.sections.contains(&Section::Nodes), "{:?}", m.sections);
    assert_eq!(m.log_filters(), ["all", "panel"]);
    m.at = m.sections.iter().position(|s| *s == Section::Nodes).unwrap();
    m.inside = true;
    for _ in 0..5 {
        m.key(KeyEvent::from(KeyCode::Down));
    }
    assert_eq!(m.pick, 2, "three rows");
    m.enter();
    assert!(matches!(m.prompt.take(), Some(Prompt::Confirm { then: Act::LocalNode, .. })));
    let mut t = Terminal::new(TestBackend::new(100, 30)).unwrap();
    t.draw(|f| m.draw(f)).unwrap();
    let rows = rows(&t);
    assert!(rows.iter().any(|r| r.contains("Node on this server")), "{rows:#?}");
    assert!(rows.iter().any(|r| r.contains("panel only 0.5.3.0")), "the title says what runs here: {rows:#?}");
    let with_node = menu_at(Section::Nodes);
    assert!(with_node.sections.contains(&Section::Sites) && with_node.node_actions().len() == 3);
    assert_eq!(with_node.node_actions()[2].0, "Node off this server");
    assert_eq!(with_node.log_filters(), ["all", "panel", "node"]);
    // The node came: Nodes stays open, the sites are back, and the third row takes the node
    // off again, after its own question.
    m.pick = 2;
    let config = Config::from_env_text("/nonexistent", "MIKAN_VERSION=0.5.3.0\n").unwrap();
    m.use_install(Install { config, node: false });
    assert_eq!((m.section(), m.pick), (Section::Nodes, 2));
    assert!(m.sections.contains(&Section::Sites));
    m.enter();
    assert!(matches!(
        m.prompt.take(),
        Some(Prompt::Confirm { question, then: Act::LocalNodeOff }) if question == crate::localnode::REMOVE_QUESTION
    ));
}

// The link's own action comes first, under the cursor when Access opens; the three changes
// after it ask before they run.
#[test]
fn access_has_the_link_and_three_changes() {
    let mut m = menu_at(Section::Access);
    m.inside = true;
    for _ in 0..6 {
        m.key(KeyEvent::from(KeyCode::Down));
    }
    assert_eq!(m.pick, 3, "four rows");
    m.pick = 1;
    m.enter();
    assert!(matches!(m.prompt.take(), Some(Prompt::Confirm { then: Act::ResetPassword, .. })));
    m.pick = 2;
    m.enter();
    assert!(matches!(m.prompt.take(), Some(Prompt::Confirm { then: Act::ResetPath, .. })));
    m.pick = 3;
    m.enter();
    assert!(matches!(m.prompt.take(), Some(Prompt::Confirm { then: Act::Disable2fa, .. })));
}

// Copy / print link sends the link in OSC 52 and, when the menu closes, prints it last and
// alone on its line, to be copied whole from the terminal.
#[test]
fn the_link_is_copied_and_printed_whole() {
    let mut m = menu_at(Section::Access);
    let mut out = Vec::new();
    m.copy_link(&mut out, Mux::Direct);
    assert!(out.is_empty() && matches!(m.job.done(), Some(Err(_))), "nothing to copy before the link is read");
    assert!(m.farewell().is_none());
    read_link(&mut m);
    m.notes.push("New admin password:\nsecret".into());
    m.copy_link(&mut out, Mux::Tmux);
    assert_eq!(out, clipboard::osc52(LINK, Mux::Tmux).as_bytes());
    assert!(matches!(m.job.done(), Some(Ok(_))) && m.job_at == Section::Access);
    let text = m.farewell().expect("the notes and the link");
    assert!(text.starts_with("New admin password:"), "{text}");
    assert_eq!(text.lines().last(), Some(LINK), "{text}");
}

// What the menu read from the panel belongs to the data a restore replaces: after a restore
// that succeeded it is read again, after a backup or a failed restore it stays.
#[test]
fn a_restore_forgets_what_was_read_from_the_panel() {
    let mut m = menu_at(Section::Backups);
    read_link(&mut m);
    m.nodes = Task::Done(Ok("1  old  203.0.113.7".into()));
    m.scan = Task::Done(Ok(sites::Scan::default()));
    m.rows = vec![Site::default()];
    m.print_link = true;
    let read = |m: &Menu| m.url.done().is_some() && m.nodes.done().is_some() && m.scan.done().is_some() && !m.rows.is_empty();
    finish(&mut m, false, Ok("Saved /opt/mikan/backups/mikan-1.tar.gz".into()));
    assert!(read(&m), "a backup changes nothing");
    finish(&mut m, true, Err("the archive is empty".into()));
    assert!(read(&m), "a failed restore changes nothing");
    assert!(m.farewell().is_some_and(|t| t.ends_with(LINK)));
    finish(&mut m, true, Ok("Restored from /opt/mikan/backups/mikan-1.tar.gz".into()));
    assert!(m.url.idle() && m.nodes.idle() && m.scan.idle() && m.rows.is_empty(), "read again when their sections open");
    assert!(m.farewell().is_none(), "the link of before the restore is not printed");
}

// A new node's steps give the command and the key apart: the command is the panel's own
// release's and holds no key, which the installer asks for.
#[test]
fn a_new_node_gets_the_command_and_the_key_apart() {
    let key = "mk1.AbCdEfGhIjKlMnOpQrStUvWxYz0123456789";
    let text = new_node_text("de-1", "0.5.2.1", key);
    let lines: Vec<&str> = text.lines().collect();
    let command = release::join_command("0.5.2.1");
    assert!(lines.contains(&command.as_str()), "the command alone on its line: {text}");
    assert!(lines.contains(&key), "the key alone on its line: {text}");
    assert!(!command.contains(key) && command.contains("--release 0.5.2.1 --join"), "{command}");
    assert!(text.starts_with("Node de-1 is added."));
}

// An update's thread that ends without its last word (a panic) ends the update for the
// menu: otherwise busy() would hold the menu open for good, and after a dropped ssh session
// the process would wait for it forever.
#[test]
fn an_update_thread_gone_without_a_word_ends_the_update() {
    let mut m = menu_at(Section::Update);
    let (tx, rx) = mpsc::channel();
    tx.send(Upd::Line("Pulling".into())).unwrap();
    drop(tx);
    m.updating = Some(rx);
    assert!(m.busy());
    m.tick();
    assert!(!m.busy());
    assert_eq!(m.upd_lines, ["Pulling"]);
    assert!(matches!(&m.upd_result, Some(Err(e)) if e.contains("stopped half way")), "{:?}", m.upd_result);
    // One that said Done ends with what it said.
    let (tx, rx) = mpsc::channel();
    tx.send(Upd::Done(Ok(()))).unwrap();
    drop(tx);
    m.updating = Some(rx);
    m.tick();
    assert!(!m.busy() && matches!(m.upd_result, Some(Ok(()))));
}

/// A server that waits for the move to addons v3, with these to stop. shop-bot has the bot, and nobody has it
/// meanwhile unless official.
fn waits_at_update(stops: &[&str], official: bool, who: Who) -> Menu {
    let stopping =
        |iid: &&str| Stopping { iid: (*iid).into(), entry: Installed::default(), version: "2.0.2".into(), origin: Origin::OwnImage };
    let from = Installed { version: "1.0.7".into(), ..Installed::default() };
    let survey = Survey {
        moves: vec![Moving { iid: "yookassa".into(), from, to: build("getmikan/yookassa", "3.0.0") }],
        stops: stops.iter().map(stopping).collect(),
        bot: match stops {
            ["shop-bot", ..] => {
                Bot::Stops { iid: "shop-bot".into(), official: official.then(|| Box::new(build("getmikan/telegram", "3.0.0"))), auto: true }
            }
            _ => Bot::Apart,
        },
        catalog: None,
        schema: 98,
    };
    let mut m = menu_at(Section::Update);
    m.inside = true;
    m.crossing.waiting = Some("the mikan command is 3.0.0, and this server waits for the move to addons v3".into());
    m.crossing.read_at = Some(Instant::now());
    let decision = confirm::decide(&survey, Answer::default(), who, None);
    m.crossing.lists = Task::Done(Ok(Lists { survey, decision }));
    m
}

/// The screen as one text, on a terminal of this size.
fn screen(m: &mut Menu, width: u16, height: u16) -> String {
    let mut t = Terminal::new(TestBackend::new(width, height)).unwrap();
    t.draw(|f| m.draw(f)).unwrap();
    rows(&t).join("\n")
}

fn press(m: &mut Menu, keys: &[KeyCode]) {
    for key in keys {
        m.key(KeyEvent::from(*key));
    }
}

#[test]
fn a_server_that_waits_for_the_move_shows_what_becomes_of_the_addons() {
    let mut m = waits_at_update(&["shop-bot", "crm"], true, Who::Admin);
    let shown = screen(&mut m, 100, 30);
    for part in [
        "Update ●",
        "0.5.2.1",
        "! the mikan command is 3.0.0",
        "yookassa 1.0.7 → 3.0.0",
        "  shop-bot 2.0.2: an image of your own",
        "  crm 2.0.2: an image of your own",
        "The bot: shop-bot has it and stops",
        "› Update now   enter",
    ] {
        assert!(shown.contains(part), "{part}: {shown}");
    }
    m.at = 0;
    assert!(screen(&mut m, 100, 30).contains("See Update."), "Status says where to go");
}

/// What the update is told when the admin answers the last question with a yes.
fn confirmed(m: &mut Menu) -> Option<Answer> {
    press(m, &[KeyCode::Down]);
    match &m.prompt {
        Some(Prompt::Choose { rows, at, .. }) => match rows[*at].2 {
            Some(Act::Cross(answer)) => Some(answer),
            _ => None,
        },
        _ => None,
    }
}

// The bot goes first to the one the lists have named.
#[test]
fn the_menu_asks_who_has_the_bot_and_then_whether_to_go_on() {
    let answer = |bot| Some(Answer { stop_addons: true, bot });
    for (keys, want) in
        [(&[KeyCode::Enter][..], Meanwhile::Official), (&[KeyCode::Down, KeyCode::Down, KeyCode::Enter][..], Meanwhile::None)]
    {
        let mut m = waits_at_update(&["shop-bot", "crm"], true, Who::Admin);
        press(&mut m, &[KeyCode::Enter]);
        let shown = screen(&mut m, 100, 30);
        assert!(shown.contains("› The official bot") && shown.contains("  Nobody") && shown.contains("  crm 2.0.2"), "{shown}");
        press(&mut m, keys);
        let shown = screen(&mut m, 100, 30);
        assert!(shown.contains("Go on? 2 addons will stop") && shown.contains("› No"), "{shown}");
        assert_eq!(confirmed(&mut m), answer(Some(want)));
    }
    for (stops, want) in [(&["shop-bot"][..], Some(Meanwhile::None)), (&["crm"][..], None)] {
        let mut m = waits_at_update(stops, false, Who::Admin);
        press(&mut m, &[KeyCode::Enter]);
        assert_eq!(confirmed(&mut m), answer(want), "there is nobody to choose");
    }
}

#[test]
fn neither_esc_nor_enter_alone_starts_the_update() {
    use KeyCode::{Enter, Esc};
    for keys in [&[Enter, Esc][..], &[Enter, Enter, Esc][..], &[Esc][..], &[Enter, Enter, Enter][..]] {
        let mut m = waits_at_update(&["shop-bot"], true, Who::Admin);
        press(&mut m, keys);
        assert!(m.prompt.is_none() && m.updating.is_none() && m.upd_result.is_none(), "{keys:?}");
    }
}

#[test]
fn an_operator_is_neither_asked_nor_starts_it() {
    let mut m = waits_at_update(&["shop-bot"], true, Who::Support);
    press(&mut m, &[KeyCode::Enter, KeyCode::Enter]);
    assert!(m.prompt.is_none() && m.updating.is_none());
    let shown = screen(&mut m, 100, 30);
    assert!(shown.contains("only the admin confirms") && !shown.contains("Update now"), "{shown}");
}

#[test]
fn enter_goes_by_what_was_read() {
    let ask = || waits_at_update(&["crm"], true, Who::Admin);
    assert_eq!(ask().next_of_crossing(), Next::Ask);
    for who in [Who::Admin, Who::Support] {
        assert_eq!(waits_at_update(&[], true, who).next_of_crossing(), Next::Update, "nothing stops");
    }
    let mut m = ask();
    m.crossing.read_at = Instant::now().checked_sub(Duration::from_secs(3600));
    assert_eq!(m.next_of_crossing(), Next::Read, "the lists are old");
    m.crossing.lists = Task::Done(Err("what becomes of the addons is not known: ask PostgreSQL".into()));
    assert_eq!(m.next_of_crossing(), Next::Read);
    assert!(screen(&mut m, 100, 30).contains("ask PostgreSQL"));
    let (_tx, rx) = mpsc::channel();
    m.crossing.lists = Task::Running(rx);
    press(&mut m, &[KeyCode::Enter]);
    assert!(m.updating.is_none() && m.prompt.is_none(), "what is not known yet is not confirmed");
    for (latest, want) in [("0.5.2.1", Next::Check), ("3.0.0", Next::Ask)] {
        let mut m = ask();
        let manifest = serde_json::json!({"version": latest, "published": "", "image": "", "digest": "", "installer": {}});
        m.latest = Task::Done(Ok(serde_json::from_value(manifest).unwrap()));
        assert_eq!(m.next_of_crossing(), want, "{latest}");
    }
}

// To open Update is to look at it, and an update that has ended does not go on by itself.
#[test]
fn what_stops_is_seen_before_enter_goes_on() {
    let mut m = waits_at_update(&["crm"], true, Who::Admin);
    m.inside = false;
    press(&mut m, &[KeyCode::Enter]);
    assert!(m.inside && m.prompt.is_none());
    m.upd_result = Some(Err("the backup failed".into()));
    assert!(screen(&mut m, 100, 30).contains("the backup failed"));
    press(&mut m, &[KeyCode::Enter]);
    assert!(m.prompt.is_none() && screen(&mut m, 100, 30).contains("crm 2.0.2"));
}

// The admin of a small terminal can read all of what they confirm.
#[test]
fn long_lists_scroll_to_their_end() {
    let stops: Vec<String> = (0..40).map(|i| format!("addon-{i}")).collect();
    let stops: Vec<&str> = stops.iter().map(String::as_str).collect();
    let mut m = waits_at_update(&stops, true, Who::Admin);
    let shown = screen(&mut m, 72, 22);
    assert!(shown.contains(" more") && !shown.contains("addon-39"), "{shown}");
    for _ in 0..9 {
        press(&mut m, &[KeyCode::PageDown]);
    }
    let shown = screen(&mut m, 72, 22);
    assert!(shown.contains("addon-39") && !shown.contains(" more"), "{shown}");
    press(&mut m, &[KeyCode::Up]);
    assert!(screen(&mut m, 72, 22).contains("↓ 1 more"), "it went no further than the end");
    press(&mut m, &[KeyCode::Enter, KeyCode::PageUp, KeyCode::PageUp, KeyCode::PageUp, KeyCode::PageUp, KeyCode::PageUp]);
    let shown = screen(&mut m, 72, 22);
    assert!(shown.contains("yookassa 1.0.7") && shown.contains("Go on? 40 addons will stop"), "{shown}");
}

// The log of an update is longer than a small terminal, and how it ended comes last.
#[test]
fn the_end_of_an_update_is_on_the_screen() {
    let mut m = menu_at(Section::Update);
    m.upd_lines = vec!["one\ntwo\n  three".into(); 20];
    m.upd_result = Some(Err("the new version did not start".into()));
    let shown = screen(&mut m, 72, 22);
    assert!(shown.contains("did not start") && shown.contains("  three"), "{shown}");
}
