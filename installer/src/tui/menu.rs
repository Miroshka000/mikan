//! The menu of an installed server: status, updates, logs, access, REALITY sites, nodes
//! and backups. Every action is a `mikan` command too.

use std::collections::VecDeque;
use std::path::PathBuf;
use std::process::Child;
use std::sync::mpsc::Receiver;
use std::time::{Duration, Instant};

use ratatui::Frame;
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};
use ratatui::layout::{Constraint, Layout};
use ratatui::style::{Style, Stylize};
use ratatui::text::{Line, Span};
use ratatui::widgets::{Block, BorderType, Borders, Clear, Padding, Paragraph};

use super::Screen;
use super::widgets::{self, ACCENT, FAINT, Task, center, dim};
use crate::backup;
use crate::config::Kind;
use crate::ops::Install;
use crate::release::{self, Manifest};
use crate::sites::{self, Site};

mod actions;
mod crossing;
mod status;
mod view;

use actions::{Job, Prompt, admin_text, job};
use crossing::Crossing;
use status::{Status, Upd, update_messages};

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Section {
    Status,
    Update,
    Logs,
    Access,
    Sites,
    Nodes,
    Backups,
    Join,
    Uninstall,
}

impl Section {
    fn label(self) -> &'static str {
        match self {
            Section::Status => "Status",
            Section::Update => "Update",
            Section::Logs => "Logs",
            Section::Access => "Access",
            Section::Sites => "REALITY sites",
            Section::Nodes => "Nodes",
            Section::Backups => "Backups",
            Section::Join => "Join key",
            Section::Uninstall => "Uninstall",
        }
    }

    /// Whether opening it does already what Enter does in it. An update that may stop addons is looked at
    /// first.
    fn enters(self, waits: bool) -> bool {
        match self {
            Section::Update => !waits,
            _ => matches!(self, Section::Status | Section::Join | Section::Uninstall),
        }
    }

    fn lead(self, kind: Kind) -> &'static str {
        match self {
            Section::Status => "Containers, resources and the release. Refreshes every 10 seconds.",
            Section::Update => "Updates pull the signed release, back up first and go back if the new version does not start.",
            Section::Logs if kind == Kind::PanelAlone => "The last lines of the panel and its database, live.",
            Section::Logs => "The last lines of the panel and the node, live.",
            Section::Access => "The panel's link and the admin's login.",
            Section::Sites => {
                "The sites whose TLS probes of the VPN ports see. Look for sites next to the server and point every REALITY inbound at one."
            }
            Section::Nodes => "Other servers the panel drives. A new node gets a one-line install command with its key.",
            Section::Backups => "The database, certificates and settings, in /opt/mikan/backups.",
            Section::Join => "The node reaches its panel with the key from the panel's Servers page.",
            Section::Uninstall => {
                "Stops mikan and removes the mikan command, the update timer and the kernel tuning. The data and backups stay in /opt/mikan."
            }
        }
    }
}

pub struct Menu {
    install: Install,
    version: String,
    sections: Vec<Section>,
    at: usize,
    inside: bool,
    tick: usize,
    status: Task<Status>,
    status_at: Instant,
    latest: Task<anyhow::Result<Manifest>>,
    updating: Option<Receiver<Upd>>,
    upd_lines: Vec<String>,
    upd_progress: Option<f64>,
    upd_result: Option<Result<(), String>>,
    crossing: Crossing,
    logs: Option<(Child, Receiver<String>)>,
    log_lines: VecDeque<String>,
    log_filter: usize,
    log_back: usize,
    pick: usize,
    prompt: Option<Prompt>,
    job: Job,
    job_title: String,
    job_at: Section,
    /// Whether the job act() started last is a restore.
    restoring: bool,
    last_status: Option<Status>,
    /// What stays in the terminal after the menu closes: new keys, links, passwords.
    notes: Vec<String>,
    /// Copy / print link was chosen: the panel's link is printed when the menu closes.
    print_link: bool,
    url: Job,
    nodes: Job,
    backups: Vec<PathBuf>,
    scan: Task<anyhow::Result<sites::Scan>>,
    rows: Vec<Site>,
    gone: bool,
    /// Whether the panel's settings have automatic updates on (a file of the panel's, read
    /// every few seconds with the status, not on every frame).
    policy_on: bool,
    /// When a quit was refused because an operation runs.
    denied: Option<Instant>,
}

impl Menu {
    pub fn new() -> anyhow::Result<Self> {
        let mut m = Self::with(Install::load()?);
        m.latest = Task::start(release::latest);
        m.refresh_status();
        Ok(m)
    }

    /// The menu of install with nothing read or running yet.
    fn with(install: Install) -> Self {
        let version = install.version();
        let sections = sections(install.kind());
        let crossing = Crossing::of(&install);
        Self {
            install,
            version,
            sections,
            at: 0,
            inside: false,
            tick: 0,
            status: Task::Idle,
            status_at: Instant::now(),
            latest: Task::Idle,
            updating: None,
            upd_lines: Vec::new(),
            upd_progress: None,
            upd_result: None,
            crossing,
            logs: None,
            log_lines: VecDeque::new(),
            log_filter: 0,
            log_back: 0,
            pick: 0,
            prompt: None,
            job: Task::Idle,
            job_title: String::new(),
            job_at: Section::Status,
            restoring: false,
            last_status: None,
            notes: Vec::new(),
            print_link: false,
            url: Task::Idle,
            nodes: Task::Idle,
            backups: Vec::new(),
            scan: Task::Idle,
            rows: Vec::new(),
            gone: false,
            policy_on: false,
            denied: None,
        }
    }

    pub fn farewell(&self) -> Option<String> {
        let mut parts = self.notes.clone();
        if self.gone {
            parts.push(format!("mikan is stopped and the mikan command removed. The data and backups stay in {}.", crate::DIR));
        } else if self.print_link
            && let Some(link) = self.panel_link()
        {
            // The link as the menu knows it now, not as it was copied: a new secret link or a
            // restore may have replaced that one. Last and alone on its line, it is copied
            // whole from the terminal.
            parts.push(format!("Panel link:\n{link}"));
        }
        (!parts.is_empty()).then(|| parts.join("\n\n"))
    }

    fn section(&self) -> Section {
        self.sections[self.at]
    }

    /// Reads the install again after a change of what the server runs (a restore, the panel's
    /// own node put here): its sections follow, the one open stays open where it is still one,
    /// and the cursor stays on a row it has.
    fn reload(&mut self) {
        let Ok(install) = Install::load() else { return };
        self.use_install(install);
    }

    fn use_install(&mut self, install: Install) {
        let open = self.section();
        self.sections = sections(install.kind());
        self.at = self.sections.iter().position(|s| *s == open).unwrap_or(0);
        self.log_filter = 0;
        self.crossing = Crossing::of(&install);
        self.install = install;
        self.pick = self.pick.min(self.rows_len().saturating_sub(1));
    }

    /// The logs Tab goes through: a node's are all of its own, and a panel alone has no node's.
    fn log_filters(&self) -> &'static [&'static str] {
        match self.install.kind() {
            Kind::Panel => &["all", "panel", "node"],
            Kind::PanelAlone => &["all", "panel"],
            Kind::Node => &["all"],
        }
    }

    /// Quits unless something is running; then it says why not.
    fn quit(&mut self) -> bool {
        if self.busy() {
            self.denied = Some(Instant::now());
            return false;
        }
        self.stop_logs();
        true
    }

    /// What a section loads when it is opened.
    fn open(&mut self) {
        self.pick = 0;
        self.prompt = None;
        if self.section() != Section::Logs {
            self.stop_logs();
        }
        match self.section() {
            Section::Logs if self.logs.is_none() => self.start_logs(),
            Section::Backups => self.backups = backup::backups(),
            Section::Update => self.look_at_crossing(),
            _ => self.read_panel(),
        }
    }

    /// The rows of the content an action list has, for ↑↓.
    fn rows_len(&self) -> usize {
        match self.section() {
            Section::Access => 4,
            Section::Nodes => self.node_actions().len(),
            Section::Backups => 1 + self.backups.len(),
            Section::Sites => self.rows.len(),
            _ => 0,
        }
    }

    /// The actions of Nodes: a panel alone can put its own node here too, and a panel with its
    /// node here can take it off.
    fn node_actions(&self) -> &'static [(&'static str, &'static str)] {
        const ALONE: [(&str, &str); 3] = [
            ("Add a node", "prints the install command with its key"),
            ("New key", "for a node whose key leaked"),
            ("Node on this server", "the panel's own node here; asks first"),
        ];
        const WITH_NODE: [(&str, &str); 3] =
            [ALONE[0], ALONE[1], ("Node off this server", "the panel runs alone, the node's protocols stay; asks first")];
        match self.install.kind() {
            Kind::PanelAlone => &ALONE,
            Kind::Panel => &WITH_NODE,
            Kind::Node => &ALONE[..2],
        }
    }
}

/// The sections of the menu of a server of kind: a node's are few, and the camouflage sites
/// are the panel's own node's.
fn sections(kind: Kind) -> Vec<Section> {
    match kind {
        Kind::Node => vec![Section::Status, Section::Update, Section::Logs, Section::Join, Section::Backups, Section::Uninstall],
        Kind::Panel => vec![
            Section::Status,
            Section::Update,
            Section::Logs,
            Section::Access,
            Section::Sites,
            Section::Nodes,
            Section::Backups,
            Section::Uninstall,
        ],
        Kind::PanelAlone => {
            vec![Section::Status, Section::Update, Section::Logs, Section::Access, Section::Nodes, Section::Backups, Section::Uninstall]
        }
    }
}

impl Screen for Menu {
    fn tick(&mut self) {
        self.tick = self.tick.wrapping_add(1);
        if self.status.poll() {
            self.last_status = self.status.take().or(self.last_status.take());
        }
        // Every refresh starts docker processes (`docker stats` samples for a second or two):
        // on a small server, every 10 s is enough.
        if self.section() == Section::Status && !self.status.running() && self.status_at.elapsed() > Duration::from_secs(10) {
            self.refresh_status();
        }
        self.latest.poll();
        self.url.poll();
        self.nodes.poll();
        self.crossing.lists.poll();
        if self.scan.poll()
            && let Some(Ok(s)) = self.scan.done()
        {
            self.rows = s.self_steal.iter().filter(|o| o.ok).cloned().chain(s.results.iter().cloned()).collect();
            let best = sites::best(s);
            self.pick = best.and_then(|b| self.rows.iter().position(|r| *r == b)).unwrap_or(0);
        }
        if self.job.poll() {
            let ok = matches!(self.job.done(), Some(Ok(_)));
            if let (Section::Access | Section::Nodes, Some(Ok(text))) = (self.job_at, self.job.done()) {
                self.notes.push(format!("{}:\n{text}", self.job_title));
            }
            match self.job_at {
                Section::Backups => {
                    self.backups = backup::backups();
                    // The backup's settings may bring the panel's own node, or take it away.
                    if self.restoring && ok {
                        self.reload();
                        self.forget_panel();
                    }
                }
                Section::Uninstall => self.gone = ok,
                Section::Access => self.url = job(|| admin_text(&["url"])),
                Section::Nodes => {
                    // The panel's own node may have come to this server.
                    if ok {
                        self.reload();
                    }
                    self.nodes = job(|| admin_text(&["node", "list"]));
                }
                _ => {}
            }
        }
        if let Some((_, rx)) = &self.logs {
            for l in rx.try_iter() {
                self.log_lines.push_back(l);
                if self.log_lines.len() > 2000 {
                    self.log_lines.pop_front();
                }
            }
        }
        if let Some(rx) = &self.updating {
            for m in update_messages(rx) {
                match m {
                    Upd::Line(l) => self.upd_lines.push(l),
                    Upd::Progress(p) => self.upd_progress = Some(p),
                    Upd::Done(r) => {
                        self.upd_result = Some(r);
                        self.updating = None;
                        self.upd_progress = None;
                        if let Ok(i) = Install::load() {
                            self.version = i.version();
                            // What it has changed for the addons is read again when it is asked for.
                            self.crossing = Crossing::of(&i);
                            self.install = i;
                        }
                        break;
                    }
                }
            }
        }
    }

    fn paste(&mut self, text: &str) {
        if let Some(Prompt::Text { input, .. }) = &mut self.prompt {
            input.paste(text);
        }
    }

    /// Whether an update, a backup, a restore or another change is running: the menu does
    /// not close on it, because the process would end with it half done.
    fn busy(&self) -> bool {
        self.updating.is_some() || self.job.running()
    }

    fn key(&mut self, k: KeyEvent) -> bool {
        if k.code == KeyCode::Char('c') && k.modifiers.contains(KeyModifiers::CONTROL) {
            return self.quit();
        }
        if self.prompt.is_some() {
            self.prompt_key(k);
            return false;
        }
        if self.gone {
            return matches!(k.code, KeyCode::Enter | KeyCode::Esc | KeyCode::Char('q'));
        }
        if !self.inside {
            match k.code {
                KeyCode::Up | KeyCode::Char('k') => {
                    self.at = self.at.saturating_sub(1);
                    self.open();
                }
                KeyCode::Down | KeyCode::Char('j') => {
                    self.at = (self.at + 1).min(self.sections.len() - 1);
                    self.open();
                }
                KeyCode::Enter | KeyCode::Right | KeyCode::Tab => {
                    self.inside = true;
                    self.open();
                    if self.section().enters(self.waits()) {
                        self.enter();
                    }
                }
                KeyCode::Char('q') | KeyCode::Esc => return self.quit(),
                _ => {}
            }
            return false;
        }
        match k.code {
            KeyCode::Esc | KeyCode::Left => self.inside = false,
            _ if self.scroll_lists(k) => {}
            KeyCode::Up | KeyCode::Char('k') if self.section() == Section::Logs => self.log_back += 1,
            KeyCode::Down | KeyCode::Char('j') if self.section() == Section::Logs => self.log_back = self.log_back.saturating_sub(1),
            KeyCode::PageUp if self.section() == Section::Logs => self.log_back += 20,
            KeyCode::PageDown if self.section() == Section::Logs => self.log_back = self.log_back.saturating_sub(20),
            KeyCode::Tab if self.section() == Section::Logs => {
                self.log_filter = (self.log_filter + 1) % self.log_filters().len();
                self.start_logs();
            }
            KeyCode::Up | KeyCode::Char('k') => self.pick = self.pick.saturating_sub(1),
            KeyCode::Down | KeyCode::Char('j') => self.pick = (self.pick + 1).min(self.rows_len().saturating_sub(1)),
            KeyCode::Enter => self.enter(),
            KeyCode::Char('r') if self.section() == Section::Sites && !self.scan.running() => self.scan = Task::start(sites::scan),
            KeyCode::Char('a') if self.section() == Section::Update && self.install.node => self.toggle_auto(),
            KeyCode::Char('q') => return self.quit(),
            _ => {}
        }
        false
    }

    fn draw(&mut self, f: &mut Frame) {
        let area = f.area();
        if area.width < 72 || area.height < 22 {
            f.render_widget(
                Paragraph::new(vec![Line::from("mikan".fg(ACCENT).bold()), Line::from(dim("Make the terminal at least 72×22."))]),
                area,
            );
            return;
        }
        let card = center(area, area.width.min(112), area.height.min(36));
        f.render_widget(Clear, card);
        let kind = self.install.kind();
        let refused = self.denied.is_some_and(|t| t.elapsed() < Duration::from_secs(4)) && self.busy();
        let keys: &[(&str, &str)] = if refused {
            &[("wait", "an operation is running: closing now would stop it half way")]
        } else if matches!(self.prompt, Some(Prompt::Choose { .. })) {
            &[("↑↓", "choose"), ("enter", "confirm"), ("esc", "cancel"), ("pgup pgdn", "scroll")]
        } else if self.prompt.is_some() {
            &[("enter", "confirm"), ("esc", "cancel")]
        } else if !self.inside {
            &[("↑↓", "section"), ("enter", "open"), ("q", "quit")]
        } else if self.section() == Section::Logs {
            match kind {
                Kind::Panel => &[("↑↓ pgup pgdn", "scroll"), ("tab", "panel · node · all"), ("esc", "back")],
                Kind::PanelAlone => &[("↑↓ pgup pgdn", "scroll"), ("tab", "panel · all"), ("esc", "back")],
                Kind::Node => &[("↑↓ pgup pgdn", "scroll"), ("esc", "back")],
            }
        } else if self.shows_crossing() {
            &[("↑↓ pgup pgdn", "scroll"), ("enter", "run"), ("esc", "back"), ("q", "quit")]
        } else {
            &[("↑↓", "choose"), ("enter", "run"), ("esc", "back"), ("q", "quit")]
        };
        let block = Block::bordered()
            .border_type(BorderType::Rounded)
            .border_style(Style::new().fg(FAINT))
            .title(Line::from(vec![Span::raw(" "), "●".fg(ACCENT), Span::raw(" "), "mikan".bold(), Span::raw(" ")]))
            .title(Line::from(dim(format!(" {} {} ", kind.name(), self.version))).right_aligned())
            .title_bottom(widgets::keys(keys))
            .padding(Padding::new(2, 2, 1, 0));
        let inner = block.inner(card);
        f.render_widget(block, card);
        let [side, content] = Layout::horizontal([Constraint::Length(20), Constraint::Min(0)]).areas(inner);
        self.draw_sidebar(f, side);
        let sep = Block::new().borders(Borders::LEFT).border_style(Style::new().fg(FAINT)).padding(Padding::left(2));
        let body = sep.inner(content);
        f.render_widget(sep, content);
        self.draw_content(f, body);
    }
}

impl Drop for Menu {
    fn drop(&mut self) {
        self.stop_logs();
    }
}

#[cfg(test)]
mod tests;
