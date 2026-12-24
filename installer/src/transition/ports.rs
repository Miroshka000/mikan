//! The ports addons v3 get on this server in the move, the same in every try. A try that fails puts the settings
//! back, and the next would draw others: an admin whose firewall is to let addons in at two ports first
//! (doctor::shut_out) would let them in at two that nobody has any more, and be asked for the next two.

use std::path::Path;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

use super::form;
use super::plan;
use crate::config::{ADDONS_PORT, Config, EGRESS_PORT};
use crate::panelfs::Dir;
use crate::system;

/// Beside this host's own plan.
const FILE: &str = "ports.json";
const MAX_BYTES: u64 = 1 << 10;

#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Ports {
    format: u32,
    /// The panel's listener for addons.
    panel: u16,
    egress: u16,
}

/// Puts the ports of the try before into config where it has none, but for one something else listens at by now.
/// Without a note that reads others are drawn.
pub fn recall(root: &Path, config: &mut Config) -> Result<()> {
    let Some(ports) = read(root)? else { return Ok(()) };
    for (key, port) in [(ADDONS_PORT, ports.panel), (EGRESS_PORT, ports.egress)] {
        if config.get(key).is_none() && system::free_tcp_port([port]).is_some() {
            config.set(key, &port.to_string())?;
        }
    }
    Ok(())
}

fn read(root: &Path) -> Result<Option<Ports>> {
    let Some(dir) = Dir::open(root, plan::ROOT_DIR, false)? else { return Ok(None) };
    let text = dir.read_private(FILE, MAX_BYTES).ok().flatten().unwrap_or_default();
    Ok(serde_json::from_slice::<Ports>(&text).ok().filter(|ports| ports.format == form::FORMAT))
}

/// Notes the ports of config for the next try.
pub fn keep(root: &Path, config: &Config) -> Result<()> {
    let port = |key: &str| config.get(key).and_then(|port| port.parse().ok()).with_context(|| format!("the settings have no {key}"));
    let ports = Ports { format: form::FORMAT, panel: port(ADDONS_PORT)?, egress: port(EGRESS_PORT)? };
    let dir = plan::own_dir(root)?;
    dir.write_own(FILE, &serde_json::to_vec(&ports)?, 0o600)?;
    dir.sync()
}

/// Forgets them once they are in the settings for good.
pub fn forget(root: &Path) -> Result<()> {
    let Some(dir) = Dir::open(root, plan::ROOT_DIR, false)? else { return Ok(()) };
    dir.discard(FILE)?;
    dir.sync()
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::net::TcpListener;

    use super::*;
    use crate::testdir::tmpdir;

    fn ports(config: &Config) -> [Option<&str>; 2] {
        [config.get(ADDONS_PORT), config.get(EGRESS_PORT)]
    }

    #[test]
    fn the_next_try_has_the_ports_of_the_one_before() {
        let root = tmpdir("ports");
        let recalled = || {
            let mut config = Config::new(&root);
            recall(&root, &mut config).unwrap();
            config
        };
        assert_eq!(ports(&recalled()), [None, None], "there was none");
        assert!(keep(&root, &Config::new(&root)).is_err());

        // One of the two is somebody else's by now.
        let taken = TcpListener::bind("127.0.0.1:0").unwrap();
        let taken = taken.local_addr().map(|at| (taken, at.port().to_string())).unwrap();
        let mut config = Config::new(&root);
        config.set(ADDONS_PORT, "1025").unwrap();
        config.set(EGRESS_PORT, &taken.1).unwrap();
        keep(&root, &config).unwrap();
        assert_eq!(ports(&recalled()), [Some("1025"), None]);
        drop(taken.0);
        assert_eq!(ports(&recalled()), [Some("1025"), Some(taken.1.as_str())]);

        // What the settings have already counts.
        let mut config = Config::new(&root);
        config.set(ADDONS_PORT, "1026").unwrap();
        recall(&root, &mut config).unwrap();
        assert_eq!(ports(&config), [Some("1026"), Some(taken.1.as_str())]);

        crate::panelfs::write_root(&root.join(plan::ROOT_DIR).join(FILE), b"{").unwrap();
        assert_eq!(ports(&recalled()), [None, None], "a note that does not read is none");
        forget(&root).unwrap();
        assert!(!root.join(plan::ROOT_DIR).join(FILE).exists());
        forget(&root).unwrap();
        fs::remove_dir_all(&root).unwrap();
    }
}
