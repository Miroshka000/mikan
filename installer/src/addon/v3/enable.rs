//! The switch of addons v3 on a server (MIKAN_ADDONS_V3), and all that comes and goes with it. Both
//! ways are made of steps that find what is there already, so either may be run again: after an
//! error, or to put back what is gone.
//!
//!   on    this server has all it takes, else nothing is changed; what a firewall is to let in first
//!         is named by its ports, so these stay in the settings for the next time
//!         the settings: the subnet, two ports, the key of the addons' secrets
//!         the tables of nftables, then the bridge they are for, then ufw's doors
//!         config.json and compose.yaml, which has the egress proxy from now on
//!         the panel and the proxy, where the panel runs; a server that is stopped stays so
//!         the units, last: they run commands that go by all of this
//!
//!   off   the containers, then the proxy: nothing runs without the tables that hold it
//!         the units, which look after those tables as long as there is something to hold
//!         the tables, the bridge, the doors
//!         config.json and compose.yaml, and the panel
//!
//! The subnet, the ports and the key stay in the settings, the marks of the stops where they are, and
//! the users of the external processes and the images made here on record (alloc::keep_while_off):
//! switched on again, the server is the one it was, with new tokens.

use std::path::Path;
use std::time::Duration;

use anyhow::{Context, Result, bail};

use super::engine::cli::Docker;
use super::faults::Faults;
use super::nft::{self, Tables};
use super::stops::Marks;
use super::{Net, Subnet, bridge, enabled, resume, support};
use crate::DIR;
use crate::addon::firewall::{Door, sync_doors};
use crate::addon::r#gen::{BRIDGE_NAME, BRIDGE_SUBNET};
use crate::config::{ADDONS_PORT, ADDONS_SUBNET, ADDONS_V3, Config, EGRESS_PORT, Kind};
use crate::docker::{self, EGRESS_SERVICE, Service};
use crate::doctor;
use crate::host::{self, addon_units};
use crate::lock::{self, Wait};
use crate::nft::Nft;
use crate::transition::stage;
use crate::{setup, signals};

/// The panel's service in compose.yaml.
const PANEL_SERVICE: &str = "panel";

/// How long the panel may take to answer after its container is made anew.
const PANEL_START: Duration = Duration::from_secs(90);

/// How long Docker may take to end the egress proxy, which writes its journal first.
const PROXY_STOP: Duration = Duration::from_secs(60);

/// `mikan addon v3 on`.
pub fn switch_on(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let mut config = current()?;
    let _critical = signals::critical();
    enable(&mut config, None, say)?;
    crate::addon::touch(say);
    say("Addons of protocol 3 are on.");
    Ok(())
}

/// `mikan addon v3 off`.
pub fn switch_off(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let mut config = current()?;
    let _critical = signals::critical();
    let off = disable(&mut config, say);
    crate::addon::touch(say);
    off?;
    say("Addons of protocol 3 are off.");
    Ok(())
}

/// The settings of this server, read under the lock. Those of an older mikan are its update's to
/// move: until then .env is what counts, and this release's compose.yaml is not for its database.
fn current() -> Result<Config> {
    let config = Config::load(DIR)?;
    stage::refuse(&config, "mikan addon v3")?;
    if config.legacy() || (config.kind() != Kind::Node && config.get("MIKAN_DATABASE_URL").is_none()) {
        bail!("this server still has the settings of an older mikan: run mikan update first");
    }
    Ok(config)
}

/// Switches addons v3 on in config and on this server. config is the caller's, who has read it under
/// the shared lock and holds that: nothing is read from the disk, and what is chosen here is in
/// config as well. port_hint is the port the panel's listener gets if it is free, one that programs of
/// the admin's know from before. What this host can do is told the panel by addon::touch, afterwards.
pub fn enable(config: &mut Config, port_hint: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<()> {
    enable_on(&mut Here, config, port_hint, say)
}

/// Has addons v3 on for the release an update goes to, whether they are on already or not, with the panel
/// stopped: its start is the one of the services too. A server that cannot have them is updated all the same
/// unless something needs them there: it has what it had, and the reason is given back.
pub fn keep_on(config: &mut Config, port_hint: Option<u16>, needed: bool, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
    keep_on_by(&mut Here, config, port_hint, needed, say)
}

fn keep_on_by(
    site: &mut dyn Site,
    config: &mut Config,
    port_hint: Option<u16>,
    needed: bool,
    say: &mut dyn FnMut(&str),
) -> Result<Option<String>> {
    let before = config.clone();
    let net = match settle(site, config, port_hint, say) {
        Err(e) if !needed => {
            // Nothing is made: what was on goes on by its settings, and the ports a firewall is to let in first
            // stay for the next time.
            if enabled(&before) {
                *config = before;
            } else {
                config.remove(ADDONS_V3);
            }
            return Ok(Some(format!("{e:#}")));
        }
        net => net?,
    };
    // The egress proxy is not made anew here: while the panel stands nothing else holds the disk its journal is
    // on (docker::up).
    match make(site, config, &net, say).and_then(|()| put_units(site)) {
        Err(e) if !needed && !enabled(&before) => match disable_on(site, config, say) {
            Ok(()) => Ok(Some(format!("{e:#}"))),
            Err(left) => bail!("{e:#}; what was made for addons v3 is not all taken away: {left:#}"),
        },
        made => made.map(|()| None),
    }
}

/// Puts into config the ports and the subnet enable would choose for it, and changes nothing on this server.
/// panels is the port the panel that runs now has for its API, which is free once it has stopped.
pub fn choose(config: &mut Config, panels: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<()> {
    choose_by(&mut Here, config, panels, say)
}

fn choose_by(site: &mut dyn Site, config: &mut Config, panels: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<()> {
    if let Some(port) = panels.filter(|port| config.get(ADDONS_PORT).is_none() && !is_ours(config, *port)) {
        config.set(ADDONS_PORT, &port.to_string())?;
    }
    choose_net(site, config, None, say).map(drop)
}

/// Fails, with the reason, where addons v3 would not come up with the settings of config: an update asks before
/// it stops the panel in vain.
pub fn check(config: &Config) -> Result<()> {
    let site = &mut Here;
    site.check()?;
    site.check_net(&Net::from_config(config)?, has_ufw(config))
}

/// Switches addons v3 off, whether they are on or were switched on in part. What cannot be taken away
/// is in the error; the switch is off all the same, unless something may still run.
pub fn disable(config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    disable_on(&mut Here, config, say)
}

/// Takes away what enable has made on a server that had none of it, whichever step it came to: for an update
/// that goes back. The settings and compose.yaml are the caller's to put back.
pub fn take_away(config: &Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    clear(&mut Here, has_ufw(config), say)?.settle()
}

/// Whether addons v3 are on here or ever were: the subnet stays in the settings when they go off.
pub fn ever_on(config: &Config) -> bool {
    // Only a panel on PostgreSQL has them; an older one's compose.yaml is not this release's to write.
    let could = config.kind() != Kind::Node && config.get("MIKAN_DATABASE_URL").is_some();
    could && (enabled(config) || config.get(ADDONS_SUBNET).is_some())
}

/// What is changed on a server, a step each; a test has a server of its own.
trait Site {
    /// Fails, with the reason, where addons v3 cannot run.
    fn check(&mut self) -> Result<()>;
    /// Fails, with the reason, where what is to be at net could not run or reach the panel. ufw: its
    /// doors are mikan's to open.
    fn check_net(&mut self, net: &Net, ufw: bool) -> Result<()>;
    fn free_port(&mut self) -> u16;
    fn is_free(&mut self, port: u16) -> bool;
    fn choose_subnet(&mut self, wanted: Subnet, say: &mut dyn FnMut(&str)) -> Result<Subnet>;

    fn put_tables(&mut self, net: &Net) -> Result<()>;
    fn put_bridge(&mut self, net: &Net) -> Result<()>;
    fn put_units(&mut self) -> Result<()>;

    fn remove_units(&mut self) -> Result<()>;
    fn remove_containers(&mut self) -> Result<()>;
    fn remove_proxy(&mut self) -> Result<()>;
    fn remove_tables(&mut self) -> Result<()>;
    fn remove_bridge(&mut self) -> Result<()>;

    fn set_doors(&mut self, doors: &[Door], say: &mut dyn FnMut(&str));
    /// Writes the settings, and the compose.yaml that is made of them.
    fn write(&mut self, config: &Config) -> Result<()>;
    /// Has the services that run and read those settings run by them.
    fn restart(&mut self, proxy: bool) -> Result<()>;
}

fn enable_on(site: &mut dyn Site, config: &mut Config, port_hint: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<()> {
    let net = settle(site, config, port_hint, say)?;
    make(site, config, &net, say)?;
    site.restart(true)?;
    put_units(site)
}

/// Puts the switch and all it takes into config, where addons v3 can run here with it.
fn settle(site: &mut dyn Site, config: &mut Config, port_hint: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<Net> {
    need_panel(config)?;
    site.check()?;
    let was_on = enabled(config);
    config.set(ADDONS_V3, "on")?;
    let net = choose_net(site, config, port_hint, say)?;
    setup::addon_master_key_env(config)?;
    if let Err(e) = site.check_net(&net, has_ufw(config)) {
        if !was_on {
            config.remove(ADDONS_V3);
            site.write(config)?;
        }
        return Err(e);
    }
    Ok(net)
}

fn choose_net(site: &mut dyn Site, config: &mut Config, port_hint: Option<u16>, say: &mut dyn FnMut(&str)) -> Result<Net> {
    choose_ports(site, config, port_hint)?;
    let wanted = Subnet::parse(config.get(ADDONS_SUBNET).unwrap_or(BRIDGE_SUBNET))?;
    config.set(ADDONS_SUBNET, &site.choose_subnet(wanted, say)?.to_string())?;
    Net::from_config(config)
}

/// Makes all of net but what runs on it, and writes the settings.
fn make(site: &mut dyn Site, config: &Config, net: &Net, say: &mut dyn FnMut(&str)) -> Result<()> {
    site.put_tables(net)?;
    site.put_bridge(net)?;
    if has_ufw(config) {
        site.set_doors(&net.doors(), say);
    }
    site.write(config)
}

fn put_units(site: &mut dyn Site) -> Result<()> {
    site.put_units().context("the units of addons v3")
}

fn disable_on(site: &mut dyn Site, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    need_panel(config)?;
    let mut faults = clear(site, has_ufw(config), say)?;
    config.remove(ADDONS_V3);
    if faults.take(site.write(config)).is_some() {
        faults.take(site.restart(false));
    }
    faults.settle()
}

/// Takes all of addons v3 off the server but its settings. An error is of what may still run, and the rest is
/// there as well then; what else did not go is in the faults.
fn clear(site: &mut dyn Site, ufw: bool, say: &mut dyn FnMut(&str)) -> Result<Faults> {
    // The tables hold what runs, and the units the tables: after an error all the rest stays. None of the
    // units starts a container meanwhile, as that takes the lock the caller holds.
    site.remove_containers()?;
    site.remove_proxy().context("the egress proxy")?;
    if let Err(e) = site.remove_units() {
        // Some may be gone, and the next want.json starts the addons again: they are to be watched then.
        let back = site.put_units().err().map_or_else(String::new, |e| format!("; they do not come back either: {e:#}"));
        bail!("the units of addons v3: {e:#}{back}");
    }

    let mut faults = Faults::default();
    faults.take(site.remove_tables());
    faults.take(site.remove_bridge());
    if ufw {
        site.set_doors(&[], say);
    }
    Ok(faults)
}

fn need_panel(config: &Config) -> Result<()> {
    if config.kind() == Kind::Node {
        bail!("this server is a node: addons run on the server of its panel");
    }
    Ok(())
}

/// Whether ufw is mikan's to change, as ops::Install::ufw.
fn has_ufw(config: &Config) -> bool {
    config.get("MIKAN_UFW") != Some("0")
}

/// Gives the listener and the proxy a port each, where the settings have none yet: those that are
/// there are known to the addons that run.
fn choose_ports(site: &mut dyn Site, config: &mut Config, hint: Option<u16>) -> Result<()> {
    if config.get(ADDONS_PORT).is_none() {
        let hinted = hint.filter(|port| !is_ours(config, *port) && site.is_free(*port));
        let port = hinted.unwrap_or_else(|| draw_port(site, config));
        config.set(ADDONS_PORT, &port.to_string())?;
    }
    if config.get(EGRESS_PORT).is_none() {
        let port = draw_port(site, config);
        config.set(EGRESS_PORT, &port.to_string())?;
    }
    Ok(())
}

fn draw_port(site: &mut dyn Site, config: &Config) -> u16 {
    loop {
        let port = site.free_port();
        if !is_ours(config, port) {
            return port;
        }
    }
}

/// Whether the settings give the port to something, which may not listen at the moment: the panel is
/// stopped while it is updated.
fn is_ours(config: &Config, port: u16) -> bool {
    let port = port.to_string();
    ["PANEL_PORT", ADDONS_PORT, EGRESS_PORT].iter().any(|key| config.get(key) == Some(port.as_str()))
}

/// The services to bring up on new settings: the panel, and the proxy beside it, where the panel
/// runs; without a panel the proxy alone, where that runs. Nothing that is stopped is started.
fn to_restart(services: &[Service], proxy: bool) -> Vec<&'static str> {
    let runs =
        |name: &str| services.iter().any(|service| service.name == name && matches!(service.state.as_str(), "running" | "restarting"));
    let panel = runs(PANEL_SERVICE);
    let mut names = Vec::new();
    if panel {
        names.push(PANEL_SERVICE);
    }
    if proxy && (panel || runs(EGRESS_SERVICE)) {
        names.push(EGRESS_SERVICE);
    }
    names
}

/// This server.
struct Here;

impl Site for Here {
    fn check(&mut self) -> Result<()> {
        let missing: Vec<String> = addon_units::commands().into_iter().filter(|command| !crate::takes_command(command)).collect();
        if !missing.is_empty() {
            bail!("this mikan does not run addons v3 yet, it has no command {}", missing.join(", "));
        }
        match support::check()? {
            Some(lack) => bail!("{}", lack.why),
            None => Ok(()),
        }
    }

    fn check_net(&mut self, net: &Net, ufw: bool) -> Result<()> {
        support::users(net)?;
        doctor::shut_out(net, ufw)
    }

    fn free_port(&mut self) -> u16 {
        setup::free_port()
    }

    fn is_free(&mut self, port: u16) -> bool {
        crate::addon::port_ok(&port.to_string()) && crate::system::free_tcp_port([port]).is_some()
    }

    fn choose_subnet(&mut self, wanted: Subnet, say: &mut dyn FnMut(&str)) -> Result<Subnet> {
        bridge::choose_subnet(wanted, say)
    }

    /// All of them anew: those that are there may be of other settings, or of the mikan before.
    fn put_tables(&mut self, net: &Net) -> Result<()> {
        Tables::here(net).ensure(&mut Marks::here(&mut Nft))
    }

    fn put_bridge(&mut self, net: &Net) -> Result<()> {
        bridge::ensure(net)
    }

    fn put_units(&mut self) -> Result<()> {
        host::install_v3_units()
    }

    fn remove_units(&mut self) -> Result<()> {
        host::remove_v3_units()
    }

    fn remove_containers(&mut self) -> Result<()> {
        resume::take_down(&Docker::default())
    }

    fn remove_proxy(&mut self) -> Result<()> {
        docker::remove_service(EGRESS_SERVICE, PROXY_STOP)
    }

    fn remove_tables(&mut self) -> Result<()> {
        nft::remove(&mut Marks::here(&mut Nft))
    }

    fn remove_bridge(&mut self) -> Result<()> {
        bridge::remove()
    }

    fn set_doors(&mut self, doors: &[Door], say: &mut dyn FnMut(&str)) {
        sync_doors(BRIDGE_NAME, doors, say);
    }

    fn write(&mut self, config: &Config) -> Result<()> {
        docker::ensure_compose(Path::new(DIR), config).map(drop)
    }

    fn restart(&mut self, proxy: bool) -> Result<()> {
        let names = to_restart(&docker::services()?, proxy);
        if names.is_empty() {
            return Ok(());
        }
        // One after the other: their volumes are emptied once neither has them (docker::up).
        for name in &names {
            docker::compose_run(&["up", "-d", "--no-deps", name])?;
        }
        if names.contains(&PANEL_SERVICE) {
            setup::wait_ready(None, PANEL_START)?;
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use std::collections::VecDeque;

    use anyhow::anyhow;

    use super::*;
    use crate::config::ADDON_MASTER_KEY;

    /// A server that notes the steps and does none; the one called fails says so.
    #[derive(Default)]
    struct Noting {
        steps: Vec<String>,
        fails: Option<&'static str>,
        /// The ports free_port gives, one after another.
        ports: VecDeque<u16>,
        /// The only port is_free finds free.
        free: Option<u16>,
        /// The subnet that is free, when the one wanted is not.
        subnet: Option<&'static str>,
        /// The settings that were written last.
        written: Option<String>,
    }

    impl Noting {
        fn new() -> Self {
            Self { ports: [2053, 41990, 41990, 41991].into(), ..Self::default() }
        }

        fn step(&mut self, step: impl Into<String>) -> Result<()> {
            let step = step.into();
            let fails = self.fails.is_some_and(|name| step.starts_with(name));
            self.steps.push(step);
            if fails { Err(anyhow!("it failed")) } else { Ok(()) }
        }

        fn taken(&mut self) -> Vec<String> {
            std::mem::take(&mut self.steps)
        }
    }

    impl Site for Noting {
        fn check(&mut self) -> Result<()> {
            self.step("check")
        }
        fn check_net(&mut self, net: &Net, ufw: bool) -> Result<()> {
            self.step(format!("check {}{}", net.subnet, if ufw { " with ufw" } else { "" }))
        }
        fn free_port(&mut self) -> u16 {
            self.ports.pop_front().expect("a port")
        }
        fn is_free(&mut self, port: u16) -> bool {
            self.free == Some(port)
        }
        fn choose_subnet(&mut self, wanted: Subnet, _: &mut dyn FnMut(&str)) -> Result<Subnet> {
            self.subnet.map_or(Ok(wanted), Subnet::parse)
        }
        fn put_tables(&mut self, net: &Net) -> Result<()> {
            self.step(format!("tables {}", net.subnet))
        }
        fn put_bridge(&mut self, net: &Net) -> Result<()> {
            self.step(format!("bridge {}", net.subnet))
        }
        fn put_units(&mut self) -> Result<()> {
            self.step("units")
        }
        fn remove_units(&mut self) -> Result<()> {
            self.step("no units")
        }
        fn remove_containers(&mut self) -> Result<()> {
            self.step("no containers")
        }
        fn remove_proxy(&mut self) -> Result<()> {
            self.step("no proxy")
        }
        fn remove_tables(&mut self) -> Result<()> {
            self.step("no tables")
        }
        fn remove_bridge(&mut self) -> Result<()> {
            self.step("no bridge")
        }
        fn set_doors(&mut self, doors: &[Door], _: &mut dyn FnMut(&str)) {
            let ports: Vec<String> = doors.iter().map(|door| door.port.to_string()).collect();
            self.steps.push(format!("doors {}", ports.join(" ")));
        }
        fn write(&mut self, config: &Config) -> Result<()> {
            self.written = Some(config.to_env_text()?);
            self.step(format!("write {}", config.get(ADDONS_V3).unwrap_or("off")))
        }
        fn restart(&mut self, proxy: bool) -> Result<()> {
            self.step(if proxy { "restart with the proxy" } else { "restart" })
        }
    }

    fn panel(more: &str) -> Config {
        Config::from_env_text("unused", &format!("PANEL_PORT=2053\n{more}")).unwrap()
    }

    fn on(site: &mut Noting, config: &mut Config) -> Result<()> {
        enable_on(site, config, None, &mut |_| {})
    }

    const ON: [&str; 9] = [
        "check",
        "check 172.30.0.0/24 with ufw",
        "tables 172.30.0.0/24",
        "bridge 172.30.0.0/24",
        "doors 41990 41991",
        "write on",
        "restart with the proxy",
        "units",
        "",
    ];

    // The bridge is never there without its tables, the settings are whole when they are written, and
    // the units come when all they go by is there. A second run changes no setting.
    #[test]
    fn the_switch_goes_on_in_order_and_again_with_the_same_settings() {
        let (mut site, mut config) = (Noting::new(), panel(""));
        on(&mut site, &mut config).unwrap();
        assert_eq!(site.taken(), ON[..8]);
        assert_eq!((config.get(ADDONS_PORT), config.get(EGRESS_PORT)), (Some("41990"), Some("41991")), "not the panel's, and two");
        assert_eq!((config.get(ADDONS_SUBNET), config.get(ADDON_MASTER_KEY).map(str::len)), (Some("172.30.0.0/24"), Some(64)));
        let settings = config.to_env_text().unwrap();
        assert_eq!(site.written.as_ref(), Some(&settings));
        on(&mut site, &mut config).unwrap();
        assert_eq!(site.taken(), ON[..8]);
        assert_eq!(config.to_env_text().unwrap(), settings);
    }

    // The panel holds the port of its API still, and gives it up when it stops.
    #[test]
    fn the_net_is_chosen_beforehand_and_enable_goes_by_it() {
        for (panels, port) in [(Some(45000), "45000"), (Some(2053), "41990"), (None, "41990")] {
            let (mut site, mut config) = (Noting::new(), panel(""));
            choose_by(&mut site, &mut config, panels, &mut |_| {}).unwrap();
            assert!(site.steps.is_empty() && !enabled(&config), "{:?}", site.steps);
            let chosen = (config.get(ADDONS_PORT).map(str::to_owned), config.get(EGRESS_PORT).map(str::to_owned));
            assert_eq!(chosen.0.as_deref(), Some(port), "{panels:?}");
            on(&mut site, &mut config).unwrap();
            assert_eq!((config.get(ADDONS_PORT).map(str::to_owned), config.get(EGRESS_PORT).map(str::to_owned)), chosen);
        }
    }

    // Whatever step fails, none after it is made, and the next run makes them all.
    #[test]
    fn a_switch_that_failed_half_way_goes_on_the_next_time() {
        for (at, fails) in ON.iter().enumerate().take(8).filter(|(_, step)| !step.starts_with("doors")) {
            let (mut site, mut config) = (Noting::new(), panel(""));
            site.fails = Some(fails);
            assert!(on(&mut site, &mut config).is_err(), "{fails}");
            let mut steps = site.taken();
            if fails.starts_with("check 172") {
                assert_eq!(steps.pop().as_deref(), Some("write off"), "the way in names the ports: they are kept");
                assert_eq!(config.get(ADDONS_PORT), Some("41990"));
            }
            assert_eq!(steps, ON[..=at], "{fails}");
            site.fails = None;
            // The next command reads what was written, or the settings of before.
            let mut config = panel(&site.written.clone().unwrap_or_default());
            site.ports = Noting::new().ports;
            on(&mut site, &mut config).unwrap();
            assert_eq!(site.taken(), ON[..8], "{fails}");
        }
        let (mut site, mut node) = (Noting::new(), panel("MIKAN_MODE=node\n"));
        assert!(on(&mut site, &mut node).is_err() && disable_on(&mut site, &mut node, &mut |_| {}).is_err());
        assert!(site.steps.is_empty(), "a node has no addons: {:?}", site.steps);
    }

    #[test]
    fn the_listener_keeps_a_port_that_is_known_and_the_bridge_goes_where_there_is_room() {
        for (hint, free, port) in [(45000, 45000, "45000"), (45000, 1, "41990"), (2053, 2053, "41990")] {
            let mut site = Noting { free: Some(free), subnet: Some("10.9.0.0/24"), ..Noting::new() };
            let mut config = panel("");
            enable_on(&mut site, &mut config, Some(hint), &mut |_| {}).unwrap();
            assert_eq!(config.get(ADDONS_PORT), Some(port), "{hint}");
            assert_eq!(config.get(ADDONS_SUBNET), Some("10.9.0.0/24"));
            assert!(site.steps.contains(&"tables 10.9.0.0/24".to_owned()));
        }
    }

    // The containers go before the tables that hold them. The watch holds those tables while there are
    // containers, and goes right before them, as it would put them back. It is the same where the switch
    // went on in part or never did, and the key is kept for the next time.
    #[test]
    fn the_switch_goes_off_in_order_whatever_was_on() {
        let off = ["no containers", "no proxy", "no units", "no tables", "no bridge", "doors ", "write off", "restart"];
        let mut site = Noting::new();
        let mut config = panel("");
        on(&mut site, &mut config).unwrap();
        site.taken();
        for _ in 0..2 {
            disable_on(&mut site, &mut config, &mut |_| {}).unwrap();
            assert_eq!(site.taken(), off);
            assert!(config.get(ADDONS_V3).is_none() && config.get(ADDON_MASTER_KEY).is_some());
        }
        // While something may run it stays held and watched, also where only some of the units went.
        for (fails, steps) in [
            ("no containers", &["no containers"][..]),
            ("no proxy", &["no containers", "no proxy"]),
            ("no units", &["no containers", "no proxy", "no units", "units"]),
        ] {
            site.fails = Some(fails);
            config.set(ADDONS_V3, "on").unwrap();
            assert!(disable_on(&mut site, &mut config, &mut |_| {}).is_err());
            assert_eq!(site.taken(), steps);
            assert_eq!(config.get(ADDONS_V3), Some("on"), "{fails}");
        }
        // A table or a bridge that does not go is told, and the switch is off.
        for fails in ["no tables", "no bridge"] {
            site.fails = Some(fails);
            assert!(disable_on(&mut site, &mut config, &mut |_| {}).is_err());
            assert_eq!(site.taken(), off);
        }
    }

    // An update goes back for addons v3 only where something needs them, or where what holds them was on and does
    // not come up. Else it goes on: without them where they were off, and with what was there where they were on.
    #[test]
    fn an_update_goes_back_for_addons_v3_only_where_something_is_lost() {
        let failed = || Some(Some("it failed".to_owned()));
        for (fails, was_on, needed, off, on_after) in [
            (None, false, true, Some(None), true),
            (Some("check"), false, false, failed(), false),
            (Some("check 172"), false, false, failed(), false),
            (Some("bridge"), false, false, failed(), false),
            (Some("units"), false, false, Some(Some("the units of addons v3: it failed".to_owned())), false),
            (Some("check"), true, false, failed(), true),
            (Some("check 172"), true, false, failed(), true),
            (Some("check"), false, true, None, false),
            (Some("bridge"), false, true, None, true),
            (Some("check"), true, true, None, true),
            (Some("bridge"), true, false, None, true),
        ] {
            let mut site = Noting { fails, ..Noting::new() };
            let mut config = panel(if was_on { "MIKAN_ADDONS_V3=on\n" } else { "" });
            let kept = keep_on_by(&mut site, &mut config, None, needed, &mut |_| {});
            let what = format!("{fails:?}, was on: {was_on}, needed: {needed}");
            assert_eq!((kept.ok(), enabled(&config)), (off.clone(), on_after), "{what}");
            // What was made of them goes again where they are off after all.
            assert_eq!(site.steps.contains(&"no bridge".to_owned()), off.is_some() && !on_after && site.steps.len() > 3, "{what}");
        }
    }

    // The panel stands while an update prepares the server, and only the proxy holds the disk its journal is on:
    // it is made anew after the panel (docker::up).
    #[test]
    fn an_update_leaves_the_services_to_its_start() {
        let (mut site, mut config) = (Noting::new(), panel("MIKAN_ADDONS_V3=on\n"));
        assert_eq!(keep_on_by(&mut site, &mut config, None, true, &mut |_| {}).unwrap(), None);
        assert_eq!(site.taken(), ON[..8].iter().filter(|step| !step.starts_with("restart")).copied().collect::<Vec<_>>());
    }

    // An update that goes back takes away whatever was made, and the settings are not its to write.
    #[test]
    fn what_was_made_goes_again_and_the_settings_stay() {
        let mut site = Noting::new();
        clear(&mut site, true, &mut |_| {}).unwrap().settle().unwrap();
        assert_eq!(site.taken(), ["no containers", "no proxy", "no units", "no tables", "no bridge", "doors "]);
        site.fails = Some("no tables");
        assert!(clear(&mut site, true, &mut |_| {}).unwrap().settle().is_err());
        assert!(site.steps.contains(&"no bridge".to_owned()) && site.written.is_none());
    }

    #[test]
    fn ufw_that_is_not_mikans_is_left_alone() {
        let (mut site, mut config) = (Noting::new(), panel("MIKAN_UFW=0\n"));
        on(&mut site, &mut config).unwrap();
        disable_on(&mut site, &mut config, &mut |_| {}).unwrap();
        assert!(!site.steps.iter().any(|step| step.starts_with("doors")), "{:?}", site.steps);
    }

    #[test]
    fn nothing_that_is_stopped_is_started() {
        let of = |states: &[(&str, &str)], proxy| {
            let service = |(name, state): &(&str, &str)| Service { name: (*name).into(), state: (*state).into(), ..Service::default() };
            to_restart(&states.iter().map(service).collect::<Vec<_>>(), proxy)
        };
        let running = [("node", "running"), ("panel", "running"), ("postgres", "running")];
        assert_eq!(of(&running, true), ["panel", "egress"]);
        assert_eq!(of(&running, false), ["panel"]);
        assert_eq!(of(&[("panel", "exited"), ("egress", "running")], true), ["egress"], "a stand without a panel");
        for stopped in [&[][..], &[("node", "running"), ("panel", "exited"), ("egress", "exited")]] {
            assert!(of(stopped, true).is_empty(), "{stopped:?}");
        }
    }
}
