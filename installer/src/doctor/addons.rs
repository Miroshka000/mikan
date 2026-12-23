//! The checks of addons v3 (§10): whether what keeps an addon from the server, from the others
//! and from the network is in place, and whether it reaches the two things it is meant to, the
//! panel and the egress proxy. A server that has not switched addons v3 on has none of these
//! items. ufw's doors for them are with the rest of ufw (firewall.rs).

use std::collections::BTreeMap;
use std::fs;
use std::net::SocketAddrV4;
use std::path::Path;
use std::process::Command;
use std::time::{Duration, SystemTime};

use super::ruleset::{Refusal, Ruleset};
use super::{Item, capture};
use crate::addon::Door;
use crate::addon::r#gen::{HEALTH_STALE_MINS, Health, StateInstall};
use crate::addon::v3::bridge::{self, Attached, Found};
use crate::addon::v3::engine::container_name;
use crate::addon::v3::nft::TABLES;
use crate::addon::v3::{self, Net, health, state, support};
use crate::docker::{self, ASK_LIMIT, Service};
use crate::host::addon_units::{self, ENABLED};
use crate::ops::Install;
use crate::{DIR, clock, system};

/// What a command printed, or why it did not.
type Answer = Result<String, String>;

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
    let mut show = Command::new("systemctl");
    show.args(["show", "--property", UNIT_PROPERTIES]).args(shown_units());
    items.push(units_item(&capture(show, ASK_LIMIT).unwrap_or_default(), uptime()));
    let now = u64::try_from(clock::unix(SystemTime::now())).unwrap_or_default() * 1000;
    items.push(health_item(health::last(Path::new(DIR)).map_err(|e| format!("{e:#}")), now));
    items
}

fn ask(command: &[&str]) -> Answer {
    system::ask(command, ASK_LIMIT).map_err(|e| format!("{e:#}"))
}

/// How long this server runs, by the clock systemd dates its units with; none when it is not told.
fn uptime() -> Duration {
    let text = fs::read_to_string("/proc/uptime").unwrap_or_default();
    let secs = text.split_whitespace().next().and_then(|secs| secs.parse().ok());
    secs.and_then(|secs| Duration::try_from_secs_f64(secs).ok()).unwrap_or_default()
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
    items.extend(ruleset.refusals(net).iter().map(|refusal| refusal_item(net, refusal)));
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

/// Fails, with the command that lets them in, where rules of this server's own keep addons from the
/// panel and the proxy: asked before addons v3 are switched on, when the bridge is not there yet. ufw:
/// its doors are opened with them, so what it refuses now is no obstacle.
pub fn shut_out(net: &Net, ufw: bool) -> anyhow::Result<()> {
    let text = system::ask(&["nft", "-s", "-t", "list", "ruleset"], ASK_LIMIT)?;
    shut_out_by(&Ruleset::parse(&text), net, ufw)
}

fn shut_out_by(ruleset: &Ruleset, net: &Net, ufw: bool) -> anyhow::Result<()> {
    let refusals = ruleset.refusals(net);
    let Some(refusal) = refusals.iter().find(|refusal| refusal.sure && !(ufw && refusal.by_ufw)) else { return Ok(()) };
    anyhow::bail!("rules of this server would keep addons from the panel: {}; let them in first: {}", refusal.by, way_in(net, refusal))
}

/// Rules of the server's own that shut the bridge out of the two ports of its gateway.
fn refusal_item(net: &Net, refusal: &Refusal) -> Item {
    const LABEL: &str = "Addons firewall";
    let at: Vec<String> = refusal.ports.iter().map(|port| format!("{}:{port}", net.gateway)).collect();
    let (at, by) = (at.join(" and "), &refusal.by);
    if refusal.sure {
        return Item::error(LABEL, format!("rules of this server keep addons from {at}, and none works: {by}"), way_in(net, refusal));
    }
    Item::warn(LABEL, format!("rules of this server may keep addons from {at}: {by}"), way_in(net, refusal))
}

/// What an admin types to let the bridge in past a refusal, with what keeps the rules there.
fn way_in(net: &Net, refusal: &Refusal) -> String {
    let Net { iface, gateway, .. } = net;
    let Refusal { table, chain, ports, .. } = refusal;
    let ports: Vec<String> = ports.iter().map(u16::to_string).collect();
    if refusal.by_ufw {
        let doors = net.doors().into_iter().filter(|door| refusal.ports.contains(&door.port));
        return doors.map(Door::raise_command).collect::<Vec<_>>().join("; ");
    }
    if table == "inet firewalld" {
        let zone = "firewall-cmd --permanent --zone=mikan-addons";
        let opened: String = ports.iter().map(|port| format!("{zone} --add-port={port}/tcp; ")).collect();
        return format!(
            "firewall-cmd --permanent --new-zone=mikan-addons; {zone} --change-interface={iface}; {opened}firewall-cmd --reload"
        );
    }
    // Its chains have the names of iptables, whose rules a boot loads from a file of its own.
    if let Some(table) = table.strip_prefix("ip ").filter(|_| matches!(chain.as_str(), "INPUT" | "PREROUTING")) {
        let ports = ports.join(",");
        return format!(
            "iptables -t {table} -I {chain} -i {iface} -d {gateway} -p tcp -m multiport --dports {ports} -j ACCEPT, \
             and save it with the other rules (netfilter-persistent save)"
        );
    }
    format!(
        "nft insert rule {table} {chain} iifname {iface} ip daddr {gateway} tcp dport '{{ {} }}' accept, \
         and put it into the file the rules are loaded from (/etc/nftables.conf)",
        ports.join(", ")
    )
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
    let Some(service) = services.iter().find(|service| service.name == docker::EGRESS_SERVICE) else {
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
            match listens(sockets, at, docker::EGRESS_PROGRAM) {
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
    system::listens(text, at, program)
}

/// The units that are active on a server that is well: those of addons v3, and the one by which the
/// panel wakes the server for them.
fn to_be_active() -> impl Iterator<Item = &'static str> {
    ENABLED.into_iter().chain([addon_units::WAKE_PATH])
}

/// The units the item is about.
fn shown_units() -> impl Iterator<Item = &'static str> {
    addon_units::NAMES.into_iter().chain([addon_units::WAKE_PATH])
}

/// What `systemctl show` is asked of a unit.
const UNIT_PROPERTIES: &str = "Id,ActiveState,SubState,Result,NRestarts,ActiveEnterTimestampMonotonic";

/// A watch that systemd has started again runs for so long before it counts as up: one that fails
/// at its start is found running between two tries.
const WATCH_SETTLES: Duration = Duration::from_secs(10);

/// A unit as `systemctl show` tells of it: a line <property>=<value> for each.
#[derive(Clone, Copy)]
struct Unit<'a>(&'a str);

impl<'a> Unit<'a> {
    fn get(self, property: &str) -> &'a str {
        self.0.lines().find_map(|line| line.strip_prefix(property)?.strip_prefix('=')).unwrap_or_default()
    }

    fn is_active(self) -> bool {
        matches!(self.get("ActiveState"), "active" | "reloading")
    }

    /// Whether systemd starts it over and over: it waits for the next try, or began one just now.
    fn keeps_falling(self, uptime: Duration) -> bool {
        let since = self.get("ActiveEnterTimestampMonotonic").parse().map(Duration::from_micros).unwrap_or_default();
        let is_new = uptime.saturating_sub(since) < WATCH_SETTLES;
        self.get("SubState") == "auto-restart" || (self.is_active() && self.get("NRestarts") != "0" && is_new)
    }
}

/// shown is what `systemctl show` prints of the units, with an empty line between two.
fn units_item(shown: &str, uptime: Duration) -> Item {
    const LABEL: &str = "Addons units";
    let units: BTreeMap<&str, Unit> = shown.split("\n\n").map(Unit).map(|unit| (unit.get("Id"), unit)).collect();
    if !shown_units().all(|name| units.contains_key(name)) {
        let status = format!("systemctl status {}", to_be_active().collect::<Vec<_>>().join(" "));
        return Item::warn(LABEL, "cannot tell whether they are active", status);
    }
    let (mut faults, mut fixes) = (Vec::new(), Vec::new());
    let falls = units[addon_units::WATCH].keeps_falling(uptime);
    let is_up = |name: &str| match name {
        // Said on its own: to start it again changes nothing.
        addon_units::WATCH if falls => true,
        // It is bringing the addons up.
        addon_units::NET => units[name].is_active() || units[name].get("ActiveState") == "activating",
        _ => units[name].is_active(),
    };
    let down: Vec<&str> = to_be_active().filter(|name| !is_up(name)).collect();
    if !down.is_empty() {
        faults.push(format!("not active: {}", down.join(", ")));
        fixes.push(format!("systemctl enable --now {}", down.join(" ")));
    }
    let mut fails = |name: &str, detail: String| {
        faults.push(detail);
        fixes.push(format!("journalctl -u {name} -n 20"));
    };
    if falls {
        let restarts = units[addon_units::WATCH].get("NRestarts");
        fails(addon_units::WATCH, format!("the watch over the tables does not stay up, systemd has started it again {restarts} times"));
    }
    for (name, what) in [(addon_units::STOP_SERVICE, "the emergency stop"), (addon_units::HEALTH_SERVICE, "the health check")] {
        if units[name].get("ActiveState") == "failed" {
            fails(name, format!("{what} failed when it last ran ({})", units[name].get("Result")));
        }
    }
    if faults.is_empty() {
        return Item::ok(LABEL, "the watch over the tables, the emergency stop and the health check are active");
    }
    Item::error(LABEL, faults.join("; "), fixes.join("; "))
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
    // It says nothing of when the check was, and would pass for a fresh one until the clock is there.
    let Some(age) = now.checked_sub(health.at) else {
        return late("cannot tell when the last check was: it is dated in the future, and this server's clock was set back".to_owned());
    };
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
    use std::collections::BTreeSet;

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
        Found::read(&format!("{bridge}\n{OTHERS}"), ROUTES, &BTreeSet::new()).unwrap()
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
        vec![service("panel"), service(docker::EGRESS_SERVICE)]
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

    const UPTIME: Duration = Duration::from_secs(5000);

    /// What `systemctl show` prints of a server where all is well, but for these units: the name,
    /// ActiveState, SubState, Result, NRestarts and when it was started, in seconds after the boot.
    fn units(others: &[(&str, &str, &str, &str, &str, &str)]) -> String {
        let shown = shown_units().map(|name| {
            let sound = if to_be_active().any(|unit| unit == name) { ("active", "running") } else { ("inactive", "dead") };
            let (_, active, sub, result, restarts, since) =
                others.iter().find(|other| other.0 == name).copied().unwrap_or((name, sound.0, sound.1, "success", "0", "12"));
            // a timer and a path have no NRestarts
            let restarts = if name.ends_with(".service") { format!("NRestarts={restarts}\n") } else { String::new() };
            format!(
                "Result={result}\n{restarts}Id={name}\nActiveState={active}\nSubState={sub}\nActiveEnterTimestampMonotonic={since}000000\n"
            )
        });
        shown.collect::<Vec<_>>().join("\n")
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
        items.push(units_item(&units(&[]), UPTIME));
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
        let none = bridge_items(&net(), &Found::read(OTHERS, ROUTES, &BTreeSet::new()).unwrap());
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
        let vpn = Found::read(INSPECTED, "172.16.0.0/12 dev tun0 table 220 proto static", &BTreeSet::new()).unwrap();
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

    // The tables are in place and the panel listens, and no call of an addon gets there.
    #[test]
    fn a_firewall_that_shuts_the_bridge_out_is_told_with_the_way_in() {
        let own = |head: &str, chain: &str| {
            format!("{head} {{\n\tchain {chain} {{\n\t\ttype filter hook input priority filter; policy drop;\n\t}}\n}}\n")
        };
        let told = |ruleset: String| {
            let mut items = nft_items(&net(), Ok(ruleset));
            assert_eq!((items.len(), items[0].level), (2, Level::Ok), "{items:?}");
            items.pop().unwrap()
        };
        let item = told(format!("{RULESET}{}", own("table inet filter", "input")));
        assert_eq!(item.level, Level::Error);
        assert_eq!(
            item.detail,
            "rules of this server keep addons from 172.30.0.1:41990 and 172.30.0.1:41991, and none works: inet filter input: policy drop"
        );
        let nft = "nft insert rule inet filter input iifname mikan-addons-v3 ip daddr 172.30.0.1 tcp dport '{ 41990, 41991 }' accept, ";
        assert!(item.fix.as_deref().unwrap().starts_with(nft), "{item:?}");
        let iptables = told(format!("{RULESET}{}", own("table ip mangle", "INPUT"))).fix.unwrap();
        let want = "iptables -t mangle -I INPUT -i mikan-addons-v3 -d 172.30.0.1 -p tcp -m multiport --dports 41990,41991 -j ACCEPT, ";
        assert!(iptables.starts_with(want), "{iptables}");
        let firewalld = told(format!("{RULESET}{}", own("table inet firewalld", "filter_INPUT"))).fix.unwrap();
        assert!(firewalld.contains("--zone=mikan-addons --add-port=41991/tcp; firewall-cmd --reload"), "{firewalld}");
        // ufw: the admin's rule is above the doors, and only a door that is made anew goes above it
        let chain = "\tchain ufw-user-input {\n";
        let ufw = told(RULESET.replace(chain, &format!("{chain}\t\tip saddr 172.16.0.0/12 tcp dport 41991 counter drop\n")));
        assert_eq!(
            ufw.fix.as_deref(),
            Some(
                "ufw --force delete allow in on mikan-addons-v3 to 172.30.0.1 port 41991 proto tcp; \
                 ufw prepend allow in on mikan-addons-v3 to 172.30.0.1 port 41991 proto tcp comment mikan-addons-v3"
            )
        );
        let doubt =
            told(format!("{RULESET}{}", own("table inet filter", "input").replace("drop;\n", "drop;\n\t\tip saddr @friends accept\n")));
        assert_eq!(doubt.level, Level::Warn);
    }

    // Before the switch goes on there are neither doors nor a bridge: what ufw refuses then its doors
    // open, and nothing opens the rest.
    #[test]
    fn a_firewall_that_would_shut_the_bridge_out_stops_the_switch() {
        let of = |ruleset: &str, ufw| shut_out_by(&Ruleset::parse(ruleset), &net(), ufw).map_err(|e| e.to_string());
        let door = |line: &&str| !(line.contains("iifname \"mikan-addons-v3\"") && line.ends_with("counter accept"));
        let no_doors: Vec<&str> = RULESET.lines().filter(door).collect();
        let deny = "\tchain ufw-user-input {\n";
        let denied = format!("{}\n", no_doors.join("\n")).replace(deny, &format!("{deny}\t\tcounter drop\n"));
        assert_eq!(of(&denied, true), Ok(()));
        assert!(of(&denied, false).unwrap_err().contains("let them in first: ufw "), "ufw is not mikan's to change");
        let own = "table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy drop;\n\t}\n}\n";
        let refused = of(own, true).unwrap_err();
        assert!(refused.contains("inet filter input: policy drop; let them in first: nft insert rule"), "{refused}");
        let doubt = own.replace("drop;\n", "drop;\n\t\tip saddr @friends accept\n");
        assert_eq!(of(&doubt, true), Ok(()), "doctor tells of what is not sure");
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
        let dead = |name| (name, "inactive", "dead", "success", "0", "0");
        let item = units_item(&units(&[dead("mikan-addon-stop.path"), dead("mikan-addon-health.timer")]), UPTIME);
        assert_eq!((item.level, item.detail.as_str()), (Level::Error, "not active: mikan-addon-stop.path, mikan-addon-health.timer"));
        assert_eq!(item.fix.as_deref(), Some("systemctl enable --now mikan-addon-stop.path mikan-addon-health.timer"));
        let deaf = units_item(&units(&[("mikan-update-request.path", "failed", "failed", "unit-start-limit-hit", "0", "0")]), UPTIME);
        assert_eq!((deaf.level, deaf.detail.as_str()), (Level::Error, "not active: mikan-update-request.path"));
        assert_eq!(deaf.fix.as_deref(), Some("systemctl enable --now mikan-update-request.path"));
        let starts = |name| units_item(&units(&[(name, "activating", "start", "success", "0", "0")]), UPTIME).level;
        assert_eq!(starts("mikan-addons-net.service"), Level::Ok, "it is bringing the addons up");
        assert_eq!(starts("mikan-addon-stop.service"), Level::Ok, "it is at work");
        assert_eq!(starts("mikan-addon-stop.path"), Level::Error);
        for none in
            ["", "System has not been booted with systemd as init system (PID 1). Can't operate.\n", "Id=mikan-addons-net.service\n"]
        {
            assert_eq!(units_item(none, UPTIME).level, Level::Warn, "{none:?}");
        }
    }

    // systemd starts the watch anew a second after each fall, for ever: it is never failed, and one
    // look in three finds it active.
    #[test]
    fn a_watch_that_falls_at_every_start_is_not_up() {
        let watch = |state: (&str, &str), restarts, since| {
            units_item(&units(&[("mikan-addons-watch.service", state.0, state.1, "exit-code", restarts, since)]), UPTIME)
        };
        for state in [("activating", "auto-restart"), ("active", "running")] {
            let item = watch(state, "812", "4999");
            assert_eq!(item.level, Level::Error, "{state:?}");
            assert_eq!(item.detail, "the watch over the tables does not stay up, systemd has started it again 812 times");
            assert_eq!(item.fix.as_deref(), Some("journalctl -u mikan-addons-watch.service -n 20"));
        }
        assert_eq!(watch(("active", "running"), "1", "3000").level, Level::Ok, "it fell once and has been up since");
        assert_eq!(watch(("active", "running"), "0", "4999").level, Level::Ok, "it was started a moment ago");
        assert!(watch(("inactive", "dead"), "0", "0").detail.starts_with("not active: mikan-addons-watch.service"));
    }

    // The path and the timer are active whatever becomes of what they start.
    #[test]
    fn a_stop_or_a_check_that_fails_is_told() {
        for (name, what) in [("mikan-addon-stop.service", "the emergency stop"), ("mikan-addon-health.service", "the health check")] {
            let item = units_item(&units(&[(name, "failed", "failed", "exit-code", "0", "0")]), UPTIME);
            assert_eq!((item.level, item.detail), (Level::Error, format!("{what} failed when it last ran (exit-code)")));
            assert_eq!(item.fix, Some(format!("journalctl -u {name} -n 20")));
        }
    }

    #[test]
    fn the_hosts_own_check_is_fresh_and_found_nothing() {
        let item = |found: Result<Option<Health>, String>, ago: u64| health_item(found, AT + ago);
        let minute = 60_000;
        assert_eq!(item(Ok(Some(health(AT, true, ""))), 2 * minute).detail, "the addons' network was sound 2 min ago");
        assert_eq!(item(Ok(Some(health(AT, true, ""))), 3 * minute).level, Level::Ok, "three minutes are not too many");
        let ahead = health_item(Ok(Some(health(AT, true, ""))), AT - minute);
        assert_eq!(ahead.level, Level::Warn, "the clock went back");
        assert!(ahead.detail.starts_with("cannot tell when the last check was"), "{}", ahead.detail);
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
        items.push(units_item(
            &units(&shown_units().map(|name| (name, "failed", "failed", "exit-code", "7", "0")).collect::<Vec<_>>()),
            UPTIME,
        ));
        items.extend(nft_items(&net(), Ok(RULESET.replace("tcp dport 4199", "tcp dport 5199"))));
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
