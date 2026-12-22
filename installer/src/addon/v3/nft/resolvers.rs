//! The name servers the egress proxy asks, for the one way its kernel's rule leaves open into the
//! closed networks: a server's resolver is often on the server itself (127.0.0.53) or in its
//! private network. The proxy is on the server's own network, where Docker gives a container the
//! server's resolv.conf as it is, or one of the engine's dns setting when there is that.

use std::collections::BTreeSet;
use std::fs;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

const RESOLV_CONF: &str = "/etc/resolv.conf";
const DAEMON_JSON: &str = "/etc/docker/daemon.json";

/// How many name servers of a resolv.conf a resolver asks, the first ones.
const ASKED: usize = 3;

/// The name servers of a proxy on this server. A file that is not there says nothing.
pub(super) fn here() -> BTreeSet<IpAddr> {
    let text = |path| fs::read_to_string(path).unwrap_or_default();
    &of_resolv_conf(&text(RESOLV_CONF)) | &of_engine(&text(DAEMON_JSON))
}

/// The name servers of a resolv.conf, as the resolver of a Go program takes them: the first of
/// them that are addresses, and this server when it names none.
fn of_resolv_conf(text: &str) -> BTreeSet<IpAddr> {
    let named = text.lines().filter_map(|line| {
        let mut words = line.split_whitespace();
        words.next().filter(|word| *word == "nameserver")?;
        address(words.next()?)
    });
    let named: BTreeSet<IpAddr> = named.take(ASKED).collect();
    if named.is_empty() { [Ipv4Addr::LOCALHOST.into(), Ipv6Addr::LOCALHOST.into()].into() } else { named }
}

/// The name servers the engine gives every container instead of the server's (dns of daemon.json).
fn of_engine(text: &str) -> BTreeSet<IpAddr> {
    let settings: serde_json::Value = serde_json::from_str(text).unwrap_or_default();
    let named = settings["dns"].as_array().map(Vec::as_slice).unwrap_or_default();
    named.iter().filter_map(|name| address(name.as_str()?)).take(ASKED).collect()
}

/// An address as a packet to it has it: without the interface of a link-local one, and an IPv4 one
/// written as IPv6 as itself.
fn address(text: &str) -> Option<IpAddr> {
    let bare = text.split('%').next()?;
    bare.parse::<IpAddr>().ok().map(|addr| addr.to_canonical())
}

/// Where a server has the name servers it asks: resolv.conf may name systemd's own resolver alone,
/// which asks those of the other file.
const FILES_OF_SERVER: [&str; 2] = ["/etc/resolv.conf", "/run/systemd/resolve/resolv.conf"];

/// The name servers this server and its containers ask on other machines: the bridge must not have
/// their addresses (bridge::room).
pub fn outside() -> BTreeSet<IpAddr> {
    let text = |path| fs::read(path).map(|text| String::from_utf8_lossy(&text).into_owned()).unwrap_or_default();
    let of_server = FILES_OF_SERVER.into_iter().flat_map(|path| of_resolv_conf(&text(path)));
    of_server.chain(of_engine(&text("/etc/docker/daemon.json"))).filter(|addr| !addr.is_loopback()).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ips(list: &[&str]) -> BTreeSet<IpAddr> {
        list.iter().map(|ip| ip.parse().unwrap()).collect()
    }

    #[test]
    fn name_servers_of_a_resolv_conf() {
        let stub = "# This is /run/systemd/resolve/stub-resolv.conf\nnameserver 127.0.0.53\noptions edns0 trust-ad\nsearch .\n";
        assert_eq!(of_resolv_conf(stub), ips(&["127.0.0.53"]));
        let many = "search x\n  nameserver\t10.0.0.2 # ours\nnameserver fe80::1%eth0\nnameserver example.com\nnameserver ::ffff:10.0.0.3\n\
            nameserver 10.0.0.4\n;nameserver 10.0.0.5\nnameservers 10.0.0.6\nnameserver\n";
        assert_eq!(of_resolv_conf(many), ips(&["10.0.0.2", "fe80::1", "10.0.0.3"]), "the first three");
        for none in ["", "nameserver\n", "#nameserver 10.0.0.2\n", "options rotate\n", "nameserver 10.0.0.2; drop\n"] {
            assert_eq!(of_resolv_conf(none), ips(&["127.0.0.1", "::1"]), "{none:?}");
        }
    }

    #[test]
    fn name_servers_of_the_engine() {
        assert_eq!(of_engine(r#"{"log-driver": "local", "dns": ["172.17.0.1", "fd00::53", 5, "x"]}"#), ips(&["172.17.0.1", "fd00::53"]));
        for none in ["", "junk", "{}", "[]", r#"{"dns": "1.1.1.1"}"#, r#"{"dns": []}"#] {
            assert_eq!(of_engine(none), ips(&[]), "{none:?}");
        }
    }
}
