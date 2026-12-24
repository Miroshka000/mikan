//! What the admin can do from the menu: the action of each row, the questions asked before
//! one runs, and the job that runs it beside the screen.

use std::io::Write;
use std::path::PathBuf;

use ratatui::crossterm::event::{KeyCode, KeyEvent};

use super::{Menu, Section};
use crate::config::{Config, Kind};
use crate::lock::{self, Wait};
use crate::ops;
use crate::release;
use crate::sites;
use crate::transition::confirm::{Answer, Meanwhile};
use crate::tui::clipboard::{self, Mux};
use crate::tui::widgets::{Input, Task};
use crate::{DIR, backup, docker, localnode};

#[derive(Clone)]
pub(super) enum Act {
    ResetPassword,
    ResetPath,
    Disable2fa,
    NodeName,
    NodeHost(String),
    NodeKey,
    /// The panel's own node on this server (localnode.rs).
    LocalNode,
    /// The panel's own node off this server (localnode.rs).
    LocalNodeOff,
    Backup,
    Restore(PathBuf),
    Join,
    Uninstall,
    /// Who has the bot in the move to addons v3 (crossing.rs).
    GiveBot(Meanwhile),
    /// The update that makes the move, as the admin has confirmed it.
    Cross(Answer),
}

pub(super) enum Prompt {
    Confirm {
        question: String,
        then: Act,
    },
    Text {
        label: String,
        hint: String,
        input: Input,
        then: Act,
    },
    /// One of rows, each a label, a hint and what it does: None leaves all as it is.
    Choose {
        question: String,
        rows: Vec<(&'static str, &'static str, Option<Act>)>,
        at: usize,
    },
}

pub(super) type Job = Task<Result<String, String>>;

pub(super) fn job(f: impl FnOnce() -> anyhow::Result<String> + Send + 'static) -> Job {
    Task::start(move || f().map_err(|e| format!("{e:#}")))
}

/// What to do on a new node's server: the command apart from the key, which the installer
/// asks for, so the key stays out of the command line and the shell's history.
pub(super) fn new_node_text(name: &str, version: &str, key: &str) -> String {
    format!(
        "Node {name} is added. On its server, as root:\n\n1. Run this command:\n{}\n\n2. When it asks for the join key, paste this one:\n{key}",
        release::join_command(version)
    )
}

/// Runs `mikan admin …` in the panel and returns what it printed.
pub(super) fn admin_text(args: &[&str]) -> anyhow::Result<String> {
    let out = docker::check(docker::admin(args, None)?)?;
    let mut text = String::from_utf8_lossy(&out.stdout).trim_end().to_owned();
    let err = String::from_utf8_lossy(&out.stderr);
    if !err.trim().is_empty() {
        if !text.is_empty() {
            text.push('\n');
        }
        text.push_str(err.trim_end());
    }
    Ok(text)
}

impl Menu {
    /// Switches a node's automatic updates. .env is read again first: the node's own timer
    /// may have changed its image since the menu opened, and saving the old copy would put
    /// the old version back.
    pub(super) fn toggle_auto(&mut self) {
        let mut quiet = |_: &str| {};
        let result = (|| -> anyhow::Result<()> {
            let Some(_lock) = lock::acquire(Wait::Skip, &mut quiet)? else {
                anyhow::bail!("an update or another change is running: try again when it ends");
            };
            let mut env = Config::load(DIR)?;
            let on = env.get("MIKAN_AUTO_UPDATE") == Some("1");
            env.set("MIKAN_AUTO_UPDATE", if on { "0" } else { "1" })?;
            env.save()?;
            self.install.config = env;
            Ok(())
        })();
        if let Err(e) = result {
            self.upd_result = Some(Err(format!("not changed: {e:#}")));
        }
    }

    /// Copy / print link: the link goes to the terminal's clipboard in OSC 52, and is printed
    /// alone on its line when the menu closes. On the screen a long link is cut in two, and
    /// a terminal without OSC 52 ignores the sequence: copied from that line, it is whole.
    pub(super) fn copy_link(&mut self, out: &mut dyn Write, mux: Mux) {
        self.job_title = "Panel link".into();
        self.job_at = Section::Access;
        let Some(link) = self.panel_link().map(str::to_owned) else {
            let why = if self.url.running() { "The link is still being read: try again in a moment." } else { "There is no link to copy." };
            self.job = Task::Done(Err(why.into()));
            return;
        };
        self.print_link = true;
        self.job = Task::Done(match clipboard::copy(out, &link, mux) {
            Ok(()) => Ok("Sent to the clipboard (a terminal without OSC 52 ignores it). When the menu closes, the link is printed alone on its line.".into()),
            Err(e) => Err(format!("The terminal did not take the link ({e}). When the menu closes, it is printed alone on its line.")),
        });
    }

    pub(super) fn enter(&mut self) {
        if self.job.running() {
            return;
        }
        let ask = |q: &str, then| Some(Prompt::Confirm { question: q.to_owned(), then });
        let text = |label: &str, hint: &str, then| {
            Some(Prompt::Text { label: label.to_owned(), hint: hint.to_owned(), input: Input::default(), then })
        };
        match self.section() {
            Section::Status => self.refresh_status(),
            Section::Update if self.updating.is_some() => {}
            Section::Update if self.waits() => self.go_on_crossing(),
            Section::Update => {
                if self.newer().is_some() {
                    self.start_update(Answer::default());
                }
            }
            Section::Access if self.pick == 0 => self.copy_link(&mut std::io::stdout().lock(), Mux::from_env()),
            Section::Access => {
                self.prompt = match self.pick {
                    1 => ask("Set a new admin password? All sessions end.", Act::ResetPassword),
                    2 => ask("Give the panel a new secret link? The old one stops working.", Act::ResetPath),
                    _ => ask("Turn off the admin's 2FA?", Act::Disable2fa),
                }
            }
            Section::Nodes => {
                self.prompt = match self.pick {
                    0 => text("Name of the node", "its group in subscriptions, like 🇺🇸 USA", Act::NodeName),
                    1 => text("Node ID", "from the list above; the old key stops working", Act::NodeKey),
                    // The third row puts the panel's own node here, or takes it off (node_actions).
                    2 if self.rows_len() > 2 => match self.install.kind() {
                        Kind::Panel => ask(localnode::REMOVE_QUESTION, Act::LocalNodeOff),
                        _ => ask(localnode::QUESTION, Act::LocalNode),
                    },
                    _ => None,
                }
            }
            Section::Backups => {
                self.prompt = if self.pick == 0 {
                    ask("Back up now?", Act::Backup)
                } else {
                    let f = self.backups[self.pick - 1].clone();
                    let name = f.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
                    ask(&format!("Replace the current data with {name}? mikan restarts."), Act::Restore(f))
                }
            }
            Section::Sites => match self.scan.done() {
                Some(Ok(scan)) if self.pick < self.rows.len() => {
                    let site = self.rows[self.pick].clone();
                    let own = scan.self_steal.clone();
                    self.job_title = format!("REALITY site {}", site.sni);
                    self.job_at = Section::Sites;
                    self.job = job(move || sites::apply(&site, own.as_ref()));
                }
                Some(Ok(_)) => {}
                _ if !self.scan.running() => self.scan = Task::start(sites::scan),
                _ => {}
            },
            Section::Join => self.prompt = text("New join key", "from the panel's Servers page", Act::Join),
            Section::Uninstall => {
                if self.gone {
                    return;
                }
                self.prompt = ask("Stop mikan and remove the mikan command? The data stays.", Act::Uninstall);
            }
            Section::Logs => {}
        }
    }

    fn act(&mut self, a: Act, value: String) {
        let restoring = matches!(a, Act::Restore(_));
        let (title, j): (&str, Job) = match a {
            Act::GiveBot(to) => return self.give_bot(to),
            Act::Cross(answer) => return self.start_update(answer),
            Act::ResetPassword => ("New admin password", job(|| admin_text(&["reset-password"]))),
            Act::ResetPath => ("New secret link", job(|| admin_text(&["reset-path"]))),
            Act::Disable2fa => ("2FA", job(|| admin_text(&["disable-2fa"]))),
            Act::NodeName => {
                self.prompt = Some(Prompt::Text {
                    label: "The node server's IP".into(),
                    hint: "or its host name".into(),
                    input: Input::default(),
                    then: Act::NodeHost(value),
                });
                return;
            }
            Act::NodeHost(name) => {
                let version = self.version.clone();
                (
                    "New node",
                    job(move || {
                        let out = docker::check(docker::admin(&["node", "add", "--name", name.as_str(), "--host", value.as_str()], None)?)?;
                        let key = String::from_utf8_lossy(&out.stdout).trim().to_owned();
                        Ok(new_node_text(&name, &version, &key))
                    }),
                )
            }
            Act::NodeKey => (
                "New node key",
                job(move || {
                    let out = docker::check(docker::admin(&["node", "key", value.as_str()], None)?)?;
                    let key = String::from_utf8_lossy(&out.stdout).trim().to_owned();
                    Ok(format!(
                        "The old key no longer works. On the node's server run `mikan join` and paste this key when asked (it holds the node's private key, so it stays out of the command line):\n\n{key}"
                    ))
                }),
            ),
            Act::LocalNode => (
                "Node on this server",
                job(|| {
                    let mut said = Vec::new();
                    localnode::add_here(&mut |l| said.push(l.to_owned()))?;
                    Ok(said.join("\n"))
                }),
            ),
            Act::LocalNodeOff => (
                "Node off this server",
                job(|| {
                    let mut said = Vec::new();
                    localnode::remove_here(&mut |l| said.push(l.to_owned()))?;
                    Ok(said.join("\n"))
                }),
            ),
            Act::Backup => ("Backup", job(|| backup::backup(&mut |_| {}).map(|f| format!("Saved {}", f.display())))),
            Act::Restore(f) => {
                ("Restore", job(move || backup::restore(&f, false, &mut |_| {}).map(|()| format!("Restored from {}", f.display()))))
            }
            Act::Join => ("Join key", job(move || ops::join(&value, None).map(|()| "The node runs with the new key.".into()))),
            Act::Uninstall => ("Uninstall", job(|| ops::uninstall().map(|_| "Done. Press Enter to leave.".into()))),
        };
        self.job_title = title.to_owned();
        self.job_at = self.section();
        self.job = j;
        self.restoring = restoring;
    }

    pub(super) fn prompt_key(&mut self, k: KeyEvent) {
        if matches!(k.code, KeyCode::PageUp | KeyCode::PageDown) && self.scroll_lists(k) {
            return;
        }
        let Some(p) = &mut self.prompt else { return };
        match p {
            Prompt::Choose { rows, at, .. } => match k.code {
                KeyCode::Up | KeyCode::Char('k') => *at = at.saturating_sub(1),
                KeyCode::Down | KeyCode::Char('j') => *at = (*at + 1).min(rows.len() - 1),
                KeyCode::Enter => {
                    let a = rows[*at].2.clone();
                    self.prompt = None;
                    if let Some(a) = a {
                        self.act(a, String::new());
                    }
                }
                KeyCode::Esc => self.prompt = None,
                _ => {}
            },
            Prompt::Confirm { then, .. } => match k.code {
                KeyCode::Enter | KeyCode::Char('y') => {
                    let a = then.clone();
                    self.prompt = None;
                    self.act(a, String::new());
                }
                KeyCode::Esc | KeyCode::Char('n') => self.prompt = None,
                _ => {}
            },
            Prompt::Text { input, then, .. } => match k.code {
                KeyCode::Enter if !input.text().is_empty() => {
                    let (a, v) = (then.clone(), input.text());
                    self.prompt = None;
                    self.act(a, v);
                }
                KeyCode::Esc => self.prompt = None,
                _ => {
                    input.key(k);
                }
            },
        }
    }
}
