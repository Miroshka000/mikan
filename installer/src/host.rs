//! What mikan changes on the host besides /opt/mikan: kernel tuning, ufw rules, the
//! update timer and the mikan command itself.

use std::fs;
use std::path::Path;
use std::process::{Command, Stdio};

use anyhow::{Context, Result, bail};

use crate::addon::v3;
use crate::config::{Config, Kind};
use crate::system;

pub mod addon_units;

pub const SYSCTL: &str = "/etc/sysctl.d/99-mikan.conf";

const SYSCTL_CONF: &str = "# mikan: BBR for the TCP protocols, bigger UDP buffers for Hysteria2 and TUIC (QUIC)
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
";

pub fn tune() -> Result<()> {
    // Replaced whole, as the units: a write cut short would leave the boot half a file.
    crate::config::write_as(Path::new(SYSCTL), SYSCTL_CONF.as_bytes(), 0o644, None)?;
    crate::system::run_quiet("sysctl", &["--system"])
}

/// HTTPS ports the panel moves a blocked inbound to on its own (internal/panel/autotune
/// Pool): the node cannot open them in the firewall itself.
pub const POOL: [u16; 15] = [2053, 2083, 2087, 2096, 2443, 3443, 4443, 5443, 6443, 7443, 8443, 9443, 10443, 11443, 12443];

/// The protocols' own port.
pub const HTTPS: u16 = 443;

/// Whether the protocols take port p where a node runs: 443 or a port of the pool.
pub fn kept_for_vpn(p: u16) -> bool {
    p == HTTPS || POOL.contains(&p)
}

/// The ufw rules of a server of kind: the port it answers on (the panel's, or a node's API
/// port; none for an API port opened for the panel's address alone), 80 for the certificate
/// authority's HTTP-01 check, and where a node runs, 443 and the pool over TCP and UDP. A node
/// needs 80 too: the panel orders its public certificate, and the CA comes to the node's port
/// 80. Without a port they are what `mikan update` opens again on a server with ufw on: 80
/// (nodes installed before they got public certificates lack it) and the pool, which may have
/// grown.
pub fn rules(kind: Kind, port: Option<u16>) -> Vec<String> {
    let mut r: Vec<String> = port.map(|p| format!("{p}/tcp")).into_iter().collect();
    r.push(ACME_RULE.into());
    if kind.runs_node() {
        r.extend(pool_rules());
    }
    r
}

/// Port 80, where the certificate authority checks the server (HTTP-01).
pub const ACME_RULE: &str = "80/tcp";

/// 443 and the pool over TCP and UDP: what the protocols and the panel's moves need open.
pub fn pool_rules() -> Vec<String> {
    std::iter::once(HTTPS).chain(POOL).flat_map(|p| [format!("{p}/tcp"), format!("{p}/udp")]).collect()
}

/// Opens the rules when ufw is on; returns whether it was.
pub fn open(rules: &[String]) -> Result<bool> {
    if !system::ufw_active() {
        return Ok(false);
    }
    for rule in rules {
        allow(rule)?;
    }
    Ok(true)
}

/// The rules a panel that runs alone again closes (its node taken off, or a restore of a panel
/// alone's backup over a panel with its node): 443 and the pool, all but the ports the panel
/// answers on (its own, a port of its own for subscriptions), which may be among them.
pub fn node_rules(kept: &[u16]) -> Vec<String> {
    let kept: Vec<String> = kept.iter().map(|p| format!("{p}/tcp")).collect();
    pool_rules().into_iter().filter(|r| !kept.contains(r)).collect()
}

/// Closes the rules when ufw is on; returns whether it was. ufw takes a rule it does not have
/// for no failure.
pub fn close(rules: &[String]) -> Result<bool> {
    if !system::ufw_active() {
        return Ok(false);
    }
    for rule in rules {
        if !valid_rule(rule) {
            bail!("{rule:?} is not a firewall rule like 8443/tcp");
        }
        ufw(&["--force", "delete", "allow", rule])?;
    }
    Ok(true)
}

/// Whether a rule is a port or a range of ports over tcp or udp, like 8443/tcp or
/// 20000:20010/udp: all `ufw allow` takes from here, so that nothing a container printed
/// can become an option or another command.
pub fn valid_rule(rule: &str) -> bool {
    let Some((ports, proto)) = rule.split_once('/') else { return false };
    if proto != "tcp" && proto != "udp" {
        return false;
    }
    let port = |p: &str| p.len() <= 5 && p.bytes().all(|b| b.is_ascii_digit()) && p.parse::<u32>().is_ok_and(|n| (1..=65535).contains(&n));
    match ports.split_once(':') {
        Some((a, b)) => port(a) && port(b) && a.parse::<u32>().unwrap_or(0) <= b.parse::<u32>().unwrap_or(0),
        None => port(ports),
    }
}

pub fn allow(rule: &str) -> Result<()> {
    if !valid_rule(rule) {
        bail!("{rule:?} is not a firewall rule like 8443/tcp");
    }
    ufw(&["allow", rule])
}

/// A node's API port for its panel's address only.
pub fn allow_from(ip: std::net::IpAddr, port: u16) -> Result<()> {
    let ip = ip.to_string();
    let port = port.to_string();
    ufw(&["allow", "from", &ip, "to", "any", "port", &port, "proto", "tcp"])
}

fn ufw(args: &[&str]) -> Result<()> {
    crate::system::run_quiet("ufw", args)
}

pub const BIN: &str = "/usr/local/bin/mikan";

/// Puts this binary at /usr/local/bin/mikan, the server's command, unless it runs from there.
pub fn install_self() -> Result<()> {
    let me = std::env::current_exe()?;
    if fs::canonicalize(&me).ok() == fs::canonicalize(BIN).ok() {
        return Ok(());
    }
    replace_bin(&fs::read(&me)?, None)
}

/// Replaces /usr/local/bin/mikan at once; the running process keeps its old copy, and the watch
/// of addons v3, which always runs, starts anew on the new one. The new file is on the disk, not
/// only in the page cache (a power cut must not leave the command, which both update units run,
/// empty), and it runs and reports the release it is meant to be before it takes the working
/// one's place.
pub fn replace_bin(data: &[u8], release: Option<&str>) -> Result<()> {
    replace_at(Path::new(BIN), data, release)?;
    if let Err(e) = restart_watch(Path::new(UNIT_DIR), &mut systemctl) {
        crate::warn(&format!("mikan: the watch over the addons' firewall tables goes on with the command from before: {e:#}"));
    }
    Ok(())
}

/// Starts the watch of addons v3 anew where there is one: it would go on putting back the tables
/// of the command it was started from.
fn restart_watch(dir: &Path, systemctl: Systemctl) -> Result<()> {
    if !dir.join(addon_units::WATCH).exists() {
        return Ok(());
    }
    systemctl(&["try-restart", addon_units::WATCH])
}

/// Has the installations of addons v3 brought up again when that can be: with their unit down, the
/// health check of every minute starts it (HEALTH_TEXT), and it fails until the tables are in place.
pub fn bring_addons_up_later() -> Result<()> {
    bring_up_later(Path::new(UNIT_DIR), &mut systemctl)
}

fn bring_up_later(dir: &Path, systemctl: Systemctl) -> Result<()> {
    if !dir.join(addon_units::NET).exists() {
        return Ok(());
    }
    // It has no process to end but a start on its way, which waits for the lock or fails as this did.
    systemctl(&["stop", "--no-block", addon_units::NET])
}

fn replace_at(bin: &Path, data: &[u8], release: Option<&str>) -> Result<()> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    let mut tmp = bin.as_os_str().to_owned();
    tmp.push(".new");
    let tmp = std::path::PathBuf::from(tmp);
    let _ = fs::remove_file(&tmp);
    let mut f =
        fs::OpenOptions::new().write(true).create_new(true).mode(0o755).open(&tmp).with_context(|| format!("create {}", tmp.display()))?;
    let checked = f.write_all(data).and_then(|()| f.sync_all()).map_err(anyhow::Error::from).and_then(|()| {
        drop(f);
        let out = version_of(&tmp)?;
        match release {
            Some(v) if !out.contains(v) => bail!("the downloaded command is {:?}, not release {v}", out.trim()),
            _ => Ok(()),
        }
    });
    if let Err(e) = checked {
        let _ = fs::remove_file(&tmp);
        return Err(e);
    }
    fs::rename(&tmp, bin).with_context(|| format!("replace {}", bin.display()))?;
    if let Some(dir) = bin.parent().and_then(|d| fs::File::open(d).ok()) {
        let _ = dir.sync_all();
    }
    Ok(())
}

/// What the command at path says to --version; it must run and succeed.
fn version_of(path: &Path) -> Result<String> {
    let mut last = None;
    for _ in 0..5 {
        match Command::new(path).arg("--version").stdin(Stdio::null()).output() {
            Ok(o) if o.status.success() => return Ok(String::from_utf8_lossy(&o.stdout).into_owned()),
            Ok(o) => bail!("the downloaded command does not run ({})", o.status),
            // A file only just written can still be busy for a moment when another thread forked.
            Err(e) if e.kind() == std::io::ErrorKind::ExecutableFileBusy => {
                last = Some(e);
                std::thread::sleep(std::time::Duration::from_millis(100));
            }
            Err(e) => return Err(e).context("run the downloaded command"),
        }
    }
    Err(last.map_or_else(|| anyhow::anyhow!("the downloaded command does not run"), Into::into))
}

/// Where the server's own units are.
const UNIT_DIR: &str = "/etc/systemd/system";

/// Runs systemctl with these arguments; the tests only write them down.
type Systemctl<'a> = &'a mut dyn FnMut(&[&str]) -> Result<()>;

const UNIT_NAMES: [&str; 10] = [
    "mikan-update.service",
    "mikan-update.timer",
    "mikan-update-request.service",
    "mikan-update-request.path",
    "mikan-doctor-request.service",
    "mikan-doctor-request.path",
    "mikan-restart-request.service",
    "mikan-restart-request.path",
    "mikan-terminal-request.service",
    "mikan-terminal-request.path",
];

/// A node's own units: the firewall rule of its API port (apilock.rs), kept by a path unit on
/// the node's request and a timer that lifts it when the panel stays away.
const NODE_UNITS: [&str; 3] = ["mikan-apilock.service", "mikan-apilock.path", "mikan-apilock.timer"];

/// The node's units that are enabled and started.
const NODE_WATCHES: [&str; 2] = ["mikan-apilock.path", "mikan-apilock.timer"];

/// The path units, which are enabled and started; the timer too.
const WATCHES: [&str; 5] = [
    "mikan-update.timer",
    "mikan-update-request.path",
    "mikan-doctor-request.path",
    "mikan-restart-request.path",
    "mikan-terminal-request.path",
];

const UPDATE_SERVICE: &str = "[Unit]
Description=mikan: update when automatic updates are on
After=docker.service network-online.target
Wants=network-online.target

[Service]
Type=oneshot
# A oneshot unit has no time limit by default: an update stuck on a dead connection
# would keep the timer from ever starting it again. Two hours: a database move alone may
# take an hour (DATABASE_LIMIT), with the pull and the backups around it.
TimeoutStartSec=2h
ExecStart=/usr/local/bin/mikan update --auto
";

const UPDATE_TIMER: &str = "[Unit]
Description=mikan: look for an update once a day

[Timer]
OnCalendar=*-*-* 03:00:00
RandomizedDelaySec=3h
Persistent=true

[Install]
WantedBy=timers.target
";

const UPDATE_REQUEST_SERVICE: &str = "[Unit]
Description=mikan: update asked for in the panel
After=docker.service
# The panel wakes the server by it for its addons too, once for every change. Without a limit of its
# own, a sixth start in ten seconds would fail this unit and the path unit, for good.
StartLimitIntervalSec=10s
StartLimitBurst=30

[Service]
Type=oneshot
TimeoutStartSec=2h
ExecStart=/usr/local/bin/mikan update --requested
";

const DOCTOR_REQUEST_SERVICE: &str = "[Unit]
Description=mikan: run the server check the panel asked for
After=docker.service

[Service]
Type=oneshot
# The checks that wait for the network end within a minute; a stuck one must not hold the
# unit (and so the next request) for ever.
TimeoutStartSec=5min
ExecStart=/usr/local/bin/mikan doctor --requested
";

const RESTART_REQUEST_SERVICE: &str = "[Unit]
Description=mikan: restart the containers as the panel asked
After=docker.service

[Service]
Type=oneshot
# It waits its turn behind an update (the one lock), which may take two hours.
TimeoutStartSec=2h
ExecStart=/usr/local/bin/mikan restart --requested
";

const TERMINAL_REQUEST_SERVICE: &str = "[Unit]
Description=mikan: one support terminal session, opened by the panel for a live grant

[Service]
Type=simple
# The agent ends the session by itself (the grant's end, the panel letting go, 15 minutes
# of silence). This is the backstop for one that is stuck: no grant lasts longer than 24
# hours. systemd kills the whole cgroup when the agent ends, so a process the shell left
# behind does not outlive the session.
RuntimeMaxSec=25h
TimeoutStartSec=1min
KillMode=control-group
SendSIGKILL=yes
TimeoutStopSec=10s
ExecStart=/usr/local/bin/mikan terminal-agent
";

fn request_path_unit(what: &str, from: &str, dir: &str, path: &str, service: &str) -> String {
    format!(
        "[Unit]
Description=mikan: wait for {what} from {from}

[Path]
PathExists=/opt/mikan/data/{dir}/{path}
Unit={service}

[Install]
WantedBy=paths.target
"
    )
}

/// A timer that starts service once a minute.
fn minute_timer(what: &str, service: &str) -> String {
    format!(
        "[Unit]
Description=mikan: {what}

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=10s
Unit={service}

[Install]
WantedBy=timers.target
"
    )
}

/// The unit files of a panel or of a node: the same, except that each path unit watches
/// the request of the one the server runs (the panel's Update button, or the panel asking
/// a node over its API: data/panel/update/request and data/node/update/request; the same
/// for a doctor run and a restart, hostreq.rs).
fn units(panel: bool) -> Vec<(&'static str, String)> {
    let (dir, from) = if panel { ("panel", "the panel") } else { ("node", "the panel this node belongs to") };
    vec![
        (UNIT_NAMES[0], UPDATE_SERVICE.into()),
        (UNIT_NAMES[1], UPDATE_TIMER.into()),
        (UNIT_NAMES[2], UPDATE_REQUEST_SERVICE.into()),
        (UNIT_NAMES[3], request_path_unit("an update request", from, dir, "update/request", UNIT_NAMES[2])),
        (UNIT_NAMES[4], DOCTOR_REQUEST_SERVICE.into()),
        (UNIT_NAMES[5], request_path_unit("a server check request", from, dir, "doctor/request", UNIT_NAMES[4])),
        (UNIT_NAMES[6], RESTART_REQUEST_SERVICE.into()),
        (UNIT_NAMES[7], request_path_unit("a restart request", from, dir, "restart/request", UNIT_NAMES[6])),
        (UNIT_NAMES[8], TERMINAL_REQUEST_SERVICE.into()),
        (UNIT_NAMES[9], request_path_unit("a support terminal request", from, dir, "support/terminal/request", UNIT_NAMES[8])),
    ]
}

/// The units of a node alone (NODE_UNITS).
fn node_units() -> Vec<(&'static str, String)> {
    vec![
        (
            NODE_UNITS[0],
            "[Unit]
Description=mikan: the firewall rule of the node's API port, for its panel alone

[Service]
Type=oneshot
# One nft run and a few small files; a stuck one must not hold the next request.
TimeoutStartSec=1min
ExecStart=/usr/local/bin/mikan api-lockdown --requested
"
            .into(),
        ),
        (
            NODE_UNITS[1],
            "[Unit]
Description=mikan: wait for the node to ask for the rule of its API port

[Path]
PathExists=/opt/mikan/data/node/apilock/request
Unit=mikan-apilock.service

[Install]
WantedBy=paths.target
"
            .into(),
        ),
        (NODE_UNITS[2], minute_timer("lift the rule of the node's API port when the panel stays away", NODE_UNITS[0])),
    ]
}

/// Whether the unit files on disk are the ones this installer writes for a panel or a node
/// (a server updated by an older command has the older ones; a node before 0.5.0.2 has no
/// request unit at all).
pub fn units_current(panel: bool) -> bool {
    units_current_in(Path::new(UNIT_DIR), Server::read(Path::new(crate::DIR), panel))
}

/// The support terminal's units, which a server with MIKAN_SUPPORT_ACCESS=off in its settings
/// does not have: nothing there can start a shell for an operator.
pub const TERMINAL_UNITS: [&str; 2] = ["mikan-terminal-request.service", "mikan-terminal-request.path"];

/// The setting of support access in config.json: "off", or no key for on.
pub const SUPPORT_ACCESS: &str = "MIKAN_SUPPORT_ACCESS";

/// Whether settings turn support access off (MIKAN_SUPPORT_ACCESS=off).
pub fn support_off(config: &Config) -> bool {
    config.get(SUPPORT_ACCESS) == Some("off")
}

/// What decides which units a server has.
#[derive(Clone, Copy)]
struct Server {
    /// A panel, with its own node or without; not a node.
    panel: bool,
    terminal_off: bool,
    /// Whether addons v3 are on (v3::enabled). None when nobody can tell: their units stay as they
    /// are, for some hold apart the addons that run and stop them.
    addons_v3: Option<bool>,
}

impl Server {
    /// The server as its settings in root have it. Settings that cannot be read (a value typed in
    /// by hand that config.rs refuses) turn the terminal off, and say so: they may say off, and the
    /// terminal's units are what starts a shell.
    fn read(root: &Path, panel: bool) -> Self {
        match Config::load(root) {
            Ok(config) => Self { panel, terminal_off: support_off(&config), addons_v3: Some(v3::enabled(&config)) },
            Err(e) => {
                crate::warn(&format!("mikan: the settings cannot be read, so the support terminal's units stay away: {e:#}"));
                Self { panel, terminal_off: true, addons_v3: None }
            }
        }
    }
}

/// The units a server should have: all of them, or all but the terminal's (terminal_off); a
/// node's own on a node only, those of addons v3 where they are on.
fn wanted(server: Server) -> Vec<(&'static str, String)> {
    let mut all: Vec<_> =
        units(server.panel).into_iter().filter(|(name, _)| !(server.terminal_off && TERMINAL_UNITS.contains(name))).collect();
    if !server.panel {
        all.extend(node_units());
    }
    if server.addons_v3 == Some(true) {
        all.extend(addon_units::units());
    }
    all
}

/// The units a server must not have: the terminal's when it is off, a node's on a panel, those of
/// addons v3 where they are off.
fn unwanted(server: Server) -> Vec<&'static str> {
    let mut out = Vec::new();
    if server.terminal_off {
        out.extend(TERMINAL_UNITS);
    }
    if server.panel {
        out.extend(NODE_UNITS);
    }
    if server.addons_v3 == Some(false) {
        out.extend(addon_units::NAMES);
    }
    out
}

/// The units that are enabled and started on a server.
fn watches(server: Server) -> Vec<&'static str> {
    let mut all: Vec<_> = WATCHES.into_iter().filter(|name| !(server.terminal_off && TERMINAL_UNITS.contains(name))).collect();
    if !server.panel {
        all.extend(NODE_WATCHES);
    }
    if server.addons_v3 == Some(true) {
        all.extend(addon_units::ENABLED);
    }
    all
}

fn units_current_in(dir: &Path, server: Server) -> bool {
    wanted(server).iter().all(|(name, text)| fs::read_to_string(dir.join(name)).is_ok_and(|have| have == *text))
        && !unwanted(server).iter().any(|name| dir.join(name).exists())
}

/// The update timer and the watches on the requests of a panel (its Update button, a server
/// check, a restart) or of a node (the panel asking over the node API), and what else the
/// settings switch on. Run again, it leaves a server as it is: the files are written only where
/// they differ, the units that are enabled stay so.
pub fn install_units(panel: bool) -> Result<()> {
    need_systemd()?;
    install_in(Path::new(UNIT_DIR), Server::read(Path::new(crate::DIR), panel), &mut systemctl)
}

pub fn need_systemd() -> Result<()> {
    if !Path::new("/run/systemd/system").exists() {
        bail!("no systemd");
    }
    Ok(())
}

fn install_in(dir: &Path, server: Server, systemctl: Systemctl) -> Result<()> {
    // Switched off after they were installed, or a node's on what is a panel now: they go before
    // their files, and a terminal session that runs ends.
    let mut gone = unwanted(server);
    if let Err(e) = stop_units(dir, &gone, systemctl) {
        crate::warn(&format!("mikan: {e:#}"));
        // The watch of addons v3 may run on and put the firewall tables back: by its file the next
        // run sees that it is to be stopped.
        gone.retain(|name| !addon_units::NAMES.contains(name));
    }
    remove_files(dir, &gone)?;
    write_files(dir, wanted(server))?;
    start_units(&watches(server), systemctl)
}

/// Stops and disables the units of names that are there: systemctl fails over one it does not know.
fn stop_units(dir: &Path, names: &[&str], systemctl: Systemctl) -> Result<()> {
    let mut there: Vec<&str> = names.iter().copied().filter(|name| dir.join(name).exists()).collect();
    if there.is_empty() {
        return Ok(());
    }
    // A service last: its timer or path unit would start it again.
    there.sort_by_key(|name| name.ends_with(".service"));
    systemctl(&[&["disable", "--now"][..], &there].concat())?;
    // One stopped in the middle of its work counts as failed, and would stay on systemd's list of
    // those when its file is gone. That systemctl fails over the others does not matter.
    let _ = systemctl(&[&["reset-failed"][..], &there].concat());
    Ok(())
}

/// Tells systemd of the files, enables the units of names and starts them.
fn start_units(names: &[&str], systemctl: Systemctl) -> Result<()> {
    systemctl(&["daemon-reload"])?;
    for name in names {
        // It waits for the lock (crate::lock), which whoever installs the units holds. If systemctl
        // waited for it in turn, neither would end before the time limit of the unit.
        let wait: &[&str] = if *name == addon_units::NET { &["--no-block"] } else { &[] };
        systemctl(&[&["enable", "--now"][..], wait, &[name]].concat())?;
    }
    Ok(())
}

fn remove_files(dir: &Path, names: &[&str]) -> Result<()> {
    for name in names {
        match fs::remove_file(dir.join(name)) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => return Err(e).with_context(|| format!("remove {name}")),
            _ => {}
        }
    }
    Ok(())
}

/// Writes the unit files into dir where they are not there or differ; returns how many it wrote. A
/// second run writes none.
fn write_files(dir: &Path, units: Vec<(&'static str, String)>) -> Result<usize> {
    let mut written = 0;
    for (name, text) in units {
        let path = dir.join(name);
        if fs::read_to_string(&path).is_ok_and(|have| have == text) {
            continue;
        }
        // Replaced whole: systemd may read a unit while it is written, and a write cut short
        // (a full disk) would leave the update timer broken.
        crate::config::write_as(&path, text.as_bytes(), 0o644, None)?;
        written += 1;
    }
    Ok(written)
}

/// Installs the units of addons v3 and touches no other: an update that switches them on may still
/// go back, and the rest is then as the version before left it.
pub fn install_v3_units() -> Result<()> {
    need_systemd()?;
    install_v3_in(Path::new(UNIT_DIR), &mut systemctl)
}

fn install_v3_in(dir: &Path, systemctl: Systemctl) -> Result<()> {
    write_files(dir, addon_units::units())?;
    start_units(&addon_units::ENABLED, systemctl)
}

/// Takes the units of addons v3 away and touches no other. It comes after the containers, whose tables
/// they look after, and before the tables and the bridge are taken away, as they put them back. After an
/// error the files are still there, for another try; where there are none it does nothing.
pub fn remove_v3_units() -> Result<()> {
    remove_v3_in(Path::new(UNIT_DIR), &mut systemctl)
}

fn remove_v3_in(dir: &Path, systemctl: Systemctl) -> Result<()> {
    if !addon_units::NAMES.iter().any(|name| dir.join(name).exists()) {
        return Ok(());
    }
    stop_units(dir, &addon_units::NAMES, systemctl)?;
    remove_files(dir, &addon_units::NAMES)?;
    systemctl(&["daemon-reload"])
}

/// Takes every unit of mikan's off the server (mikan uninstall), as far as it goes.
pub fn remove_units() {
    remove_in(Path::new(UNIT_DIR), &mut systemctl);
}

fn remove_in(dir: &Path, systemctl: Systemctl) {
    // Not the services the watches start: this command may run in a terminal session of support,
    // and would end with it. Those of addons v3 go too, for they put back the firewall tables.
    let running = [&WATCHES[..], &NODE_WATCHES, &addon_units::NAMES].concat();
    if let Err(e) = stop_units(dir, &running, systemctl) {
        crate::warn(&format!("mikan: {e:#}"));
    }
    for name in UNIT_NAMES.iter().chain(&NODE_UNITS).chain(&addon_units::NAMES) {
        let _ = fs::remove_file(dir.join(name));
    }
    let _ = systemctl(&["daemon-reload"]);
}

fn systemctl(args: &[&str]) -> Result<()> {
    crate::system::run_quiet("systemctl", args)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;

    /// The files install_in leaves in dir, without systemd; how many of them it wrote.
    fn write_units(dir: &Path, server: Server) -> Result<usize> {
        remove_files(dir, &unwanted(server))?;
        write_files(dir, wanted(server))
    }

    const PANEL: Server = Server { panel: true, terminal_off: false, addons_v3: Some(false) };
    const NODE: Server = Server { panel: false, ..PANEL };
    const NO_TERMINAL: Server = Server { terminal_off: true, ..PANEL };
    const WITH_ADDONS: Server = Server { addons_v3: Some(true), ..PANEL };

    /// The units of addons v3 in the order they are stopped: the health check brings the others back,
    /// the timers and the path unit start the services.
    const ADDONS_STOPPED: &str = "mikan-addon-health.timer mikan-addon-stop.timer mikan-addon-stop.path \
        mikan-addons-watch.service mikan-addons-net.service mikan-addon-stop.service mikan-addon-health.service";

    /// A systemctl that writes down what it is asked.
    fn noting(calls: &mut Vec<String>) -> impl FnMut(&[&str]) -> Result<()> {
        |args| {
            calls.push(args.join(" "));
            Ok(())
        }
    }

    fn is_there(dir: &Path, name: &str) -> bool {
        dir.join(name).exists()
    }

    // The panel moves a blocked inbound and puts a cascade relay on a port of this pool;
    // the installer must have opened them all.
    #[test]
    fn pool_matches_the_panel() {
        let go = fs::read_to_string("../internal/panel/domain/ports.go").unwrap();
        let start = go.find("var PortPool = []int{").expect("domain.PortPool") + "var PortPool = []int{".len();
        let list = &go[start..start + go[start..].find('}').unwrap()];
        let pool: Vec<u16> = list.split(',').map(|p| p.trim().parse().unwrap()).collect();
        assert_eq!(pool, POOL);
    }

    // What a container prints is not a command: only a port (range) and a protocol pass.
    #[test]
    fn only_port_rules_reach_ufw() {
        for ok in ["443/tcp", "8443/udp", "20000:20010/tcp", "1/tcp", "65535/udp"] {
            assert!(valid_rule(ok), "{ok}");
        }
        for bad in [
            "",
            "443",
            "443/icmp",
            "0/tcp",
            "65536/tcp",
            "99999/tcp",
            "-1/tcp",
            "443/tcp;ls",
            "443/tcp --force",
            "--help/tcp",
            "443:/tcp",
            ":443/tcp",
            "20010:20000/tcp",
            "4 43/tcp",
            "443/TCP",
            "443/tcp\n",
            "1e3/tcp",
            "+443/tcp",
            "443/tcp/udp",
        ] {
            assert!(!valid_rule(bad), "{bad:?}");
        }
        assert!(allow("--help").is_err());
    }

    // The command is replaced only by a file that runs and is the release meant: a
    // truncated or wrong download leaves the working one.
    #[test]
    fn the_command_is_replaced_only_by_a_working_release() {
        use std::os::unix::fs::PermissionsExt;
        let d = tmpdir("bin");
        let bin = d.join("mikan");
        fs::write(&bin, "#!/bin/sh\necho mikan 0.4.3\n").unwrap();
        fs::set_permissions(&bin, fs::Permissions::from_mode(0o755)).unwrap();
        let old = fs::read(&bin).unwrap();
        let new = b"#!/bin/sh\necho mikan 0.4.4\n";
        for (what, data, release) in [
            ("wrong release", &new[..], Some("0.4.5")),
            ("does not run", &b"#!/bin/sh\nexit 3\n"[..], None),
            ("truncated", &new[..8], Some("0.4.4")),
            ("empty", &b""[..], None),
        ] {
            assert!(replace_at(&bin, data, release).is_err(), "{what} replaced the command");
            assert_eq!(fs::read(&bin).unwrap(), old, "{what}");
            assert!(!d.join("mikan.new").exists(), "{what} left its file");
        }
        replace_at(&bin, new, Some("0.4.4")).unwrap();
        assert_eq!(fs::read(&bin).unwrap(), new);
        assert_eq!(fs::metadata(&bin).unwrap().permissions().mode() & 0o777, 0o755);
        fs::remove_dir_all(&d).unwrap();
    }

    // A oneshot unit has no time limit unless it is given one.
    #[test]
    fn update_units_have_a_time_limit() {
        for panel in [true, false] {
            for (name, text) in units(panel) {
                if name.ends_with(".service") {
                    assert!(text.contains("TimeoutStartSec="), "{name}");
                }
            }
        }
    }

    // A panel's path units watch the panel's requests, a node's the node's: the same units,
    // the path units apart.
    #[test]
    fn the_request_unit_watches_the_directory_of_what_the_server_runs() {
        let (panel, node) = (units(true), units(false));
        assert_eq!(panel.len(), UNIT_NAMES.len());
        let unit = |all: &[(&str, String)], name: &str| all.iter().find(|(n, _)| *n == name).unwrap().1.clone();
        for (kind, command) in [("update", "update --requested"), ("doctor", "doctor --requested"), ("restart", "restart --requested")] {
            let path_unit = format!("mikan-{kind}-request.path");
            let (p, n) = (unit(&panel, &path_unit), unit(&node, &path_unit));
            assert!(p.contains(&format!("\nPathExists=/opt/mikan/data/panel/{kind}/request\n")), "{kind}");
            assert!(n.contains(&format!("\nPathExists=/opt/mikan/data/node/{kind}/request\n")), "{kind}");
            assert!(!p.contains("data/node") && !n.contains("data/panel"), "{kind}");
            // both run the same command, which finds out by itself whose request it is
            let service = unit(&node, &format!("mikan-{kind}-request.service"));
            assert!(service.contains(&format!("ExecStart=/usr/local/bin/mikan {command}\n")), "{kind}");
            assert!(n.contains(&format!("Unit=mikan-{kind}-request.service")), "{kind}");
        }
        for ((pn, pt), (nn, nt)) in panel.iter().zip(&node) {
            assert_eq!(pn, nn);
            assert!(UNIT_NAMES.contains(pn), "{pn}");
            if !pn.ends_with(".path") {
                assert_eq!(pt, nt, "{pn} is the same on a panel and on a node");
            }
        }
        // what is enabled is a unit that exists
        assert!(WATCHES.iter().all(|w| UNIT_NAMES.contains(w)));
    }

    // The terminal's request lies deeper (support/terminal/), the agent is the one fixed
    // command, it runs apart from the others and is enabled like them.
    #[test]
    fn the_terminal_unit_watches_its_own_request_and_runs_the_agent() {
        let (panel, node) = (units(true), units(false));
        let unit = |all: &[(&str, String)], name: &str| all.iter().find(|(n, _)| *n == name).unwrap().1.clone();
        let (p, n) = (unit(&panel, "mikan-terminal-request.path"), unit(&node, "mikan-terminal-request.path"));
        assert!(p.contains("\nPathExists=/opt/mikan/data/panel/support/terminal/request\n") && !p.contains("data/node"));
        assert!(n.contains("\nPathExists=/opt/mikan/data/node/support/terminal/request\n") && !n.contains("data/panel"));
        assert!(p.contains("Unit=mikan-terminal-request.service"));
        let service = unit(&panel, "mikan-terminal-request.service");
        assert_eq!(service, unit(&node, "mikan-terminal-request.service"));
        assert!(service.contains("\nExecStart=/usr/local/bin/mikan terminal-agent\n"));
        // A session is a long-running process whose whole cgroup goes with it, and that is
        // stopped at 25 hours whatever happens (a grant lasts 24 at most).
        for want in ["Type=simple", "KillMode=control-group", "SendSIGKILL=yes", "RuntimeMaxSec=25h"] {
            assert!(service.contains(want), "{want}");
        }
        assert!(WATCHES.contains(&"mikan-terminal-request.path"));
    }

    // Run again, the install leaves the files alone: a server that is up to date is not
    // rewritten, one with an older unit set (no doctor or restart unit, a changed text) gets
    // what is missing and nothing else.
    #[test]
    fn writing_the_units_is_idempotent() {
        let d = tmpdir("write-units");
        assert_eq!(write_units(&d, PANEL).unwrap(), UNIT_NAMES.len());
        assert_eq!(write_units(&d, PANEL).unwrap(), 0, "a second run rewrites nothing");
        assert!(units_current_in(&d, PANEL));
        // An installer of 0.5.1.0 wrote the update units only.
        for gone in
            ["mikan-doctor-request.service", "mikan-doctor-request.path", "mikan-restart-request.service", "mikan-restart-request.path"]
        {
            fs::remove_file(d.join(gone)).unwrap();
        }
        assert!(!units_current_in(&d, PANEL), "an old install is not current: mikan update brings the new units");
        assert_eq!(write_units(&d, PANEL).unwrap(), 4);
        assert!(units_current_in(&d, PANEL));
        // A changed file is put back, the others stay.
        fs::write(d.join("mikan-doctor-request.path"), "[Path]\nPathExists=/tmp/x\n").unwrap();
        assert_eq!(write_units(&d, PANEL).unwrap(), 1);
        assert!(units_current_in(&d, PANEL));
        // The same directory for a node: its own watches, the files that are the same stay.
        let before = fs::read_to_string(d.join("mikan-update.timer")).unwrap();
        assert_eq!(write_units(&d, NODE).unwrap(), 4 + NODE_UNITS.len(), "only the four path units differ, and the node's own are new");
        assert_eq!(fs::read_to_string(d.join("mikan-update.timer")).unwrap(), before);
        assert!(fs::read_to_string(d.join("mikan-restart-request.path")).unwrap().contains("data/node/restart/request"));
        assert!(units_current_in(&d, NODE));
        // Back to a panel: the node's own units go.
        write_units(&d, PANEL).unwrap();
        assert!(NODE_UNITS.iter().all(|n| !d.join(n).exists()) && units_current_in(&d, PANEL));
        fs::remove_dir_all(&d).unwrap();
    }

    // The rule of a node's API port is a node's: its path unit watches the node's request, its
    // timer lifts the rule within a minute of the panel staying away too long, both run the
    // same fixed command and are enabled.
    #[test]
    fn the_api_lock_units_are_a_nodes() {
        let (panel, node) = (wanted(PANEL), wanted(NODE));
        assert!(panel.iter().all(|(n, _)| !NODE_UNITS.contains(n)));
        let unit = |name: &str| node.iter().find(|(n, _)| *n == name).unwrap().1.clone();
        assert!(unit("mikan-apilock.service").contains("\nExecStart=/usr/local/bin/mikan api-lockdown --requested\n"));
        assert!(unit("mikan-apilock.service").contains("TimeoutStartSec="));
        assert!(unit("mikan-apilock.path").contains("\nPathExists=/opt/mikan/data/node/apilock/request\nUnit=mikan-apilock.service\n"));
        let timer = unit("mikan-apilock.timer");
        assert!(
            timer.contains("\nOnUnitActiveSec=1min\n")
                && timer.contains("\nOnBootSec=1min\n")
                && timer.contains("Unit=mikan-apilock.service")
        );
        assert!(NODE_WATCHES.iter().all(|w| NODE_UNITS.contains(w)));
        for (name, text) in node_units() {
            assert!(!text.contains("$") && !text.contains("%"), "{name}: nothing is expanded from outside");
        }
    }

    // The units that answer a container run mikan with a flag nothing in a request can change.
    #[test]
    fn the_new_units_run_a_fixed_command() {
        for panel in [true, false] {
            for (name, text) in units(panel) {
                if name.starts_with("mikan-doctor-request")
                    || name.starts_with("mikan-restart-request")
                    || name.starts_with("mikan-terminal-request")
                {
                    assert!(!text.contains("$") && !text.contains("%"), "{name}: nothing is expanded from outside");
                }
            }
        }
    }

    // The panel wakes the server by this unit after every change to its addons, so a few in a row are no
    // fault: a start too many in the interval fails the path unit as well, and nothing the panel asks for
    // is heard any more. Some limit stays: a request nobody can take away would start it without a pause.
    #[test]
    fn a_few_wakes_in_a_row_do_not_end_the_watch_on_requests() {
        for panel in [true, false] {
            let all = units(panel);
            let (_, text) = all.iter().find(|(name, _)| *name == "mikan-update-request.service").unwrap();
            let head = text.split("\n[Service]").next().unwrap();
            for line in ["StartLimitIntervalSec=10s", "StartLimitBurst=30"] {
                assert!(head.lines().any(|l| l == line), "{line}");
            }
        }
    }

    // A server updated by an older command has the older units: a node with none of the
    // request unit, a panel's file on a node, are not current; each mode's own are.
    #[test]
    fn units_are_current_for_the_mode_they_were_written_for() {
        let d = tmpdir("units");
        assert!(!units_current_in(&d, PANEL) && !units_current_in(&d, NODE), "nothing written yet");
        let write = |server: Server| {
            write_units(&d, server).unwrap();
        };
        write(NODE);
        assert!(units_current_in(&d, NODE));
        assert!(!units_current_in(&d, PANEL), "a node's units are not a panel's");
        write(PANEL);
        assert!(units_current_in(&d, PANEL) && !units_current_in(&d, NODE));
        // a node of 0.5.0.1: the timer and the services, no path unit
        write(NODE);
        fs::remove_file(d.join("mikan-update-request.path")).unwrap();
        assert!(!units_current_in(&d, NODE), "a node without the request unit gets it on its next update");
        // an older text of the path unit
        write(NODE);
        let old = fs::read_to_string(d.join("mikan-update-request.path")).unwrap().replace("data/node/", "data/panel/");
        fs::write(d.join("mikan-update-request.path"), old).unwrap();
        assert!(!units_current_in(&d, NODE));
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn firewall_rules() {
        let r = rules(Kind::Panel, Some(21355));
        assert_eq!(&r[..4], ["21355/tcp", "80/tcp", "443/tcp", "443/udp"]);
        assert!(r.contains(&"9443/udp".to_string()));
        assert_eq!(rules(Kind::Node, Some(25305))[0], "25305/tcp");
        // A node gets 80 for its certificate, also when its API port opens for the panel alone.
        assert!(rules(Kind::Node, Some(25305)).contains(&"80/tcp".to_string()));
        assert!(rules(Kind::Node, None).contains(&"80/tcp".to_string()));
        // What an update opens again: 80 and the pool, wherever a node runs.
        let u = rules(Kind::Panel, None);
        assert_eq!(u[0], "80/tcp");
        assert!(u.contains(&"12443/udp".to_string()) && u.iter().all(|r| valid_rule(r)));
        assert_eq!(u, rules(Kind::Node, None));
        // A panel alone answers on its port and gets its certificate on 80: nothing of the VPN's.
        assert_eq!(rules(Kind::PanelAlone, Some(443)), ["443/tcp", "80/tcp"]);
        assert_eq!(rules(Kind::PanelAlone, None), ["80/tcp"]);
    }

    // A panel that runs alone again closes what its node took, but the ports it answers on (its
    // own, a port of its own for subscriptions) and 80.
    #[test]
    fn a_panel_alone_closes_the_node_rules() {
        assert_eq!(node_rules(&[21355]), pool_rules());
        assert_eq!(node_rules(&[]), pool_rules());
        let on_443 = node_rules(&[443]);
        assert!(!on_443.contains(&"443/tcp".to_string()) && on_443.contains(&"443/udp".to_string()), "{on_443:?}");
        assert_eq!(on_443.len(), pool_rules().len() - 1);
        assert!(node_rules(&[8443]).iter().all(|r| r != "8443/tcp" && r != ACME_RULE && valid_rule(r)));
        // The panel on 2053, its subscriptions on 8443: both stay open.
        let both = node_rules(&[2053, 8443]);
        assert!(!both.iter().any(|r| r == "2053/tcp" || r == "8443/tcp"), "{both:?}");
        assert_eq!(both.len(), pool_rules().len() - 2);
    }

    // MIKAN_SUPPORT_ACCESS=off: the terminal's units are neither written nor left behind.
    #[test]
    fn support_access_off_keeps_the_terminal_units_away() {
        let d = std::env::temp_dir().join(format!("mikan-units-off-{}", std::process::id()));
        fs::create_dir_all(&d).unwrap();
        write_units(&d, PANEL).unwrap();
        assert!(d.join(TERMINAL_UNITS[1]).exists());
        assert!(!units_current_in(&d, NO_TERMINAL), "turned off with the units still there");
        assert_eq!(write_units(&d, NO_TERMINAL).unwrap(), 0, "the other units are the current ones already");
        assert!(TERMINAL_UNITS.iter().all(|n| !d.join(n).exists()));
        assert!(units_current_in(&d, NO_TERMINAL));
        assert!(!units_current_in(&d, PANEL), "turned on again: the terminal's units come back");
        assert_eq!(write_units(&d, PANEL).unwrap(), 2);
        let _ = fs::remove_dir_all(&d);
    }

    // Settings that cannot be read may say MIKAN_SUPPORT_ACCESS=off: the terminal's units stay
    // away, as they do for off, and only readable settings without it bring them.
    #[test]
    fn unread_settings_keep_the_terminal_units_away() {
        let d = crate::testdir::tmpdir("unread");
        let settings = |text: &str| fs::write(d.join(crate::config::FILE), text).unwrap();
        settings(r#"{"MIKAN_SUPPORT_ACCESS": "off", "PANEL_PORT": "2053 x"}"#);
        assert!(Server::read(&d, true).terminal_off);
        assert!(wanted(Server::read(&d, true)).iter().all(|(name, _)| !TERMINAL_UNITS.contains(name)));
        settings(r#"{"MIKAN_SUPPORT_ACCESS": "off"}"#);
        assert!(Server::read(&d, true).terminal_off);
        settings(r#"{"PANEL_PORT": "2053"}"#);
        assert!(!Server::read(&d, true).terminal_off, "on unless the settings say off");
        fs::remove_dir_all(&d).unwrap();
    }

    // Before the switch no server has a unit of addons v3, and a node never does.
    #[test]
    fn the_units_of_addons_v3_are_a_panels_that_has_them_on() {
        let d = tmpdir("switch");
        let read = |settings: &str, panel: bool| {
            fs::write(d.join(crate::config::FILE), settings).unwrap();
            Server::read(&d, panel)
        };
        for (settings, panel, on) in [
            (r#"{"MIKAN_ADDONS_V3": "on"}"#, true, true),
            (r#"{"MIKAN_ADDONS_V3": "on", "MIKAN_LOCAL_NODE": "off"}"#, true, true),
            (r#"{"MIKAN_ADDONS_V3": "off"}"#, true, false),
            ("{}", true, false),
            (r#"{"MIKAN_MODE": "node", "MIKAN_ADDONS_V3": "on"}"#, false, false),
        ] {
            let server = read(settings, panel);
            for name in addon_units::NAMES {
                assert_eq!(wanted(server).iter().any(|(n, _)| *n == name), on, "{settings}: {name}");
                assert_eq!(unwanted(server).contains(&name), !on, "{settings}: {name}");
            }
            for name in addon_units::ENABLED {
                assert_eq!(watches(server).contains(&name), on, "{settings}: {name}");
            }
        }
        fs::remove_dir_all(&d).unwrap();
    }

    // Settings nobody can read may be those of a server whose addons run: what holds them apart and
    // stops them stays, and a server without addons gets nothing.
    #[test]
    fn unread_settings_leave_the_units_of_addons_v3_alone() {
        let d = tmpdir("unread-v3");
        fs::write(d.join(crate::config::FILE), r#"{"MIKAN_ADDONS_V3": "on", "PANEL_PORT": "2053 x"}"#).unwrap();
        let unread = Server::read(&d, true);
        assert_eq!(write_units(&d, unread).unwrap(), UNIT_NAMES.len() - TERMINAL_UNITS.len());
        assert!(units_current_in(&d, unread) && !addon_units::NAMES.iter().any(|n| is_there(&d, n)));
        write_units(&d, WITH_ADDONS).unwrap();
        assert_eq!(write_units(&d, unread).unwrap(), 0);
        assert!(units_current_in(&d, unread) && addon_units::NAMES.iter().all(|n| is_there(&d, n)));
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn the_switch_brings_the_units_of_addons_v3_and_takes_them() {
        let d = tmpdir("addons-v3");
        write_units(&d, PANEL).unwrap();
        assert!(!units_current_in(&d, WITH_ADDONS), "switched on with none of the units");
        assert_eq!(write_units(&d, WITH_ADDONS).unwrap(), addon_units::NAMES.len());
        assert!(units_current_in(&d, WITH_ADDONS));
        assert_eq!(write_units(&d, WITH_ADDONS).unwrap(), 0, "a second run rewrites nothing");
        fs::write(d.join(addon_units::WATCH), "[Service]\nExecStart=/bin/true\n").unwrap();
        assert!(!units_current_in(&d, WITH_ADDONS));
        assert_eq!(write_units(&d, WITH_ADDONS).unwrap(), 1);
        assert!(!units_current_in(&d, PANEL), "switched off with the units still there");
        assert_eq!(write_units(&d, PANEL).unwrap(), 0);
        assert!(units_current_in(&d, PANEL) && !addon_units::NAMES.iter().any(|n| is_there(&d, n)));
        fs::remove_dir_all(&d).unwrap();
    }

    // Whoever installs the units holds the lock (an update, a change of the settings), and the net
    // takes it as well: waited for, it would hold them up until its time limit.
    #[test]
    fn the_net_of_addons_is_started_and_not_waited_for() {
        let d = tmpdir("start-v3");
        let mut calls = Vec::new();
        install_in(&d, WITH_ADDONS, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls[0], "daemon-reload", "systemd knows the files before it starts them");
        let started: Vec<&str> = calls[1..].iter().map(|c| c.strip_prefix("enable --now ").unwrap()).collect();
        let mut want = WATCHES.to_vec();
        want.extend([
            "--no-block mikan-addons-net.service",
            "mikan-addons-watch.service",
            "mikan-addon-stop.path",
            "mikan-addon-stop.timer",
            "mikan-addon-health.timer",
        ]);
        assert_eq!(started, want);
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn a_server_starts_the_units_it_has() {
        for (server, want) in [
            (PANEL, WATCHES.to_vec()),
            (NO_TERMINAL, WATCHES.into_iter().filter(|n| !TERMINAL_UNITS.contains(n)).collect()),
            (NODE, [&WATCHES[..], &NODE_WATCHES].concat()),
        ] {
            let d = tmpdir("start");
            let mut calls = Vec::new();
            install_in(&d, server, &mut noting(&mut calls)).unwrap();
            let want: Vec<String> = want.iter().map(|name| format!("enable --now {name}")).collect();
            assert_eq!(calls, [&["daemon-reload".to_owned()][..], &want].concat());
            fs::remove_dir_all(&d).unwrap();
        }
    }

    // By the files of units that did not stop the next run sees that they are to go.
    #[test]
    fn units_of_addons_v3_that_do_not_stop_keep_their_files() {
        let d = tmpdir("does-not-stop");
        write_units(&d, WITH_ADDONS).unwrap();
        let mut stuck = |args: &[&str]| if args[0] == "disable" { Err(anyhow::anyhow!("Job failed")) } else { Ok(()) };
        install_in(&d, PANEL, &mut stuck).unwrap();
        assert!(!units_current_in(&d, PANEL) && addon_units::NAMES.iter().all(|n| is_there(&d, n)));
        install_in(&d, PANEL, &mut |_| Ok(())).unwrap();
        assert!(units_current_in(&d, PANEL) && !addon_units::NAMES.iter().any(|n| is_there(&d, n)));
        fs::remove_dir_all(&d).unwrap();
    }

    // What a server must not have any more is stopped while its file is there, or systemd would not
    // know it, and only then taken away. What starts a service goes before it.
    #[test]
    fn units_are_stopped_before_their_files_go() {
        for (before, after, gone) in [
            (WITH_ADDONS, PANEL, ADDONS_STOPPED),
            (PANEL, NO_TERMINAL, "mikan-terminal-request.path mikan-terminal-request.service"),
            (NODE, PANEL, "mikan-apilock.path mikan-apilock.timer mikan-apilock.service"),
        ] {
            let d = tmpdir("switch-off");
            write_units(&d, before).unwrap();
            let mut calls = Vec::new();
            install_in(&d, after, &mut |args: &[&str]| {
                calls.push((args.join(" "), gone.split(' ').filter(|n| is_there(&d, n)).count()));
                Ok(())
            })
            .unwrap();
            let all = gone.split(' ').count();
            assert_eq!(calls[0], (format!("disable --now {gone}"), all));
            assert_eq!(calls[1], (format!("reset-failed {gone}"), all));
            assert_eq!(calls[2], ("daemon-reload".to_owned(), 0));
            assert!(units_current_in(&d, after));
            fs::remove_dir_all(&d).unwrap();
        }
    }

    // An update that goes back takes what it had put in and no more: the other units are the ones
    // of the version before, byte for byte.
    #[test]
    fn the_units_of_addons_v3_come_and_go_alone() {
        let d = tmpdir("v3-alone");
        let old = "[Timer]\nOnCalendar=weekly\n";
        fs::write(d.join("mikan-update.timer"), old).unwrap();
        let mut calls = Vec::new();
        install_v3_in(&d, &mut noting(&mut calls)).unwrap();
        assert!(addon_units::units().iter().all(|(n, text)| fs::read_to_string(d.join(n)).unwrap() == *text));
        assert_eq!(fs::read_dir(&d).unwrap().count(), addon_units::NAMES.len() + 1);
        assert_eq!(calls.len(), 1 + addon_units::ENABLED.len());
        assert!(calls[1..].iter().all(|c| c.contains("mikan-addon")), "{calls:?}");
        calls.clear();
        remove_v3_in(&d, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls, [format!("disable --now {ADDONS_STOPPED}"), format!("reset-failed {ADDONS_STOPPED}"), "daemon-reload".into()]);
        assert_eq!(fs::read_dir(&d).unwrap().count(), 1);
        assert_eq!(fs::read_to_string(d.join("mikan-update.timer")).unwrap(), old);
        // Again, on a server that has none: nothing to do, and no systemd needed for it.
        calls.clear();
        remove_v3_in(&d, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls, Vec::<String>::new());
        fs::remove_dir_all(&d).unwrap();
    }

    // The watch would put the tables back that the caller takes away next. While it may still run
    // the units stay, and the caller can try again.
    #[test]
    fn units_that_do_not_stop_are_not_forgotten() {
        let d = tmpdir("v3-stuck");
        install_v3_in(&d, &mut |_: &[&str]| Ok(())).unwrap();
        let e = remove_v3_in(&d, &mut |args: &[&str]| bail!("systemctl {} failed: no answer", args[0])).unwrap_err();
        assert!(format!("{e:#}").contains("systemctl disable failed: no answer"), "{e:#}");
        assert!(addon_units::NAMES.iter().all(|n| is_there(&d, n)));
        fs::remove_dir_all(&d).unwrap();
    }

    // `mikan uninstall` may run in a terminal session of support, and must live to its end: the
    // services behind the watches are not stopped. Those of addons v3 are, as the watch puts back
    // the tables that go next.
    #[test]
    fn uninstall_takes_every_unit() {
        for (server, more) in
            [(PANEL, String::new()), (NODE, format!(" {}", NODE_WATCHES.join(" "))), (WITH_ADDONS, format!(" {ADDONS_STOPPED}"))]
        {
            let d = tmpdir("uninstall");
            write_units(&d, server).unwrap();
            fs::write(d.join("docker.service"), "").unwrap();
            let mut calls = Vec::new();
            // Whatever systemd says, nothing of mikan stays.
            remove_in(&d, &mut |args: &[&str]| {
                calls.push(args.join(" "));
                bail!("no answer")
            });
            assert_eq!(calls, [format!("disable --now {}{more}", WATCHES.join(" ")), "daemon-reload".into()]);
            assert_eq!(fs::read_dir(&d).unwrap().count(), 1, "the units of others stay");
            fs::remove_dir_all(&d).unwrap();
        }
    }

    // The watch runs all the time, on the command it was started from: a new one takes over, or it
    // would put back the tables of the version before.
    #[test]
    fn the_watch_goes_on_with_the_new_command() {
        let d = tmpdir("watch");
        let mut calls = Vec::new();
        restart_watch(&d, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls, Vec::<String>::new(), "a server without addons v3 has no watch");
        write_units(&d, WITH_ADDONS).unwrap();
        restart_watch(&d, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls, ["try-restart mikan-addons-watch.service"], "one that is stopped stays so");
        fs::remove_dir_all(&d).unwrap();
    }

    // The health check wants the unit, so all it takes is that the unit is not active.
    #[test]
    fn the_addons_come_up_again_with_their_unit() {
        let d = tmpdir("up-later");
        let mut calls = Vec::new();
        bring_up_later(&d, &mut noting(&mut calls)).unwrap();
        write_units(&d, WITH_ADDONS).unwrap();
        bring_up_later(&d, &mut noting(&mut calls)).unwrap();
        assert_eq!(calls, ["stop --no-block mikan-addons-net.service"]);
        let health = fs::read_to_string(d.join("mikan-addon-health.service")).unwrap();
        assert!(health.lines().any(|line| line.starts_with("Wants=") && line.contains(addon_units::NET)));
        fs::remove_dir_all(&d).unwrap();
    }
}
