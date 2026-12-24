//! The wizard's pages and the way between them: what Enter and Esc lead to from each, with
//! what a page checks before it lets the admin on.

use std::net::Ipv4Addr;
use std::sync::mpsc;
use std::thread;

use super::super::widgets::Task;
use super::{LANGS, MODES, PARTS, StepView, Wizard};
use crate::acme;
use crate::net;
use crate::setup::{self, Step};
use crate::sites;
use crate::system::{self, Level};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum Page {
    Lang,
    Parts,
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

/// What the way through the pages depends on besides the page: a node takes the short way, a
/// language or a panel alone given on the command line has no page, and the email and proxy
/// pages come only with a domain (the proxy page only with a web server on port 80).
#[derive(Clone, Copy)]
struct Way {
    node: bool,
    lang_given: bool,
    parts_given: bool,
    domain: bool,
    front: bool,
}

/// The page's number on the way and how many pages the way counts; None for a page it does not
/// count. The email and proxy pages count as the domain's.
fn page_number(page: Page, node: bool) -> Option<(usize, usize)> {
    let pages: &[Page] = if node {
        &[Page::Checks, Page::Confirm]
    } else {
        &[Page::Lang, Page::Parts, Page::Checks, Page::Address, Page::Domain, Page::Options, Page::Mode, Page::Confirm]
    };
    let page = if matches!(page, Page::Email | Page::Proxy) { Page::Domain } else { page };
    pages.iter().position(|p| *p == page).map(|i| (i + 1, pages.len()))
}

/// The first page of the way: what the command line left to ask.
fn first(way: Way) -> Page {
    if way.node || (way.lang_given && way.parts_given) {
        Page::Checks
    } else if way.lang_given {
        Page::Parts
    } else {
        Page::Lang
    }
}

/// The page Esc leads back to; a page with none before it stays.
fn previous(page: Page, way: Way) -> Page {
    match page {
        Page::Docker => Page::Checks,
        Page::Parts if !way.lang_given => Page::Lang,
        Page::Checks if !way.node && !way.parts_given => Page::Parts,
        Page::Checks if !way.node && !way.lang_given => Page::Lang,
        Page::Address => Page::Checks,
        Page::Domain => Page::Address,
        Page::Email => Page::Domain,
        Page::Proxy => Page::Email,
        Page::Options if !way.domain => Page::Domain,
        Page::Options if way.front => Page::Proxy,
        Page::Options => Page::Email,
        Page::Confirm if way.node => Page::Checks,
        Page::Mode => Page::Options,
        Page::Confirm => Page::Mode,
        p => p,
    }
}

impl Wizard {
    fn way(&self) -> Way {
        Way {
            node: self.node(),
            lang_given: self.plan_lang_given,
            parts_given: self.parts_given,
            domain: !self.plan.domain.is_empty(),
            front: self.front.is_some(),
        }
    }

    pub(super) fn first_page(&self) -> Page {
        first(self.way())
    }

    /// Whether Esc leads anywhere from the page.
    pub(super) fn has_back(&self) -> bool {
        previous(self.page, self.way()) != self.page
    }

    pub(super) fn numbered(&self) -> Option<(usize, usize)> {
        page_number(self.page, self.node())
    }

    pub(super) fn after_checks(&self) -> Page {
        if self.node() { Page::Confirm } else { Page::Address }
    }

    pub(super) fn back(&mut self) {
        self.page = previous(self.page, self.way());
    }

    pub(super) fn next(&mut self) {
        match self.page {
            Page::Lang => {
                self.plan.lang = LANGS[self.lang].0.to_owned();
                if self.parts_given {
                    self.page = Page::Checks;
                    self.start_checks();
                } else {
                    self.page = Page::Parts;
                }
            }
            Page::Parts => {
                self.plan.alone = PARTS[self.parts].0;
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
                let kind = self.plan.kind();
                let port = self.port.text().parse::<u16>().map_err(|_| setup::ports_allowed(kind).to_owned());
                match port.and_then(|n| setup::check_port(n, kind).map(|()| n)) {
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
                // The camouflage sites are the panel's own node's: a node of another panel and
                // a panel alone have none here.
                if let Some(o) = &self.outcome {
                    if o.node_port.is_some() || o.alone {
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

#[cfg(test)]
mod tests {
    use super::*;

    const PANEL: Way = Way { node: false, lang_given: false, parts_given: false, domain: false, front: false };
    const PANEL_PAGES: [Page; 8] =
        [Page::Lang, Page::Parts, Page::Checks, Page::Address, Page::Domain, Page::Options, Page::Mode, Page::Confirm];

    // Esc walks a panel's numbered pages back one at a time, in the order they are numbered.
    #[test]
    fn a_panel_goes_back_page_by_page() {
        for pair in PANEL_PAGES.windows(2) {
            assert_eq!(previous(pair[1], PANEL), pair[0]);
        }
        assert_eq!(previous(Page::Lang, PANEL), Page::Lang);
        for (i, page) in PANEL_PAGES.iter().enumerate() {
            assert_eq!(page_number(*page, false), Some((i + 1, PANEL_PAGES.len())), "{page:?}");
        }
        assert_eq!(previous(Page::Docker, PANEL), Page::Checks);
        assert_eq!(first(PANEL), Page::Lang);
    }

    // A language given on the command line has no page to go back to: the choice of the panel
    // with its node or alone comes first, and with --panel-only too the checks do.
    #[test]
    fn a_given_language_has_no_page() {
        let lang = Way { lang_given: true, ..PANEL };
        assert_eq!((first(lang), previous(Page::Parts, lang), previous(Page::Checks, lang)), (Page::Parts, Page::Parts, Page::Parts));
        let both = Way { parts_given: true, ..lang };
        assert_eq!((first(both), previous(Page::Checks, both)), (Page::Checks, Page::Checks));
    }

    // --panel-only makes the choice: the language goes straight on to the checks, and back.
    #[test]
    fn a_panel_alone_given_has_no_choice_page() {
        let alone = Way { parts_given: true, ..PANEL };
        assert_eq!((first(alone), previous(Page::Checks, alone)), (Page::Lang, Page::Lang));
    }

    // With a domain the options go back through the email, and through the proxy question
    // when a web server holds port 80; both count as the domain's page.
    #[test]
    fn a_domain_goes_back_through_its_email_and_proxy() {
        let domain = Way { domain: true, ..PANEL };
        assert_eq!(previous(Page::Options, domain), Page::Email);
        assert_eq!(previous(Page::Email, domain), Page::Domain);
        let front = Way { front: true, ..domain };
        assert_eq!(previous(Page::Options, front), Page::Proxy);
        assert_eq!(previous(Page::Proxy, front), Page::Email);
        for page in [Page::Email, Page::Proxy] {
            assert_eq!(page_number(page, false), page_number(Page::Domain, false));
        }
    }

    // A node has two pages: its checks and the confirmation.
    #[test]
    fn a_node_has_the_short_way() {
        let node = Way { node: true, ..PANEL };
        assert_eq!(first(node), Page::Checks);
        assert_eq!(previous(Page::Confirm, node), Page::Checks);
        assert_eq!(previous(Page::Checks, node), Page::Checks);
        assert_eq!(page_number(Page::Checks, true), Some((1, 2)));
        assert_eq!(page_number(Page::Confirm, true), Some((2, 2)));
        assert_eq!(page_number(Page::Address, true), None);
    }

    // The choice goes into the plan, and back to it changes it again; the install of a panel
    // alone ends without the camouflage sites, which are the panel's own node's.
    #[test]
    fn a_panel_alone_is_chosen_and_has_no_sites() {
        let options = setup::Options { host: Some("203.0.113.7".into()), lang: Some("en".into()), ..Default::default() };
        let mut w = Wizard::new(options.clone());
        assert_eq!((w.page, w.has_back()), (Page::Parts, false));
        w.parts = 1;
        w.next();
        assert!(w.plan.alone && w.page == Page::Checks && w.has_back());
        w.back();
        w.parts = 0;
        w.next();
        assert!(!w.plan.alone);
        let w = Wizard::new(setup::Options { panel_only: true, ..options });
        assert!(w.plan.alone && w.page == Page::Checks && !w.has_back(), "--panel-only made the choice");
        let mut w = w;
        let outcome = |alone| setup::Outcome {
            version: "0.5.3.0".into(),
            node_port: None,
            alone,
            url: "https://203.0.113.7/x/".into(),
            login: "l".into(),
            password: "p".into(),
            acme: None,
            hello: None,
            port80: None,
            addons: setup::Addons::NotYet,
        };
        w.page = Page::Install;
        w.outcome = Some(outcome(true));
        w.next();
        assert_eq!(w.page, Page::Done);
        w.page = Page::Install;
        w.outcome = Some(outcome(false));
        w.next();
        assert_eq!(w.page, Page::Sites);
    }

    // The choice is drawn with what it means under it, the second page of eight.
    #[test]
    fn the_choice_is_drawn_with_what_it_means() {
        use crate::tui::Screen;
        use ratatui::Terminal;
        use ratatui::backend::TestBackend;
        let mut w = Wizard::new(setup::Options { host: Some("203.0.113.7".into()), lang: Some("en".into()), ..Default::default() });
        w.parts = 1;
        let mut t = Terminal::new(TestBackend::new(100, 30)).unwrap();
        t.draw(|f| w.draw(f)).unwrap();
        let b = t.backend().buffer();
        let rows: Vec<String> = b.content.chunks(b.area.width as usize).map(|r| r.iter().map(|c| c.symbol()).collect()).collect();
        let all = rows.join("\n");
        for want in ["What runs on this server", "Panel and node", "› Panel only", "Only the panel and its database", " 2 of 8 "] {
            assert!(all.contains(want), "{want:?} is not on the screen:\n{all}");
        }
    }

    // Once the install has begun there is no way back.
    #[test]
    fn no_way_back_from_the_install() {
        for page in [Page::Install, Page::Sites, Page::Done] {
            assert_eq!(previous(page, PANEL), page);
            assert_eq!(page_number(page, false), None);
        }
    }
}
