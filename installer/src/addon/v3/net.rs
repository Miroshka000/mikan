//! The bridge of addons v3 as the settings have it.

use std::net::Ipv4Addr;

use anyhow::{Context, Result, bail};

use super::Subnet;
use crate::addon::firewall::Door;
use crate::addon::r#gen::{BRIDGE_NAME, BRIDGE_SUBNET, Bridge, EGRESS_UID};
use crate::config::{self, ADDONS_PORT, ADDONS_SUBNET, Config, EGRESS_PORT};

/// The bridge of addons v3 and what its containers reach on it (§10.1, §10.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Net {
    /// The network's name in Docker and its interface's on the server, which are one.
    pub iface: &'static str,
    pub subnet: Subnet,
    /// Its first address: the panel's listener and the egress proxy are there.
    pub gateway: Ipv4Addr,
    /// The last address before the broadcast one: the DNS server the containers are given, where
    /// nobody answers (§10.3). It is reserved in Docker's network, so that nobody ever does.
    pub stub: Ipv4Addr,
    /// The panel's listener for addons, on the gateway and on 127.0.0.1.
    pub listen_port: u16,
    /// The egress proxy, on the gateway.
    pub egress_port: u16,
    /// The proxy's user, which nothing else on the server has: the kernel's rule is by it.
    pub egress_uid: u32,
}

impl Net {
    /// The bridge as a panel's settings have it, whether the switch is on or not. The subnet has a
    /// usual value; the ports have none, as switching addons v3 on draws two that are free.
    pub fn from_config(config: &Config) -> Result<Self> {
        let subnet = Subnet::parse(config.get(ADDONS_SUBNET).unwrap_or(BRIDGE_SUBNET))?;
        let (listen_port, egress_port) = (port(config, ADDONS_PORT)?, port(config, EGRESS_PORT)?);
        if listen_port == egress_port {
            bail!("{ADDONS_PORT} and {EGRESS_PORT} are the same port, {listen_port}: the panel and the proxy need one each");
        }
        Ok(Self {
            iface: BRIDGE_NAME,
            subnet,
            gateway: subnet.gateway(),
            stub: subnet.stub(),
            listen_port,
            egress_port,
            egress_uid: EGRESS_UID,
        })
    }

    /// What ufw has to let the containers reach (addon::firewall): the panel's listener and the
    /// egress proxy, and nothing else of the server.
    pub fn doors(&self) -> [Door; 2] {
        [self.listen_port, self.egress_port].map(|port| Door { iface: self.iface, gateway: self.gateway, port })
    }

    /// The bridge as state.json tells the panel of it.
    pub(super) fn in_state(&self) -> Bridge {
        Bridge {
            subnet: self.subnet.to_string(),
            gateway: self.gateway.to_string(),
            stub: self.stub.to_string(),
            listen_port: self.listen_port,
            egress_port: self.egress_port,
        }
    }
}

fn port(config: &Config, key: &str) -> Result<u16> {
    let value = config.get(key).with_context(|| format!("{key} is not set in {}", config::FILE))?;
    value.parse().with_context(|| format!("{key}: {value:?} is not a port"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn settings(lines: &str) -> Config {
        Config::from_env_text("x", lines).unwrap()
    }

    #[test]
    fn the_net_is_made_of_the_settings() {
        let usual = Net::from_config(&settings("MIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41991\n")).unwrap();
        assert_eq!(
            usual,
            Net {
                iface: "mikan-addons-v3",
                subnet: Subnet::parse("172.30.0.0/24").unwrap(),
                gateway: Ipv4Addr::new(172, 30, 0, 1),
                stub: Ipv4Addr::new(172, 30, 0, 254),
                listen_port: 41990,
                egress_port: 41991,
                egress_uid: 65533,
            }
        );
        assert!(usual.iface.len() < 16, "an interface's name has 15 bytes at most");
        let own =
            Net::from_config(&settings("MIKAN_ADDONS_SUBNET=10.7.0.16/28\nMIKAN_ADDONS_PORT=2000\nMIKAN_EGRESS_PORT=2001\n")).unwrap();
        assert_eq!((own.gateway, own.stub), (Ipv4Addr::new(10, 7, 0, 17), Ipv4Addr::new(10, 7, 0, 30)));
        assert_eq!(
            own.in_state(),
            Bridge {
                subnet: "10.7.0.16/28".into(),
                gateway: "10.7.0.17".into(),
                stub: "10.7.0.30".into(),
                listen_port: 2000,
                egress_port: 2001
            }
        );
    }

    // There is no port to fall back to: one that is not free on this server would be somebody's.
    #[test]
    fn no_net_without_two_ports() {
        for (lines, want) in [
            ("", "MIKAN_ADDONS_PORT is not set in config.json"),
            ("MIKAN_ADDONS_PORT=41990\n", "MIKAN_EGRESS_PORT is not set in config.json"),
            ("MIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41990\n", "are the same port, 41990"),
        ] {
            let e = format!("{:#}", Net::from_config(&settings(lines)).unwrap_err());
            assert!(e.contains(want), "{e}");
        }
    }
}
