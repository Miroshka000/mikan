//! Addons of protocol 3 on this host: containers on a bridge of their own, each with its own
//! address and its own user, that reach the panel's listener and the egress proxy on the
//! bridge's gateway and nothing else; and processes of the admin's on 127.0.0.1.
//!
//! Until the settings say MIKAN_ADDONS_V3=on none of this is here: no bridge, no table, no unit,
//! no key and no file. Every part asks enabled() before it makes anything, and a server without
//! the switch works as it did before addons v3.
//!
//! What the parts share:
//!
//!   enabled         the switch
//!   Net, Subnet     the bridge: its subnet, the gateway, the two ports on it, from the settings
//!   bridge          the same in Docker: made once, and held to what mikan makes at every use
//!   state           the installations this host keeps, with the other keys of v3 in state.json
//!   alloc           the address, the user and the epoch of an installation
//!   health          what the host's own check of every minute found, for the panel and mikan doctor
//!   support         what a server has to have for addons v3
//!   trust           the signed documents
//!
//! A build is started under the shared lock (crate::lock), on the bridge that has just been held
//! to what mikan makes, and the state is written before the container is: the panel must know the
//! epoch and the credentials by the first handshake.
//!
//!   let net = Net::from_config(&config)?;
//!   bridge::ensure(&net)?;
//!   let mut host = state::load(Path::new(DIR), &net)?;
//!   let place = alloc::assign(&mut host, iid)?;
//!   let epoch = alloc::next_epoch(&mut host, iid);
//!   host.v3.installs.insert(iid.to_owned(), StateInstall { addr: place.addr.to_string(), .. });
//!   state::save(&mut host)?;

use crate::config::{ADDONS_V3, Config, Kind};

mod addresses;
pub mod alloc;
pub mod bridge;
#[cfg(test)]
pub mod fixture;
pub mod health;
mod net;
mod sound;
pub mod state;
mod subnet;
pub mod support;
mod trust;

pub use addresses::Addresses;
pub use net::Net;
pub use subnet::Subnet;

/// Whether addons v3 run on the server of these settings: a panel, with its own node or without,
/// whose MIKAN_ADDONS_V3 is "on". Any other value is off, and a node has no addons.
pub fn enabled(config: &Config) -> bool {
    config.kind() != Kind::Node && config.get(ADDONS_V3) == Some("on")
}

/// The name of an installation's container (§11.1).
pub fn container_name(iid: &str) -> String {
    format!("mikan-addon-{iid}")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn settings(lines: &str) -> Config {
        Config::from_env_text("x", lines).unwrap()
    }

    #[test]
    fn only_on_switches_addons_v3_on_and_only_for_a_panel() {
        assert!(enabled(&settings("MIKAN_ADDONS_V3=on\n")));
        assert!(enabled(&settings("MIKAN_ADDONS_V3=on\nMIKAN_LOCAL_NODE=off\n")), "a panel alone has addons too");
        for off in
            ["", "MIKAN_ADDONS_V3=\n", "MIKAN_ADDONS_V3=off\n", "MIKAN_ADDONS_V3=1\n", "MIKAN_ADDONS_V3=ON\n", "MIKAN_ADDONS_V3=true\n"]
        {
            assert!(!enabled(&settings(off)), "{off:?}");
        }
        assert!(!enabled(&settings("MIKAN_MODE=node\nMIKAN_ADDONS_V3=on\n")), "a node has no addons");
    }
}
