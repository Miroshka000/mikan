//! What this host was seen to do of addons v3 (host_features of state.json, §12.2). The panel starts
//! nothing that needs more, so a name is here only when what it stands for was found on the server a
//! moment ago, and only together with all it requires (host_features.yaml).

use std::net::SocketAddrV4;
use std::path::Path;
use std::process::Command;
use std::thread;
use std::time::Duration;

use anyhow::{Result, bail};

use super::support::Lack;
use super::{Net, bridge, enabled, nft, state, support};
use crate::addon::r#gen::{
    FEATURE_ADDONS_V3, FEATURE_BRIDGE_SUBNET, FEATURE_EGRESS, FEATURE_NFT, FEATURE_STOP, FEATURE_UID, HOST_FEATURES, HostFeature, V3OffCode,
};
use crate::config::{Config, Kind};
use crate::docker::{self, ASK_LIMIT, EGRESS_PROGRAM, EGRESS_SERVICE};
use crate::host::addon_units::{ENABLED, NET};
use crate::nft::{Firewall, Nft};
use crate::{release, system};

/// How many times the proxy is looked for, a second apart: it tries its address every five seconds.
const PROXY_LOOKS: usize = 10;

/// What was found, each by itself.
#[derive(Debug, Clone, Copy, Default)]
struct Seen {
    /// The bridge is there, as mikan makes it.
    bridge: bool,
    /// Every table is there, with its rules.
    tables: bool,
    /// The units that look for stops, and that keep the tables in place, are active.
    units: bool,
    /// The user of a container is the server's user of that number, and the server has it.
    users: bool,
    /// The proxy listens on the gateway as its own user.
    proxy: bool,
    /// Docker confines the containers (§11.1).
    seccomp: bool,
}

impl Seen {
    /// Whether the feature holds, with all it requires.
    fn has(&self, feature: &HostFeature) -> bool {
        let itself = match feature.name {
            name if name == FEATURE_ADDONS_V3.name => self.seccomp,
            name if name == FEATURE_BRIDGE_SUBNET.name => self.bridge,
            name if name == FEATURE_NFT.name => self.tables,
            name if name == FEATURE_STOP.name => self.units,
            name if name == FEATURE_UID.name => self.users,
            name if name == FEATURE_EGRESS.name => self.proxy,
            // A later phase's: this host does not do it.
            _ => false,
        };
        itself && feature.requires.iter().all(|name| HOST_FEATURES.iter().any(|other| other.name == *name && self.has(other)))
    }

    fn names(&self) -> Vec<String> {
        HOST_FEATURES.iter().filter(|feature| self.has(feature)).map(|feature| feature.name.to_owned()).collect()
    }
}

/// Looks at the server at root (DIR) and tells the panel what it can do, where addons v3 are on. What
/// it cannot is said with the reason. Where they are off the panel is told what the server lacks for
/// them, if anything. The caller holds the shared lock.
pub fn tell(root: &Path, say: &mut dyn FnMut(&str)) -> Result<()> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        return state::tell_off(root, why_off(&config, &mut support::check)?);
    }
    let net = Net::from_config(&config)?;
    let seen = look(&net, say);
    write(root, &net, &seen)
}

/// What the server of config can do of addons v3, by a look at it and with nothing written.
pub fn seen(config: &Config, say: &mut dyn FnMut(&str)) -> Result<Vec<String>> {
    Ok(look(&Net::from_config(config)?, say).names())
}

/// Why a server has no addons v3 though its release has them; None where the admin has switched them
/// off, and for a release from before them, whose server is not even asked.
fn why_off(config: &Config, check: &mut dyn FnMut() -> Result<Option<Lack>>) -> Result<Option<V3OffCode>> {
    if config.kind() == Kind::Node || !config.get("MIKAN_VERSION").is_some_and(release::is_v3) {
        return Ok(None);
    }
    Ok(check()?.map(|lack| lack.code))
}

fn write(root: &Path, net: &Net, seen: &Seen) -> Result<()> {
    let mut host = state::load(root, net)?;
    host.v3.host_features = seen.names();
    state::save(&mut host)
}

fn look(net: &Net, say: &mut dyn FnMut(&str)) -> Seen {
    let mut holds = |what: &str, found: Result<()>| {
        found.map_err(|e| say(&format!("Addons of protocol 3 do not run on this server, {what}: {e:#}"))).is_ok()
    };
    let options = support::security_options();
    let option = |holds: fn(&str) -> Result<bool>, why: &str| match &options {
        Ok(text) => holds(text).and_then(|ok| if ok { Ok(()) } else { bail!("{why}") }),
        Err(e) => bail!("{e:#}"),
    };
    Seen {
        bridge: holds("their network is not in place", bridge_there(net)),
        tables: holds("the firewall does not hold them", tables_there(&mut Nft)),
        units: holds("nobody watches over them", units_active()),
        users: holds(
            "they would have the users of others or none",
            option(support::own_users, "Docker gives containers users of its own").and_then(|()| support::users(net)),
        ),
        proxy: holds("they have no way out", proxy_listens(net)),
        seccomp: holds("nothing confines them", option(support::seccomp, "Docker runs containers without seccomp")),
    }
}

fn bridge_there(net: &Net) -> Result<()> {
    let Some(bridge) = bridge::look()?.bridge else { bail!("there is no network {}", net.iface) };
    let faults = bridge.faults(net);
    if !faults.is_empty() {
        bail!("the network {} is not the one mikan makes: {}", net.iface, faults.join("; "));
    }
    Ok(())
}

fn tables_there(fw: &mut dyn Firewall) -> Result<()> {
    let missing = nft::missing(fw)?;
    if !missing.is_empty() {
        bail!("not in place: {}", missing.join(", "));
    }
    Ok(())
}

/// The units that are enabled but NET, which is active once it gets the lock its installer holds.
fn units_active() -> Result<()> {
    let units: Vec<&str> = ENABLED.into_iter().filter(|unit| *unit != NET).collect();
    let mut is_active = Command::new("systemctl");
    is_active.arg("is-active").args(&units);
    // It fails when one is not active, and says how each is all the same.
    let out = docker::output_within(is_active, ASK_LIMIT)?;
    all_active(&units, &String::from_utf8_lossy(&out.stdout))
}

/// states is what `systemctl is-active` prints of units, a line for each.
fn all_active(units: &[&str], states: &str) -> Result<()> {
    let mut states = states.lines().map(str::trim);
    let down: Vec<&str> = units.iter().copied().filter(|_| states.next() != Some("active")).collect();
    if !down.is_empty() {
        bail!("not active: {}", down.join(", "));
    }
    Ok(())
}

fn proxy_listens(net: &Net) -> Result<()> {
    let services = docker::services()?;
    let Some(service) = services.iter().find(|service| service.name == EGRESS_SERVICE && service.state == "running") else {
        bail!("the egress proxy does not run");
    };
    let user = system::ask(&["docker", "inspect", "--format", "{{.Config.User}}", &service.id], ASK_LIMIT)?;
    if user.trim().split(':').next() != Some(net.egress_uid.to_string().as_str()) {
        bail!("the egress proxy runs as the user {:?} and not {}", user.trim(), net.egress_uid);
    }
    let at = SocketAddrV4::new(net.gateway, net.egress_port);
    let mut last = String::new();
    for look in 0..PROXY_LOOKS {
        if look > 0 {
            thread::sleep(Duration::from_secs(1));
        }
        match system::listens(&system::ask(&["ss", "-Hltnp"], ASK_LIMIT)?, at, EGRESS_PROGRAM) {
            Ok(()) => return Ok(()),
            Err(why) => last = why,
        }
    }
    bail!("{last}")
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::addon::v3::fixture::server;
    use crate::nft::fake::Kernel;

    const ALL: Seen = Seen { bridge: true, tables: true, units: true, users: true, proxy: true, seccomp: true };

    // The panel starts an addon by addons-v3 alone: without any one of the rest it is not there, and
    // neither is what stands on the one that is missing.
    #[test]
    fn addons_v3_come_only_with_all_they_require() {
        assert_eq!(ALL.names(), ["addons-v3", "bridge-subnet", "nft", "stop", "uid", "egress"]);
        for (seen, names) in [
            (Seen { bridge: false, ..ALL }, &["uid"][..]),
            (Seen { tables: false, ..ALL }, &["bridge-subnet", "uid"]),
            (Seen { units: false, ..ALL }, &["bridge-subnet", "nft", "uid", "egress"]),
            (Seen { users: false, ..ALL }, &["bridge-subnet", "nft", "stop", "egress"]),
            (Seen { proxy: false, ..ALL }, &["bridge-subnet", "nft", "stop", "uid"]),
            (Seen { seccomp: false, ..ALL }, &["bridge-subnet", "nft", "stop", "uid", "egress"]),
            (Seen::default(), &[]),
        ] {
            assert_eq!(seen.names(), names, "{seen:?}");
        }
    }

    #[test]
    fn what_is_missing_is_named() {
        let mut kernel = Kernel::default();
        let chain = "\tchain input {\n\t\ttype filter hook input priority 0; policy accept;\n\t\tdrop\n\t}";
        kernel.apply(&format!("table {} {{\n{chain}\n}}\ntable {} {{}}\n", nft::ADDONS, nft::EGRESS)).unwrap();
        let e = tables_there(&mut kernel).unwrap_err().to_string();
        assert_eq!(e, "not in place: bridge mikan_addons, inet mikan_egress, inet mikan_addons_stop");
        assert!(all_active(&["a.timer", "b.path"], "active\nactive\n").is_ok());
        for (states, down) in [("active\nfailed\n", "b.path"), ("activating\nactive\n", "a.timer"), ("", "a.timer, b.path")] {
            assert_eq!(all_active(&["a.timer", "b.path"], states).unwrap_err().to_string(), format!("not active: {down}"));
        }
    }

    #[test]
    fn only_a_panel_of_a_release_with_addons_v3_says_what_it_lacks() {
        let lacking = |settings: &str| {
            let config = Config::from_env_text("x", settings).unwrap();
            why_off(&config, &mut || Ok(Some(Lack { code: V3OffCode::NoNfTables, why: String::new() }))).unwrap()
        };
        assert_eq!(lacking("MIKAN_VERSION=3.0.0-rc.1\n"), Some(V3OffCode::NoNfTables));
        for settings in ["", "MIKAN_VERSION=0.5.4.0\n", "MIKAN_VERSION=dev\n", "MIKAN_VERSION=3.0.0\nMIKAN_MODE=node\n"] {
            assert_eq!(lacking(settings), None, "{settings:?}");
        }
    }

    // What was found takes the place of what was found before, and a second look changes nothing else.
    #[test]
    fn the_panel_is_told_what_was_found_last() {
        let (root, net) = server("features", "172.30.0.0/24");
        let told = |seen: &Seen| {
            write(&root, &net, seen).unwrap();
            fs::read_to_string(root.join(PANEL_DIR).join("state.json")).unwrap()
        };
        let all = told(&ALL);
        let value: serde_json::Value = serde_json::from_str(&all).unwrap();
        assert_eq!(value["host_features"], serde_json::json!(ALL.names()));
        assert_eq!(value["bridge"]["subnet"], "172.30.0.0/24", "the panel lets in the containers of this bridge");
        assert_eq!(told(&ALL), all);
        assert!(!told(&Seen::default()).contains("addons-v3\""));
        fs::remove_dir_all(&root).unwrap();
    }
}
