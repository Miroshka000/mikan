//! The addresses the egress proxy connects to in no case, for the kernel's rule by its user
//! (§10.4): those that are on no internet, and the clouds' metadata services. The proxy judges
//! every address itself and knows more of them (internal/egress AddrPolicy); what is here holds
//! when it is wrong.

use std::fmt;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

/// A network: its first address and the bits all of its addresses share with it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(super) struct Network {
    first: IpAddr,
    bits: u8,
}

impl fmt::Display for Network {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}/{}", self.first, self.bits)
    }
}

const fn v4(first: [u8; 4], bits: u8) -> (Ipv4Addr, u8) {
    (Ipv4Addr::new(first[0], first[1], first[2], first[3]), bits)
}

const fn v6(first: [u16; 8], bits: u8) -> Network {
    let [a, b, c, d, e, f, g, h] = first;
    Network { first: IpAddr::V6(Ipv6Addr::new(a, b, c, d, e, f, g, h)), bits }
}

/// The IPv4 networks no host on the internet is in: internal/netaddr Global refuses the same. The
/// bridge's subnet is in one of the private ones, whichever the settings name.
const CLOSED_V4: [(Ipv4Addr, u8); 15] = [
    v4([0, 0, 0, 0], 8),
    v4([10, 0, 0, 0], 8),
    v4([100, 64, 0, 0], 10),
    v4([127, 0, 0, 0], 8),
    // Azure's metadata service, the one that has a public address
    v4([168, 63, 129, 16], 32),
    v4([169, 254, 0, 0], 16),
    v4([172, 16, 0, 0], 12),
    v4([192, 0, 0, 0], 24),
    v4([192, 0, 2, 0], 24),
    v4([192, 168, 0, 0], 16),
    v4([198, 18, 0, 0], 15),
    v4([198, 51, 100, 0], 24),
    v4([203, 0, 113, 0], 24),
    v4([224, 0, 0, 0], 4),
    v4([240, 0, 0, 0], 4),
];

/// The IPv6 networks with hosts of the internet in them: its own addresses, and those a NAT64
/// makes of IPv4 ones. Everything outside is closed: loopback, private and link-local addresses,
/// multicast, the metadata services of AWS and Google.
pub(super) const OPEN_V6: [Network; 2] = [v6([0x2000, 0, 0, 0, 0, 0, 0, 0], 3), v6([0x64, 0xff9b, 0, 0, 0, 0, 0, 0], 96)];

/// Documentation, the one network inside OPEN_V6 that is closed for itself.
const DOCUMENTATION: Network = v6([0x2001, 0xdb8, 0, 0, 0, 0, 0, 0], 32);

/// The closed IPv4 networks, for an ip daddr.
pub(super) fn closed_v4() -> Vec<Network> {
    CLOSED_V4.iter().map(|&(first, bits)| Network { first: first.into(), bits }).collect()
}

/// The closed networks inside OPEN_V6, for an ip6 daddr: one whose address has a closed IPv4 one
/// in it, by 6to4 or by NAT64, leads where that one does.
pub(super) fn closed_v6() -> Vec<Network> {
    let forms = [six_to_four as fn(Ipv4Addr, u8) -> Network, nat64];
    let inside = forms.iter().flat_map(|form| CLOSED_V4.iter().map(|&(first, bits)| form(first, bits)));
    std::iter::once(DOCUMENTATION).chain(inside).collect()
}

/// 2002::/16 with the IPv4 address after it.
fn six_to_four(first: Ipv4Addr, bits: u8) -> Network {
    Network { first: Ipv6Addr::from(0x2002 << 112 | u128::from(first.to_bits()) << 80).into(), bits: 16 + bits }
}

/// 64:ff9b::/96 with the IPv4 address after it.
fn nat64(first: Ipv4Addr, bits: u8) -> Network {
    Network { first: Ipv6Addr::from(0x64_ff9b << 96 | u128::from(first.to_bits())).into(), bits: 96 + bits }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::fixture::net;

    fn holds(network: &Network, addr: IpAddr) -> bool {
        let bits = |addr: IpAddr| match addr {
            IpAddr::V4(a) => (32, u128::from(a.to_bits())),
            IpAddr::V6(a) => (128, a.to_bits()),
        };
        let ((width, first), (of, addr)) = (bits(network.first), bits(addr));
        width == of && first >> (width - u32::from(network.bits)) == addr >> (width - u32::from(network.bits))
    }

    /// Whether the rules of the table reject a connection to addr, as they are written.
    fn closed(addr: &str) -> bool {
        let addr: IpAddr = addr.parse().unwrap();
        let within = |networks: &[Network]| networks.iter().any(|network| holds(network, addr));
        if addr.is_ipv4() { within(&closed_v4()) } else { !within(&OPEN_V6) || within(&closed_v6()) }
    }

    #[test]
    fn closed_are_the_addresses_of_no_internet() {
        for addr in [
            "0.0.0.0",
            "10.1.2.3",
            "100.64.0.1",
            "100.100.100.200",
            "127.0.0.1",
            "127.0.0.53",
            "168.63.129.16",
            "169.254.169.254",
            "172.16.0.1",
            "172.31.255.255",
            "192.0.0.192",
            "192.0.2.1",
            "192.168.1.1",
            "198.18.0.1",
            "224.0.0.251",
            "240.0.0.1",
            "255.255.255.255",
            "::",
            "::1",
            "::127.0.0.1",
            "::ffff:127.0.0.1",
            "100::1",
            "200::1",
            "fc00::1",
            "fd00:ec2::254",
            "fd20:ce::254",
            "fe80::1",
            "fec0::1",
            "ff02::1",
            "2001:db8::1",
            "64:ff9b:1::1",
            // an IPv4 address that is closed, in another's clothes
            "64:ff9b::a9fe:a9fe",
            "64:ff9b::7f00:1",
            "64:ff9b::a83f:8110",
            "2002:7f00:1::1",
            "2002:a9fe:a9fe::1",
            "2002:ac1e:5::1",
        ] {
            assert!(closed(addr), "{addr} is open");
        }
        for addr in [
            "1.1.1.1",
            "9.255.255.255",
            "11.77.0.2",
            "100.63.255.255",
            "100.128.0.0",
            "168.63.129.17",
            "172.15.255.255",
            "172.32.0.0",
            "192.0.1.1",
            "192.169.0.1",
            "223.255.255.255",
            "2606:4700:4700::1111",
            "2001:4860:4860::8888",
            "2001:db9::1",
            "64:ff9b::101:101",
            "2002:101:101::1",
        ] {
            assert!(!closed(addr), "{addr} is closed");
        }
    }

    // The proxy and the panel judge by internal/netaddr: a network or an address that is closed
    // there is closed here too, one added there first of all.
    #[test]
    fn what_the_panel_closes_by_name_is_closed_here() {
        let go = std::fs::read_to_string("../internal/netaddr/netaddr.go").unwrap();
        // the two whose addresses are judged by the IPv4 one inside them
        let judged_inside = ["64:ff9b::", "2002::"];
        let mut seen = 0;
        for call in ["MustParsePrefix(\"", "MustParseAddr(\""] {
            for literal in go.split(call).skip(1).map(|rest| rest.split(['"', '/']).next().unwrap()) {
                assert!(
                    judged_inside.contains(&literal) || closed(literal),
                    "internal/netaddr closes {literal}, the kernel's rule does not"
                );
                seen += 1;
            }
        }
        assert!(seen > 15, "internal/netaddr names its networks another way now: {seen}");
    }

    #[test]
    fn the_bridge_is_closed_whatever_its_subnet() {
        for subnet in ["172.30.0.0/24", "10.7.0.16/28", "192.168.7.0/24", "172.16.0.0/24"] {
            assert!(closed(&net(subnet).gateway.to_string()), "{subnet}");
        }
    }

    // nft takes no set of networks that hold one another.
    #[test]
    fn no_network_is_inside_another() {
        for networks in [closed_v4(), closed_v6(), OPEN_V6.to_vec()] {
            for (i, network) in networks.iter().enumerate() {
                let others = networks.iter().enumerate().filter(|(j, _)| i != *j);
                assert!(others.into_iter().all(|(_, other)| !holds(other, network.first)), "{network}");
            }
        }
    }
}
