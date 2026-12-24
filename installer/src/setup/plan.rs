//! What the admin chose (Options, settled into a Plan with the checks of its address and
//! port), and what the install tells as it goes: its steps, its events and its outcome.

use std::net::IpAddr;

use super::addons::Addons;
use super::random::free_port;
use crate::config::{Config, Kind};
use crate::system::{self, Proto};
use crate::transition::confirm::Answer;
use crate::{acme, host};

/// The flags of `mikan install`; the installer asks for what they leave out.
#[derive(clap::Args, Clone, Debug, Default)]
pub struct Options {
    /// Default language of the panel: en or ru
    #[arg(long, value_parser = ["en", "ru"])]
    pub lang: Option<String>,
    /// Initial node mode: auto, manual, or expert (with --panel-only, the mode of the nodes
    /// added later)
    #[arg(long, value_parser = ["auto", "manual", "expert"])]
    pub mode: Option<String>,
    /// Install the panel alone, without a node of its own on this server: the VPN runs on
    /// the servers added on its Servers page (a node here later: mikan local-node add)
    #[arg(long, conflicts_with_all = ["join", "panel_ip"])]
    pub panel_only: bool,
    /// Public IPv4 address of the server (detected by default)
    #[arg(long)]
    pub host: Option<String>,
    /// Domain that points to this server, for a Let's Encrypt certificate
    #[arg(long)]
    pub domain: Option<String>,
    /// Email for Let's Encrypt
    #[arg(long)]
    pub email: Option<String>,
    /// Panel port (random from 20000–60000 by default)
    #[arg(long)]
    pub port: Option<u16>,
    /// Leave ufw alone
    #[arg(long)]
    pub no_firewall: bool,
    /// Leave the kernel settings alone (BBR, UDP buffers)
    #[arg(long)]
    pub no_tune: bool,
    /// With a domain and nginx or Caddy on port 80: leave their config alone and print the
    /// rule for Let's Encrypt instead (with --yes it is added, tested and reloaded)
    #[arg(long)]
    pub no_proxy_rule: bool,
    /// Install a node of another panel: the key from its Servers page is asked for, unseen (or
    /// taken from MIKAN_JOIN_KEY). It holds the node's private key: a key written after --join
    /// still works, but stays in the shell's history and the process list
    #[arg(long, value_name = "KEY", num_args = 0..=1, default_missing_value = "")]
    pub join: Option<String>,
    /// A node: open its API port in ufw for this address only, the panel's (all by default)
    #[arg(long, value_name = "IP")]
    pub panel_ip: Option<IpAddr>,
    /// An image instead of the latest release, for tests
    #[arg(long, value_name = "IMAGE", conflicts_with = "image_tar")]
    pub image: Option<String>,
    /// An image archive (docker save | gzip) instead of the latest release
    #[arg(long, value_name = "FILE")]
    pub image_tar: Option<String>,
    /// Ask nothing: take the flags and the defaults
    #[arg(long, short = 'y')]
    pub yes: bool,
    /// Replace a Docker without compose v2 (the distribution's docker.io) with Docker CE from
    /// Docker's apt repository (Ubuntu and Debian); images, volumes and containers stay. The
    /// interactive installer asks.
    #[arg(long)]
    pub replace_docker: bool,
    /// What an update that this server gets instead does with its addons; a fresh one has none.
    #[command(flatten)]
    pub answer: Answer,
    /// The old installer's flag; --join is enough now
    #[arg(long, hide = true)]
    pub node: bool,
}

#[derive(Clone, Debug)]
pub struct Plan {
    pub lang: String,
    pub mode: Option<String>,
    pub host: String,
    pub domain: String,
    pub email: String,
    pub port: u16,
    pub firewall: bool,
    pub tune: bool,
    pub join: Option<String>,
    /// A node: the panel's address, the only one its API port is opened for.
    pub panel_ip: Option<IpAddr>,
    /// The panel goes on alone, without a node of its own (`--panel-only`, or the wizard's
    /// "Panel only").
    pub alone: bool,
    pub image: Option<String>,
    pub image_tar: Option<String>,
    /// The admin agreed to replace a Docker without compose v2.
    pub replace_docker: bool,
    /// The admin agreed to a rule for Let's Encrypt in the nginx or Caddy on port 80.
    pub proxy_rule: bool,
    /// An earlier install stopped half way and this one continues it: .env says what it
    /// was, and what is running is not in the way.
    pub resume: bool,
}

impl Plan {
    /// The plan the flags make; host stays empty for the caller to detect or ask.
    pub fn from(o: &Options) -> Self {
        // Over SSH the admin's own locale usually comes along: a Russian one suggests Russian.
        let locale =
            ["LC_ALL", "LC_MESSAGES", "LANG"].iter().find_map(|v| std::env::var(v).ok().filter(|s| !s.is_empty())).unwrap_or_default();
        let lang = if locale.starts_with("ru") { "ru" } else { "en" };
        Self {
            lang: o.lang.clone().unwrap_or_else(|| lang.into()),
            mode: o.mode.clone(),
            host: o.host.clone().unwrap_or_default(),
            domain: o.domain.clone().unwrap_or_default().trim().to_lowercase(),
            email: o.email.clone().unwrap_or_default().trim().to_owned(),
            port: o.port.unwrap_or_else(free_port),
            firewall: !o.no_firewall,
            tune: !o.no_tune,
            join: o.join.clone().map(|k| k.trim().to_owned()),
            panel_ip: o.panel_ip,
            alone: o.panel_only,
            image: o.image.clone(),
            image_tar: o.image_tar.clone(),
            replace_docker: o.replace_docker,
            // Asked in the installer; --yes agrees to it, nothing else does.
            proxy_rule: o.yes && !o.no_proxy_rule,
            resume: false,
        }
    }

    pub fn node(&self) -> bool {
        self.join.is_some()
    }

    /// What the server will run.
    pub fn kind(&self) -> Kind {
        match (self.node(), self.alone) {
            (true, _) => Kind::Node,
            (false, true) => Kind::PanelAlone,
            (false, false) => Kind::Panel,
        }
    }

    /// The plan of an install that stopped: what it chose is in .env (the port, the mode,
    /// the key, a panel alone, the image), and that is what continues.
    pub(super) fn resumed(mut self, env: &Config) -> Self {
        self.resume = true;
        if let Some(p) = env.get("PANEL_PORT").and_then(|p| p.parse().ok()) {
            self.port = p;
        }
        if env.get("MIKAN_MODE") == Some("node") {
            self.join = env.get("MIKAN_NODE_JOIN").map(str::to_owned).or(self.join);
        }
        self.alone = env.kind() == Kind::PanelAlone;
        self
    }
}

/// Whether h can be the server's address the panel gives out: an IPv4 address or a host
/// name; why not otherwise. The installer asks the same of the wizard's page and of --host.
pub fn check_host(h: &str) -> Result<(), String> {
    if h.parse::<std::net::Ipv4Addr>().is_ok() || crate::net::valid_domain(h) {
        return Ok(());
    }
    Err("an IPv4 address like 203.0.113.10, or a host name".into())
}

/// Whether the panel of a server of kind may take port n (it runs on the host network); why
/// not otherwise. Beside the panel's own node the VPN keeps 443, 8443 and the pool; a panel
/// alone may take them, 443 too. A port another program holds is taken. The wizard's page
/// and --port ask the same.
pub fn check_port(n: u16, kind: Kind) -> Result<(), String> {
    let vpn = kind.runs_node();
    // 443 is the one port below 1024 a panel alone may take: links to it need no port.
    if n < 1024 && (vpn || n != host::HTTPS) {
        return Err(ports_allowed(kind).into());
    }
    if vpn && host::kept_for_vpn(n) {
        return Err(format!("{n} is kept for the VPN protocols"));
    }
    match system::port_owner(n, Proto::Tcp) {
        Some(who) => Err(format!("{n} is taken ({who})")),
        None => Ok(()),
    }
}

/// The numbers the panel's port may be, as the wizard's page and --port say it.
pub fn ports_allowed(kind: Kind) -> &'static str {
    if kind.runs_node() { "a number from 1024 to 65535" } else { "443, or a number from 1024 to 65535" }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Step {
    Packages,
    Clock,
    Docker,
    Image,
    Files,
    Bootstrap,
    System,
    Start,
}

impl Step {
    pub fn all(node: bool) -> Vec<Step> {
        let mut s = vec![Step::Packages, Step::Clock, Step::Docker, Step::Image, Step::Files];
        if !node {
            s.push(Step::Bootstrap);
        }
        s.extend([Step::System, Step::Start]);
        s
    }

    pub fn label(self) -> &'static str {
        match self {
            Step::Packages => "Package manager",
            Step::Clock => "Time synchronization",
            Step::Docker => "Docker",
            Step::Image => "mikan image",
            Step::Files => "Files in /opt/mikan",
            Step::Bootstrap => "Admin and secret links",
            Step::System => "Network tuning and firewall",
            Step::Start => "Start",
        }
    }
}

pub enum Event {
    Start(Step),
    Progress(Step, f64),
    Note(Step, String),
    Log(String),
    Done(Step),
    Failed(Step, String),
    Finished(Box<Outcome>),
}

#[derive(Clone, Debug)]
pub struct Outcome {
    pub version: String,
    /// A node's API port; None for a panel.
    pub node_port: Option<u16>,
    /// A panel without a node of its own.
    pub alone: bool,
    pub url: String,
    pub login: String,
    pub password: String,
    /// A domain whose port 80 something else holds: what became of Let's Encrypt.
    pub acme: Option<acme::Report>,
    /// A node: how the panel's first contact with it went. None for a panel, and for a
    /// node whose image does not report it.
    pub hello: Option<Vec<(system::Level, String)>>,
    /// A node whose port 80 another program holds: how its public certificate can come.
    pub port80: Option<String>,
    /// Whether the addons run here.
    pub addons: Addons,
}

#[cfg(test)]
mod tests {
    use super::*;

    // The wizard's pages and `mikan install --yes --host --port` refuse the same: the
    // panel on the host network must not take a port of the VPN.
    #[test]
    fn the_panels_port_and_address_are_checked_alike() {
        for vpn in [80, 443, 1023, 8443, 2053, 12443] {
            assert!(check_port(vpn, Kind::Panel).is_err(), "{vpn}");
        }
        assert_eq!(check_port(8443, Kind::Panel).unwrap_err(), "8443 is kept for the VPN protocols");
        assert_eq!(check_port(443, Kind::Panel).unwrap_err(), "a number from 1024 to 65535");
        assert!(check_host("203.0.113.10").is_ok() && check_host("vpn.example.com").is_ok());
        for bad in ["", "203.0.113.10:443", "https://vpn.example.com", "2001:db8::1", "a b"] {
            assert!(check_host(bad).is_err(), "{bad:?}");
        }
    }

    // No node of the panel's own takes the VPN's ports: the panel alone may take 443, 8443 and
    // the pool, when nothing holds them. Port 80 stays Let's Encrypt's, the rest below 1024 too.
    #[test]
    fn a_panel_alone_may_take_the_vpns_ports() {
        for p in [443, 8443, 2053, 12443] {
            match check_port(p, Kind::PanelAlone) {
                Ok(()) => {}
                Err(why) => assert!(why.starts_with(&format!("{p} is taken (")), "{p}: {why}"),
            }
        }
        for low in [80, 22, 1023] {
            assert_eq!(check_port(low, Kind::PanelAlone).unwrap_err(), "443, or a number from 1024 to 65535", "{low}");
        }
        assert_eq!(ports_allowed(Kind::Panel), "a number from 1024 to 65535");
    }

    #[test]
    fn steps() {
        assert_eq!(Step::all(false).len(), 8);
        // The clock before anything that goes over TLS: Docker's repository, the image.
        assert_eq!(Step::all(true)[1], Step::Clock);
        assert!(!Step::all(true).contains(&Step::Bootstrap));
    }

    #[test]
    fn plan_carries_node_mode_flag() {
        let auto = Plan::from(&Options::default());
        assert_eq!(auto.mode, None);
        let manual = Plan::from(&Options { mode: Some("manual".into()), ..Default::default() });
        assert_eq!(manual.mode.as_deref(), Some("manual"));
    }

    // --panel-only makes a panel alone; an install that stopped goes on as its settings say,
    // whatever the flags of the second run.
    #[test]
    fn the_plan_knows_a_panel_alone() {
        assert_eq!(Plan::from(&Options::default()).kind(), Kind::Panel);
        let alone = Plan::from(&Options { panel_only: true, ..Default::default() });
        assert!(alone.alone && alone.kind() == Kind::PanelAlone);
        assert_eq!(Plan::from(&Options { join: Some("mk1.key".into()), ..Default::default() }).kind(), Kind::Node);
        let off = Config::from_env_text("x", "PANEL_PORT=21355\nMIKAN_LOCAL_NODE=off\n").unwrap();
        assert_eq!(Plan::from(&Options::default()).resumed(&off).kind(), Kind::PanelAlone);
        let with_node = Config::from_env_text("x", "PANEL_PORT=21355\n").unwrap();
        assert_eq!(Plan::from(&Options { panel_only: true, ..Default::default() }).resumed(&with_node).kind(), Kind::Panel);
    }
}
