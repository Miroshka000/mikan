//! `mikan local-node add`: the panel's own node on a server whose panel runs alone (`mikan
//! install --panel-only`, MIKAN_LOCAL_NODE=off). The setting goes and compose.yaml is again the
//! one of a panel with its node: the node starts beside the panel, the panel starts again and
//! takes it for its own (it makes the node's row as it starts), and the VPN's ports open in
//! ufw. There is no way back to a panel alone.

use std::path::Path;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Result, bail};

use crate::config::{Kind, LOCAL_NODE};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::{DIR, docker, host, panelfs, setup, signals};

/// The command, for the texts that name it (concat! takes no const).
macro_rules! command {
    () => {
        "mikan local-node add"
    };
}
pub(crate) use command;

/// The command that puts the panel's own node on its server.
pub const COMMAND: &str = command!();

/// What the admin is asked before the node comes.
pub const QUESTION: &str = "Put the panel's own node on this server? It takes ports 443, 8443 and the spare ports of the protocols, opens them in ufw and restarts the panel.";

/// How long the node may take to run once the panel answers again.
const NODE_START: Duration = Duration::from_secs(30);

/// How often the node's container is looked at meanwhile.
const NODE_LOOK: Duration = Duration::from_secs(2);

/// `mikan local-node add`: what refuses comes before the question, which yes answers.
pub fn add(yes: bool) -> Result<()> {
    refuse(Install::load()?.kind())?;
    if !yes && !crate::ops::confirm(QUESTION) {
        return Ok(());
    }
    add_here(&mut crate::out)
}

/// Why a server of kind takes no node of its panel's own: it is a node, or its panel has one.
fn refuse(kind: Kind) -> Result<()> {
    match kind {
        Kind::PanelAlone => Ok(()),
        Kind::Panel => bail!("this panel has its own node on this server already (mikan status lists its container): nothing to add"),
        Kind::Node => bail!("this server is a node of another panel: a panel's own node goes on the panel's server"),
    }
}

/// Puts the panel's own node on this server and says what it did. A node that does not start
/// takes the server back to the panel alone, as it was.
pub fn add_here(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    // Read under the lock: an update or a restore may have changed the settings meanwhile.
    let mut install = Install::load()?;
    refuse(install.kind())?;
    let root = Path::new(DIR);
    install.config.remove(LOCAL_NODE);
    let _critical = signals::critical();
    say("Starting the node beside the panel");
    if let Err(e) = start(&install, root) {
        let _back = signals::steadfast();
        install.config.set(LOCAL_NODE, "off")?;
        return Err(match start(&install, root) {
            Ok(()) => e.context("the node did not start, and the panel runs alone again"),
            Err(back) => {
                e.context(format!("the node did not start, and the panel alone does not start again either ({back:#}): mikan doctor"))
            }
        });
    }
    // The containers run on config.json and secrets/: a .env of before, which still says off,
    // goes as after any start on them.
    if let Err(e) = install.config.retire_legacy() {
        say(&format!("Remove {} by hand: {e:#}", root.join(crate::config::LEGACY).display()));
    }
    open_ports(&install, say);
    if let Some(p) = install.panel_port().filter(|p| host::kept_for_vpn(*p)) {
        say(&format!("The panel holds port {p}, which the protocols use too: a protocol that would take it gets another free port."));
    }
    say(
        "The panel's own node runs on this server: the panel's Servers page shows it with its protocols. Camouflage sites next to it: mikan, then REALITY sites.",
    );
    Ok(())
}

/// Writes compose.yaml for the settings, gives the containers their directories and starts
/// them, then waits for the panel and, when the settings run one, the node.
fn start(install: &Install, root: &Path) -> Result<()> {
    let kind = install.kind();
    docker::ensure_compose(root, &install.config)?;
    panelfs::layout(root, kind)?;
    docker::up(kind)?;
    setup::wait_ready(None, Duration::from_secs(90))?;
    if kind.runs_node() {
        wait_node(NODE_START)?;
    }
    Ok(())
}

/// Waits up to limit for the node's container to run.
fn wait_node(limit: Duration) -> Result<()> {
    let start = Instant::now();
    loop {
        if docker::services()?.iter().any(|s| s.name == "node" && s.state == "running") {
            return Ok(());
        }
        if start.elapsed() > limit {
            let logs = docker::output_within(docker::compose(&["logs", "--tail", "30", "node"]), docker::ASK_LIMIT)
                .map(|o| String::from_utf8_lossy(&o.stdout).into_owned())
                .unwrap_or_default();
            bail!("the node does not run {} s after the panel answered. Its last logs:\n{}", limit.as_secs(), logs.trim_end());
        }
        thread::sleep(NODE_LOOK);
    }
}

/// The ports the node takes, as the texts name them.
const NODE_PORTS: &str = "443, 8443 and the spare ports of the protocols, over TCP and UDP";

/// Opens the VPN's ports in ufw when it is mikan's and on, as an install does; a firewall that
/// does not take them is said, and the node runs either way.
pub fn open_ports(install: &Install, say: &mut dyn FnMut(&str)) {
    if !install.ufw() {
        say(&format!("ufw is left alone, as at the install: open {NODE_PORTS} where the firewall is."));
        return;
    }
    match host::open(&host::rules(Kind::Panel, install.panel_port())) {
        Ok(true) => say(&format!("Opened in ufw: {NODE_PORTS}.")),
        Ok(false) => say(&format!("ufw is off: if the hoster has a firewall, open {NODE_PORTS} there.")),
        Err(e) => say(&format!("ufw did not take the rules ({e:#}): open {NODE_PORTS} yourself.")),
    }
}

/// Closes in ufw the VPN's ports a node that is gone took (a restore of a panel alone's backup),
/// when ufw is mikan's and on, as open_ports opened them; the panel's own port stays open.
pub fn close_ports(install: &Install, say: &mut dyn FnMut(&str)) {
    if !install.ufw() {
        say(&format!("ufw is left alone, as at the install: nothing of mikan listens on {NODE_PORTS} any more."));
        return;
    }
    let kept = install
        .panel_port()
        .filter(|p| host::kept_for_vpn(*p))
        .map(|p| format!(" The panel's port {p}/tcp stays open."))
        .unwrap_or_default();
    match host::close(&host::node_rules(install.panel_port())) {
        Ok(true) => say(&format!("Closed in ufw: {NODE_PORTS}.{kept}")),
        Ok(false) => say(&format!("ufw is off: if the hoster has a firewall, {NODE_PORTS} may be closed there.")),
        Err(e) => {
            say(&format!("ufw did not close the rules ({e:#}): close {NODE_PORTS} yourself (ufw delete allow 443/tcp, and so on).{kept}"))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // The node comes to a panel alone and to nothing else: a panel that has one says so, and a
    // node of another panel is no panel's server.
    #[test]
    fn only_a_panel_alone_takes_its_node() {
        assert!(refuse(Kind::PanelAlone).is_ok());
        let again = refuse(Kind::Panel).unwrap_err().to_string();
        assert!(again.contains("already") && again.contains("nothing to add"), "{again}");
        assert!(refuse(Kind::Node).unwrap_err().to_string().contains("node of another panel"));
    }

    #[test]
    fn the_ports_the_protocols_take() {
        for p in [443, 8443, 2053, 12443] {
            assert!(host::kept_for_vpn(p), "{p}");
        }
        for p in [21355, 80, 2054] {
            assert!(!host::kept_for_vpn(p), "{p}");
        }
        assert_eq!(COMMAND, "mikan local-node add");
        assert!(QUESTION.contains("443") && QUESTION.contains("restarts the panel"));
    }
}
