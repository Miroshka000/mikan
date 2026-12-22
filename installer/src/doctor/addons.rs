//! The checks of addons v3 (§10): whether what keeps an addon from the server, from the others
//! and from the network is in place, and whether it reaches the two things it is meant to, the
//! panel and the egress proxy. A server that has not switched addons v3 on has none of these
//! items. ufw's doors for them are with the rest of ufw (firewall.rs).

use std::collections::BTreeMap;
use std::net::SocketAddrV4;
use std::path::Path;
use std::process::Command;
use std::time::SystemTime;

use super::ruleset::Ruleset;
use super::{Item, capture};
use crate::addon::r#gen::{HEALTH_STALE_MINS, Health, StateInstall};
use crate::addon::v3::bridge::{self, Attached, Found};
use crate::addon::v3::engine::container_name;
use crate::addon::v3::nft::TABLES;
use crate::addon::v3::{self, Net, health, state, support};
use crate::docker::{ASK_LIMIT, Service};
use crate::host::addon_units::ENABLED;
use crate::ops::Install;
use crate::{DIR, clock, system};

/// What a command printed, or why it did not.
type Answer = Result<String, String>;

/// The egress proxy: its service in the panel's compose project, and its program.
const EGRESS_SERVICE: &str = "egress";
const EGRESS_PROGRAM: &str = "mikan-egress";

/// Puts what is made for addons v3 back in place, and what is made of the settings with it.
const SWITCH_ON: &str = "mikan addon v3 on";
/// Makes the bridge anew: the containers go first.
const ANEW: &str = "mikan addon v3 off; mikan addon v3 on";

/// The most of a list that an item names.
const NAMED_MAX: usize = 3;

/// The bridge of addons v3 on a server that has them on; an error when the settings do not say
/// where it is.
pub(super) fn net(install: &Install) -> Option<anyhow::Result<Net>> {
    v3::enabled(&install.config).then(|| Net::from_config(&install.config))
}

/// engine: whether Docker answers. services are the panel's containers, None when they are not
/// known. The report says either already, so what needs them is left out.
pub(super) fn addons(install: &Install, engine: bool, services: Option<&[Service]>) -> Vec<Item> {
    let net = match net(install) {
        None => return Vec::new(),
        Some(Err(e)) => return vec![Item::error("Addons v3", format!("{e:#}"), SWITCH_ON)],
        Some(Ok(net)) => net,
    };
    let mut items = Vec::new();
    if engine {
        items.extend(docker_items(&net));
    }
    items.push(users_item(support::users(&net).map_err(|e| format!("{e:#}"))));
    items.extend(nft_items(&net, ask(&["nft", "-s", "-t", "list", "ruleset"])));
    let sockets = ask(&["ss", "-Hltnp"]);
    items.push(listener_item(&net, &sockets));
    if let Some(services) = services {
        items.extend(egress_item(&net, services, &sockets, |id| ask(&["docker", "inspect", "--format", "{{.Config.User}}", id])));
    }
    let mut is_active = Command::new("systemctl");
    is_active.arg("is-active").args(ENABLED);
    items.push(units_item(&capture(is_active, ASK_LIMIT).unwrap_or_default()));
    let now = u64::try_from(clock::unix(SystemTime::now())).unwrap_or_default() * 1000;
    items.push(health_item(health::last(Path::new(DIR)).map_err(|e| format!("{e:#}")), now));
    items
}

fn ask(command: &[&str]) -> Answer {
    system::ask(command, ASK_LIMIT).map_err(|e| format!("{e:#}"))
}

fn docker_items(net: &Net) -> Vec<Item> {
    let mut items = match bridge::look() {
        Ok(found) => {
            let mut items = bridge_items(net, &found);
            items.extend(match state::load(Path::new(DIR), net) {
                Ok(host) => strangers_item(net, &found, &host.v3.installs),
                Err(e) => Some(Item::error("Addons state", format!("cannot be read: {e:#}"), "look at the files below /opt/mikan/addons")),
            });
            items
        }
        Err(e) => vec![Item::error("Addons bridge", format!("cannot tell how it is: {e:#}"), "docker network ls")],
    };
    items.push(seccomp_item(ask(&["docker", "info", "--format", "{{json .SecurityOptions}}"])));
    items
}

fn seccomp_item(options: Answer) -> Item {
    const LABEL: &str = "Addons seccomp";
    match options.and_then(|text| support::seccomp(&text).map_err(|e| format!("{e:#}"))) {
        Ok(true) => Item::ok(LABEL, "Docker confines the containers with it"),
        Ok(false) => Item::error(
            LABEL,
            "Docker runs containers without it: nothing limits what an addon asks of the kernel",
            "take seccomp-profile out of /etc/docker/daemon.json and restart docker; on a kernel without seccomp addons cannot run",
        ),
        Err(e) => Item::warn(LABEL, format!("cannot tell whether Docker uses it: {e}"), "docker info"),
    }
}

fn users_item(users: Result<(), String>) -> Item {
    const LABEL: &str = "Addons users";
    match users {
        Ok(()) => Item::ok(LABEL, "this server has the users of the containers"),
        Err(e) => Item::error(
            LABEL,
            format!("{e}: no addon can run in a container"),
            "on the host, let the container have 65536 ids: lxc.idmap = u 0 100000 65536 and lxc.idmap = g 0 100000 65536",
        ),
    }
}

/// Whether the bridge is the one mikan makes, and alone with its addresses.
fn bridge_items(net: &Net, found: &Found) -> Vec<Item> {
    const LABEL: &str = "Addons bridge";
    let name = net.iface;
    let Some(bridge) = &found.bridge else {
        return vec![Item::error(LABEL, format!("there is no network {name}: no addon can run"), "mikan addon net up")];
    };
    let faults = bridge.faults(net);
    let mut items = vec![if faults.is_empty() {
        Item::ok(LABEL, format!("{name}, {}: no way out and no traffic between addons", net.subnet))
    } else {
        Item::error(LABEL, format!("the network {name} is not the one mikan makes: {}", faults.join("; ")), ANEW)
    }];
    items.extend(found.in_the_way(net.subnet).map(|other| {
        let detail = format!("{} is also in {other}: the packets of one of them get lost", net.subnet);
        Item::warn(LABEL, detail, format!("take that away, or give the bridge another subnet: {ANEW}"))
    }));
    items
}

/// The containers on the bridge that are no addon's: they take addresses mikan gives to addons.
fn strangers_item(net: &Net, found: &Found, installs: &BTreeMap<String, StateInstall>) -> Option<Item> {
    // Its name alone, or the address of an addon that is stopped, makes no container an addon.
    let is_addon = |c: &Attached| {
        installs.iter().any(|(iid, entry)| c.name == container_name(iid) && !entry.addr.is_empty() && c.addr() == entry.addr)
    };
    let strangers: Vec<&Attached> = found.bridge.iter().flat_map(bridge::Network::containers).filter(|c| !is_addon(c)).collect();
    if strangers.is_empty() {
        return None;
    }
    let who: Vec<String> = strangers.iter().map(|c| format!("{} ({})", c.name, c.addr())).collect();
    let fix: Vec<String> =
        strangers.iter().take(NAMED_MAX).map(|c| format!("docker network disconnect {} {}", net.iface, c.name)).collect();
    Some(Item::warn("Addons bridge", format!("containers that are no addons are on it: {}", named(&who)), fix.join("; ")))
}

fn nft_items(net: &Net, ruleset: Answer) -> Vec<Item> {
    const LABEL: &str = "Addons nftables";
    let text = match ruleset {
        Ok(text) => text,
        Err(e) => {
            let detail = format!("cannot tell whether the tables are in place: {e}");
            return vec![Item::error(LABEL, detail, "apt install nftables; mikan addon net up --tables")];
        }
    };
    let ruleset = Ruleset::parse(&text);
    let missing = ruleset.missing();
    let mut items = vec![if missing.is_empty() {
        Item::ok(LABEL, format!("all {} tables are in place", TABLES.len()))
    } else {
        let detail = format!("not in place: {}; what they forbid is open", missing.join(", "));
        Item::error(LABEL, detail, "mikan addon net up --tables; journalctl -u mikan-addons-watch -n 20")
    }];
    let foreign = ruleset.foreign(net);
    if !foreign.is_empty() {
        let detail = format!("rules of other programs are for the addons' bridge: {}", named(&foreign));
        items.push(Item::warn(
            LABEL,
            detail,
            "find what makes them (a VPN, a firewall script) and leave the bridge out of it: nft list ruleset",
        ));
    }
    items
}

fn listener_item(net: &Net, sockets: &Answer) -> Item {
    const LABEL: &str = "Addons listener";
    let at = SocketAddrV4::new(net.gateway, net.listen_port);
    match listens(sockets, at, "mikan") {
        Ok(()) => Item::ok(LABEL, format!("the panel answers addons at {at}")),
        Err(why) => Item::error(LABEL, format!("{why}: addons cannot call the panel"), "mikan logs panel; mikan restart"),
    }
}

/// The egress proxy: who it is, and that it listens. None for a container that does not run, which
/// has an item of its own in the report. user tells the user of a container by its id.
fn egress_item(net: &Net, services: &[Service], sockets: &Answer, user: impl Fn(&str) -> Answer) -> Option<Item> {
    const LABEL: &str = "Addons egress";
    let Some(service) = services.iter().find(|service| service.name == EGRESS_SERVICE) else {
        return Some(Item::error(LABEL, "there is no egress proxy: addons reach nothing outside", SWITCH_ON));
    };
    if service.state != "running" {
        return None;
    }
    let own = net.egress_uid.to_string();
    Some(match user(&service.id) {
        Err(e) => Item::warn(LABEL, format!("cannot tell whom it runs as: {e}"), "docker inspect mikan-egress-1"),
        // The kernel's rules for the proxy (inet mikan_egress) go by its user.
        Ok(user) if user.trim().split(':').next() != Some(own.as_str()) => {
            let detail = format!("runs as the user {:?} and not {own}: the kernel's rules for it do not hold it", user.trim());
            Item::error(LABEL, detail, SWITCH_ON)
        }
        Ok(_) => {
            let at = SocketAddrV4::new(net.gateway, net.egress_port);
            match listens(sockets, at, EGRESS_PROGRAM) {
                Ok(()) => Item::ok(LABEL, format!("runs as the user {own} and answers addons at {at}")),
                Err(why) => Item::error(LABEL, format!("{why}: addons reach nothing outside"), "mikan logs egress; mikan restart"),
            }
        }
    })
}

/// Whether program is what listens at an address of the gateway, by the text of `ss -Hltnp`; the
/// error says what is so instead. No connection is tried: the tables let in none but the bridge's.
fn listens(sockets: &Answer, at: SocketAddrV4, program: &str) -> Result<(), String> {
    let text = sockets.as_ref().map_err(|e| format!("cannot tell what listens at {at}: {e}"))?;
    let at = at.to_string();
    let Some(socket) = text.lines().find(|line| line.split_whitespace().nth(3) == Some(at.as_str())) else {
        return Err(format!("nothing listens at {at}"));
    };
    match system::process_name(socket) {
        Some(other) if other != program => Err(format!("{other} listens at {at}")),
        _ => Ok(()),
    }
}

/// states is what `systemctl is-active` prints of ENABLED, a line for each.
fn units_item(states: &str) -> Item {
    const LABEL: &str = "Addons units";
    let states: Vec<&str> = states.lines().map(str::trim).collect();
    if states.len() != ENABLED.len() {
        return Item::warn(LABEL, "cannot tell whether they are active", format!("systemctl status {}", ENABLED.join(" ")));
    }
    let up = |state: &str| matches!(state, "active" | "activating" | "reloading");
    let down: Vec<&str> = ENABLED.into_iter().zip(states).filter(|(_, state)| !up(state)).map(|(unit, _)| unit).collect();
    if down.is_empty() {
        return Item::ok(LABEL, "the watch over the tables, the emergency stop and the health check are active");
    }
    Item::error(LABEL, format!("not active: {}", down.join(", ")), format!("systemctl enable --now {}", down.join(" ")))
}

/// What the host's own check of every minute found; now is in unix milliseconds.
fn health_item(health: Result<Option<Health>, String>, now: u64) -> Item {
    const LABEL: &str = "Addons health";
    const MINUTE: u64 = 60_000;
    let late = |detail: String| Item::warn(LABEL, detail, "journalctl -u mikan-addon-health -n 20");
    let health = match health {
        Err(e) => return late(format!("the last check cannot be read: {e}")),
        Ok(None) => return late("no check has run yet: one runs every minute".to_owned()),
        Ok(Some(health)) => health,
    };
    let age = now.saturating_sub(health.at);
    if age > HEALTH_STALE_MINS * MINUTE {
        return late(format!("the last check was {} min ago: one runs every minute", age / MINUTE));
    }
    if !health.net.ok {
        let detail = format!("the last check found the addons' network broken: {}", health.net.error);
        return Item::error(LABEL, detail, "mikan addon net up; journalctl -u mikan-addons-watch -n 20");
    }
    Item::ok(LABEL, format!("the addons' network was sound {} min ago", age / MINUTE))
}

/// The first of a list, and how many more there are.
fn named(list: &[String]) -> String {
    let first = list[..list.len().min(NAMED_MAX)].join("; ");
    match list.len().saturating_sub(NAMED_MAX) {
        0 => first,
        more => format!("{first}; and {more} more"),
    }
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};

    use super::super::fixture::RULESET;
    use super::*;
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::bridge::fixture::{INSPECTED, OTHERS, ROUTES};
    use crate::addon::v3::fixture::{container, net as net_of};
    use crate::config::Config;
    use crate::redact;
    use crate::system::Level;

    const SOCKETS: &str = r#"LISTEN 0      4096      172.30.0.1:41990      0.0.0.0:*    users:(("mikan",pid=901,fd=11))
LISTEN 0      4096       127.0.0.1:41990      0.0.0.0:*    users:(("mikan",pid=901,fd=12))
LISTEN 0      4096      172.30.0.1:41991      0.0.0.0:*    users:(("mikan-egress",pid=950,fd=3))
LISTEN 0      4096               *:21355            *:*    users:(("mikan",pid=901,fd=7))
"#;

    /// When the host's last check was, in unix milliseconds.
    const AT: u64 = 1_797_930_960_123;

    fn net() -> Net {
        net_of("172.30.0.0/24")
    }

    fn found(bridge: &str) -> Found {
        Found::read(&format!("{bridge}\n{OTHERS}"), ROUTES).unwrap()
    }

    /// The bridge of a sound server with these containers on it, by name and address.
    fn with_containers(containers: &[(&str, &str)]) -> Found {
        let mut network: Value = serde_json::from_str(INSPECTED).unwrap();
        let attached =
            |(at, (name, addr)): (usize, &(&str, &str))| (format!("id{at}"), json!({"Name": name, "IPv4Address": format!("{addr}/24")}));
        network["Containers"] = containers.iter().enumerate().map(attached).collect::<serde_json::Map<_, _>>().into();
        found(&network.to_string())
    }

    /// The installations of the state: an addon at each address.
    fn installs(addons: &[(&str, &str)]) -> BTreeMap<String, StateInstall> {
        addons.iter().map(|(iid, addr)| ((*iid).to_owned(), container(Place { addr: addr.parse().unwrap(), uid: 60902 }, 1))).collect()
    }

    fn services(state: &str) -> Vec<Service> {
        let service = |name: &str| Service { name: name.into(), id: format!("{name}-id"), state: state.into(), ..Default::default() };
        vec![service("panel"), service(EGRESS_SERVICE)]
    }

    fn egress(services: &[Service], sockets: &str, user: &str) -> Option<Item> {
        egress_item(&net(), services, &Ok(sockets.to_owned()), |id| {
            assert_eq!(id, "egress-id");
            Ok(format!("{user}\n"))
        })
    }

    fn health(at: u64, ok: bool, error: &str) -> Health {
        serde_json::from_value(json!({"format": 1, "at": at, "net": {"ok": ok, "error": error}, "installs": {}})).unwrap()
    }

    /// Every item of a server where all is well.
    fn sound() -> Vec<Item> {
        let sockets = Ok(SOCKETS.to_owned());
        let mut items = bridge_items(&net(), &found(INSPECTED));
        items.extend(strangers_item(&net(), &found(INSPECTED), &installs(&[("crm", "172.30.0.2")])));
        items.push(seccomp_item(Ok(r#"["name=apparmor","name=seccomp,profile=builtin"]"#.into())));
        items.push(users_item(Ok(())));
        items.extend(nft_items(&net(), Ok(RULESET.to_owned())));
        items.push(listener_item(&net(), &sockets));
        items.extend(egress(&services("running"), SOCKETS, "65533:65533"));
        items.push(units_item("active\nactive\nactive\nactive\nactive\n"));
        items.push(health_item(Ok(Some(health(AT, true, ""))), AT + 1000));
        items
    }

    #[test]
    fn a_sound_server_has_a_line_for_each_check() {
        let items = sound();
        let labels: Vec<&str> = items.iter().map(|i| i.label.as_str()).collect();
        let want = [
            "Addons bridge",
            "Addons seccomp",
            "Addons users",
            "Addons nftables",
            "Addons listener",
            "Addons egress",
            "Addons units",
            "Addons health",
        ];
        assert_eq!(labels, want);
        for item in &items {
            assert_eq!((item.level, &item.fix), (Level::Ok, &None), "{item:?}");
            assert!(item.label.len() <= 16, "the details stand in one column: {}", item.label);
        }
        assert_eq!(items[0].detail, "mikan-addons-v3, 172.30.0.0/24: no way out and no traffic between addons");
        assert_eq!(items[5].detail, "runs as the user 65533 and answers addons at 172.30.0.1:41991");
    }

    // No server has these items before addons v3 are switched on, whatever else its settings hold.
    #[test]
    fn a_server_without_addons_v3_has_none_of_the_items() {
        let install = |settings: &str, node: bool| Install { config: Config::from_env_text("/nonexistent", settings).unwrap(), node };
        let ports = "MIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41991\n";
        for (settings, node) in
            [("", false), (ports, false), ("MIKAN_ADDONS_V3=off\n", false), ("MIKAN_MODE=node\nMIKAN_ADDONS_V3=on\n", true)]
        {
            assert_eq!(addons(&install(settings, node), true, Some(&[])), Vec::new(), "{settings:?}");
        }
        // switched on, and the settings do not say where the bridge is: that alone is said
        let items = addons(&install("MIKAN_ADDONS_V3=on\n", false), false, None);
        assert_eq!(items.len(), 1);
        assert_eq!((items[0].level, items[0].fix.as_deref()), (Level::Error, Some(SWITCH_ON)));
        assert!(items[0].detail.contains("MIKAN_ADDONS_PORT is not set"), "{}", items[0].detail);
    }

    #[test]
    fn the_bridge_has_to_be_there_and_mikans() {
        let none = bridge_items(&net(), &Found::read(OTHERS, ROUTES).unwrap());
        assert_eq!((none.len(), none[0].level, none[0].fix.as_deref()), (1, Level::Error, Some("mikan addon net up")));
        assert!(none[0].detail.contains("there is no network mikan-addons-v3"), "{}", none[0].detail);
        let other =
            INSPECTED.replace(r#"enable_icc":"false""#, r#"enable_icc":"true""#).replace(r#""EnableIPv6":false"#, r#""EnableIPv6":true"#);
        let other = bridge_items(&net(), &found(&other));
        assert_eq!((other.len(), other[0].level, other[0].fix.as_deref()), (1, Level::Error, Some(ANEW)));
        assert_eq!(
            other[0].detail,
            "the network mikan-addons-v3 is not the one mikan makes: it has IPv6; com.docker.network.bridge.enable_icc is true, not false"
        );
    }

    #[test]
    fn something_else_with_the_bridges_addresses_is_told() {
        let vpn = Found::read(INSPECTED, "172.16.0.0/12 dev tun0 table 220 proto static").unwrap();
        let items = bridge_items(&net(), &vpn);
        assert_eq!((items.len(), items[0].level, items[1].level), (2, Level::Ok, Level::Warn), "the bridge itself is sound");
        assert!(items[1].detail.starts_with("172.30.0.0/24 is also in the route 172.16.0.0/12 dev tun0"), "{}", items[1].detail);
    }

    #[test]
    fn a_container_on_the_bridge_is_an_addon_by_its_name_and_its_address() {
        let addons = installs(&[("crm", "172.30.0.2"), ("telegram", "172.30.0.3")]);
        let strangers = |containers: &[(&str, &str)]| strangers_item(&net(), &with_containers(containers), &addons);
        assert_eq!(strangers(&[]), None);
        assert_eq!(strangers(&[("mikan-addon-crm", "172.30.0.2"), ("mikan-addon-telegram", "172.30.0.3")]), None);
        let one = strangers(&[("mikan-addon-crm", "172.30.0.2"), ("shop-db", "172.30.0.9")]).unwrap();
        assert_eq!((one.level, one.detail.as_str()), (Level::Warn, "containers that are no addons are on it: shop-db (172.30.0.9)"));
        assert_eq!(one.fix.as_deref(), Some("docker network disconnect mikan-addons-v3 shop-db"));
        for (name, addr) in [
            // at the address of an addon, and with the name of one: neither is enough
            ("shop-db", "172.30.0.2"),
            ("mikan-addon-crm", "172.30.0.3"),
            ("mikan-addon-gone", "172.30.0.4"),
        ] {
            let one = strangers(&[(name, addr)]).unwrap_or_else(|| panic!("{name} at {addr}"));
            assert!(one.detail.ends_with(&format!("{name} ({addr})")), "{}", one.detail);
        }
        let many =
            strangers(&[("a", "172.30.0.5"), ("b", "172.30.0.6"), ("c", "172.30.0.7"), ("d", "172.30.0.8"), ("e", "172.30.0.9")]).unwrap();
        assert!(many.detail.ends_with("a (172.30.0.5); b (172.30.0.6); c (172.30.0.7); and 2 more"), "{}", many.detail);
    }

    #[test]
    fn the_tables_have_to_be_in_place() {
        let lost = nft_items(
            &net(),
            Ok(RULESET.replace("table bridge mikan_addons {", "table bridge other {").replace("inet mikan_egress", "inet x")),
        );
        assert_eq!((lost.len(), lost[0].level), (1, Level::Error));
        assert_eq!(lost[0].detail, "not in place: bridge mikan_addons, inet mikan_egress; what they forbid is open");
        assert!(lost[0].fix.as_deref().unwrap().starts_with("mikan addon net up --tables"));
        let none = nft_items(&net(), Err("run nft -s -t list ruleset: No such file or directory (os error 2)".into()));
        assert_eq!((none.len(), none[0].level), (1, Level::Error));
        assert!(none[0].detail.contains("No such file") && none[0].fix.as_deref().unwrap().contains("apt install nftables"), "{none:?}");
    }

    #[test]
    fn rules_of_others_for_the_bridge_are_told() {
        let rule = r#"iifname "mikan-addons-v3" oifname "eth0" counter accept"#;
        let text = RULESET.replace("\tchain ufw-user-forward {\n", &format!("\tchain ufw-user-forward {{\n\t\t{rule}\n"));
        let items = nft_items(&net(), Ok(text));
        assert_eq!((items.len(), items[0].level, items[1].level), (2, Level::Ok, Level::Warn));
        assert_eq!(items[1].detail, format!("rules of other programs are for the addons' bridge: ip filter ufw-user-forward: {rule}"));
    }

    #[test]
    fn the_panel_listens_on_the_gateway_itself() {
        let item = |sockets: &str| listener_item(&net(), &Ok(sockets.to_owned()));
        assert_eq!(item(SOCKETS).detail, "the panel answers addons at 172.30.0.1:41990");
        // an ss that cannot name the process
        assert_eq!(item("LISTEN 0 4096 172.30.0.1:41990 0.0.0.0:*\n").level, Level::Ok);
        for (sockets, why) in [
            ("", "nothing listens at 172.30.0.1:41990"),
            // on loopback alone, on another port, on a name that goes on
            (r#"LISTEN 0 4096 127.0.0.1:41990 0.0.0.0:* users:(("mikan",pid=1,fd=1))"#, "nothing listens at 172.30.0.1:41990"),
            (r#"LISTEN 0 4096 172.30.0.1:4199 0.0.0.0:* users:(("mikan",pid=1,fd=1))"#, "nothing listens at 172.30.0.1:41990"),
            (r#"LISTEN 0 4096 172.30.0.1:41990 0.0.0.0:* users:(("nginx",pid=1,fd=1))"#, "nginx listens at 172.30.0.1:41990"),
        ] {
            let item = item(sockets);
            assert_eq!((item.level, item.detail), (Level::Error, format!("{why}: addons cannot call the panel")), "{sockets}");
        }
        assert!(listener_item(&net(), &Err("run ss: No such file".into())).detail.contains("cannot tell what listens at 172.30.0.1:41990"));
    }

    // The kernel's rules for the proxy are by its user: another one is a proxy that nothing holds.
    #[test]
    fn the_egress_proxy_is_its_own_user_and_listens() {
        assert_eq!(egress(&services("running"), SOCKETS, "65533").unwrap().level, Level::Ok);
        for user in ["", "0", "65532:65532", "655330:65533", "mikan"] {
            let item = egress(&services("running"), SOCKETS, user).unwrap();
            assert_eq!((item.level, item.fix.as_deref()), (Level::Error, Some(SWITCH_ON)), "{user:?}");
            assert!(item.detail.contains(&format!("runs as the user {user:?} and not 65533")), "{}", item.detail);
        }
        let deaf = egress(&services("running"), "", "65533:65533").unwrap();
        assert_eq!((deaf.level, deaf.detail.as_str()), (Level::Error, "nothing listens at 172.30.0.1:41991: addons reach nothing outside"));
        // a stopped one is said by the item of its container; one that is not there by nobody else
        assert_eq!(egress(&services("exited"), "", ""), None);
        let gone = egress(&services("running")[..1], SOCKETS, "").unwrap();
        assert_eq!((gone.level, gone.fix.as_deref()), (Level::Error, Some(SWITCH_ON)));
        let unknown = egress_item(&net(), &services("running"), &Ok(SOCKETS.into()), |_| Err("no such object".into())).unwrap();
        assert_eq!(unknown.level, Level::Warn);
    }

    #[test]
    fn every_unit_has_to_be_active() {
        let item = units_item("active\nactive\ninactive\nactive\nfailed\n");
        assert_eq!((item.level, item.detail.as_str()), (Level::Error, "not active: mikan-addon-stop.path, mikan-addon-health.timer"));
        assert_eq!(item.fix.as_deref(), Some("systemctl enable --now mikan-addon-stop.path mikan-addon-health.timer"));
        assert_eq!(units_item("activating\nactive\nactive\nactive\nactive\n").level, Level::Ok, "it is bringing the addons up");
        assert_eq!(units_item("unknown\nunknown\nunknown\nunknown\nunknown\n").level, Level::Error);
        for none in ["", "System has not been booted with systemd as init system (PID 1). Can't operate.\n"] {
            assert_eq!(units_item(none).level, Level::Warn, "{none:?}");
        }
    }

    #[test]
    fn the_hosts_own_check_is_fresh_and_found_nothing() {
        let item = |found: Result<Option<Health>, String>, ago: u64| health_item(found, AT + ago);
        let minute = 60_000;
        assert_eq!(item(Ok(Some(health(AT, true, ""))), 2 * minute).detail, "the addons' network was sound 2 min ago");
        assert_eq!(item(Ok(Some(health(AT, true, ""))), 3 * minute).level, Level::Ok, "three minutes are not too many");
        assert_eq!(health_item(Ok(Some(health(AT, true, ""))), AT - minute).level, Level::Ok, "the clock went back");
        let late = item(Ok(Some(health(AT, true, ""))), 12 * minute + 1);
        assert_eq!((late.level, late.detail.as_str()), (Level::Warn, "the last check was 12 min ago: one runs every minute"));
        // what an old check found says nothing of now
        assert_eq!(item(Ok(Some(health(AT, false, "no table"))), 4 * minute).level, Level::Warn);
        let broken = item(Ok(Some(health(AT, false, "no table inet mikan_addons_stop, put back"))), minute);
        assert_eq!(broken.level, Level::Error);
        assert!(broken.detail.ends_with("network broken: no table inet mikan_addons_stop, put back"), "{}", broken.detail);
        assert_eq!(item(Ok(None), 0).level, Level::Warn);
        assert!(item(Err("health.json is a link".into()), 0).detail.contains("is a link"));
    }

    #[test]
    fn seccomp_has_to_be_on() {
        let off = seccomp_item(Ok(r#"["name=apparmor","name=seccomp,profile=unconfined"]"#.into()));
        assert_eq!(off.level, Level::Error);
        assert!(off.fix.as_deref().unwrap().contains("daemon.json"));
        assert_eq!(seccomp_item(Err("no answer".into())).level, Level::Warn);
        assert_eq!(seccomp_item(Ok(String::new())).level, Level::Warn);
    }

    // The panel shows the same report, with what looks like a secret cut out: nothing here does.
    #[test]
    fn the_items_reach_the_panel_whole() {
        let mut items = sound();
        items.extend(bridge_items(&net(), &found(&INSPECTED.replace("\"false\"", "\"true\""))));
        items.extend(strangers_item(&net(), &with_containers(&[("shop-db", "172.30.0.9")]), &BTreeMap::new()));
        items.extend(nft_items(&net(), Ok(String::new())));
        items.push(units_item("inactive\ninactive\ninactive\ninactive\ninactive\n"));
        items.push(listener_item(&net(), &Ok(String::new())));
        items.extend(egress(&services("running"), SOCKETS, "0"));
        items.push(health_item(Ok(Some(health(AT, false, "no table inet mikan_addons_stop, put back"))), AT));
        for item in items {
            for text in [Some(item.detail), item.fix].into_iter().flatten() {
                assert_eq!(redact::text(&text), text);
                assert!(text.len() <= 1000, "the panel cuts it: {text}");
            }
        }
    }
}
