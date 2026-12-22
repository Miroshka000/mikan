//! Where on this server a bridge has room. Its subnet must be in no other network of Docker's and
//! in no route: one of the two would lose its packets to the other.

use std::net::Ipv4Addr;
use std::ops::RangeInclusive;

use super::network::Network;
use crate::addon::r#gen::BRIDGE_NAME;
use crate::addon::v3::Subnet;

/// The widest private network, 10.0.0.0/8, has this many addresses. A wider route leads everywhere:
/// the default one, or the halves a VPN cuts it into. The bridge's own is always the narrower.
const WIDEST: u32 = 1 << 24;

/// Addresses something else on this server has.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Taken {
    /// Whose they are, for a sentence: the Docker network shop_default (172.19.0.0/16).
    pub by: String,
    addresses: RangeInclusive<u32>,
}

/// What the networks and the routes of this server have, but for the bridge and its own routes.
/// routes is the text of `ip -4 route show table all`: a VPN keeps its routes in a table of its
/// own, and the addresses of the server itself are in another.
pub fn taken(networks: &[Network], routes: &str) -> Vec<Taken> {
    let others = networks.iter().filter(|network| network.name != BRIDGE_NAME);
    let by_docker = others.flat_map(|network| {
        let whose = |subnet: &str| format!("the Docker network {} ({subnet})", network.name);
        // One of IPv6 is no range of IPv4 addresses.
        network.subnets().filter_map(move |subnet| Some(Taken { by: whose(subnet), addresses: addresses(subnet)? }))
    });
    by_docker.chain(routes.lines().filter_map(route)).collect()
}

/// What a line of the routes has: `[type] <network> … dev <interface> …`. None for the bridge's
/// own and for one that leads everywhere; a line that leads nowhere (unreachable, blackhole,
/// prohibit, throw) keeps addresses from leaving the server, which is no network of it.
fn route(line: &str) -> Option<Taken> {
    let words: Vec<&str> = line.split_whitespace().collect();
    let to = match words.first()? {
        &("unicast" | "local" | "broadcast" | "multicast" | "anycast") => words.get(1)?,
        to => to,
    };
    let dev = words.iter().position(|word| *word == "dev").and_then(|at| words.get(at + 1));
    if dev == Some(&BRIDGE_NAME) {
        return None;
    }
    let addresses = addresses(to).filter(|range| range.end() - range.start() < WIDEST)?;
    let by = dev.map_or_else(|| format!("the route {to}"), |dev| format!("the route {to} dev {dev}"));
    Some(Taken { by, addresses })
}

/// What has an address of subnet as well, the first of it.
pub fn in_the_way(subnet: Subnet, taken: &[Taken]) -> Option<&Taken> {
    let own = subnet.addresses();
    taken.iter().find(|other| other.addresses.start() <= own.end() && own.start() <= other.addresses.end())
}

/// The first place where nothing is in the way: below the usual one, then in 10.0.0.0/8 from its
/// far end, as hosters and VPNs begin at the near one.
pub fn free_subnet(taken: &[Taken]) -> Option<Subnet> {
    let near = (16..30).rev().map(|n| format!("172.{n}.0.0/24"));
    let far = (0..=255).rev().map(|n| format!("10.{n}.0.0/24"));
    near.chain(far).filter_map(|text| Subnet::parse(&text).ok()).find(|subnet| in_the_way(*subnet, taken).is_none())
}

/// The addresses of an IPv4 network as Docker and ip write it, or of a single address.
fn addresses(text: &str) -> Option<RangeInclusive<u32>> {
    let (addr, bits) = text.split_once('/').unwrap_or((text, "32"));
    let addr = u32::from(addr.parse::<Ipv4Addr>().ok()?);
    let bits = bits.parse::<u32>().ok().filter(|bits| *bits <= u32::BITS)?;
    let hosts = u32::MAX.checked_shr(bits).unwrap_or_default();
    Some(addr & !hosts..=addr | hosts)
}

#[cfg(test)]
mod tests {
    use super::super::fixture::{INSPECTED, OTHERS, ROUTES};
    use super::super::network::parse;
    use super::*;

    fn subnet(text: &str) -> Subnet {
        Subnet::parse(text).unwrap()
    }

    fn by_routes(routes: &str) -> Vec<Taken> {
        taken(&[], routes)
    }

    #[test]
    fn an_ipv4_network_is_a_range_of_addresses() {
        let range = |first: [u8; 4], last: [u8; 4]| Some(u32::from(Ipv4Addr::from(first))..=u32::from(Ipv4Addr::from(last)));
        for (text, want) in [
            ("172.30.0.0/24", range([172, 30, 0, 0], [172, 30, 0, 255])),
            ("10.0.0.0/8", range([10, 0, 0, 0], [10, 255, 255, 255])),
            ("10.20.0.7", range([10, 20, 0, 7], [10, 20, 0, 7])),
            ("10.20.0.7/32", range([10, 20, 0, 7], [10, 20, 0, 7])),
            ("172.19.0.5/16", range([172, 19, 0, 0], [172, 19, 255, 255])),
            ("0.0.0.0/0", range([0, 0, 0, 0], [255, 255, 255, 255])),
            ("172.30.0.0/33", None),
            ("172.30.0.0/", None),
            ("172.30.0/24", None),
            ("fd00:30::/64", None),
            ("default", None),
            ("", None),
        ] {
            assert_eq!(addresses(text), want, "{text}");
        }
    }

    // The bridge is in Docker's list and in the routes too: it is not in its own way.
    #[test]
    fn what_a_server_has_is_read_without_the_bridge() {
        let networks = parse(&format!("{INSPECTED}\n{OTHERS}")).unwrap();
        let found: Vec<String> = taken(&networks, ROUTES).into_iter().map(|t| t.by).collect();
        assert_eq!(
            found,
            [
                "the Docker network bridge (172.17.0.0/16)",
                "the Docker network shop_default (172.19.0.0/16)",
                "the Docker network lan (192.168.1.0/24)",
                "the route 10.20.0.0/16 dev enp7s0",
                "the route 10.20.0.1 dev enp7s0",
                "the route 172.17.0.0/16 dev docker0",
                "the route 172.19.0.0/16 dev br-efef050479db",
                "the route 203.0.113.0/24 dev eth0",
                "the route 10.20.0.7 dev enp7s0",
                "the route 10.20.0.255 dev enp7s0",
                "the route 127.0.0.0/8 dev lo",
                "the route 127.0.0.1 dev lo",
                "the route 127.255.255.255 dev lo",
            ]
        );
    }

    #[test]
    fn a_network_or_a_route_with_an_address_of_the_subnet_is_in_the_way() {
        let usual = subnet("172.30.0.0/24");
        for route in [
            "172.30.0.0/16 dev br-0 proto kernel scope link src 172.30.0.1",
            "172.16.0.0/12 via 10.20.0.1 dev enp7s0",
            "172.0.0.0/8 via 10.20.0.1 dev enp7s0",
            "172.30.0.0/24 dev tun0",
            "172.30.0.128/25 dev tun0",
            "172.30.0.255 dev tun0",
            "local 172.30.0.0 dev lo table local proto kernel scope host src 172.30.0.0",
            "172.16.0.0/12 proto static",
            "10.0.0.0/8 dev tun0\n172.30.0.9 dev tun0 table 220 proto static",
        ] {
            assert!(in_the_way(usual, &by_routes(route)).is_some(), "{route}");
        }
        for route in [
            "172.29.0.0/16 dev br-0",
            "172.30.1.0/24 dev tun0",
            "172.29.255.255 dev tun0",
            // the ways everywhere: the bridge's own route is the narrower one
            "default via 203.0.113.1 dev eth0",
            "0.0.0.0/1 via 10.8.0.1 dev tun0\n128.0.0.0/1 via 10.8.0.1 dev tun0",
            "160.0.0.0/3 via 10.8.0.1 dev tun0",
            // a server that keeps private addresses from leaving it has no such network
            "unreachable 172.16.0.0/12 metric 1024\nblackhole 172.30.0.0/16\nprohibit 172.30.0.0/24",
            // the bridge's own
            "172.30.0.0/24 dev mikan-addons-v3 proto kernel scope link src 172.30.0.1 linkdown",
            "",
        ] {
            assert_eq!(in_the_way(usual, &by_routes(route)), None, "{route}");
        }
        let networks = parse(&OTHERS.replace("172.19.0.0/16", "172.30.0.0/16")).unwrap();
        assert_eq!(in_the_way(usual, &taken(&networks, "")).unwrap().by, "the Docker network shop_default (172.30.0.0/16)");
        assert_eq!(in_the_way(subnet("172.29.0.0/24"), &taken(&networks, "")), None);
    }

    #[test]
    fn the_next_free_place_is_below_the_usual_one_then_at_the_far_end_of_10() {
        let free = |routes: &str| free_subnet(&by_routes(routes)).map(|s| s.to_string());
        assert_eq!(free("").as_deref(), Some("172.29.0.0/24"));
        assert_eq!(free("172.29.0.0/16 dev br-1\n172.28.0.0/16 dev br-2").as_deref(), Some("172.27.0.0/24"));
        assert_eq!(free("172.16.0.0/12 dev tun0").as_deref(), Some("10.255.0.0/24"));
        assert_eq!(free("172.16.0.0/12 dev tun0\n10.255.0.64/26 dev tun1").as_deref(), Some("10.254.0.0/24"));
        assert_eq!(free("172.16.0.0/12 dev tun0\n10.128.0.0/9 dev tun1").as_deref(), Some("10.127.0.0/24"));
        assert_eq!(free("172.16.0.0/12 dev tun0\n10.0.0.0/8 dev tun1"), None);
    }
}
