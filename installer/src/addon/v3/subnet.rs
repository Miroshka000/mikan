//! The subnet of the bridge of addons v3 (§10.1) and what each of its addresses is for.

#![cfg_attr(not(test), expect(dead_code, reason = "the settings hold a subnet to its form, the bridge is a later part of step 6 (§19)"))]

use std::fmt;
use std::net::Ipv4Addr;
use std::ops::{Range, RangeInclusive};

use anyhow::{Context, Result};

use crate::addon::r#gen::BRIDGE_SUBNET_BITS;

/// A private IPv4 network of /24 to /28, the ones the panel takes too (MIKAN_ADDONS_SUBNET,
/// internal/panel/config): it gives the addresses of this network none of the trust private ones
/// have, so a wider network would take that from the admin's own.
///
/// Its addresses by number: 0 is the network, 1 the gateway, then the containers', the last but
/// one the DNS server nobody answers at, the last one for broadcasts.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Subnet {
    network: Ipv4Addr,
    bits: u8,
}

impl Subnet {
    /// Reads a network in the one form the settings, Docker and the panel all write: 172.30.0.0/24,
    /// with no bit of a host, no sign and no leading zero.
    pub fn parse(text: &str) -> Result<Self> {
        Self::read(text).with_context(|| {
            format!("{text:?} is not a private IPv4 network of /{} to /{}", BRIDGE_SUBNET_BITS.min, BRIDGE_SUBNET_BITS.max)
        })
    }

    fn read(text: &str) -> Option<Self> {
        let (network, bits) = text.split_once('/')?;
        let subnet = Self { network: network.parse().ok()?, bits: bits.parse().ok()? };
        let fits = (BRIDGE_SUBNET_BITS.min..=BRIDGE_SUBNET_BITS.max).contains(&subnet.bits) && subnet.network.is_private();
        (fits && u32::from(subnet.network) % subnet.size() == 0 && subnet.to_string() == text).then_some(subnet)
    }

    /// How many addresses it has, with those no container gets.
    fn size(self) -> u32 {
        1 << (32 - u32::from(self.bits))
    }

    /// All of them, as numbers of IPv4.
    pub(super) fn addresses(self) -> RangeInclusive<u32> {
        let first = u32::from(self.network);
        first..=first + (self.size() - 1)
    }

    /// The address of a number below size.
    pub(super) fn address(self, number: u32) -> Ipv4Addr {
        Ipv4Addr::from(u32::from(self.network) | number)
    }

    /// The number of an address of this network, None for any other.
    pub fn number(self, addr: Ipv4Addr) -> Option<u32> {
        u32::from(addr).checked_sub(u32::from(self.network)).filter(|number| *number < self.size())
    }

    pub fn gateway(self) -> Ipv4Addr {
        self.address(1)
    }

    /// The DNS server of the containers, which nobody is (§10.3).
    pub fn stub(self) -> Ipv4Addr {
        self.address(self.size() - 2)
    }

    /// The numbers of the addresses containers get.
    pub fn containers(self) -> Range<u32> {
        2..self.size() - 2
    }
}

impl fmt::Display for Subnet {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}/{}", self.network, self.bits)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::r#gen::BRIDGE_SUBNET;

    fn ip(text: &str) -> Ipv4Addr {
        text.parse().unwrap()
    }

    #[test]
    fn every_address_has_its_use() {
        let usual = Subnet::parse(BRIDGE_SUBNET).unwrap();
        assert_eq!((usual.gateway(), usual.stub()), (ip("172.30.0.1"), ip("172.30.0.254")));
        let given: Vec<Ipv4Addr> = usual.containers().map(|n| usual.address(n)).collect();
        assert_eq!((given.len(), given[0], given[251]), (252, ip("172.30.0.2"), ip("172.30.0.253")));
        let small = Subnet::parse("192.168.7.240/28").unwrap();
        assert_eq!((small.gateway(), small.stub()), (ip("192.168.7.241"), ip("192.168.7.254")));
        assert_eq!(small.addresses(), u32::from(ip("192.168.7.240"))..=u32::from(ip("192.168.7.255")));
        let given: Vec<Ipv4Addr> = small.containers().map(|n| small.address(n)).collect();
        assert_eq!((given.len(), given[0], given[11]), (12, ip("192.168.7.242"), ip("192.168.7.253")));
    }

    #[test]
    fn an_address_has_a_number_in_its_own_network_only() {
        let subnet = Subnet::parse("172.30.0.16/28").unwrap();
        for (addr, number) in [("172.30.0.16", Some(0)), ("172.30.0.18", Some(2)), ("172.30.0.31", Some(15))] {
            assert_eq!(subnet.number(ip(addr)), number, "{addr}");
        }
        for other in ["172.30.0.15", "172.30.0.32", "172.30.1.18", "127.0.0.1", "0.0.0.0", "255.255.255.255"] {
            assert_eq!(subnet.number(ip(other)), None, "{other}");
        }
    }

    // What the host takes the panel takes: TestAddonsSubnetEnv of internal/panel/config refuses the
    // rest, but for blanks around a network and the bits of a host, which only the panel forgives.
    #[test]
    fn a_subnet_has_one_form() {
        for ok in ["172.30.0.0/24", "10.9.8.16/28", "192.168.7.64/26", "172.16.0.0/25", "10.255.255.0/24"] {
            assert_eq!(Subnet::parse(ok).unwrap().to_string(), ok);
        }
        for bad in [
            "",
            "172.30.0.0",
            "172.30.0.0/",
            "/24",
            "172.30.0.1/24",
            "10.9.8.8/28",
            "172.30.0.0/23",
            "172.30.0.0/29",
            "172.16.0.0/12",
            "0.0.0.0/0",
            "203.0.113.0/24",
            "172.32.0.0/24",
            "127.0.0.0/24",
            "100.64.0.0/24",
            "169.254.0.0/24",
            "fd00::/24",
            "fd00:30::/120",
            "::ffff:172.30.0.0/120",
            "172.30.0.0/+24",
            "172.30.0.0/024",
            "172.030.0.0/24",
            "172.30.0/24",
            " 172.30.0.0/24",
            "172.30.0.0/24 ",
            "172.30.0.0/24/24",
            "172.30.0.0/24,172.29.0.0/24",
            "mikan-addons-v3",
        ] {
            let e = Subnet::parse(bad).unwrap_err().to_string();
            assert_eq!(e, format!("{bad:?} is not a private IPv4 network of /24 to /28"));
        }
    }
}
