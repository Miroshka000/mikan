//! The panel's own node on the panel's server. `mikan local-node add` puts it on a server whose
//! panel runs alone (`mikan install --panel-only`, MIKAN_LOCAL_NODE=off): the setting goes and
//! compose.yaml is again the one of a panel with its node, the node starts beside the panel,
//! the panel starts again and takes it for its own (it makes the node's row as it starts, or
//! keeps the one it had), and the VPN's ports open in ufw. `mikan local-node remove` takes it
//! off: the setting comes, the node's container goes, the panel starts alone and the VPN's
//! ports close in ufw, all but the ones the panel answers on. The node's row and its protocols
//! stay in the panel, which serves them to no client (an idle own node), so add brings the
//! node back with them.

use std::path::Path;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use crate::config::{Kind, LOCAL_NODE};
use crate::lock::{self, Wait};
use crate::ops::Install;
use crate::transition::stage;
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

/// The command that takes the panel's own node off its server.
pub const REMOVE_COMMAND: &str = "mikan local-node remove";

/// What the admin is asked before the node goes.
pub const REMOVE_QUESTION: &str = concat!(
    "Take the panel's own node off this server? Its protocols stay in the panel but serve no client until they are copied to another node, ",
    "ports 443, 8443 and the spare ports of the protocols close in ufw, and the panel restarts. ",
    command!(),
    " brings the node back."
);

/// How long the node may take to run once the panel answers again.
const NODE_START: Duration = Duration::from_secs(30);

/// How often the node's container is looked at meanwhile.
const NODE_LOOK: Duration = Duration::from_secs(2);

/// `mikan local-node add`: what refuses comes before the question, which yes answers.
pub fn add(yes: bool) -> Result<()> {
    let install = Install::load()?;
    stage::refuse(&install.config, COMMAND)?;
    refuse(install.kind())?;
    if !yes && !crate::ops::confirm(QUESTION) {
        return Ok(());
    }
    add_here(&mut crate::out)
}

/// Why a server of kind takes no node of its panel's own: it is a node, or its panel has one.
fn refuse(kind: Kind) -> Result<()> {
    match kind {
        Kind::PanelAlone => Ok(()),
        Kind::Panel => bail!(
            "this panel has its own node on this server already (mikan status lists its container): nothing to add. To take it off: {REMOVE_COMMAND}"
        ),
        Kind::Node => bail!("this server is a node of another panel: a panel's own node goes on the panel's server"),
    }
}

/// Puts the panel's own node on this server and says what it did. A node that does not start
/// takes the server back to the panel alone, as it was.
pub fn add_here(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    // Read under the lock: an update or a restore may have changed the settings meanwhile.
    let mut install = Install::load()?;
    stage::refuse(&install.config, COMMAND)?;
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

/// `mikan local-node remove`: what refuses comes before the question, which yes answers.
pub fn remove(yes: bool) -> Result<()> {
    let install = Install::load()?;
    stage::refuse(&install.config, REMOVE_COMMAND)?;
    refuse_remove(install.kind())?;
    if !yes && !crate::ops::confirm(REMOVE_QUESTION) {
        return Ok(());
    }
    remove_here(&mut crate::out)
}

/// Why a server of kind has no node of its panel's own to take off: its panel runs alone, or
/// it is a node.
fn refuse_remove(kind: Kind) -> Result<()> {
    match kind {
        Kind::Panel => Ok(()),
        Kind::PanelAlone => bail!("this panel runs alone, with no node on this server (mikan status): nothing to take off"),
        Kind::Node => bail!("this server is a node of another panel: delete it in that panel (Servers), then mikan uninstall here"),
    }
}

/// Takes the panel's own node off this server and says what it did. A panel that does not
/// start alone gets its node back, as it was.
pub fn remove_here(say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    // Read under the lock: an update or a restore may have changed the settings meanwhile.
    let mut install = Install::load()?;
    stage::refuse(&install.config, REMOVE_COMMAND)?;
    refuse_remove(install.kind())?;
    let root = Path::new(DIR);
    install.config.set(LOCAL_NODE, "off")?;
    let _critical = signals::critical();
    say("Stopping the node and starting the panel alone");
    if let Err(e) = start(&install, root) {
        let _back = signals::steadfast();
        install.config.remove(LOCAL_NODE);
        return Err(match start(&install, root) {
            Ok(()) => e.context("the panel did not start alone, and its node runs beside it again"),
            Err(back) => e.context(format!(
                "the panel did not start alone, and the panel with its node does not start again either ({back:#}): mikan doctor"
            )),
        });
    }
    // The containers run on config.json and secrets/: a .env of before goes, as after any
    // start on them.
    if let Err(e) = install.config.retire_legacy() {
        say(&format!("Remove {} by hand: {e:#}", root.join(crate::config::LEGACY).display()));
    }
    close_ports(&install, say);
    say(concat!(
        "The panel runs alone on this server. Its own node's protocols stay in the panel (Servers) and serve no client until they are copied to another node; ",
        command!(),
        " brings the node back with them."
    ));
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

/// The ports the panel answers on, which stay open when its node's close: its port in the
/// settings and the ones it says (`mikan admin ports`: its own, a port of its own for
/// subscriptions), asked of the running panel.
fn kept_ports(install: &Install) -> Result<Vec<u16>> {
    let said = docker::admin(&["ports"], None).and_then(docker::check).and_then(|o| parse_ports(&o.stdout))?;
    let mut kept: Vec<u16> = install.panel_port().into_iter().chain(said).collect();
    kept.sort_unstable();
    kept.dedup();
    Ok(kept)
}

/// The ports in the answer of `mikan admin ports`, 0 (none) left out.
fn parse_ports(json: &[u8]) -> Result<Vec<u16>> {
    #[derive(serde::Deserialize)]
    struct Ports {
        panel: u16,
        sub: u16,
    }
    let p: Ports = serde_json::from_slice(json).context("the panel's ports")?;
    Ok([p.panel, p.sub].into_iter().filter(|p| *p != 0).collect())
}

/// What the closing says of the panel's ports that are among the node's: they stay open.
fn kept_text(kept: &[u16]) -> String {
    let open: Vec<String> = kept.iter().filter(|p| host::kept_for_vpn(**p)).map(|p| format!("{p}/tcp")).collect();
    match open.len() {
        0 => String::new(),
        1 => format!(" The panel's port {} stays open.", open[0]),
        _ => format!(" The panel's ports {} stay open.", open.join(" and ")),
    }
}

/// Closes in ufw the VPN's ports of a node that is gone (taken off, or a restore of a panel
/// alone's backup), when ufw is mikan's and on, as open_ports opened them; the ports the
/// running panel answers on (kept_ports) stay open. When the panel does not say them, ufw is
/// left as it is: a port nothing listens on is open, rather than the subscriptions' closed.
pub fn close_ports(install: &Install, say: &mut dyn FnMut(&str)) {
    if !install.ufw() {
        say(&format!("ufw is left alone, as at the install: nothing of mikan listens on {NODE_PORTS} any more."));
        return;
    }
    let kept = match kept_ports(install) {
        Ok(kept) => kept,
        Err(e) => {
            say(&format!(
                "ufw is left as it was, as the panel did not say its ports ({e:#}): close {NODE_PORTS} yourself, all but the panel's port and a subscription port of its own (ufw delete allow 443/tcp, and so on)."
            ));
            return;
        }
    };
    let kept_said = kept_text(&kept);
    match host::close(&host::node_rules(&kept)) {
        Ok(true) => say(&format!("Closed in ufw: {NODE_PORTS}.{kept_said}")),
        Ok(false) => say(&format!("ufw is off: if the hoster has a firewall, close {NODE_PORTS} there.{kept_said}")),
        Err(e) => say(&format!(
            "ufw did not close the rules ({e:#}): close {NODE_PORTS} yourself (ufw delete allow 443/tcp, and so on).{kept_said}"
        )),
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
        assert!(again.contains("already") && again.contains("nothing to add") && again.ends_with(REMOVE_COMMAND), "{again}");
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

    // The node goes from a panel that has it and from nothing else: a panel alone has none
    // here, and a node of another panel is deleted in that panel.
    #[test]
    fn only_a_panel_with_its_node_takes_it_off() {
        assert!(refuse_remove(Kind::Panel).is_ok());
        let alone = refuse_remove(Kind::PanelAlone).unwrap_err().to_string();
        assert!(alone.contains("no node on this server") && alone.contains("nothing to take off"), "{alone}");
        assert!(refuse_remove(Kind::Node).unwrap_err().to_string().contains("node of another panel"));
        assert_eq!(REMOVE_COMMAND, "mikan local-node remove");
        // The question says what stops, what stays and how the node comes back.
        for part in ["443", "stay in the panel", "copied to another node", "restarts", COMMAND] {
            assert!(REMOVE_QUESTION.contains(part), "{part}: {REMOVE_QUESTION}");
        }
    }

    // The panel's answer to `mikan admin ports`: 0 is no port of its own.
    #[test]
    fn the_panels_ports() {
        assert_eq!(parse_ports(br#"{"panel":2053,"sub":8443}"#).unwrap(), [2053, 8443]);
        assert_eq!(parse_ports(b"{\"panel\":0,\"sub\":2096}\n").unwrap(), [2096]);
        assert!(parse_ports(br#"{"panel":0,"sub":0}"#).unwrap().is_empty());
        for bad in [&b"usage: mikan admin ..."[..], br#"{"panel":70000,"sub":0}"#, b""] {
            assert!(parse_ports(bad).is_err(), "{}", String::from_utf8_lossy(bad));
        }
    }

    // Only the panel's ports among the node's are named as staying open.
    #[test]
    fn what_stays_open_is_said() {
        assert_eq!(kept_text(&[21355]), "");
        assert_eq!(kept_text(&[]), "");
        assert_eq!(kept_text(&[2053, 21355]), " The panel's port 2053/tcp stays open.");
        assert_eq!(kept_text(&[2053, 8443]), " The panel's ports 2053/tcp and 8443/tcp stay open.");
    }
}
