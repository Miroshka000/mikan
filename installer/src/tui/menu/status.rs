//! What the menu shows of the server as it runs: the containers and their use, the panel's
//! address, the logs, and an update with its progress.

use std::sync::mpsc::{self, Receiver, TryRecvError};
use std::thread;
use std::time::Instant;

use super::actions::{admin_text, job};
use super::{Menu, Section};
use crate::release::{self, Manifest};
use crate::transition::confirm::Answer;
use crate::tui::widgets::Task;
use crate::update::{self, UpdateArgs};
use crate::{docker, system};

pub(super) struct Status {
    pub(super) services: Vec<docker::Service>,
    pub(super) stats: Vec<docker::Stats>,
    pub(super) healthy: bool,
}

pub(super) enum Upd {
    Line(String),
    Progress(f64),
    Done(Result<(), String>),
}

/// What the update's thread said since the last look. A thread that ended without its Done
/// (a panic) gets one, so the menu does not wait for it for good.
pub(super) fn update_messages(rx: &Receiver<Upd>) -> Vec<Upd> {
    let mut msgs = Vec::new();
    loop {
        match rx.try_recv() {
            Ok(m) => msgs.push(m),
            Err(TryRecvError::Empty) => return msgs,
            Err(TryRecvError::Disconnected) => {
                if !msgs.iter().any(|m| matches!(m, Upd::Done(_))) {
                    msgs.push(Upd::Done(Err("the update stopped half way: see mikan status, then run mikan update".into())));
                }
                return msgs;
            }
        }
    }
}

impl Menu {
    pub(super) fn refresh_status(&mut self) {
        self.policy_on = update::policy_on();
        let node_port = self.install.node_port();
        self.status = Task::start(move || {
            let services = docker::services().unwrap_or_default();
            Status {
                stats: docker::stats(&services),
                healthy: match node_port {
                    Some(p) => system::port_owner(p, system::Proto::Tcp).is_some(),
                    None => docker::panel_healthy(),
                },
                services,
            }
        });
        self.status_at = Instant::now();
    }

    pub(super) fn newer(&self) -> Option<&Manifest> {
        match self.latest.done() {
            Some(Ok(m)) if release::newer(&m.version, &self.version) => Some(m),
            _ => None,
        }
    }

    /// Starts reading what Access or Nodes shows of the panel, unless it is read already.
    pub(super) fn read_panel(&mut self) {
        match self.section() {
            Section::Access if self.url.idle() => self.url = job(|| admin_text(&["url"])),
            Section::Nodes if self.nodes.idle() => self.nodes = job(|| admin_text(&["node", "list"])),
            _ => {}
        }
    }

    /// A restore put the backup's data in place: the link, the nodes and the sites read
    /// before it may be another server's, so they are read again (the section open now at
    /// once, the others when they open).
    pub(super) fn forget_panel(&mut self) {
        self.url = Task::Idle;
        self.nodes = Task::Idle;
        self.scan = Task::Idle;
        self.rows.clear();
        self.read_panel();
    }

    /// The panel's link, once read: the first line `mikan admin url` printed.
    pub(super) fn panel_link(&self) -> Option<&str> {
        match self.url.done() {
            Some(Ok(t)) => t.lines().next().map(str::trim).filter(|l| !l.is_empty()),
            _ => None,
        }
    }

    pub(super) fn start_logs(&mut self) {
        self.stop_logs();
        self.log_lines.clear();
        self.log_back = 0;
        let mut args = vec!["logs", "-f", "--tail", "300", "--no-color"];
        // "all" names no service; every other filter names its own.
        args.extend(self.log_filters().get(self.log_filter).copied().filter(|f| *f != "all"));
        match docker::follow(docker::compose(&args)) {
            Ok(l) => self.logs = Some(l),
            Err(e) => self.log_lines.push_back(format!("cannot read the logs: {e:#}")),
        }
    }

    pub(super) fn stop_logs(&mut self) {
        if let Some((mut child, _)) = self.logs.take() {
            let _ = child.kill();
            let _ = child.wait();
        }
    }

    /// answer is what the admin has confirmed of the addons that stop.
    pub(super) fn start_update(&mut self, answer: Answer) {
        let (tx, rx) = mpsc::channel();
        thread::spawn(move || {
            let lines = tx.clone();
            let progress = tx.clone();
            let r = update::update(
                &UpdateArgs { answer, ..UpdateArgs::default() },
                &mut |l| {
                    let _ = lines.send(Upd::Line(l.to_owned()));
                },
                &mut |p| {
                    let _ = progress.send(Upd::Progress(p));
                },
            );
            let _ = tx.send(Upd::Done(r.map_err(|e| format!("{e:#}"))));
        });
        self.updating = Some(rx);
        self.upd_lines.clear();
        self.upd_result = None;
        self.upd_progress = None;
    }
}
