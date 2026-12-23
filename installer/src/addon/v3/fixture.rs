//! A server with addons v3, for the tests of what keeps and starts them.

use std::fs;
use std::path::PathBuf;

use super::Net;
use super::alloc::Place;
use crate::addon::r#gen::{RuntimeType, StateInstall, Status};
use crate::config::{self, Config};
use crate::testdir::{file, tmpdir};

/// The net of a panel whose bridge has this subnet.
pub fn net(subnet: &str) -> Net {
    let settings = format!("MIKAN_ADDONS_SUBNET={subnet}\nMIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41991\n");
    Net::from_config(&Config::from_env_text("x", &settings).unwrap()).unwrap()
}

/// The files of a panel's server, in a directory of the test's own, with addons v3 switched on and
/// no addon yet; and its net.
#[track_caller]
pub fn server(name: &str, subnet: &str) -> (PathBuf, Net) {
    let root = tmpdir(name);
    file(
        &root,
        config::FILE,
        &format!(r#"{{"MIKAN_ADDONS_V3":"on","MIKAN_ADDONS_SUBNET":"{subnet}","MIKAN_ADDONS_PORT":"41990","MIKAN_EGRESS_PORT":"41991"}}"#),
    );
    fs::create_dir_all(root.join("data/panel")).unwrap();
    (root, net(subnet))
}

/// The entry of a container that runs at place in this epoch.
pub fn container(place: Place, epoch: u64) -> StateInstall {
    StateInstall {
        runtime: Some(RuntimeType::Container),
        uid: place.uid,
        owner: String::new(),
        addr: place.addr.to_string(),
        epoch,
        digest: format!("sha256:{}", "a".repeat(64)),
        manifest_sha256: "b".repeat(64),
        bootstrap_sha256: "c".repeat(64),
        bot_token_sha256: String::new(),
        status: Status::Running,
        last: None,
    }
}
