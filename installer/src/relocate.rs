//! `mikan move user@new-server`: the panel goes to another server in one command, run on
//! the old one. It backs the panel up, installs mikan on the new server over ssh with the
//! same panel port, copies the backup there and restores it, and opens in the new
//! server's ufw what this one lets in for mikan. The old panel keeps running until the
//! admin stops it (or --stop-old does).
//!
//! ssh is the system's, with the admin's own keys and agent: the move never asks for a
//! password and keeps none. A step that fails stops the move, and what is left is printed
//! as commands to run by hand.

use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail};

use crate::config::Kind;
use crate::ops::Install;
use crate::transition::stage;
use crate::{DIR, release, system};

mod old;
mod runner;
mod scripts;

use runner::System;
use scripts::{VERSION_PROBE, as_root, copy_script, parse_probe, parse_version, probe_script, valid_backup_name};

/// The page with the move by hand.
pub const GUIDE: &str = "https://miroshka000.github.io/mikan/en/start/migrate/#moving-mikan-to-another-server";

/// Where the backup lands on the new server: where its own backups are.
const REMOTE_BACKUPS: &str = "/opt/mikan/backups";

/// The command mikan has on a server.
const REMOTE_MIKAN: &str = "/usr/local/bin/mikan";

/// The daily update: on a stopped panel it would start the containers again (`compose up`)
/// with the node keys the new panel holds now.
const UPDATE_TIMER: &str = "mikan-update.timer";

/// The payment adapters' compose file (addon/project.rs).
const ADDONS_COMPOSE: &str = "/opt/mikan/addons/compose.yml";

#[derive(clap::Args, Debug, Clone)]
pub struct MoveArgs {
    /// The new server as ssh takes it: user@host or a Host of ~/.ssh/config. The user is
    /// root or has sudo without a password; ssh logs in with your key or agent
    pub target: String,
    /// The new server's ssh port
    #[arg(long, short = 'p', value_name = "PORT")]
    pub ssh_port: Option<u16>,
    /// Go on when the new server already has mikan: its data are replaced with this panel's
    /// (a copy of them stays in its /opt/mikan/backups)
    #[arg(long)]
    pub force: bool,
    /// Stop the panel here once the new server runs it
    #[arg(long)]
    pub stop_old: bool,
    /// Print the steps and do nothing
    #[arg(long)]
    pub dry_run: bool,
    /// Do not ask
    #[arg(long, short = 'y')]
    pub yes: bool,
}

/// What the move does, from this server's settings.
#[derive(Debug, Clone, PartialEq)]
pub struct Plan {
    pub target: String,
    pub ssh_port: Option<u16>,
    pub panel_port: u16,
    /// This panel's release: the new server must run the same or a newer one.
    pub version: String,
    /// ufw is mikan's here (not installed with --no-firewall).
    pub firewall: bool,
    /// The panel runs alone here, and so it does there (--panel-only).
    pub alone: bool,
    /// Addons v3 run here. They come over with the backup, whose restore switches them on there.
    pub addons_v3: bool,
    /// The ufw rules to open on the new server beside the install's own.
    pub rules: Vec<String>,
    pub force: bool,
    pub stop_old: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Step {
    Check,
    Backup,
    Install,
    Copy,
    Restore,
    Firewall,
    StopOld,
}

/// Whether s is a destination ssh takes as one, never as an option: [user@]host, a host
/// being a name, an IPv4 or an IPv6 address.
pub fn valid_target(s: &str) -> bool {
    let host = s.rsplit_once('@').map_or(s, |(user, host)| if valid_user(user) { host } else { "" });
    !host.is_empty()
        && !host.starts_with('-')
        && host.len() <= 253
        && host.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_' | b':'))
}

fn valid_user(u: &str) -> bool {
    !u.is_empty() && !u.starts_with('-') && u.len() <= 64 && u.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_'))
}

/// The host part of a target, for the messages.
fn host_of(target: &str) -> &str {
    target.rsplit_once('@').map_or(target, |(_, h)| h)
}

impl Plan {
    /// The plan for this server: a panel, run as root.
    pub fn load(a: &MoveArgs) -> Result<Self> {
        let install = Install::load()?;
        install.require_panel()?;
        stage::refuse(&install.config, "mikan move")?;
        let panel_port = install.panel_port().context("PANEL_PORT is not set in /opt/mikan/config.json")?;
        let rules = if install.ufw() { crate::doctor::moved_rules(&install) } else { Vec::new() };
        let plan = Self::new(a, panel_port, install.version(), install.ufw(), install.kind() == Kind::PanelAlone, rules)?;
        Ok(Self { addons_v3: crate::addon::v3::enabled(&install.config), ..plan })
    }

    pub fn new(a: &MoveArgs, panel_port: u16, version: String, firewall: bool, alone: bool, rules: Vec<String>) -> Result<Self> {
        let target = a.target.trim().to_owned();
        if !valid_target(&target) {
            bail!("{target:?} is not a server for ssh: give user@host, such as root@203.0.113.7");
        }
        if let Some(bad) = rules.iter().find(|r| !crate::host::valid_rule(r)) {
            bail!("{bad:?} is not a firewall rule like 8443/tcp");
        }
        Ok(Self {
            target,
            ssh_port: a.ssh_port,
            panel_port,
            version,
            firewall,
            alone,
            addons_v3: false,
            rules,
            force: a.force,
            stop_old: a.stop_old,
        })
    }

    pub fn steps(&self) -> Vec<Step> {
        let mut s = vec![Step::Check, Step::Backup, Step::Install, Step::Copy, Step::Restore];
        if self.firewall {
            s.push(Step::Firewall);
        }
        if self.stop_old {
            s.push(Step::StopOld);
        }
        s
    }

    fn ssh_hint(&self) -> String {
        match self.ssh_port {
            Some(p) => format!("ssh -p {p} {}", self.target),
            None => format!("ssh {}", self.target),
        }
    }

    /// What a step does, for the progress and --dry-run; name is the backup's, once made.
    pub fn describe(&self, step: Step, name: Option<&str>) -> String {
        let t = &self.target;
        let file = name.unwrap_or("<the backup>");
        match step {
            Step::Check => format!(
                "Check that {t} lets ssh in with your key, runs as root or sudo without a password, has no mikan yet, and gets a release no older than this panel's {}",
                self.version
            ),
            Step::Backup => "Back up this panel (mikan backup)".into(),
            Step::Install => {
                format!("Install mikan on {t} with the panel port {} (install.sh {})", self.panel_port, self.install_flags())
            }
            Step::Copy => format!("Copy {file} to {t}:{REMOTE_BACKUPS} and compare its sha256"),
            Step::Restore => format!("Restore it there (mikan restore -y {REMOTE_BACKUPS}/{file})"),
            Step::Firewall => {
                format!("Open in the new server's ufw the panel's port and what this one lets in for mikan: {}", self.ufw_rules().join(" "))
            }
            Step::StopOld => "Stop the panel here, its payment adapters and its daily update".into(),
        }
    }

    /// What is left for the admin once the move is done.
    fn after(&self) -> Vec<String> {
        let host = host_of(&self.target);
        let mut l = vec![
            format!("The panel runs on {host}, at the same port and link (mikan url there shows it). What is left:"),
            format!(
                "  1. Point the panel's domain (and the subscription domain, if you have one) at {host}'s IP. Subscription links keep working once it does."
            ),
            "     The new panel finds its own address by itself within minutes (or: mikan address <its IP> there). Without a domain the links handed out hold this server's IP: clients add the subscription again.".into(),
            "  2. The nodes reach the new panel by themselves. Those with \"API only from the panel\" let it in within 15 minutes.".into(),
        ];
        if self.stop_old {
            let addons = if self.addons_v3 { ", and mikan addon v3 on its addons" } else { "" };
            l.push(format!(
                "  3. The panel here is stopped and its daily update is off, so nothing starts it again. mikan uninstall removes it for good (the data stay in {DIR}); systemctl enable --now {UPDATE_TIMER} and mikan restart bring it back{addons}."
            ));
        } else {
            l.push("  3. The panel here still runs: what changes in it from now on does not come over. Once the new one works, stop it: mikan uninstall (the data stay in /opt/mikan).".into());
        }
        l
    }
}

/// What the move does through: the new server over ssh, this one's backup and containers.
pub trait Runner {
    /// Runs a command line on the new server; its output goes to the terminal, or comes back
    /// when capture is set. input is a file fed to it on stdin.
    fn remote(&mut self, command: &str, input: Option<&Path>, capture: bool) -> Result<String>;
    fn backup(&mut self) -> Result<PathBuf>;
    fn sha256(&mut self, file: &Path) -> Result<String>;
    /// The newest stable release, the one install.sh puts on a fresh server.
    fn latest_stable(&mut self) -> Result<String>;
    fn stop_old(&mut self) -> Result<()>;
    fn say(&mut self, line: &str);
}

#[derive(Default)]
struct State {
    sudo: bool,
    backup: Option<PathBuf>,
    copied: bool,
}

impl State {
    fn name(&self) -> Option<&str> {
        self.backup.as_deref().and_then(Path::file_name).and_then(|n| n.to_str())
    }
}

/// The plan's steps in order. One that fails stops the move: the rest is printed as
/// commands to run by hand.
pub fn execute(plan: &Plan, r: &mut dyn Runner) -> Result<()> {
    let steps = plan.steps();
    let mut st = State::default();
    for (i, &step) in steps.iter().enumerate() {
        r.say(&format!("▸ {}", plan.describe(step, st.name())));
        if let Err(e) = run(plan, step, &mut st, r) {
            r.say("");
            // The check changes nothing and its refusal says what to do: no steps to follow.
            if step == Step::Check {
                r.say(&format!("Nothing is changed. The move step by step: {GUIDE}"));
                return Err(e);
            }
            if step == Step::StopOld {
                r.say("The move is done, but the panel here did not stop. By hand:");
            } else {
                r.say("The panel here runs as before. The rest by hand:");
            }
            for &s in &steps[i..] {
                for l in plan.by_hand(s, st.name(), st.sudo, st.copied) {
                    r.say(&format!("  {l}"));
                }
            }
            if !matches!(step, Step::Backup | Step::StopOld) {
                r.say("The install there has begun: running mikan move again needs --force.");
            }
            r.say(&format!("All the steps: {GUIDE}"));
            return Err(e);
        }
    }
    r.say("");
    for l in plan.after() {
        r.say(&l);
    }
    Ok(())
}

fn run(plan: &Plan, step: Step, st: &mut State, r: &mut dyn Runner) -> Result<()> {
    match step {
        Step::Check => run_check(plan, st, r),
        Step::Backup => run_backup(st, r),
        Step::Install => {
            r.remote(&as_root(st.sudo, &plan.install_script()), None, false)
                .with_context(|| format!("the install on {} failed", plan.target))?;
            Ok(())
        }
        Step::Copy => run_copy(plan, st, r),
        Step::Restore => run_restore(plan, st, r),
        Step::Firewall => run_firewall(plan, st, r),
        Step::StopOld => r.stop_old(),
    }
}

fn run_check(plan: &Plan, st: &mut State, r: &mut dyn Runner) -> Result<()> {
    let t = &plan.target;
    let id = r.remote("id -u", None, true).with_context(|| {
        format!(
            "ssh to {t} without a password failed: check that `{}` logs in with your key (ssh-agent works) and knows the host key",
            plan.ssh_hint()
        )
    })?;
    st.sudo = id.trim() != "0";
    let out = r
        .remote(&as_root(st.sudo, &probe_script()), None, true)
        .with_context(|| format!("{t} needs the user root, or sudo without a password"))?;
    let p = parse_probe(&out);
    if p.node {
        bail!("{t} is a node of a panel: the panel needs a server of its own");
    }
    if p.installed && !plan.force {
        bail!(
            "{t} already has mikan in /opt/mikan: --force replaces its data with this panel's (a copy of them stays in its /opt/mikan/backups)"
        );
    }
    if !p.curl {
        bail!("{t} has no curl: install it there (apt install curl) and run the move again");
    }
    let v = &plan.version;
    if !release::valid_version(v) {
        // A local build: no release can be told to be as new as it.
        if !plan.force {
            bail!(
                "this panel runs {v:?}, not a release: the move cannot tell whether the new server's release takes its backup. --force moves it anyway"
            );
        }
        return Ok(());
    }
    // The install takes a fresh server to the newest stable release, and updates a
    // mikan that is there no lower than that.
    let latest = r.latest_stable().context("cannot read the newest stable release")?;
    let after = match p.version.filter(|there| p.installed && release::newer(there, &latest)) {
        Some(there) => there,
        None => latest,
    };
    if release::newer(v, &after) {
        bail!(
            "this panel runs mikan {v}, and {t} would get mikan {after}: a backup goes onto the same release or a newer one. Update the new server to {v} first, then run mikan move --force"
        );
    }
    Ok(())
}

fn run_backup(st: &mut State, r: &mut dyn Runner) -> Result<()> {
    let file = r.backup()?;
    let name = file.file_name().and_then(|n| n.to_str()).unwrap_or_default();
    if !valid_backup_name(name) {
        bail!("the backup {} has a name the move does not take", file.display());
    }
    r.say(&format!("  {}", file.display()));
    st.backup = Some(file);
    Ok(())
}

fn run_copy(plan: &Plan, st: &mut State, r: &mut dyn Runner) -> Result<()> {
    let t = &plan.target;
    let file = st.backup.clone().context("no backup")?;
    let name = st.name().unwrap_or_default().to_owned();
    let want = r.sha256(&file)?;
    if !release::is_sha256_hex(&want) {
        bail!("the sha256 of {} is {want:?}", file.display());
    }
    let out = r
        .remote(&as_root(st.sudo, &copy_script(&name, &want)), Some(&file), true)
        .with_context(|| format!("copying the backup to {t} failed"))?;
    match out.lines().map(str::trim).find(|l| l.starts_with("copy-")) {
        Some("copy-ok") => st.copied = true,
        Some("copy-damaged") => {
            bail!("the copy on {t} differs from this backup (sha256 {want}): it was damaged on the way and removed")
        }
        _ => bail!("copying the backup to {t} did not finish"),
    }
    Ok(())
}

fn run_restore(plan: &Plan, st: &State, r: &mut dyn Runner) -> Result<()> {
    let t = &plan.target;
    // What the install left there is the panel the backup goes onto.
    let out = r.remote(&as_root(st.sudo, VERSION_PROBE), None, true)?;
    let there = parse_version(&out).unwrap_or_default();
    if release::valid_version(&plan.version) && release::newer(&plan.version, &there) {
        bail!(
            "{t} runs mikan {there:?}, older than this panel's {}: a backup goes onto the same release or a newer one. Update the new server to {} first",
            plan.version,
            plan.version
        );
    }
    let name = st.name().unwrap_or_default().to_owned();
    r.remote(&as_root(st.sudo, &format!("{REMOTE_MIKAN} restore -y {REMOTE_BACKUPS}/{name}")), None, false)
        .with_context(|| format!("the restore on {t} failed"))?;
    Ok(())
}

fn run_firewall(plan: &Plan, st: &State, r: &mut dyn Runner) -> Result<()> {
    let t = &plan.target;
    let out = r.remote(&as_root(st.sudo, &plan.ufw_script()), None, true).with_context(|| format!("ufw on {t} did not take the rules"))?;
    if out.lines().any(|l| l.trim() == "ufw-off") {
        r.say(&format!(
            "  ufw is off on {t}: nothing to open there. A firewall in the hoster's panel needs: {}",
            plan.ufw_rules().join(" ")
        ));
    } else {
        r.say(&format!("  opened: {}", plan.ufw_rules().join(" ")));
    }
    Ok(())
}

/// `mikan move`.
pub fn run_move(a: &MoveArgs) -> Result<()> {
    if !system::is_root() {
        bail!("run as root: sudo mikan move {}", a.target);
    }
    let plan = Plan::load(a)?;
    if a.dry_run {
        crate::out(&format!("mikan move to {}: the steps (nothing is done with --dry-run)", plan.target));
        for (i, s) in plan.steps().into_iter().enumerate() {
            crate::out(&format!("  {}. {}", i + 1, plan.describe(s, None)));
        }
        return Ok(());
    }
    if !system::succeeds("ssh", &["-V"]) {
        bail!("ssh is missing here: apt install openssh-client");
    }
    let question = format!("Move this panel to {}? It keeps running here until you stop it.", plan.target);
    if !a.yes && !crate::ops::confirm(&question) {
        return Ok(());
    }
    execute(&plan, &mut System { target: plan.target.clone(), ssh_port: plan.ssh_port })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::release::REPO;
    use std::process::Command;

    use clap::Parser;

    #[derive(Parser)]
    struct Cli {
        #[command(flatten)]
        args: MoveArgs,
    }

    fn args(line: &[&str]) -> MoveArgs {
        Cli::try_parse_from(std::iter::once("move").chain(line.iter().copied())).unwrap().args
    }

    fn plan(line: &[&str]) -> Plan {
        Plan::new(&args(line), 21355, "0.5.2.1".into(), true, false, vec!["2097/tcp".into(), "20000:20100/udp".into()]).unwrap()
    }

    #[test]
    fn the_flags() {
        let a = args(&["root@203.0.113.7"]);
        assert_eq!(
            (a.target.as_str(), a.ssh_port, a.force, a.stop_old, a.dry_run, a.yes),
            ("root@203.0.113.7", None, false, false, false, false)
        );
        let a = args(&["admin@new", "-p", "2222", "--force", "--stop-old", "--dry-run", "-y"]);
        assert_eq!((a.ssh_port, a.force, a.stop_old, a.dry_run, a.yes), (Some(2222), true, true, true, true));
        assert!(Cli::try_parse_from(["move"]).is_err(), "the target is needed");
        assert!(Cli::try_parse_from(["move", "a", "b"]).is_err());
    }

    #[test]
    fn a_target_is_never_an_option() {
        for ok in ["root@203.0.113.7", "new-server", "admin@panel.example.com", "root@2001:db8::1", "u_1.x@h"] {
            assert!(valid_target(ok), "{ok}");
        }
        for bad in
            ["", "-oProxyCommand=sh", "root@-oProxyCommand=sh", "-l@host", "root@", "@host", "a b", "root@h;id", "root@h$(id)", "root@h\n"]
        {
            assert!(!valid_target(bad), "{bad:?}");
        }
        let a = args(&["--", "-oProxyCommand=x"]);
        assert!(Plan::new(&a, 1, String::new(), true, false, Vec::new()).is_err());
        let a = args(&["root@h"]);
        assert!(Plan::new(&a, 1, String::new(), true, false, vec!["22; reboot".into()]).is_err(), "rules go into a shell line");
    }

    // A panel alone goes on alone: the install there takes --panel-only, by hand too, and the
    // restore of its backup keeps it so (MIKAN_LOCAL_NODE is in the archive).
    #[test]
    fn a_panel_alone_moves_alone() {
        let p = Plan { alone: true, ..plan(&["root@new"]) };
        assert_eq!(p.install_flags(), "--yes --port 21355 --panel-only");
        assert!(p.install_script().contains("bash \"$f\" --yes --port 21355 --panel-only;"), "{}", p.install_script());
        assert!(p.describe(Step::Install, None).ends_with("(install.sh --yes --port 21355 --panel-only)"));
        let by_hand = p.by_hand(Step::Install, None, false, false).join("\n");
        assert!(by_hand.ends_with("| bash -s -- --yes --port 21355 --panel-only"), "{by_hand}");
        let p = Plan { firewall: false, ..p };
        assert_eq!(p.install_flags(), "--yes --port 21355 --no-firewall --panel-only");
        assert!(!plan(&["root@new"]).install_flags().contains("--panel-only"));
    }

    #[test]
    fn the_plan() {
        let p = plan(&["root@new"]);
        assert_eq!(p.steps(), [Step::Check, Step::Backup, Step::Install, Step::Copy, Step::Restore, Step::Firewall]);
        let p = plan(&["root@new", "--stop-old"]);
        assert_eq!(p.steps().last(), Some(&Step::StopOld));
        let mut p = plan(&["root@new"]);
        p.rules.clear();
        assert!(p.steps().contains(&Step::Firewall), "the panel's port is always opened");
        assert_eq!(p.ufw_rules(), ["21355/tcp"]);
        assert!(p.install_script().contains("bash \"$f\" --yes --port 21355;"));
        assert!(p.install_script().contains(&format!("https://github.com/{REPO}/releases/latest/download/install.sh")));
        p.firewall = false;
        assert!(p.install_script().contains("--port 21355 --no-firewall"), "ufw left alone here, left alone there");
        assert!(!p.steps().contains(&Step::Firewall));
        let p = plan(&["root@new"]);
        assert_eq!(
            p.ufw_script(),
            "if ufw status 2>/dev/null | grep -q 'Status: active'; then ufw allow 21355/tcp >/dev/null && ufw allow 2097/tcp >/dev/null && ufw allow 20000:20100/udp >/dev/null && echo ufw-on; else echo ufw-off; fi"
        );
        let mut p = plan(&["root@new"]);
        p.rules.insert(0, "21355/tcp".into());
        assert_eq!(p.ufw_rules(), ["21355/tcp", "2097/tcp", "20000:20100/udp"], "the panel's port once");
        assert!(p.describe(Step::Install, None).contains("port 21355"));
    }

    /// The new server and this one as the test says they answer.
    struct Fake {
        uid: &'static str,
        probe: &'static str,
        /// The newest stable release.
        latest: &'static str,
        /// The release the new server's settings name after the install.
        there: &'static str,
        /// The sha256 the new server finds for the copy.
        copy_sum: &'static str,
        ufw: &'static str,
        /// A remote command with this in it fails.
        fail: Option<&'static str>,
        stop_fails: bool,
        calls: Vec<String>,
        said: Vec<String>,
    }

    const SUM: &str = "5f2b2bbbd2a8a01f41e4fdeb3e0e7a5fca0ea0b2d1e3c96f8ed52f8a1e1b4a10";

    impl Default for Fake {
        fn default() -> Self {
            Self {
                uid: "0\n",
                probe: "",
                latest: "0.5.2.1",
                there: "version=0.5.2.1\n",
                copy_sum: SUM,
                ufw: "ufw-on\n",
                fail: None,
                stop_fails: false,
                calls: Vec::new(),
                said: Vec::new(),
            }
        }
    }

    impl Runner for Fake {
        fn remote(&mut self, command: &str, input: Option<&Path>, _capture: bool) -> Result<String> {
            let fed = input.map(|f| format!(" < {}", f.display())).unwrap_or_default();
            self.calls.push(format!("remote {command}{fed}"));
            if self.fail.is_some_and(|f| command.contains(f)) {
                bail!("exit status 1");
            }
            Ok(if command == "id -u" {
                self.uid.into()
            } else if command.contains("command -v curl") {
                self.probe.into()
            } else if command.contains("sha256sum") {
                // As the script does: the copy's own sum against the one it was sent.
                if command.contains(&format!("= {} ]", self.copy_sum)) { "copy-ok\n" } else { "copy-damaged\n" }.into()
            } else if command.contains("MIKAN_VERSION") {
                self.there.into()
            } else if command.contains("ufw status") {
                self.ufw.into()
            } else {
                String::new()
            })
        }
        fn backup(&mut self) -> Result<PathBuf> {
            self.calls.push("backup".into());
            Ok(PathBuf::from("/opt/mikan/backups/mikan-1.tar.gz"))
        }
        fn sha256(&mut self, _: &Path) -> Result<String> {
            Ok(SUM.into())
        }
        fn latest_stable(&mut self) -> Result<String> {
            Ok(self.latest.into())
        }
        fn stop_old(&mut self) -> Result<()> {
            self.calls.push("stop old".into());
            if self.stop_fails {
                bail!("docker compose stop: no");
            }
            Ok(())
        }
        fn say(&mut self, line: &str) {
            self.said.push(line.into());
        }
    }

    impl Fake {
        /// Whether the calls were these, each told by its start.
        fn began(&self, starts: &[&str]) -> bool {
            self.calls.len() == starts.len() && self.calls.iter().zip(starts).all(|(c, s)| c.starts_with(s))
        }
        fn said(&self, s: &str) -> bool {
            self.said.iter().any(|l| l.contains(s))
        }
        fn restored(&self) -> bool {
            self.calls.iter().any(|c| c.contains("mikan restore"))
        }
        fn installed(&self) -> bool {
            self.calls.iter().any(|c| c.contains("install.sh"))
        }
    }

    #[test]
    fn a_move_runs_its_steps_in_order() {
        let mut f = Fake::default();
        execute(&plan(&["root@new", "--stop-old"]), &mut f).unwrap();
        assert!(
            f.began(&[
                "remote id -u",
                "remote sh -c 'if [ -e /opt/mikan/config.json ] ",
                "backup",
                "remote sh -c 'f=$(mktemp) && curl -fsSL --proto",
                "remote sh -c 'umask 077 && mkdir -p /opt/mikan/backups",
                "remote sh -c 'sed -n ",
                "remote sh -c '/usr/local/bin/mikan restore -y",
                "remote sh -c 'if ufw status 2>/dev/null | grep",
                "stop old",
            ]),
            "{:#?}",
            f.calls
        );
        assert!(f.calls[4].ends_with("< /opt/mikan/backups/mikan-1.tar.gz"), "the backup goes on stdin: {}", f.calls[4]);
        assert!(f.calls[6].contains("restore -y /opt/mikan/backups/mikan-1.tar.gz"));
        assert!(f.said("opened: 21355/tcp 2097/tcp 20000:20100/udp"));
        assert!(f.said("Point the panel's domain") && f.said("within 15 minutes") && f.said("daily update is off"));
    }

    #[test]
    fn a_user_not_root_goes_through_sudo() {
        let mut f = Fake { uid: "1000\n", ufw: "ufw-off\n", ..Default::default() };
        execute(&plan(&["admin@new"]), &mut f).unwrap();
        assert!(f.calls[1..].iter().filter(|c| c.starts_with("remote")).all(|c| c.starts_with("remote sudo -n sh -c '")), "{:?}", f.calls);
        assert!(f.said("ufw is off on admin@new"));
        assert!(f.said("still runs"), "the old panel is not stopped without --stop-old");
        assert!(!f.calls.contains(&"stop old".to_owned()));
    }

    #[test]
    fn a_server_with_mikan_is_refused_without_force() {
        let mut f = Fake { probe: "installed\nversion=0.5.2.1\n", ..Default::default() };
        let e = execute(&plan(&["root@new"]), &mut f).unwrap_err();
        assert!(format!("{e:#}").contains("--force"), "{e:#}");
        assert_eq!(f.calls.len(), 2, "nothing is done after the check: {:?}", f.calls);
        assert!(f.said("Nothing is changed"));

        let mut f = Fake { probe: "installed\nversion=0.5.2.1\n", ..Default::default() };
        execute(&plan(&["root@new", "--force"]), &mut f).unwrap();
        assert!(f.restored());

        let mut f = Fake { probe: "installed\nnode\n", ..Default::default() };
        assert!(execute(&plan(&["root@new", "--force"]), &mut f).is_err(), "a node never takes a panel");
        assert!(!f.said("install.sh") && !f.said("mikan restore"), "no steps by hand for a node: {:?}", f.said);
        let mut f = Fake { probe: "no-curl\n", ..Default::default() };
        assert!(format!("{:#}", execute(&plan(&["root@new"]), &mut f).unwrap_err()).contains("curl"));
    }

    /// Over a mikan that was there the install keeps its old port, and the restore brings
    /// this panel's: its rule is opened whatever else is.
    #[test]
    fn a_forced_move_opens_the_panel_port() {
        let mut p = plan(&["root@new", "--force"]);
        p.rules.clear();
        let mut f = Fake { probe: "installed\nversion=0.5.2.1\n", ..Default::default() };
        execute(&p, &mut f).unwrap();
        let ufw = f.calls.iter().find(|c| c.contains("ufw status")).expect("the firewall step runs");
        assert!(ufw.contains("ufw allow 21355/tcp"), "{ufw}");
        assert!(f.said("opened: 21355/tcp"));
    }

    /// The release the new server will run is known before anything is done: a backup does
    /// not go onto an older one.
    #[test]
    fn a_panel_newer_than_the_new_server_stops_at_the_check() {
        let rc = |line: &[&str]| Plan { version: "0.5.3.0-rc.1".into(), ..plan(line) };
        let mut f = Fake::default();
        let e = format!("{:#}", execute(&rc(&["root@new"]), &mut f).unwrap_err());
        assert!(e.contains("would get mikan 0.5.2.1") && e.contains("Update the new server to 0.5.3.0-rc.1 first"), "{e}");
        assert!(!e.contains("restore"), "{e}");
        assert_eq!(f.calls.len(), 2, "stopped at the check: {:?}", f.calls);

        // --force onto a server already at that release: its own panel's release counts
        let mut f = Fake { probe: "installed\nversion=0.5.3.0-rc.1\n", there: "version=0.5.3.0-rc.1\n", ..Default::default() };
        execute(&rc(&["root@new", "--force"]), &mut f).unwrap();
        assert!(f.restored());
        // ... and onto one older than it, never
        let mut f = Fake { probe: "installed\nversion=0.5.2.0\n", ..Default::default() };
        assert!(execute(&rc(&["root@new", "--force"]), &mut f).is_err());
        assert!(!f.installed());

        // a stable release newer than this panel: fine
        let mut f = Fake { latest: "0.5.3.0", there: "version=0.5.3.0\n", ..Default::default() };
        execute(&plan(&["root@new"]), &mut f).unwrap();
        // the settings there name an older panel after the install (it did not update): no restore
        let mut f = Fake { there: "version=0.5.2.0\n", ..Default::default() };
        let e = format!("{:#}", execute(&plan(&["root@new"]), &mut f).unwrap_err());
        assert!(e.contains("older than this panel's 0.5.2.1"), "{e}");
        assert!(!f.restored());
        let mut f = Fake { there: "", ..Default::default() };
        assert!(execute(&plan(&["root@new"]), &mut f).is_err(), "no release there: no restore");
        assert!(!f.restored());
    }

    /// A local build is no release: the move cannot tell what takes its backup.
    #[test]
    fn a_panel_of_no_release_needs_force() {
        for v in ["dev", "unknown", ""] {
            let p = Plan { version: v.into(), ..plan(&["root@new"]) };
            let mut f = Fake::default();
            let e = format!("{:#}", execute(&p, &mut f).unwrap_err());
            assert!(e.contains("not a release") && e.contains("--force"), "{v}: {e}");
            assert!(!f.installed());
            let p = Plan { version: v.into(), ..plan(&["root@new", "--force"]) };
            let mut f = Fake::default();
            execute(&p, &mut f).unwrap();
            assert!(f.restored());
        }
    }

    #[test]
    fn a_failed_step_stops_and_tells_the_rest() {
        let mut f = Fake { uid: "1000\n", fail: Some("install.sh"), ..Default::default() };
        let e = execute(&plan(&["admin@new", "-p", "2222"]), &mut f).unwrap_err();
        assert!(format!("{e:#}").contains("the install on admin@new failed"), "{e:#}");
        assert_eq!(f.calls.len(), 4, "nothing after the install: {:?}", f.calls);
        assert!(f.said("The rest by hand"));
        assert!(f.said("install.sh | sudo bash -s -- --yes --port 21355"));
        assert!(f.said("scp -P 2222 /opt/mikan/backups/mikan-1.tar.gz admin@new:"));
        assert!(f.said("sudo mikan restore ~/mikan-1.tar.gz"), "not copied: the restore takes it from the home");
        assert!(f.said("sudo ufw allow 21355/tcp; sudo ufw allow 2097/tcp; sudo ufw allow 20000:20100/udp"));
        assert!(f.said("needs --force"));
        assert!(f.said(GUIDE));

        let mut f = Fake { fail: Some("mikan restore"), ..Default::default() };
        assert!(execute(&plan(&["root@new"]), &mut f).is_err());
        assert!(f.said(": mikan restore /opt/mikan/backups/mikan-1.tar.gz"), "copied, as root: {:?}", f.said);
        assert!(!f.said("sudo mikan") && !f.said("sudo ufw"), "root needs no sudo: {:?}", f.said);
        assert!(!f.said("scp "), "the copy is done, not repeated");

        let mut f = Fake { fail: Some("id -u"), ..Default::default() };
        let e = execute(&plan(&["root@new", "-p", "2222"]), &mut f).unwrap_err();
        assert!(format!("{e:#}").contains("`ssh -p 2222 root@new` logs in with your key"), "{e:#}");
        assert!(!f.said("needs --force"));

        let mut f = Fake { stop_fails: true, ..Default::default() };
        assert!(execute(&plan(&["root@new", "--stop-old"]), &mut f).is_err());
        assert!(f.said("The move is done, but the panel here did not stop"), "{:?}", f.said);
        assert!(!f.said("runs as before") && !f.said("needs --force"));
        assert!(f.said("compose.yml down") && f.said("--project-directory /opt/mikan stop") && f.said("disable --now mikan-update.timer"));
        assert!(!f.said("addon v3"), "none run here: {:?}", f.said);
    }

    // The switch goes first: with the panel up it is undone whole, and nothing starts the addons again.
    #[test]
    fn the_addons_of_the_old_panel_end_with_it() {
        let plan = Plan { addons_v3: true, ..plan(&["root@new", "--stop-old"]) };
        assert_eq!(plan.by_hand(Step::StopOld, None, false, true)[0], "mikan addon v3 off");
        let mut f = Fake::default();
        execute(&plan, &mut f).unwrap();
        assert!(f.said("mikan addon v3 on its addons"), "{:?}", f.said);
    }

    #[test]
    fn a_damaged_copy_is_not_restored() {
        let mut f = Fake { copy_sum: "0000000000000000000000000000000000000000000000000000000000000000", ..Default::default() };
        let e = execute(&plan(&["root@new"]), &mut f).unwrap_err();
        assert!(format!("{e:#}").contains("damaged on the way and removed"), "{e:#}");
        assert!(!f.restored());
    }

    /// The scripts as the new server's shell reads them: each one parses, and the line ssh
    /// carries gives sh the script as it was.
    #[test]
    fn the_scripts_parse_in_sh() {
        let p = plan(&["root@new"]);
        for s in [probe_script(), VERSION_PROBE.to_owned(), p.install_script(), p.ufw_script(), copy_script("mikan-1.tar.gz", SUM)] {
            let line = as_root(false, &s);
            for check in [&s, &line] {
                let ok = Command::new("sh").args(["-n", "-c", check]).status().unwrap().success();
                assert!(ok, "sh does not take: {check}");
            }
        }
        let out = Command::new("sh").args(["-c", &as_root(false, r#"printf '%s|' "it's" '$HOME' "a b""#)]).output().unwrap();
        assert_eq!(String::from_utf8_lossy(&out.stdout), "it's|$HOME|a b|");
    }
}
