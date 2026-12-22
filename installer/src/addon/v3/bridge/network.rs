//! What Docker says of its networks (`docker network inspect`), and whether one is the bridge
//! mikan makes for addons v3.

use std::collections::BTreeMap;

use anyhow::{Context, Result};
use serde::Deserialize;

use crate::addon::r#gen::BRIDGE_NAME;
use crate::addon::v3::Net;

pub const DRIVER: &str = "bridge";

/// The options mikan gives the bridge: its interface has the network's name, which the tables of
/// nftables and ufw's doors go by, no container reaches another, and none leaves under the
/// server's address.
pub const OPTIONS: [(&str, &str); 3] = [
    ("com.docker.network.bridge.name", BRIDGE_NAME),
    ("com.docker.network.bridge.enable_icc", "false"),
    ("com.docker.network.bridge.enable_ip_masquerade", "false"),
];

/// The options Docker writes into a network by itself (seen in 29), and the values they have here.
const OF_DOCKER: [(&str, &str); 2] = [("com.docker.network.enable_ipv4", "true"), ("com.docker.network.enable_ipv6", "false")];

/// The options an admin gives every network in default-network-opts of daemon.json, for a hoster's
/// small MTU or to publish ports on loopback. The bridge reaches this server alone and publishes
/// nothing, so to it they mean nothing.
const HARMLESS: [&str; 2] = ["com.docker.network.driver.mtu", "com.docker.network.bridge.host_binding_ipv4"];

/// The name Docker keeps the reserved address under, that of the DNS server nobody is (Net::stub).
pub const STUB: &str = "dns-stub";

/// A network of Docker's, as far as the bridge and its neighbours go. What decides whether it is
/// the bridge is never left to a default: a text without it does not read.
#[derive(Deserialize, Debug, Clone)]
#[serde(rename_all = "PascalCase")]
pub struct Network {
    pub name: String,
    driver: String,
    internal: bool,
    #[serde(rename = "EnableIPv6")]
    enable_ipv6: bool,
    #[serde(rename = "IPAM")]
    ipam: Ipam,
    options: Option<BTreeMap<String, String>>,
    containers: Option<BTreeMap<String, Attached>>,
}

/// Where a network's addresses come from.
#[derive(Deserialize, Debug, Clone)]
#[serde(rename_all = "PascalCase")]
struct Ipam {
    driver: String,
    /// None for the networks without addresses of their own: host and none.
    config: Option<Vec<Pool>>,
}

#[derive(Deserialize, Debug, Clone, Default)]
#[serde(rename_all = "PascalCase", default)]
struct Pool {
    subnet: String,
    #[serde(rename = "IPRange")]
    ip_range: String,
    gateway: String,
    auxiliary_addresses: BTreeMap<String, String>,
}

/// A running container on a network.
#[derive(Deserialize, Debug, Clone, PartialEq, Eq)]
#[serde(rename_all = "PascalCase")]
pub struct Attached {
    pub name: String,
    /// With the length of the network's prefix: 172.30.0.2/24.
    #[serde(rename = "IPv4Address")]
    ipv4_address: String,
}

impl Attached {
    /// Its address on the network, "" when it has none.
    pub fn addr(&self) -> &str {
        self.ipv4_address.split('/').next().unwrap_or_default()
    }
}

/// The networks in the text of `docker network inspect --format '{{json .}}'`, one on a line.
pub fn parse(text: &str) -> Result<Vec<Network>> {
    text.lines().filter(|l| !l.trim().is_empty()).map(|l| serde_json::from_str(l).context("docker network inspect is malformed")).collect()
}

impl Network {
    /// The subnets, as Docker writes them.
    pub fn subnets(&self) -> impl Iterator<Item = &str> {
        self.ipam.config.iter().flatten().map(|pool| pool.subnet.as_str())
    }

    pub fn containers(&self) -> impl Iterator<Item = &Attached> {
        self.containers.iter().flat_map(BTreeMap::values)
    }

    /// In what this network is not the one mikan makes for net, each a clause of a sentence; none
    /// when it is that one. The set of its options is closed: one that mikan does not know may
    /// open the containers to others (gateway_mode_ipv4, trusted_host_interfaces).
    pub fn faults(&self, net: &Net) -> Vec<String> {
        let mut faults = Vec::new();
        if self.driver != DRIVER {
            faults.push(format!("its driver is {}", self.driver));
        }
        if !self.internal {
            faults.push("it has a way out: it is not internal".to_owned());
        }
        if self.enable_ipv6 {
            faults.push("it has IPv6".to_owned());
        }
        faults.extend(self.ipam.faults(net));
        faults.extend(option_faults(self.options.as_ref().unwrap_or(&BTreeMap::new())));
        faults
    }
}

impl Ipam {
    fn faults(&self, net: &Net) -> Vec<String> {
        let mut faults = Vec::new();
        // Another giver of addresses (a plugin) need not keep to those mikan names.
        if self.driver != "default" {
            faults.push(format!("its addresses are given by {}", self.driver));
        }
        match self.config.as_deref().unwrap_or_default() {
            [] => faults.push("it has no subnet".to_owned()),
            [pool] => faults.extend(pool.faults(net)),
            pools => faults.push(format!("it has {} subnets", pools.len())),
        }
        faults
    }
}

impl Pool {
    fn faults(&self, net: &Net) -> Vec<String> {
        let mut faults = Vec::new();
        if self.subnet != net.subnet.to_string() {
            // The rest follows from the subnet.
            return vec![format!("its subnet is {}", self.subnet)];
        }
        if self.gateway.is_empty() {
            faults.push("it has no gateway".to_owned());
        } else if self.gateway != net.gateway.to_string() {
            faults.push(format!("its gateway is {}", self.gateway));
        }
        if !self.ip_range.is_empty() {
            faults.push(format!("Docker gives addresses of {} alone", self.ip_range));
        }
        if self.auxiliary_addresses != BTreeMap::from([(STUB.to_owned(), net.stub.to_string())]) {
            faults.push(format!("{} is not reserved for the DNS server nobody is", net.stub));
        }
        faults
    }
}

fn option_faults(options: &BTreeMap<String, String>) -> Vec<String> {
    let wrong = OPTIONS.iter().filter_map(|(key, value)| match options.get(*key) {
        None => Some(format!("{key} is not set")),
        Some(other) if other != value => Some(format!("{key} is {other}, not {value}")),
        Some(_) => None,
    });
    let known = |key: &str, value: &str| {
        OPTIONS.iter().any(|(ours, _)| *ours == key) || OF_DOCKER.contains(&(key, value)) || HARMLESS.contains(&key)
    };
    let foreign = options.iter().filter(|(key, value)| !known(key, value)).map(|(key, value)| format!("it has the option {key}={value}"));
    wrong.chain(foreign).collect()
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};

    use super::super::fixture::{INSPECTED, INSPECTED_BEFORE_28, OTHERS};
    use super::*;
    use crate::addon::v3::fixture::net;

    fn faults(network: &Value) -> Vec<String> {
        let [network] = &parse(&network.to_string()).unwrap()[..] else { panic!("one network") };
        network.faults(&net("172.30.0.0/24"))
    }

    /// The bridge as Docker tells of it, with one thing changed.
    fn with(change: impl FnOnce(&mut Value)) -> Vec<String> {
        let mut network: Value = serde_json::from_str(INSPECTED).unwrap();
        change(&mut network);
        faults(&network)
    }

    #[test]
    fn the_bridge_mikan_makes_has_no_fault() {
        for text in [INSPECTED, INSPECTED_BEFORE_28] {
            assert_eq!(faults(&serde_json::from_str(text).unwrap()), Vec::<String>::new());
        }
    }

    // Each thing that would let an addon out, or let another in, is a fault of its own.
    #[test]
    fn a_network_made_otherwise_is_not_the_bridge() {
        type Change = fn(&mut Value);
        let cases: [(&str, Change, &str); 21] = [
            ("driver", |n| n["Driver"] = "macvlan".into(), "its driver is macvlan"),
            ("a way out", |n| n["Internal"] = false.into(), "it has a way out: it is not internal"),
            ("IPv6", |n| n["EnableIPv6"] = true.into(), "it has IPv6"),
            ("another subnet", |n| n["IPAM"]["Config"][0]["Subnet"] = "172.30.1.0/24".into(), "its subnet is 172.30.1.0/24"),
            ("a wider subnet", |n| n["IPAM"]["Config"][0]["Subnet"] = "172.30.0.0/16".into(), "its subnet is 172.30.0.0/16"),
            ("no subnet", |n| n["IPAM"]["Config"] = Value::Null, "it has no subnet"),
            ("no subnet either", |n| n["IPAM"]["Config"] = json!([]), "it has no subnet"),
            (
                "a second subnet",
                |n| n["IPAM"]["Config"].as_array_mut().unwrap().push(json!({"Subnet": "fd00:30::/64", "Gateway": "fd00:30::1"})),
                "it has 2 subnets",
            ),
            ("another gateway", |n| n["IPAM"]["Config"][0]["Gateway"] = "172.30.0.2".into(), "its gateway is 172.30.0.2"),
            ("no gateway", |n| drop(n["IPAM"]["Config"][0].as_object_mut().unwrap().remove("Gateway")), "it has no gateway"),
            (
                "a range of addresses to give",
                |n| n["IPAM"]["Config"][0]["IPRange"] = "172.30.0.128/25".into(),
                "Docker gives addresses of 172.30.0.128/25 alone",
            ),
            (
                "no reserved address",
                |n| drop(n["IPAM"]["Config"][0].as_object_mut().unwrap().remove("AuxiliaryAddresses")),
                "172.30.0.254 is not reserved for the DNS server nobody is",
            ),
            (
                "another reserved address",
                |n| n["IPAM"]["Config"][0]["AuxiliaryAddresses"] = json!({"dns-stub": "172.30.0.253"}),
                "172.30.0.254 is not reserved for the DNS server nobody is",
            ),
            ("another giver of addresses", |n| n["IPAM"]["Driver"] = "dhcp".into(), "its addresses are given by dhcp"),
            (
                "traffic between containers",
                |n| n["Options"]["com.docker.network.bridge.enable_icc"] = "true".into(),
                "com.docker.network.bridge.enable_icc is true, not false",
            ),
            (
                "masquerade",
                |n| n["Options"]["com.docker.network.bridge.enable_ip_masquerade"] = "true".into(),
                "com.docker.network.bridge.enable_ip_masquerade is true, not false",
            ),
            (
                "another interface",
                |n| n["Options"]["com.docker.network.bridge.name"] = "br-addons".into(),
                "com.docker.network.bridge.name is br-addons, not mikan-addons-v3",
            ),
            (
                "an option left to Docker",
                |n| drop(n["Options"].as_object_mut().unwrap().remove("com.docker.network.bridge.enable_icc")),
                "com.docker.network.bridge.enable_icc is not set",
            ),
            (
                "containers reached by a route",
                |n| n["Options"]["com.docker.network.bridge.gateway_mode_ipv4"] = "routed".into(),
                "it has the option com.docker.network.bridge.gateway_mode_ipv4=routed",
            ),
            (
                "interfaces that reach the containers",
                |n| n["Options"]["com.docker.network.bridge.trusted_host_interfaces"] = "eth0".into(),
                "it has the option com.docker.network.bridge.trusted_host_interfaces=eth0",
            ),
            (
                "Docker's own option with another value",
                |n| n["Options"]["com.docker.network.enable_ipv6"] = "true".into(),
                "it has the option com.docker.network.enable_ipv6=true",
            ),
        ];
        for (what, change, fault) in cases {
            assert_eq!(with(change), [fault], "{what}");
        }
        let bare = with(|n| n["Options"] = Value::Null);
        assert_eq!(bare.len(), 3, "a network without options has none of the three: {bare:?}");
    }

    // default-network-opts of the daemon go into every network that is made. These two are common,
    // and to containers with no port published neither changes anything.
    #[test]
    fn harmless_defaults_of_the_daemon_are_no_fault() {
        let made = with(|n| {
            n["Options"]["com.docker.network.driver.mtu"] = "1450".into();
            n["Options"]["com.docker.network.bridge.host_binding_ipv4"] = "127.0.0.1".into();
        });
        assert_eq!(made, Vec::<String>::new());
    }

    // What decides is never taken for granted: a text without it is no network.
    #[test]
    fn a_text_that_leaves_something_out_is_refused() {
        assert_eq!(parse("").unwrap().len(), 0);
        assert_eq!(parse("\n").unwrap().len(), 0);
        for field in ["Name", "Driver", "Internal", "EnableIPv6", "IPAM"] {
            let mut network: Value = serde_json::from_str(INSPECTED).unwrap();
            network.as_object_mut().unwrap().remove(field).unwrap();
            assert!(parse(&network.to_string()).is_err(), "{field}");
        }
        assert!(parse("[]").is_err());
        assert!(parse("Error response from daemon: network mikan-addons-v3 not found").is_err());
    }

    #[test]
    fn the_other_networks_of_a_server_are_read() {
        let networks = parse(OTHERS).unwrap();
        assert_eq!(networks.iter().map(|n| n.name.as_str()).collect::<Vec<_>>(), ["bridge", "host", "none", "shop_default", "lan"]);
        for network in &networks {
            assert!(!network.faults(&net("172.30.0.0/24")).is_empty(), "{}", network.name);
        }
    }
}
