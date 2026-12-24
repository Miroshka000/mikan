//! mikan: installs the mikan VPN panel, or a node of one, and manages it from the
//! server's shell. Without a command it opens the installer on a fresh server and the
//! menu on an installed one; every menu action is a command too.

mod acme;
mod addon;
mod apilock;
mod apt;
mod backup;
mod clock;
mod config;
mod docker;
mod dockerrepo;
mod doctor;
mod hello;
mod host;
mod hostreq;
mod localnode;
mod lock;
mod net;
mod nft;
mod ops;
mod panelfs;
mod panelip;
mod redact;
mod release;
mod relocate;
mod scratch;
mod setup;
mod signals;
mod sites;
mod sub;
mod support;
mod system;
mod terminal;
#[cfg(test)]
mod testdir;
mod text;
mod timesync;
mod transition;
mod tui;
mod ufw;
mod update;

use std::io::Write;
use std::net::IpAddr;
use std::path::PathBuf;
use std::process::ExitCode;

use clap::{Parser, Subcommand};

/// Where mikan lives on the server.
pub const DIR: &str = "/opt/mikan";

/// This installer's version: the release tag it was built from, "dev" otherwise.
pub fn version() -> &'static str {
    option_env!("MIKAN_VERSION").map(|v| v.trim_start_matches('v')).unwrap_or("dev")
}

#[derive(Parser)]
#[command(
    name = "mikan",
    version = version(),
    about = "mikan VPN panel: the installer and the server's menu",
    after_help = "Without a command: the installer on a fresh server, the menu on an installed one."
)]
struct Cli {
    #[command(subcommand)]
    cmd: Option<Cmd>,
}

#[derive(Subcommand)]
enum Cmd {
    /// Install the panel, or with --join a node of another panel
    Install(setup::Options),
    /// Install an external subscription relay
    Sub(sub::Options),
    /// Containers, version, health and whether an update is out
    Status,
    /// Check this server: Docker, containers, ports, firewall, clock, DNS, access to GitHub and GHCR, disk and memory
    Doctor {
        /// Print the report as JSON (secrets cut out) instead of text
        #[arg(long)]
        json: bool,
        /// The panel, or a node's panel, asked for it (a systemd path unit runs this)
        #[arg(long, hide = true, conflicts_with = "json")]
        requested: bool,
    },
    /// Send support what this server says (the check, the status, the last log lines, secrets
    /// cut out) with the code from your ticket: for a panel that is down or a node the panel
    /// cannot reach
    Support {
        /// The code from the ticket
        code: String,
        /// Print what would be sent and send nothing
        #[arg(long)]
        dry_run: bool,
    },
    /// Follow the logs (Ctrl+C stops)
    Logs {
        #[arg(value_parser = ["panel", "node"])]
        service: Option<String>,
    },
    /// Print the panel's link
    Url,
    /// The panel's domain: show it, change it (the old one keeps working for the links handed
    /// out with it while it leads here), or drop it with --clear
    Domain {
        /// The new domain, such as vpn.example.com
        name: Option<String>,
        /// No domain any more: the links go to the server's address
        #[arg(long, conflicts_with = "name")]
        clear: bool,
    },
    /// The server's address the links use without a domain: show it or change it (the panel
    /// follows a new IP by itself as well)
    Address {
        /// The new address
        ip: Option<String>,
    },
    /// Set a new admin password; all sessions end
    ResetPassword,
    /// Give the panel a new secret link
    ResetPath,
    /// Turn off the admin's 2FA (a lost phone)
    #[command(name = "disable-2fa")]
    Disable2fa,
    /// The panel's nodes: list, add, key, set
    #[command(disable_help_flag = true)]
    Node {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Inbounds: list, add, set; a new port is opened in ufw
    #[command(disable_help_flag = true)]
    Inbound {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Your own TLS certificate for the panel or a node (certbot, acme.sh, Caddy…)
    #[command(subcommand)]
    Cert(CertCmd),
    /// REALITY camouflage sites: scan, check, apply
    #[command(disable_help_flag = true)]
    Targets {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Back up the database, certificates and settings to /opt/mikan/backups
    Backup,
    /// Replace the data with a backup's
    Restore {
        file: PathBuf,
        /// Do not ask
        #[arg(long, short = 'y')]
        yes: bool,
        /// Save only the files before replacing them, not the current database: for a
        /// PostgreSQL too broken to dump. Its current data are lost if the restore fails
        #[arg(long)]
        no_db_snapshot: bool,
    },
    /// Move this panel to a new server over ssh: back up, install there with the same panel
    /// port, restore, open its ports in ufw. This panel keeps running until you stop it
    Move(relocate::MoveArgs),
    /// Update to the latest release, backing up and migrating the database safely
    Update(update::UpdateArgs),
    /// Payment adapters of the marketplace: list, install, remove
    #[command(subcommand)]
    Addon(AddonCmd),
    /// Node: take a new join key from the panel's Servers page, asked for unseen (MIKAN_JOIN_KEY
    /// works too). The key holds the node's private key: written after join it stays in the
    /// shell's history
    Join {
        key: Option<String>,
        /// Open the node's API port in ufw for this address only, the panel's
        #[arg(long, value_name = "IP")]
        panel_ip: Option<IpAddr>,
    },
    /// Node: the API port for the panel's addresses only ("API only from the panel" in the
    /// node's settings): status says how the firewall rule is, off takes it away at once (it
    /// comes back when the panel reaches the node with the setting on)
    ApiLockdown {
        #[arg(value_parser = ["status", "off"])]
        state: Option<String>,
        /// The node asked for the rule, or the timer looks again (the apilock units run this)
        #[arg(long, hide = true, conflicts_with = "state")]
        requested: bool,
    },
    /// The files of this release: compose.yaml and the update units (`update` runs it, and
    /// the new command runs it after replacing the old one)
    #[command(hide = true)]
    PostUpdate,
    /// Support access on this server: off turns it off for good (no access can be opened in
    /// the panel, no support terminal on this server), on gives the choice back to the panel,
    /// and with --for allows the support terminal here for that long
    #[command(subcommand)]
    SupportAccess(SupportAccessCmd),
    /// Restart the containers
    Restart {
        /// The panel asked for it (a systemd path unit runs this)
        #[arg(long, hide = true)]
        requested: bool,
    },
    /// The panel's own node on this server: add puts it beside a panel that runs alone
    /// (--panel-only), remove takes it off
    #[command(subcommand)]
    LocalNode(LocalNodeCmd),
    /// One support terminal session the panel opened for a live grant of the terminal level,
    /// while root allows the terminal here (support-access on --for; a systemd path unit runs
    /// this; it listens on no port and ends with the grant or the permission)
    #[command(hide = true)]
    TerminalAgent,
    /// Stop mikan and remove the command; the data stays in /opt/mikan
    Uninstall {
        /// Do not ask
        #[arg(long, short = 'y')]
        yes: bool,
    },
}

#[derive(Subcommand)]
enum SupportAccessCmd {
    /// Give the choice back to the panel (Settings, Security, Support access). The support
    /// terminal, a root shell on this server for a grant of that level, also needs --for
    On {
        /// Allow the support terminal on this server for this long: 30m, 24h, 7d (7d at most)
        #[arg(long = "for", value_name = "DURATION", value_parser = terminal::permit::parse_for)]
        duration: Option<u64>,
    },
    /// No support access and no support terminal on this server
    Off,
    /// Whether support access is on, and until when the support terminal is allowed
    Status,
}

#[derive(Subcommand)]
enum LocalNodeCmd {
    /// Put the panel's own node on this server: it takes ports 443, 8443 and the spare ports of
    /// the protocols, opens them in ufw and restarts the panel. A node taken off comes back
    /// with its protocols
    Add {
        /// Do not ask
        #[arg(long, short = 'y')]
        yes: bool,
    },
    /// Take the panel's own node off this server: the panel runs alone, the node's protocols
    /// stay in the panel and serve no client until they are copied to another node, and ports
    /// 443, 8443 and the protocols' spare ones close in ufw (the panel's own stay open)
    Remove {
        /// Do not ask
        #[arg(long, short = 'y')]
        yes: bool,
    },
}

#[derive(Subcommand)]
enum AddonCmd {
    /// What runs here and what the marketplace offers
    List,
    /// Install an adapter, or update it to the marketplace's build
    Install { id: String },
    /// Stop and remove an adapter; the panel keeps its settings and payments
    Remove { id: String },
    /// Load an addon's image from an archive (docker save image@digest), for a server
    /// that cannot reach the registry; only the build the marketplace pins is taken
    Load {
        tar: PathBuf,
        /// The addon the archive must hold; without it, the one pinned to its digest
        #[arg(long)]
        id: Option<String>,
    },
    /// Build the image of an addon of your own (protocol 3) out of a directory with its Dockerfile and
    /// mikan.addon.json, for a server without a registry. The panel installs what comes out
    Build { dir: PathBuf },
    /// Do what the panel asked for (the update request unit runs this)
    Apply,
    /// Stop an addon of protocol 3 at once, whatever else mikan is doing on this server: it is cut
    /// off from the network, and then its container is stopped. Only the panel starts it again
    Stop {
        /// The addon's id, from its page in the panel
        #[arg(required_unless_present = "requested")]
        iid: Option<String>,
        /// The panel asked for stops (a systemd path unit and a timer run this)
        #[arg(long, hide = true, conflicts_with = "iid")]
        requested: bool,
    },
    /// Give an addon that is a process of your own (protocol 3, external) its credentials: the
    /// files of its tokens, which only its user and root can read, and the panel's addresses
    Credentials {
        /// The addon's id, from its page in the panel
        iid: String,
        /// The user the process runs as: a UID or a name
        #[arg(long, value_name = "USER")]
        owner: String,
    },
    /// Give an addon of protocol 3 new tokens. Those before are void at once: its container is
    /// made anew, a process of your own is yours to restart
    Rotate {
        /// The addon's id, from its page in the panel
        iid: String,
    },
    /// Switch addons of protocol 3 on or off on this server: their network, the firewall tables, the
    /// egress proxy and the units. Run again, on puts back what is gone of these
    #[command(hide = true)]
    V3 {
        #[arg(value_parser = ["on", "off"])]
        state: String,
    },
    /// Look at the containers and the firewall tables of the addons of protocol 3 (a timer runs this)
    #[command(hide = true)]
    Health {
        #[arg(long)]
        requested: bool,
    },
    /// The network of the addons of protocol 3 on this server
    #[command(subcommand)]
    Net(AddonNetCmd),
}

#[derive(Subcommand)]
enum AddonNetCmd {
    /// Put the firewall tables and the bridge in place and start the addons that are to run, as after
    /// a boot. What is in place stays
    Up {
        /// The firewall tables only; it waits for no other mikan command
        #[arg(long)]
        tables: bool,
    },
    /// Put the firewall tables back whenever they are gone (a systemd unit runs this)
    #[command(hide = true)]
    Watch,
}

#[derive(Subcommand)]
enum CertCmd {
    /// Install a certificate: the chain and its key. Fits a renewal hook:
    /// certbot ... --deploy-hook "mikan cert set --cert $RENEWED_LINEAGE/fullchain.pem --key $RENEWED_LINEAGE/privkey.pem"
    Set {
        /// The chain, leaf first (fullchain.pem)
        #[arg(long)]
        cert: PathBuf,
        /// The private key (privkey.pem)
        #[arg(long)]
        key: PathBuf,
        /// A node's own certificate instead of the panel's (mikan node list)
        #[arg(long)]
        node: Option<u32>,
    },
    /// Go back to Let's Encrypt (a node: to its self-signed certificate)
    Clear {
        #[arg(long)]
        node: Option<u32>,
    },
    /// What the own certificate is
    Show {
        #[arg(long)]
        node: Option<u32>,
    },
    /// nginx or Caddy holds port 80: pass Let's Encrypt's checks for the domain through it
    /// to this panel or node (the rule is backed up, tested and reloaded)
    Proxy {
        /// The address clients reach this server by: its domain, or its IP
        domain: String,
        /// Do not ask
        #[arg(long, short = 'y')]
        yes: bool,
    },
}

fn main() -> ExitCode {
    let cli = Cli::parse();
    let result = match cli.cmd {
        None => tui::start(),
        Some(Cmd::Install(o)) => setup::install(o),
        Some(Cmd::Sub(o)) => sub::install(o),
        Some(Cmd::Status) => ops::status(),
        Some(Cmd::Doctor { json: true, .. }) => doctor::json(),
        Some(Cmd::Doctor { requested: true, .. }) => doctor::requested(),
        Some(Cmd::Doctor { .. }) => doctor::run(),
        Some(Cmd::Support { code, dry_run }) => support::run(&code, dry_run),
        Some(Cmd::Logs { service }) => ops::logs(service.as_deref()),
        Some(Cmd::Url) => ops::admin(&["url"]),
        Some(Cmd::Domain { name, clear }) => match (name, clear) {
            (_, true) => ops::admin(&["domain", "--clear"]),
            (Some(n), _) => ops::admin(&["domain", &n]),
            (None, _) => ops::admin(&["domain"]),
        },
        Some(Cmd::Address { ip }) => match ip {
            Some(ip) => ops::admin(&["address", &ip]),
            None => ops::admin(&["address"]),
        },
        Some(Cmd::ResetPassword) => ops::admin(&["reset-password"]),
        Some(Cmd::ResetPath) => ops::admin(&["reset-path"]),
        Some(Cmd::Disable2fa) => ops::admin(&["disable-2fa"]),
        Some(Cmd::Node { args }) => passthrough("node", &args),
        Some(Cmd::Targets { args }) => passthrough("targets", &args),
        Some(Cmd::Cert(c)) => match c {
            CertCmd::Set { cert, key, node } => ops::cert_set(&cert, &key, node),
            CertCmd::Clear { node } => ops::cert(&["clear"], node),
            CertCmd::Show { node } => ops::cert(&["show"], node),
            CertCmd::Proxy { domain, yes } => ops::cert_proxy(&domain, yes),
        },
        Some(Cmd::Inbound { args }) => ops::inbound(&args),
        Some(Cmd::Backup) => backup::backup(&mut out).map(|f| out(&format!("Backup: {}", f.display()))),
        Some(Cmd::Restore { file, yes, no_db_snapshot }) => {
            let question = if no_db_snapshot {
                format!("Replace the current data with {}? The current database is NOT saved first.", file.display())
            } else {
                format!("Replace the current data with {}?", file.display())
            };
            if yes || ops::confirm(&question) {
                backup::restore(&file, no_db_snapshot, &mut out).map(|()| {
                    out(&format!("Restored from {}.", file.display()));
                    ops::link_after_restore(yes);
                })
            } else {
                Ok(())
            }
        }
        Some(Cmd::Move(a)) => relocate::run_move(&a),
        Some(Cmd::Update(a)) => update::update(&a, &mut out, &mut progress_line()),
        Some(Cmd::Addon(c)) => addon_cmd(c),
        Some(Cmd::Join { key, panel_ip }) => ops::join_key(key).and_then(|k| ops::join(&k, panel_ip)),
        Some(Cmd::ApiLockdown { requested: true, .. }) => apilock::requested(),
        Some(Cmd::ApiLockdown { state, .. }) if state.as_deref() == Some("off") => apilock::off(),
        Some(Cmd::ApiLockdown { .. }) => apilock::show(),
        Some(Cmd::PostUpdate) => update::converge(&mut out),
        Some(Cmd::SupportAccess(c)) => match c {
            SupportAccessCmd::On { duration } => ops::support_access_on(duration),
            SupportAccessCmd::Off => ops::support_access_off(),
            SupportAccessCmd::Status => ops::support_access_status(),
        },
        Some(Cmd::Restart { requested: true }) => ops::restart_requested(),
        Some(Cmd::Restart { requested: false }) => ops::restart(),
        Some(Cmd::LocalNode(LocalNodeCmd::Add { yes })) => localnode::add(yes),
        Some(Cmd::LocalNode(LocalNodeCmd::Remove { yes })) => localnode::remove(yes),
        Some(Cmd::TerminalAgent) => terminal::agent(),
        Some(Cmd::Uninstall { yes }) => {
            if yes || ops::confirm("Stop mikan and remove the mikan command? The data stays in /opt/mikan.") {
                ops::uninstall().map(|panel| {
                    if panel {
                        out(&format!(
                            "Done. The data and backups stay in {DIR}, the database in the Docker volume {}; remove them with: rm -rf {DIR} && docker volume rm {}",
                            docker::PG_VOLUME,
                            docker::PG_VOLUME
                        ))
                    } else {
                        out(&format!("Done. The data and backups stay in {DIR}; remove them with: rm -rf {DIR}"))
                    }
                })
            } else {
                Ok(())
            }
        }
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            let _ = writeln!(std::io::stderr(), "mikan: {e:#}");
            ExitCode::FAILURE
        }
    }
}

/// Prints a line and goes on when nobody reads it any more: an ssh session that dropped in
/// the middle of an update must not panic the update half way (println! would).
pub fn out(l: &str) {
    let _ = writeln!(std::io::stdout(), "{l}");
}

/// out for stderr: a warning of an update (or of the menu's thread that runs one).
pub fn warn(l: &str) {
    let _ = writeln!(std::io::stderr(), "{l}");
}

fn addon_cmd(c: AddonCmd) -> anyhow::Result<()> {
    let panel = match &c {
        // These work even when the settings do not read and Docker does not answer.
        AddonCmd::Stop { .. } | AddonCmd::Health { .. } | AddonCmd::Net(_) => String::new(),
        _ => addon::panel_version()?,
    };
    let mut say = out;
    match c {
        AddonCmd::List => addon::list(&panel),
        AddonCmd::Install { id } => addon::install(&id, &panel, &mut say),
        AddonCmd::Remove { id } => addon::remove(&id, &mut say),
        AddonCmd::Load { tar, id } => addon::load(&tar, id.as_deref(), &panel, &mut say),
        AddonCmd::Build { dir } => addon::v3::local_build::build(&dir, &mut say),
        AddonCmd::Apply => addon::apply(&panel, &mut say),
        AddonCmd::Stop { iid: Some(iid), .. } => addon::v3::stop::stop(&iid, &mut say),
        AddonCmd::Stop { iid: None, .. } => addon::v3::stop::requested(&mut say),
        AddonCmd::Credentials { iid, owner } => addon::v3::creds::credentials(&iid, &owner, &mut say),
        AddonCmd::Rotate { iid } => addon::v3::rotate::rotate(&iid, &mut say),
        AddonCmd::V3 { state } if state == "on" => addon::v3::enable::switch_on(&mut say),
        AddonCmd::V3 { .. } => addon::v3::enable::switch_off(&mut say),
        AddonCmd::Health { .. } => addon::v3::health::requested(&mut say),
        AddonCmd::Net(AddonNetCmd::Up { tables }) => addon::v3::boot::up(tables, &mut say),
        AddonCmd::Net(AddonNetCmd::Watch) => addon::v3::watch::watch(&mut say),
    }
}

/// Whether this mikan takes a command, written as after its name in a unit.
pub fn takes_command(command: &str) -> bool {
    Cli::try_parse_from(std::iter::once("mikan").chain(command.split_whitespace())).is_ok()
}

fn passthrough(cmd: &str, args: &[String]) -> anyhow::Result<()> {
    let mut full = vec![cmd];
    full.extend(args.iter().map(String::as_str));
    ops::admin(&full)
}

/// Prints the pull's progress in quarters.
fn progress_line() -> impl FnMut(f64) {
    let mut last = -1;
    move |p| {
        let q = (p * 4.0) as i32;
        if q != last {
            last = q;
            out(&format!("  {}%", q * 25));
        }
    }
}

#[cfg(test)]
mod tests {
    use clap::CommandFactory;

    use super::*;

    fn parse(args: &[&str]) -> Result<Option<Cmd>, clap::Error> {
        Cli::try_parse_from(std::iter::once("mikan").chain(args.iter().copied())).map(|c| c.cmd)
    }

    #[test]
    fn the_commands_are_well_formed() {
        Cli::command().debug_assert();
    }

    // Every job of both workflows builds the installer with one Rust, named by its version: a
    // new one, with new lints, comes in a change of its own and never stops a release. A cargo
    // command there that could write Cargo.lock is --locked, so a stale lock fails it.
    #[test]
    fn the_workflows_build_with_one_rust_and_the_lock() {
        let mut toolchains = Vec::new();
        for (name, text) in [
            ("ci.yml", include_str!("../../.github/workflows/ci.yml")),
            ("release.yml", include_str!("../../.github/workflows/release.yml")),
        ] {
            assert!(!text.contains("uses: dtolnay/rust-toolchain"), "{name}: Rust comes from the runner's rustup");
            for line in text.lines().map(str::trim) {
                let command = line.strip_prefix("- run: ").or_else(|| line.strip_prefix("run: ")).unwrap_or(line);
                if let Some(rest) = command.strip_prefix("rustup toolchain install ") {
                    let version = rest.split_whitespace().next().unwrap_or_default();
                    assert!(command.ends_with(&format!("&& rustup default {version}")), "{name}: {command}");
                    toolchains.push(version);
                }
                if ["cargo clippy", "cargo test", "cargo build", "cargo zigbuild"].iter().any(|c| command.starts_with(c)) {
                    assert!(command.contains(" --locked"), "{name}: {command}");
                }
            }
        }
        assert!(toolchains.len() >= 4, "{toolchains:?}");
        let rust = toolchains[0];
        assert!(rust.split('.').count() == 3 && rust.split('.').all(|n| n.parse::<u32>().is_ok()), "{rust} is not a version of Rust");
        assert!(toolchains.iter().all(|t| *t == rust), "{toolchains:?}");
    }

    // The panel's command gives --join alone and the key is asked for; a key after it, as older
    // panels give it, still parses, and so does a flag after --join.
    #[test]
    fn install_takes_join_with_or_without_a_key() {
        let install = |args: &[&str]| match parse(&[&["install"][..], args].concat()) {
            Ok(Some(Cmd::Install(o))) => o,
            _ => panic!("{args:?} does not parse"),
        };
        assert_eq!(install(&["--join"]).join.as_deref(), Some(""));
        assert_eq!(install(&["--join", "mk1.key"]).join.as_deref(), Some("mk1.key"));
        assert_eq!(install(&["--join=mk1.key"]).join.as_deref(), Some("mk1.key"));
        let o = install(&["--join", "--yes", "--panel-ip", "203.0.113.7"]);
        assert_eq!((o.join.as_deref(), o.yes), (Some(""), true));
        assert!(o.panel_ip.is_some());
        assert_eq!(install(&["--yes"]).join, None, "a panel");
        assert!(parse(&["install", "--join", "a", "b"]).is_err(), "one key at most");
    }

    // A panel goes on alone with --panel-only, never as a node; its node comes later by a
    // command that asks first unless told not to.
    #[test]
    fn a_panel_alone_and_its_node_later() {
        let Ok(Some(Cmd::Install(o))) = parse(&["install", "--panel-only", "--yes", "--mode", "manual"]) else { panic!("no install") };
        assert!(o.panel_only && o.yes && o.mode.as_deref() == Some("manual"));
        assert!(matches!(parse(&["install"]), Ok(Some(Cmd::Install(o))) if !o.panel_only));
        for bad in [
            &["install", "--panel-only", "--join"][..],
            &["install", "--join", "mk1.key", "--panel-only"],
            &["install", "--panel-only", "--panel-ip", "203.0.113.7"],
        ] {
            assert!(parse(bad).is_err(), "{bad:?}");
        }
        assert!(matches!(parse(&["local-node", "add"]), Ok(Some(Cmd::LocalNode(LocalNodeCmd::Add { yes: false })))));
        assert!(matches!(parse(&["local-node", "add", "-y"]), Ok(Some(Cmd::LocalNode(LocalNodeCmd::Add { yes: true })))));
        assert!(matches!(parse(&["local-node", "remove"]), Ok(Some(Cmd::LocalNode(LocalNodeCmd::Remove { yes: false })))));
        assert!(matches!(parse(&["local-node", "remove", "--yes"]), Ok(Some(Cmd::LocalNode(LocalNodeCmd::Remove { yes: true })))));
        assert!(parse(&["local-node"]).is_err() && parse(&["local-node", "drop"]).is_err());
        assert_eq!(localnode::COMMAND, "mikan local-node add", "what the texts name is the command");
        assert_eq!(localnode::REMOVE_COMMAND, "mikan local-node remove", "what the texts name is the command");
    }

    // The credentials are for somebody: without --owner there is no command.
    #[test]
    fn credentials_have_an_owner() {
        let Ok(Some(Cmd::Addon(AddonCmd::Credentials { iid, owner }))) = parse(&["addon", "credentials", "own-bot", "--owner", "1001"])
        else {
            panic!("no credentials")
        };
        assert_eq!((iid.as_str(), owner.as_str()), ("own-bot", "1001"));
        for bad in
            [&["own-bot"][..], &["own-bot", "--owner"], &["--owner", "bot"], &["own-bot", "bot"], &["own-bot", "--owner", "bot", "x"]]
        {
            assert!(parse(&[&["addon", "credentials"][..], bad].concat()).is_err(), "{bad:?}");
        }
    }

    // The tokens of one addon at a time: a slip of the pen voids no others.
    #[test]
    fn new_tokens_are_one_addons() {
        let Ok(Some(Cmd::Addon(AddonCmd::Rotate { iid }))) = parse(&["addon", "rotate", "crm"]) else { panic!("no rotate") };
        assert_eq!(iid, "crm");
        assert!(parse(&["addon", "rotate"]).is_err() && parse(&["addon", "rotate", "crm", "mailer"]).is_err());
    }

    #[test]
    fn addons_v3_are_switched_by_on_and_off_alone() {
        for word in ["on", "off"] {
            assert!(matches!(parse(&["addon", "v3", word]), Ok(Some(Cmd::Addon(AddonCmd::V3 { state }))) if state == word));
        }
        assert!(parse(&["addon", "v3"]).is_err() && parse(&["addon", "v3", "status"]).is_err());
    }

    // The admin names the addon; the units name none, as the panel does that in files. Neither is a
    // command without a word more.
    #[test]
    fn a_stop_is_of_one_addon_or_of_those_the_panel_asks_for() {
        assert!(matches!(
            parse(&["addon", "stop", "crm"]),
            Ok(Some(Cmd::Addon(AddonCmd::Stop { iid: Some(iid), requested: false }))) if iid == "crm"
        ));
        assert!(matches!(parse(&["addon", "stop", "--requested"]), Ok(Some(Cmd::Addon(AddonCmd::Stop { iid: None, requested: true })))));
        for bad in [&["addon", "stop"][..], &["addon", "stop", "crm", "--requested"], &["addon", "stop", "crm", "mailer"]] {
            assert!(parse(bad).is_err(), "{bad:?}");
        }
    }

    // systemd runs what the units of addons v3 say: a name that is no command's fails once a second.
    #[test]
    fn the_units_of_addons_v3_run_commands_there_are() {
        let mut commands = Vec::new();
        for (name, text) in host::addon_units::units() {
            for line in text.lines().filter(|line| line.starts_with("Exec")) {
                let args = line.split_once("=/usr/local/bin/mikan ").unwrap_or_else(|| panic!("{name}: {line}")).1;
                assert!(parse(&args.split(' ').collect::<Vec<_>>()).is_ok(), "{name}: {line}");
                commands.push(args.to_owned());
            }
        }
        commands.sort();
        assert_eq!(
            commands,
            ["addon health --requested", "addon net up", "addon net up --tables", "addon net watch", "addon stop --requested"]
        );
        let up = |args: &[&str]| matches!(parse(args), Ok(Some(Cmd::Addon(AddonCmd::Net(AddonNetCmd::Up { tables: true })))));
        assert!(up(&["addon", "net", "up", "--tables"]) && !up(&["addon", "net", "up"]));
    }

    // on and off as before; the terminal only with a time of a week at most, and only for on.
    #[test]
    fn support_access_allows_the_terminal_for_a_time() {
        assert!(matches!(parse(&["support-access", "on"]), Ok(Some(Cmd::SupportAccess(SupportAccessCmd::On { duration: None })))));
        assert!(matches!(
            parse(&["support-access", "on", "--for", "24h"]),
            Ok(Some(Cmd::SupportAccess(SupportAccessCmd::On { duration: Some(86_400) })))
        ));
        assert!(matches!(parse(&["support-access", "off"]), Ok(Some(Cmd::SupportAccess(SupportAccessCmd::Off)))));
        assert!(matches!(parse(&["support-access", "status"]), Ok(Some(Cmd::SupportAccess(SupportAccessCmd::Status)))));
        for bad in [
            &["support-access"][..],
            &["support-access", "on", "--for", "8d"],
            &["support-access", "on", "--for"],
            &["support-access", "off", "--for", "1h"],
            &["support-access", "status", "--for", "1h"],
            &["support-access", "maybe"],
        ] {
            assert!(parse(bad).is_err(), "{bad:?}");
        }
    }
}
