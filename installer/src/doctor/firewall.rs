//! ufw against what mikan listens on: the ports the panel or the node wants open (its state
//! names a node's inbounds, relays and router), the verdict on each, and the rules a move to
//! another server carries.

use std::net::Ipv4Addr;

use serde::Deserialize;

use super::{Item, addons};
use crate::addon::v3::Net;
use crate::addon::{self, Door};
use crate::ops::Install;
use crate::system::{self, Level, Proto};

/// A port or a range the firewall must let through.
#[derive(Debug, Clone, PartialEq)]
struct Want {
    what: String,
    lo: u16,
    hi: u16,
    /// None: the protocol is not known, any rule for the port will do.
    proto: Option<Proto>,
    /// The rule must be for everyone; a rule for the panel's address alone is enough when not.
    anyone: bool,
    /// How bad it is when missing.
    level: Level,
}

impl Want {
    /// The rule as ufw writes it: 443, 443/tcp, 20000:20100/udp.
    fn rule(&self) -> String {
        let ports = if self.lo == self.hi { self.lo.to_string() } else { format!("{}:{}", self.lo, self.hi) };
        match self.proto {
            Some(p) => format!("{ports}/{}", p.name()),
            None => ports,
        }
    }

    /// The commands that open it; ufw wants a protocol for a range.
    fn commands(&self) -> Vec<String> {
        if self.proto.is_none() && self.lo != self.hi {
            let ports = format!("{}:{}", self.lo, self.hi);
            return vec![format!("ufw allow {ports}/tcp"), format!("ufw allow {ports}/udp")];
        }
        vec![format!("ufw allow {}", self.rule())]
    }
}

/// An allow rule of `ufw status`.
#[derive(Debug, Clone, PartialEq)]
struct Rule {
    lo: u16,
    hi: u16,
    /// None: both.
    proto: Option<Proto>,
    /// From anywhere, not from one address.
    anywhere: bool,
}

/// The allow rules in the text of `ufw status`. Deny rules, rules for outgoing traffic and
/// application profiles are left out.
fn parse_ufw(text: &str) -> Vec<Rule> {
    crate::ufw::rules(text)
        .filter(|l| matches!(l.action, "ALLOW" | "LIMIT") && l.direction != Some("OUT"))
        .flat_map(|l| {
            let anywhere = l.anyone();
            parse_to(l.to[0]).into_iter().map(move |(lo, hi, proto)| Rule { lo, hi, proto, anywhere })
        })
        .collect()
}

/// The "To" column: 443, 443/tcp, 20000:20100/udp, 80,443/tcp, or Anywhere for every port.
fn parse_to(spec: &str) -> Vec<(u16, u16, Option<Proto>)> {
    if spec.eq_ignore_ascii_case("anywhere") {
        return vec![(1, u16::MAX, None)];
    }
    let (ports, proto) = match spec.split_once('/') {
        Some((p, "tcp")) => (p, Some(Proto::Tcp)),
        Some((p, "udp")) => (p, Some(Proto::Udp)),
        Some(_) => return Vec::new(),
        None => (spec, None),
    };
    ports
        .split(',')
        .filter_map(|part| match part.split_once(':') {
            Some((a, b)) => Some((a.parse().ok()?, b.parse().ok()?, proto)),
            None => part.parse().ok().map(|p| (p, p, proto)),
        })
        .filter(|(lo, hi, _)| lo <= hi && *lo > 0)
        .collect()
}

/// Whether every port of the wish is let through by some rule.
fn allowed(rules: &[Rule], w: &Want) -> bool {
    (w.lo..=w.hi).all(|port| {
        rules.iter().any(|r| {
            r.lo <= port
                && port <= r.hi
                && (r.anywhere || !w.anyone)
                && match (w.proto, r.proto) {
                    (Some(a), Some(b)) => a == b,
                    _ => true,
                }
        })
    })
}

/// The part of node-state.json the firewall check reads: the ports of the inbounds, of the
/// relay and of the SNI router.
#[derive(Deserialize, Default, Debug)]
struct NodeState {
    #[serde(default)]
    inbounds: Vec<StateInbound>,
    relay: Option<StateRelay>,
    sni_router: Option<StateRouter>,
}

/// The SNI router (nodeapi.SNIRouter): clients of the inbounds behind it reach them on its
/// port. Those listen on loopback, which the state does not say of them: the node puts them
/// there when it builds its config.
#[derive(Deserialize, Default, Debug)]
struct StateRouter {
    #[serde(default)]
    listen: String,
    #[serde(default)]
    routes: Vec<StateRoute>,
    #[serde(default)]
    default: String,
}

#[derive(Deserialize, Default, Debug)]
struct StateRoute {
    #[serde(default)]
    inbound: String,
}

impl StateRouter {
    /// Whether inbound `name` runs behind the router (nodeapi.SNIRouter.Routed).
    fn routed(&self, name: &str) -> bool {
        (!self.default.is_empty() && self.default == name) || self.routes.iter().any(|r| r.inbound == name)
    }

    /// The port the router listens on: its address's, 443 when it names none.
    fn port(&self) -> Option<u16> {
        if self.listen.is_empty() {
            return Some(443);
        }
        self.listen.rsplit_once(':').and_then(|(_, p)| p.parse().ok())
    }
}

#[derive(Deserialize, Default, Debug)]
struct StateInbound {
    #[serde(default)]
    name: String,
    listen: Option<String>,
    #[serde(default)]
    port: String,
    config: Option<serde_json::Value>,
    preset: Option<String>,
}

#[derive(Deserialize, Default, Debug)]
struct StateRelay {
    #[serde(default)]
    port: String,
}

impl StateInbound {
    /// UDP for the QUIC protocols, TCP for the ones known to run over it; None when the file
    /// does not say (then any rule for the port will do).
    fn proto(&self) -> Option<Proto> {
        let kind = self.config.as_ref().and_then(|c| c.get("type")).and_then(|t| t.as_str()).or(self.preset.as_deref());
        match kind? {
            "hysteria2" | "tuic" | "tuic_v5" | "shadowquic" => Some(Proto::Udp),
            "vless" | "vmess" | "trojan" | "anytls" | "trusttunnel" | "vless_reality_vision" | "vless_reality_xhttp" => Some(Proto::Tcp),
            _ => None,
        }
    }

    fn local(&self) -> bool {
        self.listen.as_deref().is_some_and(|l| l.starts_with("127.") || l == "::1" || l == "localhost")
    }
}

/// "443" or "20000-20100" (or with a colon).
fn parse_ports(s: &str) -> Option<(u16, u16)> {
    let (lo, hi) = match s.trim().split_once(['-', ':']) {
        Some((a, b)) => (a.trim().parse().ok()?, b.trim().parse().ok()?),
        None => {
            let p = s.trim().parse().ok()?;
            (p, p)
        }
    };
    (lo > 0 && lo <= hi).then_some((lo, hi))
}

/// What the firewall must let through: the port the panel or its panel connects to, and the
/// ports of the inbounds the node listens on.
fn wants(api: Option<u16>, panel: Option<u16>, state: Option<&NodeState>) -> Vec<Want> {
    let mut out: Vec<Want> = Vec::new();
    let mut add = |what: String, (lo, hi): (u16, u16), proto: Option<Proto>, anyone: bool, level: Level| {
        let w = Want { what, lo, hi, proto, anyone, level };
        if !out.iter().any(|o| (o.lo, o.hi, o.proto) == (w.lo, w.hi, w.proto)) {
            out.push(w);
        }
    };
    if let Some(p) = api {
        // The panel's address alone may be let in.
        add("the node's API port".into(), (p, p), Some(Proto::Tcp), false, Level::Error);
    }
    if let Some(p) = panel {
        add("the panel's port".into(), (p, p), Some(Proto::Tcp), true, Level::Error);
    }
    if let Some(state) = state {
        let router = state.sni_router.as_ref();
        let behind_router = |i: &StateInbound| router.is_some_and(|r| r.routed(&i.name));
        for i in state.inbounds.iter().filter(|i| !i.local() && !behind_router(i)) {
            if let Some(range) = parse_ports(&i.port) {
                add(format!("inbound {}", i.name), range, i.proto(), true, Level::Warn);
            }
        }
        if let Some(p) = router.and_then(StateRouter::port) {
            add("the SNI router".into(), (p, p), Some(Proto::Tcp), true, Level::Warn);
        }
        if let Some(range) = state.relay.as_ref().and_then(|r| parse_ports(&r.port)) {
            add("the cascade relay".into(), range, None, true, Level::Warn);
        }
    }
    out
}

/// The verdicts for the wishes against the text of `ufw status`: all open, or what is not.
fn firewall_items(status: &str, wanted: &[Want]) -> Vec<Item> {
    let rules = parse_ufw(status);
    let missing: Vec<&Want> = wanted.iter().filter(|w| !allowed(&rules, w)).collect();
    if missing.is_empty() {
        let list: Vec<String> = wanted.iter().map(Want::rule).collect();
        return vec![Item::ok("Firewall (ufw)", if list.is_empty() { "active".to_owned() } else { format!("open: {}", list.join(", ")) })];
    }
    [Level::Error, Level::Warn]
        .into_iter()
        .filter_map(|level| {
            let group: Vec<&&Want> = missing.iter().filter(|w| w.level == level).collect();
            if group.is_empty() {
                return None;
            }
            let list: Vec<String> = group.iter().map(|w| format!("{} ({})", w.rule(), w.what)).collect();
            let commands: Vec<String> = group.iter().flat_map(|w| w.commands()).collect();
            let detail = format!("no rule lets through {}", list.join(", "));
            Some(if level == Level::Error {
                Item::error("Firewall (ufw)", detail, commands.join("; "))
            } else {
                Item::warn("Firewall (ufw)", detail, commands.join("; "))
            })
        })
        .collect()
}

pub(super) fn firewall(install: &Install) -> Vec<Item> {
    // Settings that do not say where the bridge is have an item of their own (addons.rs).
    let addons_net = addons::net(install).and_then(Result::ok);
    if !install.ufw() {
        // The admin keeps ufw and knows what it lets in, but for the doors of addons v3: the host
        // makes none then, and no addon works without them.
        let doors = addons_net.and_then(|net| Some(addons_v3_item(&system::ufw_status()?, &net)));
        return doors.into_iter().collect();
    }
    let Some(status) = system::ufw_status() else {
        return vec![Item::ok("Firewall (ufw)", "off; a firewall in the hoster's panel is not checked here")];
    };
    let panel = (!install.node).then(|| install.panel_port()).flatten();
    let mut items = firewall_items(&status, &wants(install.node_port(), panel, node_state(install).as_ref()));
    if !install.node {
        let bridge = addon::load_state().map(|s| s.panel_api_bridge).unwrap_or_default();
        items.extend(addons_item(&status, &bridge));
    }
    items.extend(addons_net.map(|net| addons_v3_item(&status, &net)));
    items
}

/// What the node's container last wrote of its inbounds and relay; a state that cannot be
/// read leaves the firewall check with the ports it knows of itself. A panel alone runs no
/// node: what an earlier one left in data/node wants nothing of the firewall.
fn node_state(install: &Install) -> Option<NodeState> {
    if !install.kind().runs_node() {
        return None;
    }
    crate::panelip::node_state().ok().flatten().and_then(|raw| serde_json::from_slice(&raw).ok())
}

/// The public ports mikan's own processes listen on, in the text of `ss -Hlntup`: the
/// panel's port, its subscription port (no file here names it: it is in the database) and
/// the inbounds of the panel's node. Loopback sockets are left out, and so is one on addons_gateway,
/// that of the bridge of addons v3: it is for their containers alone.
fn mikan_listeners(ss: &str, addons_gateway: Option<Ipv4Addr>) -> Vec<(u16, Proto)> {
    let addons_gateway = addons_gateway.map(|ip| ip.to_string());
    let mut out = Vec::new();
    for line in ss.lines() {
        let f: Vec<&str> = line.split_whitespace().collect();
        if f.len() < 6 {
            continue;
        }
        let proto = match f[0] {
            "tcp" => Proto::Tcp,
            "udp" => Proto::Udp,
            _ => continue,
        };
        if !matches!(system::process_name(line).as_deref(), Some("mikan" | "mikan-node")) {
            continue;
        }
        let Some((addr, port)) = f[4].rsplit_once(':') else { continue };
        let inner = addr.starts_with("127.") || addr == "[::1]" || addr.contains("%lo") || Some(addr) == addons_gateway.as_deref();
        if let (false, Ok(port)) = (inner, port.parse::<u16>())
            && !out.contains(&(port, proto))
        {
            out.push((port, proto));
        }
    }
    out
}

/// The ufw rules a move carries to the new server (`mikan move`): the ports mikan uses
/// here, as doctor knows them and as its processes listen, that this server's ufw lets in
/// from anywhere (with ufw off here, all of them: nothing closed them). What the install on
/// the new server opens itself (the panel's port, 80, and with the panel's node 443 and the
/// pool) is left out.
pub fn moved_rules(install: &Install) -> Vec<String> {
    let panel = install.panel_port();
    let mut wanted = wants(None, panel, node_state(install).as_ref());
    let status = if install.ufw() { system::ufw_status() } else { None };
    let ss = system::output("ss", &["-Hlntup"]).unwrap_or_default();
    let addons_gateway = addons::net(install).and_then(Result::ok).map(|net| net.gateway);
    // With ufw off no rule tells the core's own UDP sockets (its outgoing ones, on random
    // ports) from a listener: only TCP listeners count then.
    for (port, proto) in mikan_listeners(&ss, addons_gateway).into_iter().filter(|(_, p)| status.is_some() || *p == Proto::Tcp) {
        wanted.push(Want { what: "mikan listens".into(), lo: port, hi: port, proto: Some(proto), anyone: true, level: Level::Warn });
    }
    let skip = crate::host::rules(install.kind(), panel);
    carried(status.as_deref(), &wanted).into_iter().filter(|r| !skip.contains(r)).collect()
}

/// The rules of the wishes that `ufw status` lets through from anywhere (None: ufw is off,
/// every wish), each once. A port of an unknown protocol goes over each protocol the rules
/// let it in by.
fn carried(status: Option<&str>, wanted: &[Want]) -> Vec<String> {
    let rules = status.map(parse_ufw);
    let mut out: Vec<String> = Vec::new();
    for w in wanted {
        let protos = match w.proto {
            Some(p) => vec![p],
            None => vec![Proto::Tcp, Proto::Udp],
        };
        for p in protos {
            let one = Want { proto: Some(p), anyone: true, ..w.clone() };
            let rule = one.rule();
            if rules.as_ref().is_none_or(|r| allowed(r, &one)) && !out.contains(&rule) {
                out.push(rule);
            }
        }
    }
    out
}

/// Custom addons call the panel at the bridge's gateway, which ufw's default `deny incoming`
/// drops unless a rule lets the bridge in; the host makes the rule with the addon. None while
/// no custom addon runs (panel_api_bridge is empty then).
fn addons_item(status: &str, panel_api_bridge: &str) -> Option<Item> {
    const LABEL: &str = "Firewall (ufw)";
    let door = addon::door(panel_api_bridge)?;
    Some(if addon::parse_doors(status, door.iface).contains(&door) {
        Item::ok(LABEL, format!("custom addons reach the panel at {panel_api_bridge}"))
    } else {
        Item::warn(
            LABEL,
            format!("no rule lets the custom addons' network reach the panel at {panel_api_bridge}: they cannot call it"),
            door.allow_command(),
        )
    })
}

/// Addons v3 reach the panel and the egress proxy at the gateway of their bridge, and nothing else
/// of the server. The host makes a rule for each, without which ufw's default `deny incoming`
/// drops both: no addon works then.
fn addons_v3_item(status: &str, net: &Net) -> Item {
    const LABEL: &str = "Firewall (ufw)";
    let open = addon::parse_doors(status, net.iface);
    let doors = ["the panel", "the egress proxy"].into_iter().zip(net.doors());
    let closed: Vec<(&str, Door)> = doors.filter(|(_, door)| !open.contains(door)).collect();
    if closed.is_empty() {
        return Item::ok(LABEL, format!("addons reach the panel and the egress proxy at {}", net.gateway));
    }
    let what: Vec<String> = closed.iter().map(|(to, door)| format!("{to} at {}:{}", door.gateway, door.port)).collect();
    let fix: Vec<String> = closed.iter().map(|(_, door)| door.allow_command()).collect();
    Item::error(LABEL, format!("no rule lets addons reach {}: they do not work", what.join(" and ")), fix.join("; "))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::fixture::net;

    const UFW: &str = "Status: active

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW       Anywhere
31234/tcp                  ALLOW       203.0.113.5
443                        ALLOW       Anywhere
20000:20100/udp            ALLOW       Anywhere
80,8080/tcp                ALLOW       Anywhere
8443/tcp (v6)              ALLOW       Anywhere (v6)
2053/tcp                   DENY        Anywhere
2087/tcp                   ALLOW OUT   Anywhere
3000/tcp                   ALLOW IN    Anywhere on eth0
OpenSSH                    ALLOW       Anywhere
Anywhere                   ALLOW       10.0.0.0/8
";

    fn want(lo: u16, hi: u16, proto: Option<Proto>, anyone: bool) -> Want {
        Want { what: "test".into(), lo, hi, proto, anyone, level: Level::Error }
    }

    #[test]
    fn the_rules_of_ufw_status() {
        let rules = parse_ufw(UFW);
        let has = |lo, hi, proto, anywhere| rules.contains(&Rule { lo, hi, proto, anywhere });
        assert!(has(22, 22, Some(Proto::Tcp), true));
        assert!(has(31234, 31234, Some(Proto::Tcp), false), "a rule for one address is kept, marked");
        assert!(has(443, 443, None, true));
        assert!(has(20000, 20100, Some(Proto::Udp), true));
        assert!(has(80, 80, Some(Proto::Tcp), true) && has(8080, 8080, Some(Proto::Tcp), true));
        assert!(has(8443, 8443, Some(Proto::Tcp), true), "the (v6) mark is not part of the port");
        assert!(has(3000, 3000, Some(Proto::Tcp), true));
        assert!(has(1, 65535, None, false));
        assert!(!rules.iter().any(|r| r.lo == 2053), "a deny rule opens nothing");
        assert!(!rules.iter().any(|r| r.lo == 2087), "outgoing rules open nothing");
        assert_eq!(parse_ufw("Status: inactive\n"), Vec::new());
        assert_eq!(parse_to("esp"), Vec::new());
        assert_eq!(parse_to("70000"), vec![]);
    }

    #[test]
    fn which_ports_are_open() {
        let rules = parse_ufw(UFW);
        let tcp = Some(Proto::Tcp);
        let udp = Some(Proto::Udp);
        assert!(allowed(&rules, &want(443, 443, tcp, true)), "443 without a protocol is both");
        assert!(allowed(&rules, &want(443, 443, udp, true)));
        assert!(allowed(&rules, &want(443, 443, None, true)));
        assert!(allowed(&rules, &want(20000, 20100, udp, true)));
        assert!(allowed(&rules, &want(20050, 20060, udp, true)));
        assert!(!allowed(&rules, &want(20000, 20100, tcp, true)), "the range is udp only");
        assert!(!allowed(&rules, &want(20000, 20101, udp, true)), "one port outside the range");
        assert!(allowed(&rules, &want(20000, 20100, None, true)), "a rule of either protocol serves an unknown one");
        // the API port may be open for the panel's address alone, an inbound may not
        assert!(allowed(&rules, &want(31234, 31234, tcp, false)));
        assert!(!allowed(&rules, &want(31234, 31234, tcp, true)));
        assert!(!allowed(&rules, &want(2053, 2053, tcp, true)));
        assert!(!allowed(&rules, &want(9999, 9999, None, true)));
        assert!(!allowed(&[], &want(443, 443, None, false)));
        // two rules side by side cover a range together
        let split = parse_ufw("5000:5009/tcp ALLOW Anywhere\n5010:5019/tcp ALLOW Anywhere\n");
        assert!(allowed(&split, &want(5000, 5019, tcp, true)));
    }

    #[test]
    fn the_wishes_of_a_node() {
        let state: NodeState = serde_json::from_str(
            r#"{"inbounds":[
                {"name":"vision","listen":"0.0.0.0","port":"443","config":{"type":"vless"}},
                {"name":"hy2","listen":"::","port":"20000-20100","config":{"type":"hysteria2"}},
                {"name":"hy2 again","port":"443","config":{"type":"hysteria2"}},
                {"name":"inner","listen":"127.0.0.1","port":"9999"},
                {"name":"old","port":"8443","preset":"tuic_v5"},
                {"name":"odd","port":"nothing"}
              ],"relay":{"port":"31000","config":{}},"slots":[]}"#,
        )
        .unwrap();
        let w = wants(Some(31234), None, Some(&state));
        let rules: Vec<String> = w.iter().map(Want::rule).collect();
        assert_eq!(rules, ["31234/tcp", "443/tcp", "20000:20100/udp", "443/udp", "8443/udp", "31000"]);
        assert!(!w[0].anyone && w[1].anyone);
        assert_eq!((w[0].level, w[1].level), (Level::Error, Level::Warn));
        assert_eq!(w[5].commands(), ["ufw allow 31000"]);
        assert_eq!(want(2000, 2010, None, true).commands(), ["ufw allow 2000:2010/tcp", "ufw allow 2000:2010/udp"]);
        // a panel wants its own port, for everyone
        let p = wants(None, Some(21355), None);
        assert_eq!((p.len(), p[0].rule(), p[0].anyone), (1, "21355/tcp".to_owned(), true));
        assert!(wants(None, None, None).is_empty());
        assert_eq!(parse_ports("20000-20100"), Some((20000, 20100)));
        assert_eq!(parse_ports("20000:20100"), Some((20000, 20100)));
        assert_eq!(parse_ports("20100-20000"), None);
        assert_eq!(parse_ports("0"), None);
    }

    #[test]
    fn the_router_wants_its_port_for_the_inbounds_behind_it() {
        // Behind the router an inbound listens on loopback, which its entry does not say: no
        // rule for its inner port, the router's 443 in its place.
        let state: NodeState = serde_json::from_str(
            r#"{"inbounds":[
                {"name":"vless-xhttp","port":"20000","config":{"type":"vless"}},
                {"name":"fallback","port":"20001","config":{"type":"trojan"}},
                {"name":"own","port":"8443","config":{"type":"vless"}}
              ],"sni_router":{"routes":[{"inbound":"vless-xhttp","names":["a.example.com"]}],"default":"fallback"}}"#,
        )
        .unwrap();
        let rules: Vec<String> = wants(None, None, Some(&state)).iter().map(Want::rule).collect();
        assert_eq!(rules, ["8443/tcp", "443/tcp"]);
        let elsewhere: NodeState = serde_json::from_str(r#"{"sni_router":{"listen":"0.0.0.0:8443","routes":[]}}"#).unwrap();
        let rules: Vec<String> = wants(None, None, Some(&elsewhere)).iter().map(Want::rule).collect();
        assert_eq!(rules, ["8443/tcp"]);
    }

    #[test]
    fn the_ports_mikan_listens_on() {
        let ss = r#"tcp LISTEN 0 4096 0.0.0.0:21355 0.0.0.0:* users:(("mikan",pid=901,fd=7))
tcp LISTEN 0 4096 *:2096 *:* users:(("mikan",pid=901,fd=9))
tcp LISTEN 0 4096 [::]:443 [::]:* users:(("mikan-node",pid=880,fd=12))
udp UNCONN 0 0 *:20000 *:* users:(("mikan-node",pid=880,fd=14))
tcp LISTEN 0 4096 127.0.0.1:18080 0.0.0.0:* users:(("mikan",pid=901,fd=8))
tcp LISTEN 0 4096 [::1]:9090 [::]:* users:(("mikan-node",pid=880,fd=3))
udp UNCONN 0 0 127.0.0.53%lo:53 0.0.0.0:* users:(("systemd-resolve",pid=500,fd=13))
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=700,fd=3))
tcp LISTEN 0 4096 0.0.0.0:21355 0.0.0.0:* users:(("mikan",pid=901,fd=10))
"#;
        let tcp = Proto::Tcp;
        assert_eq!(mikan_listeners(ss, None), [(21355, tcp), (2096, tcp), (443, tcp), (20000, Proto::Udp)]);
        assert!(mikan_listeners("", None).is_empty());
        // what the panel serves addons v3 on their bridge is no port of the server's to open
        let bridge = format!("tcp LISTEN 0 4096 172.30.0.1:41990 0.0.0.0:* users:((\"mikan\",pid=901,fd=11))\n{ss}");
        assert_eq!(mikan_listeners(&bridge, Some(net("172.30.0.0/24").gateway)), mikan_listeners(ss, None));
        assert_eq!(mikan_listeners(&bridge, None)[0], (41990, tcp));
    }

    #[test]
    fn a_move_carries_what_ufw_lets_in() {
        let tcp = Some(Proto::Tcp);
        let wanted = [
            want(2096, 2096, tcp, true),
            want(20000, 20100, None, true),
            want(443, 443, None, true),
            want(31234, 31234, tcp, true),
            want(9999, 9999, tcp, true),
            want(2096, 2096, tcp, true),
        ];
        // 2096 has no rule here: closed on purpose, it stays closed; 31234 is let in from one address only
        assert_eq!(carried(Some(UFW), &wanted), ["20000:20100/udp", "443/tcp", "443/udp"]);
        let open = format!("{UFW}2096/tcp ALLOW Anywhere\n");
        assert_eq!(carried(Some(&open), &wanted)[0], "2096/tcp");
        // ufw off: every port was open, every one goes
        assert_eq!(
            carried(None, &wanted),
            ["2096/tcp", "20000:20100/tcp", "20000:20100/udp", "443/tcp", "443/udp", "31234/tcp", "9999/tcp"]
        );
        assert!(carried(None, &wanted).iter().all(|r| crate::host::valid_rule(r)));
    }

    #[test]
    fn the_firewall_verdicts() {
        let ok = firewall_items(UFW, &wants(Some(31234), None, None));
        assert_eq!(ok.len(), 1);
        assert_eq!((ok[0].level, ok[0].detail.as_str()), (Level::Ok, "open: 31234/tcp"));

        let plain = "Status: active\n\n22/tcp ALLOW Anywhere\n";
        let items = firewall_items(
            plain,
            &[want(31235, 31235, Some(Proto::Tcp), false), Want { level: Level::Warn, ..want(2053, 2053, None, true) }],
        );
        assert_eq!(items.len(), 2);
        assert_eq!(items[0].level, Level::Error);
        assert!(items[0].detail.contains("31235/tcp (test)"), "{}", items[0].detail);
        assert_eq!(items[0].fix.as_deref(), Some("ufw allow 31235/tcp"));
        assert_eq!((items[1].level, items[1].fix.as_deref()), (Level::Warn, Some("ufw allow 2053")));
        assert_eq!(items[0].lines()[1], "    fix: ufw allow 31235/tcp");
        assert_eq!(firewall_items("Status: active\n", &[]).len(), 1);
    }

    #[test]
    fn custom_addons_need_the_bridge_open() {
        let rule = "172.18.0.1 21355/tcp on mikan-addons ALLOW       Anywhere";
        let open = format!("Status: active\n\n22/tcp ALLOW Anywhere\n{rule}\n");
        assert!(addons_item(&open, "").is_none(), "no custom addon runs");
        assert_eq!(addons_item(&open, "172.18.0.1:21355").unwrap().level, Level::Ok);
        let closed = addons_item("Status: active\n\n22/tcp ALLOW Anywhere\n", "172.18.0.1:21355").unwrap();
        assert_eq!(closed.level, Level::Warn);
        assert_eq!(
            closed.fix.as_deref(),
            Some("ufw prepend allow in on mikan-addons to 172.18.0.1 port 21355 proto tcp comment mikan-addons")
        );
        // the rule of the gateway before it moved does not open the new one
        assert_eq!(addons_item(&open, "172.19.0.1:21355").unwrap().level, Level::Warn);
    }

    #[test]
    fn addons_v3_need_both_of_their_doors() {
        let net = net("172.30.0.0/24");
        let panel = "172.30.0.1 41990/tcp on mikan-addons-v3 ALLOW       Anywhere                   # mikan-addons-v3";
        let proxy = "172.30.0.1 41991/tcp on mikan-addons-v3 ALLOW       Anywhere                   # mikan-addons-v3";
        let item = |rules: &[&str]| addons_v3_item(&format!("Status: active\n\n22/tcp ALLOW Anywhere\n{}\n", rules.join("\n")), &net);
        let open = item(&[panel, proxy]);
        assert_eq!((open.level, open.detail.as_str()), (Level::Ok, "addons reach the panel and the egress proxy at 172.30.0.1"));
        let half = item(&[panel]);
        assert_eq!(half.level, Level::Error);
        assert_eq!(half.detail, "no rule lets addons reach the egress proxy at 172.30.0.1:41991: they do not work");
        assert_eq!(
            half.fix.as_deref(),
            Some("ufw prepend allow in on mikan-addons-v3 to 172.30.0.1 port 41991 proto tcp comment mikan-addons-v3")
        );
        // the door of custom addons, on their bridge, is none of these
        let none = item(&["172.30.0.1 41990/tcp on mikan-addons ALLOW       Anywhere"]);
        assert_eq!(
            none.detail,
            "no rule lets addons reach the panel at 172.30.0.1:41990 and the egress proxy at 172.30.0.1:41991: they do not work"
        );
        assert_eq!(none.fix.as_deref().unwrap().matches("ufw prepend allow in on mikan-addons-v3 ").count(), 2);
    }
}
