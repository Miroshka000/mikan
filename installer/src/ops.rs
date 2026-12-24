//! The server's commands: what the menu does, for scripts and old habits (the bash
//! `mikan` of 0.3.8 and before had the same names). Updates are in update.rs, backups in
//! backup.rs.

use std::fs::{self, OpenOptions};
use std::io::{BufRead, IsTerminal, Write};
use std::net::IpAddr;
use std::os::unix::fs::OpenOptionsExt;
use std::path::Path;
use std::process::Stdio;
use std::time::{Duration, Instant, SystemTime};

use anyhow::{Context, Result, anyhow, bail};
use rustix::event::{PollFd, PollFlags, poll};
use rustix::io::{Errno, retry_on_intr};
use rustix::termios::{LocalModes, OptionalActions, tcgetattr, tcsetattr};

use crate::config::{Config, Kind};
use crate::setup;
use crate::terminal::{self, permit, permit::Permit};
use crate::transition::{stage, survey, text};
use crate::{DIR, acme, docker, doctor, hello, host, lock, panelfs, release, system};

mod uninstall;

pub use uninstall::uninstall;

pub struct Install {
    pub config: Config,
    pub node: bool,
}

impl Install {
    pub fn load() -> Result<Self> {
        Self::load_in(Path::new(DIR))
    }

    /// The install in root, which is DIR but in tests.
    fn load_in(root: &Path) -> Result<Self> {
        let config = Config::load(root).map_err(|e| {
            let missing = e.root_cause().downcast_ref::<std::io::Error>().is_some_and(|io| io.kind() == std::io::ErrorKind::NotFound);
            // Only missing settings mean "not installed": settings that cannot be read say why.
            if missing { anyhow!("mikan is not installed here: run `mikan install`") } else { e }
        })?;
        let node = config.get("MIKAN_MODE") == Some("node");
        Ok(Self { config, node })
    }

    /// Takes the shared lock, for as long as the guard lives, and reads the settings under it: the command
    /// it has waited for, such as an update, may have changed them.
    pub fn locked() -> Result<(Option<lock::Guard>, Self)> {
        Self::locked_in(Path::new(DIR), Path::new(lock::FILE))
    }

    fn locked_in(root: &Path, file: &Path) -> Result<(Option<lock::Guard>, Self)> {
        let guard = lock::acquire_at(file, lock::Wait::Block, &mut crate::out)?;
        Ok((guard, Self::load_in(root)?))
    }

    /// The version installed: the settings know it since 0.3.9, the image before that.
    pub fn version(&self) -> String {
        if let Some(v) = self.config.get("MIKAN_VERSION") {
            return v.to_owned();
        }
        let service = if self.node { "node" } else { "panel" };
        let bin = if self.node { "/usr/local/bin/mikan-node" } else { "mikan" };
        docker::output_within(docker::compose(&["exec", "-T", service, bin, "version"]), docker::ASK_LIMIT)
            .ok()
            .filter(|o| o.status.success())
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_owned())
            .filter(|v| !v.is_empty())
            .unwrap_or_else(|| "unknown".into())
    }

    /// A node's API port; None for a panel.
    pub fn node_port(&self) -> Option<u16> {
        if !self.node {
            return None;
        }
        self.config.get("NODE_API_PORT").and_then(|p| p.parse().ok())
    }

    /// What the server runs: a node, or a panel with or without its own node.
    pub fn kind(&self) -> Kind {
        if self.node { Kind::Node } else { self.config.kind() }
    }

    /// The panel's port, as the settings name it.
    pub fn panel_port(&self) -> Option<u16> {
        self.config.get("PANEL_PORT").and_then(|p| p.parse().ok())
    }

    /// Refuses a node's server: what only a panel's server does, a panel with its own node or
    /// one alone.
    pub fn require_panel(&self) -> Result<()> {
        if self.node {
            bail!("this server is a node: the panel it is joined to manages it (Servers page)");
        }
        Ok(())
    }

    pub fn ufw(&self) -> bool {
        self.config.get("MIKAN_UFW") != Some("0")
    }
}

/// `mikan admin …` in the panel with the terminal attached; exits with its status.
pub fn admin(args: &[&str]) -> Result<()> {
    Install::load()?.require_panel()?;
    let mut full = vec!["exec", "-T", "panel", "mikan", "admin"];
    full.extend_from_slice(args);
    let status = docker::compose(&full).status()?;
    if !status.success() {
        std::process::exit(status.code().unwrap_or(1));
    }
    Ok(())
}

/// The largest PEM file the panel takes (tlscert.MaxPEM).
const MAX_PEM: u64 = 64 << 10;

/// Installs an own certificate: both files go to the panel on stdin, never on the
/// command line or into another file; the panel checks them and serves them at once.
/// `mikan cert proxy <domain>`: Let's Encrypt checks domain on port 80, which nginx or Caddy
/// may hold on this server. The rule that passes the check to mikan goes into that web
/// server (backed up, tested, reloaded; or shown when it cannot be added), and mikan
/// answers on a local port behind it. With port 80 free again, mikan takes it back.
pub fn cert_proxy(domain: &str, yes: bool) -> Result<()> {
    let domain = domain.trim().trim_end_matches('.').to_ascii_lowercase();
    if !crate::net::valid_domain(&domain) && domain.parse::<IpAddr>().is_err() {
        bail!("{domain:?} is not a domain or an IP address: give the address clients reach this server by");
    }
    let (_lock, mut install) = Install::locked()?;
    stage::refuse(&install.config, "mikan cert proxy")?;
    // recreate writes this release's compose file, which runs the panel on PostgreSQL: a
    // panel still on SQLite moves there only through `mikan update`. Asked only where
    // something is about to change.
    let movable = |install: &Install| -> Result<()> {
        if !install.node && install.config.get("MIKAN_DATABASE_URL").is_none() {
            bail!("this panel still keeps its data in SQLite (mikan 0.4): run `mikan update` first, then this command");
        }
        Ok(())
    };
    let what = if install.node { "node" } else { "panel" };
    let owner = system::port_owner(80, system::Proto::Tcp);
    match acme::port80(owner.as_deref(), install.config.get("MIKAN_ACME_LISTEN"), acme::free_port) {
        acme::Port80::Own { drop: false } => {
            crate::out(&format!("Port 80 is free: the {what} answers Let's Encrypt there by itself, nothing to change."));
            Ok(())
        }
        acme::Port80::Own { drop: true } => {
            movable(&install)?;
            install.config.remove("MIKAN_ACME_LISTEN");
            install.config.save()?;
            recreate(&mut install)?;
            crate::out(&format!("Port 80 is free now: the {what} answers Let's Encrypt there by itself again."));
            Ok(())
        }
        acme::Port80::Other(who) => bail!(
            "port 80 is held by {who}, which mikan cannot configure. Free port 80, or make {who} pass /.well-known/acme-challenge/ to 127.0.0.1:{port}, set \"MIKAN_ACME_LISTEN\": \"127.0.0.1:{port}\" in {DIR}/config.json and run: mikan restart",
            port = acme::free_port()
        ),
        acme::Port80::Front(front, port) => {
            movable(&install)?;
            let question = format!(
                "{} holds port 80, where Let's Encrypt checks {domain}. Add a rule that passes only those checks to the {what}? Its config is backed up and tested before a reload.",
                front.name()
            );
            if !yes && !confirm(&question) {
                crate::out(&format!(
                    "Nothing changed. What to add by hand:

{}",
                    acme::manual_text(front, &domain, port)
                ));
                return Ok(());
            }
            let report = acme::setup(front, &domain, port, true);
            // The rule may be in, or left for the admin: mikan answers behind it either way.
            install.config.set("MIKAN_ACME_LISTEN", &acme::listen(port))?;
            install.config.save()?;
            recreate(&mut install)?;
            crate::out(&report.note());
            match report.text() {
                Some(t) => crate::out(&t),
                None => crate::out(&format!(
                    "Done. The {what} gets its certificate by itself within minutes; on the panel's {} page Retry asks for it now.",
                    if install.node { "Nodes" } else { "Settings → Security" }
                )),
            }
            Ok(())
        }
    }
}

/// Starts the containers again with what config.json says now, through this release's compose
/// file: one written by an older mikan may not pass MIKAN_ACME_LISTEN on.
fn recreate(install: &mut Install) -> Result<()> {
    if !install.node && install.config.get("MIKAN_DATABASE_URL").is_none() {
        bail!("this SQLite installation needs mikan update first");
    }
    docker::ensure_compose(Path::new(DIR), &install.config)?;
    docker::up(install.kind())?;
    setup::wait_ready(install.node_port(), Duration::from_secs(90))?;
    install.config.retire_legacy()
}

pub fn cert_set(cert: &Path, key: &Path, node: Option<u32>) -> Result<()> {
    Install::load()?.require_panel()?;
    let mut pem = String::new();
    for path in [cert, key] {
        let size = fs::metadata(path).with_context(|| format!("{}", path.display()))?.len();
        if size > MAX_PEM {
            bail!("{} is larger than a certificate or a key can be", path.display());
        }
        pem.push_str(&fs::read_to_string(path).with_context(|| format!("{}", path.display()))?);
        pem.push('\n');
    }
    let mut args = vec!["cert", "set"];
    let n = node.map(|n| n.to_string());
    if let Some(n) = &n {
        args.extend(["--node", n.as_str()]);
    }
    let out = docker::check(docker::admin(&args, Some(&pem))?)?;
    print!("{}", String::from_utf8_lossy(&out.stdout));
    Ok(())
}

/// `mikan admin cert clear|show` for the panel or a node.
pub fn cert(cmd: &[&str], node: Option<u32>) -> Result<()> {
    let mut args = vec!["cert"];
    args.extend_from_slice(cmd);
    let n = node.map(|n| n.to_string());
    if let Some(n) = &n {
        args.extend(["--node", n.as_str()]);
    }
    admin(&args)
}

/// Inbounds; a new or moved port on this server is opened in ufw.
pub fn inbound(args: &[String]) -> Result<()> {
    let args: Vec<&str> = args.iter().map(String::as_str).collect();
    if !matches!(args.first(), Some(&("add" | "set"))) {
        let mut full = vec!["inbound"];
        full.extend(&args);
        return admin(&full);
    }
    let install = Install::load()?;
    install.require_panel()?;
    let mut full = vec!["exec", "-T", "panel", "mikan", "admin", "inbound"];
    full.extend_from_slice(&args);
    // stdout is "port/network" when the port is on this server; messages are on stderr.
    let out = docker::compose(&full).stderr(Stdio::inherit()).output()?;
    if !out.status.success() {
        std::process::exit(out.status.code().unwrap_or(1));
    }
    let rule = String::from_utf8_lossy(&out.stdout).trim().replacen('-', ":", 1);
    if rule.is_empty() {
        return Ok(());
    }
    // What the panel printed is a port to open, nothing more: it is checked before it is
    // handed to the firewall.
    if !host::valid_rule(&rule) {
        eprintln!("mikan: the panel named {rule:?}, which is not a port to open: ufw is left alone");
        return Ok(());
    }
    if install.ufw() && system::ufw_active() {
        host::allow(&rule)?;
        crate::out(&format!("Opened {rule} in ufw."));
    }
    Ok(())
}

pub fn status() -> Result<()> {
    let install = Install::load()?;
    status_to(&install, &mut crate::out)?;
    let deadline = Instant::now() + RELEASE_DEADLINE;
    // Beside the releases: the marketplace is asked for them, and shares their time.
    let lists = stage::waits(&install.config).then(|| {
        doctor::background(|| Install::load().and_then(|install| survey::here(&install, false)).map(|survey| text::full(&survey)))
    });
    release_line(&install, deadline, &mut crate::out);
    if let Some(lists) = lists {
        crate::out(&lists_line(doctor::answer(&lists, deadline)));
    }
    Ok(())
}

/// What becomes of the addons in the move, as `mikan status` has it: None when it was not read in time.
fn lists_line(lists: Option<Result<String>>) -> String {
    match lists {
        Some(Ok(lists)) => lists,
        Some(Err(why)) => format!("{why:#}"),
        None => "What becomes of the addons was not read in time: mikan update --check".into(),
    }
}

/// How long `mikan status` waits for GitHub, all its questions together, as doctor does: on
/// a server where GitHub is cut off without an answer, the updater's patient downloads
/// (two minutes a try, three tries a file) would hold the status for many minutes.
const RELEASE_DEADLINE: Duration = Duration::from_secs(12);

/// The line of `mikan status` about the releases: is there a newer one to update to.
fn release_line(install: &Install, deadline: Instant, say: &mut dyn FnMut(&str)) {
    let version = install.version();
    let fetch = |url: &str, limit: u64| crate::net::get_until(url, limit, deadline);
    let found = release::keys().and_then(|keys| release::find_with(Some(&version), crate::update::channel(install), &keys, &fetch));
    match found {
        Ok(found) => {
            // Where the answer came from is worth a line only when it is not the index.
            if let Some(why) = &found.fallback {
                say(&format!("The release index is unavailable ({why}): the latest release on GitHub answers instead."));
            }
            let m = &found.manifest;
            match &found.newest {
                Some(newest) if found.unreachable => say(&format!("mikan {newest} is out, but this version cannot update to it directly.")),
                Some(newest) => say(&format!("mikan {newest} is out: mikan update (through mikan {} first)", m.version)),
                None if release::newer(&m.version, &version) => say(&format!("mikan {} is out: mikan update", m.version)),
                None => say("This is the latest release."),
            }
        }
        Err(e) => say(&format!("Cannot check for updates: {e:#}")),
    }
}

/// `mikan status` without the releases, said line by line to say: the containers and
/// whether the panel or the node answers (`mikan support` keeps the lines; GitHub has
/// nothing to tell support).
pub fn status_to(install: &Install, say: &mut dyn FnMut(&str)) -> Result<()> {
    let version = install.version();
    say(&format!("mikan {version}, {}", install.kind().name()));
    if let Some(waiting) = stage::waiting(&install.config) {
        say(&format!("Note: {waiting}: mikan update"));
    } else if let Ok(Some(why)) = stage::cut_short(Path::new(DIR)) {
        say(&format!("Note: {why}"));
    }
    let mut wrong = false;
    let services = docker::services()?;
    for s in &services {
        say(&format!("  {:<6} {}", s.name, s.status));
        wrong |= s.state != "running";
    }
    for s in docker::stats(&services) {
        say(&format!("  {:<16} CPU {:>6}  memory {}", s.name, s.cpu, s.mem));
    }
    if let Some(p) = install.node_port() {
        match system::port_owner(p, system::Proto::Tcp) {
            Some(_) => say(&format!("The node waits for its panel on port {p}.")),
            None => {
                wrong = true;
                say(&format!("The node does not listen on port {p}: mikan logs node"));
            }
        }
    } else if docker::panel_healthy() {
        say("The panel answers.");
    } else {
        wrong = true;
        say("The panel does not answer: mikan logs panel");
    }
    if wrong {
        say("Run mikan doctor for a full check with fixes.");
    }
    Ok(())
}

pub fn logs(service: Option<&str>) -> Result<()> {
    has_logs(Install::load()?.kind(), service)?;
    let mut args = vec!["logs", "-f", "--tail", "200"];
    args.extend(service);
    docker::compose(&args).status()?;
    Ok(())
}

/// Whether a server of kind has the logs of service: a panel alone has no node's to follow,
/// and is told where they are.
fn has_logs(kind: Kind, service: Option<&str>) -> Result<()> {
    if service == Some("node") && kind == Kind::PanelAlone {
        bail!(
            "this panel runs alone, with no node on this server: a node's logs are on its own server (mikan logs node there). A node here too: {}",
            crate::localnode::COMMAND
        );
    }
    Ok(())
}

pub fn restart() -> Result<()> {
    let (_lock, install) = Install::locked()?;
    if stage::waits(&install.config) {
        // The compose.yaml of this release is not for the panel there is.
        crate::out("This server waits for the move to addons v3 (mikan update): a setting changed in config.json counts after it.");
    } else {
        stage::refuse(&install.config, "mikan restart")?;
        // compose.yaml carries config.json's values: a setting changed by hand reaches the
        // containers only through a fresh one, and `up` recreates the services it changed. One of
        // MIKAN_LOCAL_NODE changes the directories they mount, which are made and given first.
        docker::ensure_compose(Path::new(DIR), &install.config)?;
        panelfs::own_dirs(Path::new(DIR), install.kind())?;
        docker::up(install.kind())?;
    }
    docker::restart()?;
    setup::wait_ready(install.node_port(), Duration::from_secs(90))?;
    crate::out("Restarted.");
    Ok(())
}

/// `mikan support-access on [--for D]`: support access is the panel's to give again, and with
/// --for root allows the support terminal on this server until D from now (terminal/permit.rs).
/// Without --for the terminal stays as it is, and the last line says how it stands.
pub fn support_access_on(terminal_for: Option<u64>) -> Result<()> {
    let (_lock, mut install) = Install::locked()?;
    stage::refuse(&install.config, "mikan support-access on")?;
    install.config.remove(host::SUPPORT_ACCESS);
    apply_support_access(&install)?;
    crate::out("Support access is back in the panel's hands: Settings, Security, Support access.");
    let root = Path::new(DIR);
    let now = terminal::now_unix();
    if let Some(secs) = terminal_for {
        permit::allow(root, now + secs)?;
    }
    crate::out(&terminal_line(&permit::read(&permit::host_dir(root)?), now, false));
    Ok(())
}

/// `mikan support-access off`: root's permission for the terminal goes first (end_terminal),
/// then support access itself. It waits for no move to addons v3.
pub fn support_access_off() -> Result<()> {
    let root = Path::new(DIR);
    end_terminal(root)?;
    let (_lock, mut install) = Install::locked()?;
    install.config.set(host::SUPPORT_ACCESS, "off")?;
    if stage::waits(&install.config) {
        support_off_before_the_move(root, &install.config)?;
        docker::compose_run(&["up", "-d", "panel"])?;
        setup::wait_ready(None, Duration::from_secs(90))?;
    } else {
        stage::refuse(&install.config, "mikan support-access off")
            .context("no support terminal runs here, and once a panel does it may open support access")?;
        apply_support_access(&install)?;
    }
    crate::out("Support access is off on this server: the panel opens none, and no support terminal runs here.");
    Ok(())
}

/// Puts support access, off in config, in force on a server whose compose.yaml and units are not of this
/// mikan's release: one line of the file changes. The settings keep it off after the move as well, so they
/// are written first, whatever the file says.
fn support_off_before_the_move(root: &Path, config: &Config) -> Result<()> {
    // While there is a .env the settings are read from it.
    if config.legacy() {
        config.write_legacy()?
    } else {
        config.save()?
    }
    docker::patch_setting(root, host::SUPPORT_ACCESS, "off")
        .context("the panel may still open support access; no support terminal runs here")
}

/// Takes root's permission for the terminal away, then reads the install in root: a session
/// that runs ends within a second even when the settings cannot be read (that error stops the
/// rest of `off`) or an update holds the lock for minutes.
fn end_terminal(root: &Path) -> Result<()> {
    permit::remove(root)?;
    Install::load_in(root).map(drop)
}

/// `mikan support-access status`: the setting, and until when the terminal is allowed.
pub fn support_access_status() -> Result<()> {
    let install = Install::load()?;
    let off = host::support_off(&install.config);
    crate::out(if off {
        "Support access: off on this server; mikan support-access on gives it back to the panel."
    } else {
        "Support access: on; the panel gives it (Settings, Security, Support access)."
    });
    let permit = permit::read(&permit::host_dir(Path::new(DIR))?);
    crate::out(&terminal_line(&permit, terminal::now_unix(), off));
    Ok(())
}

/// The support terminal's line, with what to run when it is off.
fn terminal_line(permit: &Permit, now: u64, access_off: bool) -> String {
    if access_off {
        return "Support terminal: off, as support access is.".into();
    }
    let state = permit.state(now);
    match permit {
        _ if permit.open_until(now).is_some() => format!("Support terminal: {state}; mikan support-access off ends it at once."),
        Permit::Broken(_) => format!("Support terminal: {state}. mikan support-access on --for 24h writes a good permission."),
        _ => format!("Support terminal: {state}. To allow it for a while: mikan support-access on --for 24h (7d at most)."),
    }
}

/// Puts the setting of support access in force: config.json, the support terminal's units
/// (host.rs keeps them away while it is off) and, on a panel, its container, which reads the
/// variable when it is created.
fn apply_support_access(install: &Install) -> Result<()> {
    docker::ensure_compose(Path::new(DIR), &install.config)?;
    if Path::new("/run/systemd/system").exists() {
        host::install_units(!install.node)?;
    }
    if !install.node {
        docker::up(install.kind())?;
        setup::wait_ready(None, Duration::from_secs(90))?;
    }
    Ok(())
}

/// How long a restart the panel asked for waits: the answer to the page that asked goes out
/// before the container it came from stops.
const RESTART_GRACE: Duration = Duration::from_secs(2);

/// `mikan restart --requested` (the restart request unit): takes the request the panel, or
/// a node, wrote, and restarts the containers. A request that is not one is removed and
/// nothing restarts.
pub fn restart_requested() -> Result<()> {
    let install = Install::load()?;
    let Some(dir) = crate::hostreq::dir(install.node, "restart")? else { return Ok(()) };
    if crate::hostreq::take(&dir)?.is_none() {
        return Ok(());
    }
    crate::out("restart asked for by the panel");
    std::thread::sleep(RESTART_GRACE);
    restart()
}

pub fn confirm(question: &str) -> bool {
    print!("{question} [y/N] ");
    let _ = std::io::stdout().flush();
    let mut answer = String::new();
    std::io::stdin().lock().read_line(&mut answer).is_ok() && matches!(answer.trim(), "y" | "Y" | "yes")
}

/// A warning that fails nothing, on stderr; like crate::out, it goes on when nobody reads it.
fn warn(msg: &str) {
    let _ = writeln!(std::io::stderr(), "mikan: {msg}");
}

/// The command that prints the panel's link at any time.
const URL_COMMAND: &str = "mikan url";

/// How `mikan admin url` starts the line with the admin's login, on stderr.
pub const LOGIN_LINE: &str = "Login: ";

/// Whether `mikan restore` prints the panel's link. The link holds the panel's secret path,
/// so it goes only to a person at a terminal who was asked: `mikan move` runs
/// `mikan restore -y` over ssh, and what that prints may end up in a log.
fn shows_link(stdout_tty: bool, yes: bool) -> bool {
    stdout_tty && !yes
}

/// What `mikan restore` prints of the answer of `mikan admin url`: the link alone on its
/// line, to be copied whole, and the login, which comes on stderr among whatever compose
/// says there.
fn link_lines(stdout: &str, stderr: &str) -> Vec<String> {
    let mut lines = vec!["Panel link:".to_owned()];
    lines.extend(stdout.lines().map(str::trim).filter(|l| !l.is_empty()).map(str::to_owned));
    lines.extend(stderr.lines().filter(|l| l.starts_with(LOGIN_LINE)).map(str::to_owned));
    lines.push(format!("Run '{URL_COMMAND}' anytime to print the panel link again."));
    lines
}

/// After `mikan restore` of a panel: its link as the restored data have it, as the one known
/// before may open nothing now (GitHub issue #362). The restore is done either way, so a link
/// that cannot be read is only a warning, and the warning never holds the link.
pub fn link_after_restore(yes: bool) {
    let install = match Install::load() {
        Ok(i) => i,
        Err(e) => {
            warn(&format!("{e:#}"));
            return;
        }
    };
    if install.node {
        return;
    }
    if !shows_link(std::io::stdout().is_terminal(), yes) {
        crate::out(&format!("Run '{URL_COMMAND}' to print the panel link."));
        return;
    }
    match docker::admin(&["url"], None).and_then(docker::check) {
        Ok(o) => {
            for l in link_lines(&String::from_utf8_lossy(&o.stdout), &String::from_utf8_lossy(&o.stderr)) {
                crate::out(&l);
            }
        }
        Err(e) => warn(&format!("the panel's link could not be read ({e:#}); run '{URL_COMMAND}' once the panel answers")),
    }
}

/// Gives a node's join key without the command line.
pub const JOIN_ENV: &str = "MIKAN_JOIN_KEY";

/// Where a join key comes from.
#[derive(Debug, PartialEq, Eq)]
enum KeyFrom {
    /// The command line, which keeps it in the shell's history and shows it in the process list.
    Line(String),
    Env(String),
    Prompt,
}

/// The source of a join key: arg (empty is none, as `--join` alone gives it), else env, else
/// the prompt.
fn key_from(arg: Option<String>, env: Option<String>) -> KeyFrom {
    let given = |k: Option<String>| k.map(|k| k.trim().to_owned()).filter(|k| !k.is_empty());
    match (given(arg), given(env)) {
        (Some(k), _) => KeyFrom::Line(k),
        (None, Some(k)) => KeyFrom::Env(k),
        (None, None) => KeyFrom::Prompt,
    }
}

/// MIKAN_JOIN_KEY, when it holds a key.
pub fn join_env() -> Option<String> {
    match key_from(None, std::env::var(JOIN_ENV).ok()) {
        KeyFrom::Env(k) => Some(k),
        _ => None,
    }
}

/// The join key: from the command line, from MIKAN_JOIN_KEY, or typed (unseen) or piped in.
/// The key holds the node's private key: the last three keep it out of the process list and
/// the shell's history, and a key on the command line gets a warning.
pub fn join_key(arg: Option<String>) -> Result<String> {
    let key = match key_from(arg, std::env::var(JOIN_ENV).ok()) {
        KeyFrom::Line(k) => {
            warn("the join key on the command line stays in the shell's history: next time leave it out and paste it when asked");
            k
        }
        KeyFrom::Env(k) => k,
        KeyFrom::Prompt => read_join_key()?.trim().to_owned(),
    };
    if key.is_empty() {
        bail!("no join key: paste it when asked, or set MIKAN_JOIN_KEY");
    }
    Ok(key)
}

fn read_join_key() -> Result<String> {
    const PROMPT: &str = "Join key (from the panel's Servers page): ";
    let key = if std::io::stdin().is_terminal() { read_secret(PROMPT, "join key") } else { read_install_input(PROMPT) };
    key.context("read the join key")
}

pub fn read_install_input(prompt: &str) -> Result<String> {
    if std::io::stdin().is_terminal() {
        eprint!("{prompt}");
        let _ = std::io::stderr().flush();
    }
    let mut line = String::new();
    std::io::stdin().lock().read_line(&mut line)?;
    Ok(line)
}

/// Reads a secret typed at the terminal, which shows nothing of it. Ctrl+C, a hangup or
/// SIGTERM ends the prompt, and the terminal's settings are put back either way. what names
/// the secret in the errors ("subscription key").
pub fn read_secret(prompt: &str, what: &str) -> Result<String> {
    crate::signals::with_cancellation(|signal| {
        // A separate descriptor lets the read stay nonblocking even if Ctrl+C
        // flushes pending input between poll and read. The shell's stdin is untouched.
        let stdin = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NONBLOCK | libc::O_NOCTTY)
            .open("/proc/self/fd/0")
            .context("open the terminal for key entry")?;
        let original = tcgetattr(&stdin).context("read terminal settings")?;
        let mut hidden = original.clone();
        hidden.local_modes.remove(LocalModes::ECHO | LocalModes::ECHONL);
        hidden.local_modes.insert(LocalModes::ICANON | LocalModes::ISIG);
        tcsetattr(&stdin, OptionalActions::Now, &hidden).context("disable terminal echo")?;

        let key = (|| {
            write!(std::io::stderr(), "{prompt}")?;
            let mut fds = [PollFd::new(signal, PollFlags::IN), PollFd::new(&stdin, PollFlags::IN)];
            // Linux's canonical terminal input delivers a whole line (up to 4096 bytes).
            let mut line = [0; 4096];
            let len = loop {
                retry_on_intr(|| poll(&mut fds, None))?;
                if fds[0].revents().contains(PollFlags::IN) {
                    let mut info = [0; std::mem::size_of::<libc::signalfd_siginfo>()];
                    retry_on_intr(|| rustix::io::read(signal, &mut info[..]))?;
                    bail!("{what} entry cancelled");
                }
                match retry_on_intr(|| rustix::io::read(&stdin, &mut line[..])) {
                    Err(Errno::AGAIN) => continue,
                    len => break len.with_context(|| format!("read {what}"))?,
                }
            };
            Ok(std::str::from_utf8(&line[..len]).with_context(|| format!("read {what} as UTF-8"))?.to_owned())
        })();

        let action = if key.is_ok() { OptionalActions::Now } else { OptionalActions::Flush };
        let restored = retry_on_intr(|| tcsetattr(&stdin, action, &original));
        let _ = writeln!(std::io::stderr());
        restored.context("restore terminal settings")?;
        key
    })
}

/// A node takes a new join key from its panel. The firewall opens the node's API port for
/// everyone, or with the panel's address only for it.
pub fn join(key: &str, panel_ip: Option<IpAddr>) -> Result<()> {
    let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
    let mut install = Install::load()?;
    if !install.node {
        bail!("join is for a node: this server runs a panel");
    }
    let image = install.config.get("MIKAN_IMAGE").context("no MIKAN_IMAGE in config.json")?.to_owned();
    let port = setup::node_port(&image, key.trim())?;
    install.config.set("MIKAN_NODE_JOIN", key.trim())?;
    install.config.set("NODE_API_PORT", &port.to_string())?;
    docker::ensure_compose(Path::new(DIR), &install.config)?;
    if install.ufw() && system::ufw_active() {
        match panel_ip {
            Some(ip) => host::allow_from(ip, port)?,
            None => host::allow(&format!("{port}/tcp"))?,
        }
    }
    let since = SystemTime::now();
    // The key is a secrets file, replaced by a rename: only a new container mounts the new one.
    docker::compose_run(&["up", "-d", "--force-recreate"])?;
    setup::wait_ready(Some(port), Duration::from_secs(90))?;
    crate::out(&format!("The node runs with the new key and waits for its panel on port {port}."));
    // What the panel found is told, never made an error: the key is in place either way.
    crate::out("Waiting for the panel to connect…");
    if let Some(h) = hello::wait(since, hello::LIMIT) {
        for line in hello::render(&hello::lines(&h, Some(port))) {
            crate::out(&line);
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::io::Read;
    use std::os::fd::FromRawFd;
    use std::os::unix::process::CommandExt;
    use std::process::Command;
    use std::time::Instant;

    use anyhow::ensure;

    use super::*;

    #[test]
    fn secret_prompt_restores_terminal_on_entry_and_cancellation() {
        const CHILD: &str = "MIKAN_TEST_KEY_PROMPT";
        const KEY: &str = "mk_1234567890123456789012345678901234567890";
        const PROMPT: &str = "Test key: ";
        let signals = crate::signals::cancellation_set();
        if let Some(mode) = std::env::var_os(CHILD) {
            // SAFETY: only the prompt's thread needs the CLI's unblocked starting mask.
            assert_eq!(unsafe { libc::pthread_sigmask(libc::SIG_UNBLOCK, &signals, std::ptr::null_mut()) }, 0);
            let result = read_secret(PROMPT, "test key");
            if mode == "entry" {
                assert!(result.unwrap().trim() == KEY);
            } else {
                assert_eq!(result.unwrap_err().to_string(), "test key entry cancelled");
            }
            return;
        }

        for mode in ["entry", "ctrl-c", "hangup", "terminate"] {
            let (mut master, mut slave) = (-1, -1);
            // SAFETY: openpty returns two new owned descriptors, with default terminal settings.
            let (mut master, slave) = unsafe {
                assert_eq!(libc::openpty(&mut master, &mut slave, std::ptr::null_mut(), std::ptr::null(), std::ptr::null()), 0);
                (fs::File::from_raw_fd(master), fs::File::from_raw_fd(slave))
            };
            let original = tcgetattr(&slave).unwrap();
            let mut command = Command::new(std::env::current_exe().unwrap());
            command
                .args(["--exact", "ops::tests::secret_prompt_restores_terminal_on_entry_and_cancellation", "--nocapture"])
                .env(CHILD, mode)
                .stdin(Stdio::from(slave.try_clone().unwrap()))
                .stderr(Stdio::from(slave.try_clone().unwrap()))
                .stdout(Stdio::null());
            // SAFETY: the child creates its own session and uses its PTY as the controlling terminal.
            // Keep the process's signals away from the test harness threads after exec.
            unsafe {
                command.pre_exec(move || {
                    if libc::setsid() < 0 || libc::ioctl(0, libc::TIOCSCTTY as _, 0) < 0 {
                        return Err(std::io::Error::last_os_error());
                    }
                    let result = libc::pthread_sigmask(libc::SIG_BLOCK, &signals, std::ptr::null_mut());
                    if result == 0 { Ok(()) } else { Err(std::io::Error::from_raw_os_error(result)) }
                });
            }
            let mut child = command.spawn().unwrap();
            let mut output = Vec::new();
            let timeout = rustix::event::Timespec { tv_sec: 5, tv_nsec: 0 };
            let result = (|| -> Result<()> {
                while !output.ends_with(PROMPT.as_bytes()) {
                    let mut fds = [PollFd::new(&master, PollFlags::IN)];
                    ensure!(retry_on_intr(|| poll(&mut fds, Some(&timeout)))? > 0, "key prompt did not appear");
                    let mut chunk = [0; 128];
                    let count = master.read(&mut chunk)?;
                    ensure!(count > 0, "terminal closed before the prompt appeared");
                    output.extend_from_slice(&chunk[..count]);
                }
                ensure!(!tcgetattr(&slave)?.local_modes.contains(LocalModes::ECHO), "the key would be echoed");
                match mode {
                    "entry" => writeln!(master, "{KEY}")?,
                    "ctrl-c" => master.write_all(b"unfinished\x03")?,
                    _ => {
                        let signal = if mode == "hangup" { libc::SIGHUP } else { libc::SIGTERM };
                        // SAFETY: this is our child process, which we have not reaped.
                        ensure!(unsafe { libc::kill(child.id() as libc::pid_t, signal) } == 0, "could not signal key prompt");
                    }
                }
                let deadline = Instant::now() + Duration::from_secs(5);
                while Instant::now() < deadline {
                    if let Some(status) = child.try_wait()? {
                        ensure!(status.success(), "key prompt child exited with {status}");
                        ensure!(tcgetattr(&slave)?.local_modes == original.local_modes, "terminal settings were not restored");
                        return Ok(());
                    }
                    std::thread::sleep(Duration::from_millis(10));
                }
                bail!("key prompt did not finish")
            })();
            if result.is_err() {
                let _ = child.kill();
            }
            let _ = child.wait();
            result.unwrap_or_else(|error| panic!("{mode}: {error:#}"));
        }
    }

    // The link holds the panel's secret path: it is printed for a person at a terminal who
    // was asked, never into a pipe or a log, and never with -y, which `mikan move` passes
    // over ssh.
    #[test]
    fn a_restore_prints_the_link_to_a_person_only() {
        assert!(shows_link(true, false));
        assert!(!shows_link(true, true), "-y: a script, or mikan move");
        assert!(!shows_link(false, false), "a pipe or a log");
        assert!(!shows_link(false, true));
    }

    // A key after --join (or after join) is taken, with a warning; --join alone, as the panel's
    // command gives it, reads MIKAN_JOIN_KEY or asks.
    #[test]
    fn where_the_join_key_comes_from() {
        let s = |v: &str| Some(v.to_owned());
        assert_eq!(key_from(s(" mk1.line\n"), s("mk1.env")), KeyFrom::Line("mk1.line".into()));
        assert_eq!(key_from(s(""), s(" mk1.env ")), KeyFrom::Env("mk1.env".into()));
        assert_eq!(key_from(None, s("mk1.env")), KeyFrom::Env("mk1.env".into()));
        assert_eq!(key_from(s("  "), None), KeyFrom::Prompt);
        assert_eq!(key_from(None, s("")), KeyFrom::Prompt);
        assert_eq!(key_from(None, None), KeyFrom::Prompt);
    }

    // The terminal's line says how it stands and what to run; with support access off there is
    // no terminal, whatever the permission says.
    #[test]
    fn the_terminal_line_says_what_to_run() {
        let now = 1_800_000_000;
        let open = terminal_line(&Permit::Until(now + 60), now, false);
        assert!(open.starts_with("Support terminal: allowed until") && open.contains("mikan support-access off"), "{open}");
        for off in [Permit::Absent, Permit::Until(now), Permit::Broken("broken".into())] {
            let line = terminal_line(&off, now, false);
            assert!(line.starts_with("Support terminal: off") && line.contains("mikan support-access on --for 24h"), "{line}");
        }
        assert_eq!(terminal_line(&Permit::Until(now + 60), now, true), "Support terminal: off, as support access is.");
    }

    // support-access off with settings that cannot be read (a value typed by hand with a space)
    // fails, after the terminal's permission is gone: the off switch works whatever they say.
    #[test]
    fn off_ends_the_terminal_whatever_the_settings() {
        let root = crate::testdir::tmpdir("off");
        permit::allow(&root, u64::from(u32::MAX)).unwrap();
        fs::write(root.join(crate::config::FILE), r#"{"MIKAN_MODE": "panel x"}"#).unwrap();
        let Err(e) = end_terminal(&root) else { panic!("the settings were read") };
        assert!(format!("{e:#}").contains("MIKAN_MODE"), "{e:#}");
        assert!(!root.join(permit::FILE).exists(), "the permission is still there");
        fs::remove_dir_all(&root).unwrap();
    }

    // Before the move to addons v3 the switch turns support access off for the panel there is, for the one
    // after the move, and for the terminal even where the compose file cannot be changed.
    #[test]
    fn support_access_goes_off_before_the_move() {
        let compose = "name: mikan\nservices:\n  panel:\n    environment:\n      MIKAN_SUPPORT_ACCESS: \"on\"\n    old: true\n";
        for (compose, changed) in [(compose, true), ("name: mikan\n", false)] {
            let root = crate::testdir::tmpdir("off-before");
            crate::testdir::file(&root, crate::config::FILE, r#"{"MIKAN_VERSION":"0.5.3.1","PANEL_PORT":"2053"}"#);
            crate::testdir::file(&root, "compose.yaml", compose);
            permit::allow(&root, u64::from(u32::MAX)).unwrap();
            end_terminal(&root).unwrap();
            let mut config = Config::load(&root).unwrap();
            config.set(host::SUPPORT_ACCESS, "off").unwrap();
            assert_eq!(support_off_before_the_move(&root, &config).is_ok(), changed);
            assert!(!root.join(permit::FILE).exists());
            assert!(host::support_off(&Config::load(&root).unwrap()));
            assert_eq!(fs::read_to_string(root.join("compose.yaml")).unwrap(), compose.replace("\"on\"", "\"off\""));
            fs::remove_dir_all(&root).unwrap();
        }
    }

    // A restart, or any other command of the settings, that has waited for an update takes those the update
    // has left.
    #[test]
    fn the_settings_are_read_once_the_lock_is_held() {
        let root = crate::testdir::tmpdir("locked");
        let settings = |version: &str| format!(r#"{{"MIKAN_VERSION":"{version}"}}"#);
        crate::testdir::file(&root, crate::config::FILE, &settings("0.5.3.1"));
        let lock_file = root.join("lock");
        let update = lock::acquire_at(&lock_file, lock::Wait::Block, &mut |_| {}).unwrap();
        std::thread::scope(|scope| {
            let waiting = scope.spawn(|| Install::locked_in(&root, &lock_file).unwrap().1.version());
            std::thread::sleep(Duration::from_millis(200));
            crate::testdir::file(&root, crate::config::FILE, &settings("3.0.0"));
            drop(update);
            assert_eq!(waiting.join().unwrap(), "3.0.0");
        });
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn the_status_says_what_became_of_the_lists() {
        assert_eq!(lists_line(Some(Ok("These addons stop.".into()))), "These addons stop.");
        assert_eq!(lists_line(Some(Err(anyhow!("no catalog").context("not known")))), "not known: no catalog");
        assert!(lists_line(None).ends_with("mikan update --check"));
    }

    // A panel alone has no node to follow the logs of: it says where they are and how a node
    // comes here; the panel's, all of them, and a node's own stay as they were.
    #[test]
    fn a_panel_alone_has_no_node_logs() {
        let e = has_logs(Kind::PanelAlone, Some("node")).unwrap_err().to_string();
        assert!(e.contains("no node on this server") && e.ends_with(crate::localnode::COMMAND), "{e}");
        for (kind, service) in
            [(Kind::PanelAlone, Some("panel")), (Kind::PanelAlone, None), (Kind::Panel, Some("node")), (Kind::Node, Some("node"))]
        {
            assert!(has_logs(kind, service).is_ok(), "{kind:?} {service:?}");
        }
        let alone = Install { config: Config::from_env_text("x", "MIKAN_LOCAL_NODE=off\n").unwrap(), node: false };
        assert_eq!((alone.kind(), alone.kind().name()), (Kind::PanelAlone, "panel only"));
        let node = Install { config: Config::from_env_text("x", "MIKAN_MODE=node\nMIKAN_LOCAL_NODE=off\n").unwrap(), node: true };
        assert_eq!(node.kind(), Kind::Node);
    }

    // The link alone on its line, the login under it; what compose says on stderr is not the
    // panel's answer.
    #[test]
    fn the_restored_link_is_alone_on_its_line() {
        let link = "https://vpn.example.com:21707/Kq7vN2xTg4mRz8pLw3YbC5dE/";
        let lines = link_lines(&format!("{link}\n"), "WARN[0000] the attribute `version` is obsolete\nLogin: admin\n");
        assert_eq!(lines, ["Panel link:", link, "Login: admin", "Run 'mikan url' anytime to print the panel link again."]);
    }
}
