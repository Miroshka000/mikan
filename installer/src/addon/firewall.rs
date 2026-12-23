//! ufw's doors for the bridges of addons: the rules that let a bridge's containers reach what
//! mikan serves on its gateway, kept in step with what runs and never touching other rules. The
//! bridge of custom addons (protocol 2) has one, to the panel's API; that of addons v3 has two, to
//! the panel's listener and to the egress proxy (v3::Net::doors).

use std::net::Ipv4Addr;

use super::NETWORK;
use super::validate::bridge_api;

/// One port of a bridge's gateway, as ufw lets the bridge's containers reach it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Door {
    /// The bridge's interface: one of mikan's own names, never a value of somebody's.
    pub iface: &'static str,
    pub gateway: Ipv4Addr,
    pub port: u16,
}

impl Door {
    /// The door on iface to an address of a gateway, <IPv4>:<port>; None if it is no sound one.
    fn parse(iface: &'static str, address: &str) -> Option<Self> {
        if !bridge_api(address) {
            return None;
        }
        let (ip, port) = address.rsplit_once(':')?;
        Some(Self { iface, gateway: ip.parse().ok()?, port: port.parse().ok()? })
    }

    /// The words of ufw for a rule that lets the bridge's containers reach this port and
    /// nothing else of the host. Without it the default `deny incoming` drops their traffic to the
    /// gateway, where mikan listens for them. Each value goes as an argument of its own, never
    /// through a shell.
    fn rule_args(self) -> Vec<String> {
        let (gateway, port) = (self.gateway.to_string(), self.port.to_string());
        ["allow", "in", "on", self.iface, "to", &gateway, "port", &port, "proto", "tcp"].map(str::to_owned).to_vec()
    }

    /// What puts the rule in, before every other: ufw takes the first that fits, and an admin's
    /// `deny from 172.16.0.0/12` above it would shut the door. The bridge's name is its comment,
    /// for whoever reads `ufw show added`.
    fn allow_args(self) -> Vec<String> {
        let mut args = vec!["prepend".to_owned()];
        args.extend(self.rule_args());
        args.extend(["comment", self.iface].map(str::to_owned));
        args
    }

    /// `--force` because ufw asks before it deletes; the comment is no part of what it matches.
    fn delete_args(self) -> Vec<String> {
        let mut args = ["--force", "delete"].map(str::to_owned).to_vec();
        args.extend(self.rule_args());
        args
    }

    /// What an admin types to open the door by hand (mikan doctor).
    pub fn allow_command(self) -> String {
        format!("ufw {}", self.allow_args().join(" "))
    }

    /// What an admin types when the door is there and a rule above it shuts it: ufw leaves a rule it
    /// has where it is.
    pub fn raise_command(self) -> String {
        format!("ufw {}; {}", self.delete_args().join(" "), self.allow_command())
    }
}

/// The door of custom addons from the panel's address on their bridge as the state holds it; None
/// if it is no sound address.
pub fn door(panel_api_bridge: &str) -> Option<Door> {
    Door::parse(NETWORK, panel_api_bridge)
}

/// The doors `ufw status` lists for the bridge iface: an allow rule from anywhere, into one IPv4
/// address and a TCP port, on that interface. Nothing else is read, so what the admin wrote for
/// other interfaces is never touched, and a value that is no sound door is not taken.
pub fn parse_doors(status: &str, iface: &'static str) -> Vec<Door> {
    let on_bridge = |w: &[&str]| w.windows(2).any(|p| p[0] == "on" && p[1] == iface);
    crate::ufw::rules(status)
        // ufw writes the interface of an incoming rule with its destination.
        .filter(|l| l.action == "ALLOW" && l.to.len() >= 2 && (on_bridge(&l.to) || on_bridge(&l.from)))
        .filter(|l| l.incoming() && l.anyone())
        .filter_map(|l| Door::parse(iface, &format!("{}:{}", l.to[0], l.to[1].strip_suffix("/tcp")?)))
        .collect()
}

/// What to run so that a bridge has the doors that are wanted (none: nothing of its runs) and no
/// other: an old one goes when the gateway or the port moved, the new one comes.
fn firewall_plan(have: &[Door], want: &[Door]) -> Vec<Vec<String>> {
    let mut plan: Vec<Vec<String>> = Vec::new();
    for old in have.iter().filter(|door| !want.contains(door)) {
        let args = old.delete_args();
        if !plan.contains(&args) {
            plan.push(args);
        }
    }
    plan.extend(want.iter().filter(|door| !have.contains(door)).map(|door| door.allow_args()));
    plan
}

/// Opens in ufw the doors of the bridge iface that are wanted, closes its others, and leaves every
/// other rule alone. Does nothing without an active ufw, or when the install keeps mikan out of
/// it (MIKAN_UFW=0). A rule that cannot be made is told, not fatal: the addons run and only
/// cannot reach the panel, which doctor says.
pub(super) fn sync_doors(iface: &'static str, want: &[Door], say: &mut dyn FnMut(&str)) {
    if crate::ops::Install::load().is_ok_and(|i| !i.ufw()) {
        return;
    }
    let Some(status) = crate::system::ufw_status() else { return };
    for args in firewall_plan(&parse_doors(&status, iface), want) {
        let args: Vec<&str> = args.iter().map(String::as_str).collect();
        if let Err(e) = crate::system::run_quiet("ufw", &args) {
            say(&format!("The firewall rule for the addons' bridge was not changed: {e:#}"));
        }
    }
}

/// The door of custom addons follows them: open to the panel's API while one runs
/// (panel_api_bridge is set), closed when none does.
pub(super) fn sync_firewall(panel_api_bridge: &str, say: &mut dyn FnMut(&str)) {
    sync_doors(NETWORK, door(panel_api_bridge).as_slice(), say);
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::fixture::net;

    const STATUS: &str = "Status: active

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW       Anywhere
172.18.0.1 21355/tcp on mikan-addons ALLOW       Anywhere
172.18.0.1 21355/tcp on mikan-addons ALLOW       Anywhere # mikan-addons
172.30.0.1 41990/tcp on mikan-addons-v3 ALLOW       Anywhere                   # mikan-addons-v3
fe80::1 21355/tcp on mikan-addons ALLOW       Anywhere (v6)
172.18.0.1 80/udp on mikan-addons ALLOW       Anywhere
172.18.0.1 22/tcp on mikan-addons ALLOW       Anywhere
172.18.0.1 9000/tcp on mikan-addons DENY       Anywhere
172.18.0.1 9001/tcp on mikan-addons ALLOW OUT   Anywhere
172.18.0.1 9002/tcp on docker0 ALLOW       Anywhere
172.18.0.1 9003/tcp on mikan-addons ALLOW       203.0.113.5
10.0.0.1 9004/tcp ALLOW IN    Anywhere on mikan-addons
";

    /// A door of custom addons.
    fn own(gateway: [u8; 4], port: u16) -> Door {
        Door { iface: "mikan-addons", gateway: gateway.into(), port }
    }

    /// A door of addons v3.
    fn v3(gateway: [u8; 4], port: u16) -> Door {
        Door { iface: "mikan-addons-v3", gateway: gateway.into(), port }
    }

    #[test]
    fn the_door_of_custom_addons_is_the_state_address() {
        assert_eq!(door("172.18.0.1:21355"), Some(own([172, 18, 0, 1], 21355)));
        for bad in [
            "",
            "172.18.0.1",
            "172.18.0.1:80",
            "172.18.0.1:021355",
            "0.0.0.0:21355",
            "127.0.0.1:21355",
            "fe80::1:21355",
            "x; ufw reset:21355",
        ] {
            assert_eq!(door(bad), None, "{bad}");
        }
    }

    // What the containers of addons v3 reach is the listener and the proxy, and nothing else.
    #[test]
    fn addons_v3_have_two_doors() {
        assert_eq!(net("172.30.0.0/24").doors(), [v3([172, 30, 0, 1], 41990), v3([172, 30, 0, 1], 41991)]);
        assert_eq!(net("10.7.0.16/28").doors(), [v3([10, 7, 0, 17], 41990), v3([10, 7, 0, 17], 41991)]);
    }

    #[test]
    fn the_rule_goes_as_separate_arguments() {
        let d = own([172, 18, 0, 1], 21355);
        assert_eq!(
            d.allow_args(),
            [
                "prepend",
                "allow",
                "in",
                "on",
                "mikan-addons",
                "to",
                "172.18.0.1",
                "port",
                "21355",
                "proto",
                "tcp",
                "comment",
                "mikan-addons"
            ]
        );
        assert_eq!(
            d.delete_args(),
            ["--force", "delete", "allow", "in", "on", "mikan-addons", "to", "172.18.0.1", "port", "21355", "proto", "tcp"]
        );
        assert_eq!(d.allow_command(), "ufw prepend allow in on mikan-addons to 172.18.0.1 port 21355 proto tcp comment mikan-addons");
        let d = v3([172, 30, 0, 1], 41991);
        assert_eq!(
            d.allow_args(),
            [
                "prepend",
                "allow",
                "in",
                "on",
                "mikan-addons-v3",
                "to",
                "172.30.0.1",
                "port",
                "41991",
                "proto",
                "tcp",
                "comment",
                "mikan-addons-v3"
            ]
        );
        assert_eq!(
            d.delete_args(),
            ["--force", "delete", "allow", "in", "on", "mikan-addons-v3", "to", "172.30.0.1", "port", "41991", "proto", "tcp"]
        );
    }

    #[test]
    fn only_our_doors_are_read_from_ufw_status() {
        // allow rules from anywhere into an address and a TCP port on the bridge, nothing else:
        // not other interfaces, denials, outgoing rules, rules for one address, IPv6, UDP, or
        // a port that is not unprivileged
        assert_eq!(
            parse_doors(STATUS, "mikan-addons"),
            [own([172, 18, 0, 1], 21355), own([172, 18, 0, 1], 21355), own([10, 0, 0, 1], 9004)]
        );
        // one bridge's name begins the other's, and neither has the other's doors
        assert_eq!(parse_doors(STATUS, "mikan-addons-v3"), [v3([172, 30, 0, 1], 41990)]);
        assert_eq!(parse_doors("Status: inactive\n", "mikan-addons"), []);
    }

    #[test]
    fn the_firewall_follows_the_bridge() {
        let a = own([172, 18, 0, 1], 21355);
        let moved = own([172, 19, 0, 1], 21355);
        let rerouted = own([172, 18, 0, 1], 31000);
        // a custom addon starts: the door opens
        assert_eq!(firewall_plan(&[], &[a]), [a.allow_args()]);
        // another run: nothing to do (idempotent)
        assert!(firewall_plan(&[a], &[a]).is_empty());
        // the gateway or the port changed: the old rule goes, the new comes
        assert_eq!(firewall_plan(&[a], &[moved]), [a.delete_args(), moved.allow_args()]);
        assert_eq!(firewall_plan(&[a], &[rerouted]), [a.delete_args(), rerouted.allow_args()]);
        // the last custom addon is gone: the door closes, once however many copies there are
        assert_eq!(firewall_plan(&[a, a], &[]), [a.delete_args()]);
        assert!(firewall_plan(&[], &[]).is_empty());
        // a stale rule beside the right one is removed, the right one stays
        assert_eq!(firewall_plan(&[moved, a], &[a]), [moved.delete_args()]);
    }

    #[test]
    fn two_doors_are_kept_each_on_its_own() {
        let [listener, proxy] = net("172.30.0.0/24").doors();
        assert_eq!(firewall_plan(&[], &[listener, proxy]), [listener.allow_args(), proxy.allow_args()]);
        assert!(firewall_plan(&[proxy, listener], &[listener, proxy]).is_empty(), "in whatever order ufw has them");
        // one is missing, or its port moved: the other is left alone
        assert_eq!(firewall_plan(&[listener], &[listener, proxy]), [proxy.allow_args()]);
        let elsewhere = v3([172, 30, 0, 1], 42000);
        assert_eq!(firewall_plan(&[listener, proxy], &[listener, elsewhere]), [proxy.delete_args(), elsewhere.allow_args()]);
        // the subnet moved, and the gateway with it: both go before the new ones come
        let [other_listener, other_proxy] = net("172.29.0.0/24").doors();
        assert_eq!(
            firewall_plan(&[listener, proxy], &[other_listener, other_proxy]),
            [listener.delete_args(), proxy.delete_args(), other_listener.allow_args(), other_proxy.allow_args()]
        );
        // addons v3 are switched off
        assert_eq!(firewall_plan(&[listener, proxy], &[]), [listener.delete_args(), proxy.delete_args()]);
    }
}
