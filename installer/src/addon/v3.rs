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
//!   enable          the switch turned on and off, with all that is made for addons v3
//!   Net, Subnet     the bridge: its subnet, the gateway, the two ports on it, from the settings
//!   bridge          the same in Docker: made once, and held to what mikan makes at every use
//!   state           the installations this host keeps, with the other keys of v3 in state.json
//!   alloc           the address, the user and the epoch of an installation
//!   creds           its tokens, and the files it reads them from
//!   want            what the panel wants this host to run
//!   build           what a build is run by, from its manifest
//!   image           the image of a container: its size, the room for it, its VOLUMEs
//!   local_build     mikan addon build: an image of the admin's own, made on this server
//!   compose         the compose file of the containers
//!   engine          Docker, as far as the containers need it
//!   runner          the steps of a start and of a stop, in their order
//!   handshake       the panel's word that a build is up
//!   failure         why a build does not run, as the panel is told it
//!   apply           want.json made true: starts and their handshakes, the way back, stops, removals
//!   resume          every container taken down, and brought up again as it was
//!   before          the builds others took the place of and that may still be gone back to
//!   rotate, list    mikan addon rotate, and what mikan addon list shows
//!   nft             the nftables tables that isolate the bridge
//!   stops           the installations held stopped: their marks, and the drops of the marks
//!   stop            the emergency stop, which waits for nothing: the panel's, the admin's and the
//!                   host's own
//!   guard           the tables put back when they are gone, or no container running
//!   watch           the guard at work on every change of the ruleset
//!   health          the host's own check of every minute: the tables, the crashes, health.json
//!   boot            mikan addon net up: the tables, the bridge and the containers after a boot
//!   report          the files this host writes for the panel
//!   features        what this host was seen to do, for the panel (host_features)
//!   support         what a server has to have for addons v3
//!   trust           the signed documents
//!   catalog         the catalog of the official addons and the registry, read by the host itself
//!   api_range       whether an addon is made for the addon API of this build
//!
//! What must not wait for the shared lock (crate::lock), an emergency stop first of all, goes by a
//! narrow one, stops::LOCK. A build is started under the shared one, on the bridge that has just
//! been held to what mikan makes, and the state is written before the container is: the panel must
//! know the epoch and the credentials by the first handshake.

use crate::config::{ADDONS_V3, Config, Kind};

mod addresses;
pub mod alloc;
mod api_range;
pub mod apply;
mod before;
pub mod boot;
pub mod bridge;
mod build;
pub mod catalog;
pub mod compose;
pub mod creds;
pub mod enable;
pub mod engine;
mod failure;
mod faults;
pub mod features;
#[cfg(test)]
pub mod fixture;
mod guard;
mod handshake;
pub mod health;
pub mod image;
pub mod list;
pub mod local_build;
mod net;
pub mod nft;
mod report;
pub mod resume;
pub mod rotate;
mod runner;
mod sound;
pub mod state;
pub mod stop;
pub mod stops;
mod subnet;
pub mod support;
pub mod trust;
pub mod want;
pub mod watch;

pub use addresses::Addresses;
pub use net::Net;
pub use subnet::Subnet;

/// Whether addons v3 run on the server of these settings: a panel, with its own node or without,
/// whose MIKAN_ADDONS_V3 is "on". Any other value is off, and a node has no addons.
pub fn enabled(config: &Config) -> bool {
    config.kind() != Kind::Node && config.get(ADDONS_V3) == Some("on")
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
