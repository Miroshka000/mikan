//! The wizard's pages and the way between them: what Enter and Esc lead to from each, with
//! what a page checks before it lets the admin on.

use std::net::Ipv4Addr;
use std::sync::mpsc;
use std::thread;

use super::super::widgets::Task;
use super::{LANGS, MODES, StepView, Wizard};
use crate::acme;
use crate::net;
use crate::setup::{self, Step};
use crate::sites;
use crate::system::{self, Level};

#[derive(Clone, Copy, PartialEq, Eq)]
pub(super) enum Page {
    Lang,
    Checks,
    Docker,
    Address,
    Domain,
    Email,
    Proxy,
    Options,
    Mode,
    Confirm,
    Install,
    Sites,
    Done,
}

impl Wizard {
    pub(super) fn numbered(&self) -> Option<(usize, usize)> {
        let pages: &[Page] = if self.node() {
            &[Page::Checks, Page::Confirm]
        } else {
            &[Page::Lang, Page::Checks, Page::Address, Page::Domain, Page::Options, Page::Mode, Page::Confirm]
        };
        let page = if matches!(self.page, Page::Email | Page::Proxy) { Page::Domain } else { self.page };
        pages.iter().position(|p| *p == page).map(|i| (i + 1, pages.len()))
    }

    pub(super) fn after_checks(&self) -> Page {
        if self.node() { Page::Confirm } else { Page::Address }
    }

    pub(super) fn back(&mut self) {
        self.page = match self.page {
            Page::Docker => Page::Checks,
            Page::Checks if !self.node() && !self.plan_lang_given => Page::Lang,
            Page::Address => Page::Checks,
            Page::Domain => Page::Address,
            Page::Email => Page::Domain,
            Page::Proxy => Page::Email,
            Page::Options => {
                if self.plan.domain.is_empty() {
                    Page::Domain
                } else if self.front.is_some() {
                    Page::Proxy
                } else {
                    Page::Email
                }
            }
            Page::Confirm if self.node() => Page::Checks,
            Page::Mode => Page::Options,
            Page::Confirm => Page::Mode,
            p => p,
        };
    }

    pub(super) fn next(&mut self) {
        match self.page {
            Page::Lang => {
                self.plan.lang = LANGS[self.lang].0.to_owned();
                self.page = Page::Checks;
                self.start_checks();
            }
            Page::Checks => match self.checks.done() {
                Some(c) if c.iter().any(|c| c.level == Level::Error) => self.start_checks(),
                Some(c) if system::docker_to_replace(c).is_some() && !self.plan.replace_docker => self.page = Page::Docker,
                Some(_) => self.page = self.after_checks(),
                None => {}
            },
            Page::Docker => {
                self.plan.replace_docker = true;
                self.page = self.after_checks();
            }
            Page::Address => {
                let h = self.host.text();
                self.host_err = setup::check_host(&h).err().unwrap_or_default();
                if self.host_err.is_empty() {
                    self.plan.host = h;
                    self.page = Page::Domain;
                }
            }
            Page::Domain => self.domain_next(),
            Page::Email => {
                let e = self.email.text();
                self.email_err =
                    if e.is_empty() || net::valid_email(&e) { String::new() } else { "an address like you@example.com".into() };
                if self.email_err.is_empty() {
                    self.plan.email = e;
                    // A web server on port 80 is asked about before Let's Encrypt goes through it.
                    self.front = acme::front();
                    self.page = if self.front.is_some() { Page::Proxy } else { Page::Options };
                }
            }
            Page::Proxy => {
                self.plan.proxy_rule = true;
                self.page = Page::Options;
            }
            Page::Options => {
                let port = self.port.text().parse::<u16>().map_err(|_| "a number from 1024 to 65535".to_owned());
                match port.and_then(|n| setup::check_port(n).map(|()| n)) {
                    Ok(n) => {
                        self.port_err.clear();
                        self.plan.port = n;
                        self.page = Page::Mode;
                    }
                    Err(why) => self.port_err = why,
                }
            }
            Page::Mode => {
                self.plan.mode = Some(MODES[self.mode].0.to_owned());
                self.page = Page::Confirm;
            }
            Page::Confirm => self.start_install(),
            Page::Install => {
                if let Some(o) = &self.outcome {
                    if o.node_port.is_some() {
                        self.page = Page::Done;
                    } else {
                        self.page = Page::Sites;
                        self.scan = Task::start(sites::scan);
                    }
                }
            }
            Page::Sites => self.sites_next(),
            Page::Done => self.finished = true,
        }
    }

    fn domain_next(&mut self) {
        let d = self.domain.text().to_lowercase();
        self.domain_err.clear();
        if d.is_empty() {
            self.plan.domain.clear();
            self.plan.email.clear();
            self.front = None;
            self.page = Page::Options;
            return;
        }
        if !net::valid_domain(&d) {
            self.domain_err = "a domain name like vpn.example.com".into();
            return;
        }
        if self.dns.running() {
            return;
        }
        let checked = self.dns_for == d && self.dns.done().is_some_and(|c| c.level() != Level::Error);
        if checked {
            self.plan.domain = d;
            self.page = Page::Email;
            return;
        }
        let Ok(server) = self.plan.host.parse::<Ipv4Addr>() else {
            // The address is a host name: nothing to compare the A record with.
            self.plan.domain = d;
            self.page = Page::Email;
            return;
        };
        self.dns_for = d.clone();
        self.dns = Task::start(move || net::check_domain(&d, server));
    }

    fn start_install(&mut self) {
        let (tx, rx) = mpsc::channel();
        let plan = self.plan.clone();
        thread::spawn(move || setup::execute(plan, tx));
        self.run = Some(rx);
        self.steps = Step::all(self.node())
            .into_iter()
            .map(|step| StepView { step, state: Level::Ok, running: false, note: String::new(), progress: None })
            .collect();
        self.page = Page::Install;
    }

    fn sites_next(&mut self) {
        if self.applied.is_some() || matches!(self.scan.done(), Some(Err(_))) {
            self.page = Page::Done;
            return;
        }
        if self.apply.running() || self.scan.running() {
            return;
        }
        if self.pick >= self.rows.len() {
            self.applied = Some("the default site stays".into());
            self.page = Page::Done;
            return;
        }
        let site = self.rows[self.pick].clone();
        let own = self.own.clone();
        self.apply = Task::start(move || sites::apply(&site, own.as_ref()));
    }
}
