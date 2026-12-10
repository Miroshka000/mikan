use std::sync::mpsc;

use ratatui::Terminal;
use ratatui::backend::TestBackend;

use super::actions::{Act, new_node_text};
use super::*;
use crate::config::Config;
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
