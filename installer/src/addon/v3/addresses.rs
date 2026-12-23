//! Runs of IPv4 addresses as Docker, ip and nft write them. By these the server is searched for
//! whatever else has an address of the bridge of addons v3.

use std::net::Ipv4Addr;

/// The widest private network, 10.0.0.0/8, has this many addresses.
const WIDEST: u32 = 1 << 24;

/// The addresses from the first to the last, which is never before it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Addresses {
    pub(super) first: u32,
    pub(super) last: u32,
}

impl Addresses {
    /// One address alone.
    pub fn of(addr: Ipv4Addr) -> Self {
        let number = u32::from(addr);
        Self { first: number, last: number }
    }

    /// Reads an address (10.0.0.1), a network (10.0.0.0/8) or a range (10.0.0.1-10.0.0.9). None for
    /// anything else, IPv6 too.
    pub fn parse(text: &str) -> Option<Self> {
        let number = |addr: &str| addr.parse::<Ipv4Addr>().ok().map(u32::from);
        if let Some((first, last)) = text.split_once('-') {
            return Some(Self { first: number(first)?, last: number(last)? }).filter(|range| range.first <= range.last);
        }
        let (addr, bits) = text.split_once('/').unwrap_or((text, "32"));
        let bits = bits.parse::<u32>().ok().filter(|bits| *bits <= u32::BITS)?;
        let hosts = u32::MAX.checked_shr(bits).unwrap_or_default();
        let addr = number(addr)?;
        Some(Self { first: addr & !hosts, last: addr | hosts })
    }

    /// Whether the two have an address in common.
    pub fn meet(self, other: Self) -> bool {
        self.first <= other.last && other.first <= self.last
    }

    /// Whether every one of other is among them.
    pub fn hold(self, other: Self) -> bool {
        self.first <= other.first && other.last <= self.last
    }

    /// Whether they are more than a private network has: 0.0.0.0/0, or the halves a VPN cuts it
    /// into. Those name every address and none in particular.
    pub fn are_everywhere(self) -> bool {
        self.last - self.first >= WIDEST
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn some(text: &str) -> Addresses {
        Addresses::parse(text).unwrap_or_else(|| panic!("{text}"))
    }

    #[test]
    fn an_address_a_network_and_a_range_are_read() {
        let range = |first: [u8; 4], last: [u8; 4]| Addresses { first: u32::from_be_bytes(first), last: u32::from_be_bytes(last) };
        for (text, want) in [
            ("10.20.0.7", range([10, 20, 0, 7], [10, 20, 0, 7])),
            ("10.20.0.7/32", range([10, 20, 0, 7], [10, 20, 0, 7])),
            ("172.30.0.0/24", range([172, 30, 0, 0], [172, 30, 0, 255])),
            ("172.19.0.5/16", range([172, 19, 0, 0], [172, 19, 255, 255])),
            ("0.0.0.0/0", range([0, 0, 0, 0], [255, 255, 255, 255])),
            ("172.30.0.7-172.30.0.9", range([172, 30, 0, 7], [172, 30, 0, 9])),
        ] {
            assert_eq!(some(text), want, "{text}");
        }
        for text in [
            "",
            "default",
            "172.30.0.0/33",
            "172.30.0.0/",
            "172.30.0.0/-1",
            "172.30.0/24",
            "172.30.0.7-",
            "172.30.0.9-172.30.0.7",
            "established-related",
            "fd00:30::/64",
            "::ffff:172.30.0.7",
        ] {
            assert_eq!(Addresses::parse(text), None, "{text:?}");
        }
    }

    #[test]
    fn two_meet_when_they_have_an_address_in_common() {
        let bridge = some("172.30.0.0/24");
        for other in
            ["172.30.0.0", "172.30.0.255", "172.30.0.128/25", "172.30.0.0/24", "172.16.0.0/12", "0.0.0.0/0", "172.29.0.1-172.30.0.0"]
        {
            assert!(bridge.meet(some(other)) && some(other).meet(bridge), "{other}");
        }
        for other in ["172.29.255.255", "172.30.1.0", "172.30.1.0/24", "172.29.0.0/16", "10.0.0.0/8", "172.30.1.0-172.30.2.0"] {
            assert!(!bridge.meet(some(other)) && !some(other).meet(bridge), "{other}");
        }
    }

    #[test]
    fn wider_than_a_private_network_is_everywhere() {
        for text in ["0.0.0.0/0", "0.0.0.0/1", "128.0.0.0/1", "160.0.0.0/3", "172.0.0.0/7"] {
            assert!(some(text).are_everywhere(), "{text}");
        }
        for text in ["10.0.0.0/8", "172.16.0.0/12", "172.30.0.1"] {
            assert!(!some(text).are_everywhere(), "{text}");
        }
    }
}
