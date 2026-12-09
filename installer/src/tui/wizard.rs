//! The first run: language, the panel with its node or alone, checks, address, domain,
//! options, then the install itself, the REALITY site and the admin's login.

use std::collections::VecDeque;
use std::net::Ipv4Addr;
use std::sync::mpsc::{self, Receiver};

use ratatui::Frame;
use ratatui::crossterm::event::{KeyCode, KeyEvent, KeyModifiers};

use super::Screen;
use super::widgets::{Input, Task};
use crate::acme;
use crate::net::{self, DomainCheck};
use crate::setup::{self, Event, Options, Outcome, Plan, Step};
use crate::sites::{self, Site};
use crate::system::{self, Check, Level};

mod flow;
mod view;

use flow::Page;

const LANGS: [(&str, &str, &str); 2] = [
    ("en", "English", "the panel, subscription pages and bot in English"),
    ("ru", "Русский", "админка, страницы подписки и бот на русском"),
];

const MODES: [(&str, &str, &str); 3] = [
    ("auto", "Auto", "creates default connections (VLESS XHTTP, Hysteria2, TUIC, VLESS Vision)"),
    ("manual", "Manual", "starts without default connections; full protocol forms from the schema"),
    ("expert", "Expert", "starts without default connections; extended protocol keys and formats"),
];

/// What goes on the server: (the panel alone, name, hint, what it means).
const PARTS: [(bool, &str, &str, &str); 2] = [
    (
        false,
        "Panel and node",
        "the VPN runs on this server too",
        "The panel and its own node run here. Other servers can join the panel as its nodes later.",
    ),
    (
        true,
        "Panel only",
        "the VPN runs on other servers",
        concat!(
            "Only the panel and its database run here: no node, and none of the VPN's ports are taken or opened. The VPN runs on the servers added on the panel's Servers page. A node here later: ",
            crate::localnode::command!(),
            "."
        ),
    ),
];

struct StepView {
    step: Step,
    state: Level,
    running: bool,
    note: String,
    progress: Option<f64>,
}

pub struct Wizard {
    plan: Plan,
    page: Page,
    tick: usize,
    lang: usize,
    /// The choice of PARTS.
    parts: usize,
    mode: usize,
    checks: Task<Vec<Check>>,
    detect: Task<Option<Ipv4Addr>>,
    host: Input,
    host_err: String,
    domain: Input,
    domain_err: String,
    dns: Task<DomainCheck>,
    dns_for: String,
    email: Input,
    email_err: String,
    /// The nginx or Caddy on port 80 of a domain's server.
    front: Option<acme::Front>,
    port: Input,
    port_err: String,
    ufw: bool,
    focus: usize,
    run: Option<Receiver<Event>>,
    steps: Vec<StepView>,
    log: VecDeque<String>,
    failed: Option<(Step, String)>,
    outcome: Option<Outcome>,
    scan: Task<anyhow::Result<sites::Scan>>,
    rows: Vec<Site>,
    own: Option<Site>,
    own_wait: Task<Option<Site>>,
    pick: usize,
    moved: bool,
    apply: Task<anyhow::Result<String>>,
    applied: Option<String>,
    show_qr: bool,
    quit_armed: bool,
    finished: bool,
    plan_lang_given: bool,
    /// --panel-only made the choice of PARTS.
    parts_given: bool,
}

impl Wizard {
    pub fn new(opts: Options) -> Self {
        let plan = Plan::from(&opts);
        let lang = LANGS.iter().position(|l| l.0 == plan.lang).unwrap_or(0);
        let parts = PARTS.iter().position(|p| p.0 == plan.alone).unwrap_or(0);
        let mode = plan.mode.as_deref().and_then(|m| MODES.iter().position(|x| x.0 == m)).unwrap_or(0);
        let mut w = Self {
            page: Page::Lang,
            tick: 0,
            lang,
            parts,
            mode,
            checks: Task::Idle,
            detect: Task::Idle,
            host: Input::new(&plan.host),
            host_err: String::new(),
            domain: Input::new(&plan.domain),
            domain_err: String::new(),
            dns: Task::Idle,
            dns_for: String::new(),
            email: Input::new(&plan.email),
            email_err: String::new(),
            front: None,
            port: Input::new(&plan.port.to_string()),
            port_err: String::new(),
            ufw: false,
            focus: 0,
            run: None,
            steps: Vec::new(),
            log: VecDeque::new(),
            failed: None,
            outcome: None,
            scan: Task::Idle,
            rows: Vec::new(),
            own: None,
            own_wait: Task::Idle,
            pick: 0,
            moved: false,
            apply: Task::Idle,
            applied: None,
            show_qr: false,
            quit_armed: false,
            finished: false,
            plan_lang_given: opts.lang.is_some(),
            parts_given: opts.panel_only,
            plan,
        };
        w.page = w.first_page();
        if w.page == Page::Checks {
            w.start_checks();
        }
        w
    }

    fn node(&self) -> bool {
        self.plan.node()
    }

    /// What stays in the terminal after the TUI closes: the admin's login is shown once.
    pub fn farewell(&self) -> Option<String> {
        let o = self.outcome.as_ref()?;
        let mut text = setup::summary(o, false);
        if let Some(a) = &self.applied {
            text.push_str(&format!("\n\nREALITY camouflage:\n{a}"));
        }
        Some(text)
    }

    pub fn result(&self) -> anyhow::Result<()> {
        match (&self.failed, &self.outcome) {
            (Some((s, e)), _) => anyhow::bail!("{}: {e}", s.label()),
            (None, Some(_)) => Ok(()),
            (None, None) => anyhow::bail!("the install was cancelled"),
        }
    }

    fn start_checks(&mut self) {
        let (node, kind) = (self.node(), self.plan.kind());
        self.checks = Task::start(move || system::checks(kind));
        if !node && self.host.value.is_empty() && !self.detect.running() {
            self.detect = Task::start(net::public_ipv4);
        }
        self.ufw = system::ufw_active();
    }

    fn installing(&self) -> bool {
        self.run.is_some() && self.outcome.is_none() && self.failed.is_none()
    }

    fn take_events(&mut self) {
        let Some(rx) = &self.run else { return };
        let mut events: Vec<Event> = Vec::new();
        let mut gone = false;
        loop {
            match rx.try_recv() {
                Ok(ev) => events.push(ev),
                Err(mpsc::TryRecvError::Empty) => break,
                Err(mpsc::TryRecvError::Disconnected) => {
                    gone = true;
                    break;
                }
            }
        }
        for ev in events {
            match ev {
                Event::Start(s) => self.view(s, |v| v.running = true),
                Event::Progress(s, p) => self.view(s, |v| v.progress = Some(p)),
                Event::Note(s, n) => self.view(s, |v| v.note = n),
                Event::Log(l) => {
                    self.log.push_back(l);
                    if self.log.len() > 4 {
                        self.log.pop_front();
                    }
                }
                Event::Done(s) => {
                    self.view(s, |v| {
                        v.running = false;
                        v.progress = None;
                    });
                    self.log.clear();
                }
                Event::Failed(s, e) => {
                    self.view(s, |v| {
                        v.running = false;
                        v.state = Level::Error;
                    });
                    self.failed = Some((s, e));
                }
                Event::Finished(o) => self.outcome = Some(*o),
            }
        }
        // The worker is gone without a last word (it panicked past its own handler): the
        // screen would wait for it for ever.
        if gone && self.outcome.is_none() && self.failed.is_none() {
            let at = self.steps.iter().find(|v| v.running).map_or(Step::Start, |v| v.step);
            self.view(at, |v| {
                v.running = false;
                v.state = Level::Error;
            });
            self.failed = Some((at, "the installer stopped without saying why; `mikan install` continues from here".into()));
        }
    }

    /// The text field of the page, when it has one.
    fn text_field(&mut self) -> Option<&mut Input> {
        match self.page {
            Page::Address => Some(&mut self.host),
            Page::Domain => Some(&mut self.domain),
            Page::Email => Some(&mut self.email),
            Page::Options if self.focus == 0 => Some(&mut self.port),
            _ => None,
        }
    }

    fn view(&mut self, s: Step, f: impl FnOnce(&mut StepView)) {
        if let Some(v) = self.steps.iter_mut().find(|v| v.step == s) {
            f(v);
        }
    }

    fn scan_finished(&mut self) {
        let Some(Ok(scan)) = self.scan.done() else { return };
        let scan = scan.clone();
        self.rows.clear();
        if let Some(own) = &scan.self_steal {
            self.rows.push(own.clone());
            self.own = Some(own.clone());
            if !own.ok {
                let own = own.clone();
                self.own_wait = Task::start(move || sites::wait_own(&own));
            }
        }
        self.rows.extend(scan.results.iter().cloned());
        let best = sites::best(&scan);
        self.pick = best.and_then(|b| self.rows.iter().position(|r| *r == b)).unwrap_or(self.rows.len());
    }
}

impl Screen for Wizard {
    fn tick(&mut self) {
        self.tick = self.tick.wrapping_add(1);
        self.checks.poll();
        if self.detect.poll()
            && let Some(Some(ip)) = self.detect.done()
            && self.host.value.is_empty()
        {
            self.host.set(&ip.to_string());
        }
        self.dns.poll();
        self.take_events();
        if self.scan.poll() {
            self.scan_finished();
        }
        if self.own_wait.poll()
            && let Some(Some(ready)) = self.own_wait.done()
        {
            let ready = ready.clone();
            if let Some(r) = self.rows.first_mut() {
                *r = ready.clone();
            }
            self.own = Some(ready);
            if !self.moved {
                self.pick = 0;
            }
        }
        if self.apply.poll() {
            self.applied = Some(match self.apply.done() {
                Some(Ok(msg)) => msg.clone(),
                Some(Err(e)) => format!("not changed: {e:#}"),
                None => "not changed".into(),
            });
        }
    }

    fn paste(&mut self, text: &str) {
        let Some(field) = self.text_field() else { return };
        field.paste(text);
        if self.page == Page::Domain {
            self.dns = Task::Idle;
            self.domain_err.clear();
        }
    }

    fn key(&mut self, k: KeyEvent) -> bool {
        let ctrl_c = k.code == KeyCode::Char('c') && k.modifiers.contains(KeyModifiers::CONTROL);
        if ctrl_c {
            if self.installing() && !self.quit_armed {
                self.quit_armed = true;
                return false;
            }
            return true;
        }
        self.quit_armed = false;
        if self.finished {
            return true;
        }
        let text_page = matches!(self.page, Page::Address | Page::Domain | Page::Email) || (self.page == Page::Options && self.focus == 0);
        match k.code {
            KeyCode::Enter => {
                self.next();
                return self.finished;
            }
            KeyCode::Esc => {
                if matches!(self.page, Page::Install | Page::Sites | Page::Done) {
                    return self.page == Page::Done || self.failed.is_some();
                }
                self.back();
                return false;
            }
            _ => {}
        }
        if text_page {
            let field = match self.page {
                Page::Address => &mut self.host,
                Page::Domain => &mut self.domain,
                Page::Email => &mut self.email,
                _ => &mut self.port,
            };
            if field.key(k) {
                if self.page == Page::Domain {
                    self.dns = Task::Idle;
                    self.domain_err.clear();
                }
                return false;
            }
        }
        match (self.page, k.code) {
            (Page::Lang, KeyCode::Up | KeyCode::Char('k')) => self.lang = self.lang.saturating_sub(1),
            (Page::Lang, KeyCode::Down | KeyCode::Char('j')) => self.lang = (self.lang + 1).min(LANGS.len() - 1),
            (Page::Parts, KeyCode::Up | KeyCode::Char('k')) => self.parts = self.parts.saturating_sub(1),
            (Page::Parts, KeyCode::Down | KeyCode::Char('j')) => self.parts = (self.parts + 1).min(PARTS.len() - 1),
            (Page::Mode, KeyCode::Up | KeyCode::Char('k')) => self.mode = self.mode.saturating_sub(1),
            (Page::Mode, KeyCode::Down | KeyCode::Char('j')) => self.mode = (self.mode + 1).min(MODES.len() - 1),
            (Page::Lang | Page::Parts | Page::Checks | Page::Docker | Page::Proxy | Page::Mode | Page::Confirm, KeyCode::Char('q')) => {
                return true;
            }
            (Page::Proxy, KeyCode::Char('n')) => {
                self.plan.proxy_rule = false;
                self.page = Page::Options;
            }
            (Page::Checks, KeyCode::Char('r')) if !self.checks.running() => self.start_checks(),
            (Page::Options, KeyCode::Up | KeyCode::BackTab) => self.focus = self.focus.saturating_sub(1),
            (Page::Options, KeyCode::Down | KeyCode::Tab) => self.focus = (self.focus + 1).min(2),
            (Page::Options, KeyCode::Char(' ')) if self.focus == 1 => self.plan.firewall = !self.plan.firewall,
            (Page::Options, KeyCode::Char(' ')) if self.focus == 2 => self.plan.tune = !self.plan.tune,
            (Page::Install, KeyCode::Char('q')) if self.failed.is_some() => return true,
            (Page::Sites, KeyCode::Up | KeyCode::Char('k')) if !self.apply.running() && self.applied.is_none() => {
                self.pick = self.pick.saturating_sub(1);
                self.moved = true;
            }
            (Page::Sites, KeyCode::Down | KeyCode::Char('j')) if !self.apply.running() && self.applied.is_none() => {
                self.pick = (self.pick + 1).min(self.rows.len());
                self.moved = true;
            }
            (Page::Sites, KeyCode::Char('s')) if !self.apply.running() => {
                self.applied.get_or_insert_with(|| "the default site stays".into());
                self.page = Page::Done;
            }
            (Page::Done, KeyCode::Char('q')) => self.show_qr = !self.show_qr,
            _ => {}
        }
        false
    }

    fn draw(&mut self, f: &mut Frame) {
        match self.page {
            Page::Lang => self.draw_lang(f),
            Page::Parts => self.draw_parts(f),
            Page::Checks => self.draw_checks(f),
            Page::Docker => self.draw_docker(f),
            Page::Address => self.draw_address(f),
            Page::Domain => self.draw_domain(f),
            Page::Email => self.draw_email(f),
            Page::Proxy => self.draw_proxy(f),
            Page::Options => self.draw_options(f),
            Page::Mode => self.draw_mode(f),
            Page::Confirm => self.draw_confirm(f),
            Page::Install => self.draw_install(f),
            Page::Sites => self.draw_sites(f),
            Page::Done => self.draw_done(f),
        }
    }
}
