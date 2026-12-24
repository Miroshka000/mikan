//! Docker and compose, through the docker command: what the server's admin would run by
//! hand, so nothing here needs the Docker socket's API.

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::process::{Command, Output, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail};
use serde::Deserialize;

use crate::DIR;
use crate::addon::v3::{self, Net};
use crate::config::{ADDON_MASTER_KEY, APP_UID, Config, Kind, write_private};
use crate::dockerrepo::Repo;
use crate::system::output;

mod exec;

use exec::{ask, succeeded, wait_within};
pub use exec::{check, follow, output_within, stream, stream_with, with_stdin};

/// The database's image, pinned to the multi-arch index: compose.yaml and the pull before
/// an update name the same bytes, and a moved tag never starts another PostgreSQL.
macro_rules! postgres_image {
    () => {
        "postgres:18-alpine@sha256:77f585114c32fbca283dc835b0596f4e52b51b4c6662d7810b2f4084f60a1873"
    };
}
pub const POSTGRES_IMAGE: &str = postgres_image!();

/// The panel with its own node. Both run as an unprivileged user on the host network with
/// a read-only root; the panel reaches the node over a socket in a shared volume.
///
/// Each sees only its own data: the node parses traffic from the whole internet, and a
/// flaw in a protocol's parser must not hand over the panel's database, keys and the
/// files root reads (update/, addons/). The limits are far above what a busy node uses
/// (memory is cgroup-accounted; pids count threads, not connections): they stop a leak or
/// a flood from taking the host down with the containers.
///
/// PostgreSQL gets time to finish its shutdown checkpoint (a SIGKILL means crash recovery
/// on the next start) and only the capabilities its entrypoint uses to own its directories
/// and drop to its user (checked on Docker 28: initdb, a restart, an existing volume). The
/// panel waits up to about 30 s for its workers, so it gets 45 s; it reaches the socket
/// through a read-only mount (connecting needs no write access to the mount).
///
/// The panel answers Let's Encrypt on port 80, or where MIKAN_ACME_LISTEN says when a web
/// server holds that port and passes the challenge on (see acme.rs).
///
/// The ${...} are filled from config.json when the file is written (compose_text), so
/// compose reads no .env; the secrets are files in ./secrets mounted as /run/secrets/*, and
/// the containers get their paths only.
pub const PANEL_COMPOSE: &str = concat!(
    r#"name: mikan

x-hardening: &hardening
  image: ${MIKAN_IMAGE}
  network_mode: host
  restart: unless-stopped
  user: "65532:65532"
  cap_drop: [ALL]
  cap_add: [NET_BIND_SERVICE]
  security_opt: ["no-new-privileges:true"]
  read_only: true
  tmpfs: ["/tmp:rw,size=64m"]
  logging:
    driver: json-file
    options: {max-size: "10m", max-file: "3"}

services:
  node:
    <<: *hardening
    entrypoint: ["/usr/local/bin/mikan-node"]
    environment:
      MIKAN_DATA_DIR: /data/node
      MIKAN_NODE_SOCKET: /run/mikan/node.sock
    volumes: ["./data/node:/data/node", "run:/run/mikan"]
    pids_limit: 1024

  panel:
    <<: *hardening
    command: ["serve"]
    depends_on:
      node: {condition: service_started}
      postgres: {condition: service_healthy}
    environment:
      MIKAN_DATA_DIR: /data/panel
      MIKAN_NODE_SOCKET: /run/mikan/node.sock
      MIKAN_PANEL_LISTEN: 0.0.0.0:${PANEL_PORT}
      MIKAN_ACME_LISTEN: "${MIKAN_ACME_LISTEN:-:80}"
      MIKAN_SUPPORT_ACCESS: "${MIKAN_SUPPORT_ACCESS:-on}"
      MIKAN_DATABASE_URL_FILE: /run/secrets/database_url
    secrets: [database_url]
    volumes: ["./data/panel:/data/panel", "run:/run/mikan", "pg-run:/run/postgresql:ro"]
    mem_limit: 1g
    pids_limit: 512
    stop_grace_period: 45s
    healthcheck:
      test: ["CMD", "/usr/local/bin/mikan", "health"]
      interval: 30s
      timeout: 5s
      retries: 3

  postgres:
    image: "#,
    postgres_image!(),
    r#"
    network_mode: none
    restart: unless-stopped
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID]
    security_opt: ["no-new-privileges:true"]
    environment:
      POSTGRES_USER: mikan
      POSTGRES_DB: mikan
      POSTGRES_PASSWORD_FILE: /run/secrets/postgres_password
      POSTGRES_INITDB_ARGS: --auth-local=scram-sha-256 --auth-host=scram-sha-256
    command: ["postgres", "-c", "listen_addresses=", "-c", "unix_socket_directories=/run/postgresql", "-c", "unix_socket_permissions=0777", "-c", "max_connections=50"]
    secrets: [postgres_password]
    volumes: ["pg-data:/var/lib/postgresql", "pg-run:/run/postgresql"]
    shm_size: 256m
    mem_limit: 1g
    pids_limit: 256
    stop_grace_period: 120s
    healthcheck:
      test: ["CMD", "pg_isready", "-h", "/run/postgresql", "-U", "mikan", "-d", "mikan"]
      interval: 10s
      timeout: 5s
      start_period: 60s
      retries: 6
    logging:
      driver: json-file
      options: {max-size: "10m", max-file: "3"}

volumes:
  run: {}
  pg-run: {}
  pg-data: {}

secrets:
  database_url: {file: ./secrets/database_url}
  postgres_password: {file: ./secrets/postgres_password}
"#
);

/// The name of the compose project, the first line of every compose.yaml.
const PROJECT: &str = "mikan";

/// The egress proxy of a panel that runs addons v3: its service in compose.yaml, and its program.
pub const EGRESS_SERVICE: &str = "egress";
pub const EGRESS_PROGRAM: &str = "mikan-egress";

/// The compose project's volume that holds the database (compose prefixes the project).
pub const PG_VOLUME: &str = "mikan_pg-data";
/// The volumes the panel and the egress proxy share, both in memory.
pub const EGRESS_VOLUMES: [&str; 2] = ["mikan_egress-policy", "mikan_egress-spool"];

/// A node of another panel, which drives it over its API port.
pub const NODE_COMPOSE: &str = r#"name: mikan

services:
  node:
    image: ${MIKAN_IMAGE}
    network_mode: host
    restart: unless-stopped
    user: "65532:65532"
    cap_drop: [ALL]
    cap_add: [NET_BIND_SERVICE]
    security_opt: ["no-new-privileges:true"]
    read_only: true
    tmpfs: ["/tmp:rw,size=64m"]
    logging:
      driver: json-file
      options: {max-size: "10m", max-file: "3"}
    entrypoint: ["/usr/local/bin/mikan-node"]
    environment:
      MIKAN_DATA_DIR: /data/node
      MIKAN_NODE_SOCKET: /run/mikan/node.sock
      MIKAN_NODE_JOIN_FILE: /run/secrets/node_join
      MIKAN_ACME_LISTEN: "${MIKAN_ACME_LISTEN:-:80}"
    secrets: [node_join]
    volumes: ["./data/node:/data/node", "run:/run/mikan"]
    pids_limit: 1024

volumes:
  run: {}

secrets:
  node_join: {file: ./secrets/node_join}
"#;

/// The compose file of this installer for a panel, with or without its node, or for a node,
/// with the server's settings in it: ${KEY} and ${KEY:-default} take config's values (never
/// a secret's).
pub fn compose_text(config: &Config) -> Result<String> {
    let template = match config.kind() {
        Kind::Panel => PANEL_COMPOSE.to_owned(),
        Kind::PanelAlone => panel_alone_compose()?,
        Kind::Node => NODE_COMPOSE.to_owned(),
    };
    if v3::enabled(config) {
        return fill(&addons_compose(&template, config).context("addons v3 are on (mikan addon v3 on puts their settings right)")?, config);
    }
    fill(&template, config)
}

/// The compose file of a panel that runs addons v3: template with the egress proxy beside the
/// panel, and with what the panel serves addons by: its listener on their bridge, the key of their
/// secrets, and the two directories it shares with the proxy.
///
/// The proxy is a door to the internet for programs nobody here wrote, so it has nothing of the
/// server but these: no secret, no socket, no data, no capability, and a user of its own, by which
/// the kernel's rules hold it (addon/v3/nft). The panel does not wait for it: the policy without
/// which the proxy is not healthy comes from the panel. Its memory limit holds two things, and
/// GOMEMLIMIT is of the first alone: Go's memory, which Go frees before it gets there, and the
/// buffers of the sockets, which the proxy bounds itself, 160 MiB for all the tunnels it takes
/// (internal/egress/proxy/buffers.go). Change one of the three with the others.
///
/// The directories are on tmpfs, never on the disk or in a backup: after a boot nothing goes out
/// until the panel has written its policy. Each lets in its writer, and the other by the group. What
/// is in them lasts for as long as one of the two containers runs, so they are never made anew at
/// once (up).
fn addons_compose(template: &str, config: &Config) -> Result<String> {
    let net = Net::from_config(config)?;
    // Compose mounts the key's file, which no save makes without a key (config.rs).
    if config.get(ADDON_MASTER_KEY).is_none() {
        bail!("{ADDON_MASTER_KEY} is not set in {}", crate::config::SECRETS);
    }
    let Net { subnet, gateway, listen_port, egress_port, egress_uid, .. } = net;
    let panel = format!(
        r#"      MIKAN_DATABASE_URL_FILE: /run/secrets/database_url
      MIKAN_ADDONS_LISTEN: "{gateway}:{listen_port}"
      MIKAN_ADDONS_SUBNET: "{subnet}"
      MIKAN_ADDON_MASTER_KEY_FILE: /run/secrets/addon_master_key
    secrets: [database_url, addon_master_key]
"#
    );
    let egress = format!(
        r#"
  egress:
    image: ${{MIKAN_IMAGE}}
    entrypoint: ["/usr/local/bin/mikan-egress"]
    network_mode: host
    restart: unless-stopped
    user: "{egress_uid}:{egress_uid}"
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    read_only: true
    environment:
      MIKAN_EGRESS_LISTEN: "{gateway}:{egress_port}"
      MIKAN_ADDONS_SUBNET: "{subnet}"
      GOMEMLIMIT: 80MiB
    volumes: ["egress-policy:/run/mikan-egress/policy:ro", "egress-spool:/run/mikan-egress/spool"]
    cpus: 0.5
    mem_limit: 256m
    pids_limit: 128
    healthcheck:
      test: ["CMD", "/usr/local/bin/mikan-egress", "health"]
      interval: 30s
      timeout: 5s
      start_period: 60s
      retries: 3
    logging:
      driver: json-file
      options: {{max-size: "10m", max-file: "3"}}

volumes:
  egress-policy:
    driver_opts: {{type: tmpfs, device: tmpfs, o: "size=4m,uid={APP_UID},gid={egress_uid},mode=0750"}}
  egress-spool:
    driver_opts: {{type: tmpfs, device: tmpfs, o: "size=64m,uid={egress_uid},gid={APP_UID},mode=0770"}}
"#
    );
    replace_once(
        template,
        &[
            ("      MIKAN_DATABASE_URL_FILE: /run/secrets/database_url\n    secrets: [database_url]\n", panel.as_str()),
            (
                "\"pg-run:/run/postgresql:ro\"]\n",
                "\"pg-run:/run/postgresql:ro\", \"egress-policy:/run/mikan-egress/policy\", \"egress-spool:/run/mikan-egress/spool\"]\n",
            ),
            ("\nvolumes:\n", egress.as_str()),
            ("\nsecrets:\n", "\nsecrets:\n  addon_master_key: {file: ./secrets/addon_master_key}\n"),
        ],
    )
}

/// The panel alone (MIKAN_LOCAL_NODE=off): PANEL_COMPOSE without the node's service, the
/// panel's wait for it and the socket they share, and the panel told it has no node of its
/// own. Made of PANEL_COMPOSE, so that the two never differ in anything else.
fn panel_alone_compose() -> Result<String> {
    let start = PANEL_COMPOSE.find(NODE_SERVICE).context("compose.yaml: no node service to leave out")?;
    let end = PANEL_COMPOSE.find(PANEL_SERVICE).filter(|e| *e > start).context("compose.yaml: no panel service after the node's")?;
    replace_once(
        &[&PANEL_COMPOSE[..start], &PANEL_COMPOSE[end..]].concat(),
        &[
            ("      node: {condition: service_started}\n", ""),
            ("      MIKAN_NODE_SOCKET: /run/mikan/node.sock\n", "      MIKAN_LOCAL_NODE: \"off\"\n"),
            ("\"run:/run/mikan\", ", ""),
            ("  run: {}\n", ""),
        ],
    )
}

/// A compose file with parts of it replaced. Each is in it once: one that is gone would leave a
/// half-cut file.
fn replace_once(template: &str, parts: &[(&str, &str)]) -> Result<String> {
    parts.iter().try_fold(template.to_owned(), |text, (from, to)| {
        if text.matches(from).count() != 1 {
            bail!("compose.yaml: {from:?} is not in it once");
        }
        Ok(text.replacen(from, to, 1))
    })
}

/// Where the node's service and the panel's begin in PANEL_COMPOSE.
const NODE_SERVICE: &str = "  node:\n";
const PANEL_SERVICE: &str = "  panel:\n";

fn fill(template: &str, config: &Config) -> Result<String> {
    let mut out = String::with_capacity(template.len());
    let mut rest = template;
    while let Some(at) = rest.find("${") {
        out.push_str(&rest[..at]);
        let end = rest[at..].find('}').context("compose.yaml: an unclosed ${")? + at;
        let inner = &rest[at + 2..end];
        let (key, def) = match inner.split_once(":-") {
            Some((k, d)) => (k, Some(d)),
            None => (inner, None),
        };
        // Config takes nothing else, and a value that ever got past it would be YAML of its own here.
        match config.compose_value(key).or(def) {
            Some(v) if crate::config::plain(v) => out.push_str(v),
            Some(_) => bail!("{key}: the value cannot go into compose.yaml"),
            None => bail!("{key} is not set in {}", crate::config::FILE),
        }
        rest = &rest[end + 1..];
    }
    out.push_str(rest);
    Ok(out)
}

/// Makes compose.yaml the one this installer writes: it has been written once, at install,
/// so a server installed by an older mikan keeps that one (the whole ./data mounted in both
/// containers, no limits, secrets from .env) until this runs. The settings go into
/// config.json and secrets/ first, as the new file reads them. Returns the text it
/// replaced, for the caller to put back if the new one does not start; the old file also
/// stays as compose.yaml.old.
pub fn ensure_compose(root: &Path, config: &Config) -> Result<Option<String>> {
    let path = root.join("compose.yaml");
    let want = compose_text(config)?;
    config.save()?;
    let have = fs::read_to_string(&path).ok();
    if have.as_deref() == Some(want.as_str()) {
        return Ok(None);
    }
    if let Some(old) = &have {
        write_private(&root.join("compose.yaml.old"), old.as_bytes())?;
    }
    write_private(&path, want.as_bytes())?;
    Ok(Some(have.unwrap_or_default()))
}

/// Puts a compose.yaml back (the one ensure_compose replaced).
pub fn put_compose(root: &Path, text: &str) -> Result<()> {
    if text.is_empty() {
        return Ok(());
    }
    write_private(&root.join("compose.yaml"), text.as_bytes())
}

/// Sets key to value in the environment compose.yaml gives a service, and changes nothing else in the file:
/// for a panel whose release this mikan is not of, and so cannot write the file for.
pub fn patch_setting(root: &Path, key: &str, value: &str) -> Result<()> {
    let path = root.join("compose.yaml");
    let text = fs::read_to_string(&path).context("read compose.yaml")?;
    let patched = with_setting(&text, key, value)?;
    if patched == text { Ok(()) } else { write_private(&path, patched.as_bytes()) }
}

/// compose with the one line that sets key setting it to value.
fn with_setting(compose: &str, key: &str, value: &str) -> Result<String> {
    if !crate::config::plain(value) {
        bail!("{key}: the value cannot go into compose.yaml");
    }
    let sets_key = |line: &str| line.trim_start().strip_prefix(key).is_some_and(|rest| rest.starts_with(':'));
    if compose.lines().filter(|line| sets_key(line)).count() != 1 {
        bail!("compose.yaml does not set {key} in one line");
    }
    let patch = |line: &str| {
        if !sets_key(line) {
            return line.to_owned();
        }
        let indent = &line[..line.len() - line.trim_start().len()];
        let end = if line.ends_with('\n') { "\n" } else { "" };
        format!("{indent}{key}: \"{value}\"{end}")
    };
    Ok(compose.split_inclusive('\n').map(patch).collect())
}

/// How long a question to the engine may take (a version, the containers, a health check):
/// a wedged dockerd must not hang `mikan doctor`, the menu's status or a wait for the panel.
pub const ASK_LIMIT: Duration = Duration::from_secs(20);

/// The last lines the containers wrote, as compose prints them (each line starts with its
/// service); None when Docker does not answer in time. Not cleaned of anything: whoever
/// sends it on does that.
pub fn recent_logs(tail: usize) -> Option<String> {
    let out = ask(compose(&["logs", "--no-color", "--tail", &tail.to_string()]), Duration::from_secs(30))?;
    out.status.success().then(|| String::from_utf8_lossy(&out.stdout).into_owned())
}

/// The Docker engine's version, None without Docker.
pub fn version() -> Option<String> {
    let mut cmd = Command::new("docker");
    cmd.args(["version", "--format", "{{.Server.Version}}"]);
    ask(cmd, ASK_LIMIT)
        .filter(|o| o.status.success())
        .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_owned())
        .filter(|v| !v.is_empty())
}

pub fn compose_ok() -> bool {
    output("docker", &["compose", "version"]).is_some()
}

/// `docker args`, to be run.
fn docker(args: &[&str]) -> Command {
    let mut cmd = Command::new("docker");
    cmd.args(args);
    cmd
}

/// `docker args` for up to limit; fails naming the command and what it said last on stderr.
pub fn run(args: &[&str], limit: Duration) -> Result<Output> {
    check(output_within(docker(args), limit)?).with_context(|| format!("docker {}", args.join(" ")))
}

/// What a distribution ships as Docker (Ubuntu's and Debian's docker.io, often without
/// compose v2) and what Docker CE replaces.
const DISTRO_PACKAGES: [&str; 7] =
    ["docker.io", "docker-compose", "docker-compose-v2", "docker-doc", "podman-docker", "containerd", "runc"];

/// Replaces a Docker that cannot run mikan (no compose v2) with Docker CE from Docker's apt
/// repository. The packages are removed, not purged: images, volumes and containers stay in
/// /var/lib/docker and come back with the new engine. Nothing is removed on a system the
/// repository is not set up for.
pub fn replace(mut line: impl FnMut(&str)) -> Result<()> {
    let repo = repo_here()?;
    let snap = which("docker").is_some_and(|p| p.starts_with("/snap"));
    if snap {
        // snap keeps a snapshot of its data on removal.
        let mut cmd = Command::new("snap");
        cmd.args(["remove", "docker"]);
        stream(cmd, &mut line).context("remove the snap docker")?;
    }
    let installed: Vec<&str> = DISTRO_PACKAGES.into_iter().filter(|p| package_installed(p)).collect();
    if !installed.is_empty() {
        let mut cmd = Command::new("apt-get");
        cmd.args(["remove", "-y"]).args(&installed).env("DEBIAN_FRONTEND", "noninteractive");
        stream(cmd, &mut line).context("remove the old Docker")?;
    }
    install_from(&repo, line)
}

fn package_installed(name: &str) -> bool {
    output("dpkg-query", &["-W", "-f=${Status}", name]).is_some_and(|s| s.contains("install ok installed"))
}

/// Where cmd is on PATH, as `command -v` finds it: the first directory with an executable
/// file of that name.
fn which(cmd: &str) -> Option<std::path::PathBuf> {
    use std::os::unix::fs::PermissionsExt;
    std::env::split_paths(&std::env::var_os("PATH")?)
        .map(|dir| dir.join(cmd))
        .find(|p| fs::metadata(p).is_ok_and(|m| m.is_file() && m.permissions().mode() & 0o111 != 0))
}

/// Installs Docker CE with compose v2 from Docker's apt repository (Ubuntu and Debian).
pub fn install(line: impl FnMut(&str)) -> Result<()> {
    install_from(&repo_here()?, line)
}

/// Docker's repository for this server; on another system the admin installs Docker.
fn repo_here() -> Result<Repo> {
    Repo::here().with_context(|| format!("this installer sets Docker up on Ubuntu and Debian only: {}", crate::dockerrepo::BY_HAND))
}

fn install_from(repo: &Repo, mut line: impl FnMut(&str)) -> Result<()> {
    crate::dockerrepo::install(repo, &mut line)?;
    // The package starts the engine on a system with systemd; this makes sure it comes up
    // with the server too.
    if let Err(e) = crate::system::run_quiet("systemctl", &["enable", "--now", "docker"]) {
        line(&format!("{e:#}"));
    }
    if !compose_ok() {
        bail!("Docker is installed without compose v2");
    }
    Ok(())
}

/// Counts layers in `docker pull` output: its share of done layers is the progress.
#[derive(Default)]
pub struct PullProgress {
    layers: BTreeMap<String, bool>,
}

impl PullProgress {
    /// Takes one line of `docker pull`; returns the progress when it moved.
    pub fn feed(&mut self, line: &str) -> Option<f64> {
        let (id, state) = line.split_once(": ")?;
        if id.len() != 12 || !id.bytes().all(|b| b.is_ascii_hexdigit()) {
            return None;
        }
        let done = matches!(state.trim(), "Pull complete" | "Already exists");
        let entry = self.layers.entry(id.to_owned()).or_insert(false);
        *entry |= done;
        let finished = self.layers.values().filter(|d| **d).count();
        Some(finished as f64 / self.layers.len() as f64)
    }
}

/// A pull that prints nothing for this long has lost its connection (without a terminal
/// docker prints a line per layer, not a progress bar): without a limit it would hold the
/// update unit, and every update after it, for good.
const PULL_IDLE: Duration = Duration::from_secs(20 * 60);

pub fn pull(reference: &str, mut progress: impl FnMut(f64)) -> Result<()> {
    let mut p = PullProgress::default();
    let mut cmd = Command::new("docker");
    cmd.args(["pull", reference]);
    stream_with(cmd, None, Some(PULL_IDLE), |l| {
        if let Some(x) = p.feed(l) {
            progress(x);
        }
    })
}

/// Whether the engine has the image already (a pulled one, or one loaded from an archive);
/// an engine that does not answer in time has not.
pub fn image_present(reference: &str) -> bool {
    ask(docker(&["image", "inspect", reference]), ASK_LIMIT).is_some_and(|o| o.status.success())
}

/// The longest `docker load` of an image archive: tens of megabytes from the disk.
const LOAD_LIMIT: Duration = Duration::from_secs(30 * 60);

/// Loads an image archive (docker save | gzip) and returns the image's name.
pub fn load(archive: &str) -> Result<String> {
    let mut cmd = Command::new("docker");
    cmd.args(["load", "-i", archive]);
    let out = succeeded("docker load", output_within(cmd, LOAD_LIMIT)?)?;
    String::from_utf8_lossy(&out.stdout)
        .lines()
        .filter_map(|l| l.strip_prefix("Loaded image: "))
        .next_back()
        .map(str::to_owned)
        .context("the archive has no image")
}

/// `docker compose` for /opt/mikan.
pub fn compose(args: &[&str]) -> Command {
    let mut cmd = Command::new("docker");
    cmd.args(["compose", "--project-directory", DIR]).args(args).current_dir(DIR);
    cmd
}

/// The longest compose command: a stop waits out the containers' grace periods, an up may
/// pull an image that is not there yet.
pub const COMPOSE_LIMIT: Duration = Duration::from_secs(30 * 60);

/// Runs a compose command and fails with its output.
pub fn compose_run(args: &[&str]) -> Result<Output> {
    succeeded(&format!("docker compose {}", args.first().unwrap_or(&"")), output_within(compose(args), COMPOSE_LIMIT)?)
}

/// `compose up -d`: the containers of compose.yaml start, and the ones it changed are made
/// again. Compose keeps a container whose service the file no longer has: on a panel alone
/// that is a node a compose file of before ran (a restore of a panel-only archive), and it
/// goes.
///
/// The panel goes before the egress proxy, which holds their volumes meanwhile: Docker empties one
/// on tmpfs once no container has it, and in it is what went out while the panel was stopped, the
/// time of an update.
pub fn up(kind: Kind) -> Result<Output> {
    if service_names(&compose_file()?).contains(&EGRESS_SERVICE) {
        compose_run(&["up", "-d", "panel"])?;
    }
    if kind.runs_node() { compose_run(&["up", "-d"]) } else { compose_run(&["up", "-d", "--remove-orphans"]) }
}

/// `compose restart`, with the egress proxy after the others for the same reason as in up.
pub fn restart() -> Result<()> {
    for services in restart_order(&compose_file()?) {
        compose_run(&[&["restart"][..], &services].concat())?;
    }
    Ok(())
}

/// The services of a compose file to restart together, one group after another; none named is all.
fn restart_order(compose: &str) -> Vec<Vec<&str>> {
    let (proxy, others): (Vec<&str>, Vec<&str>) = service_names(compose).into_iter().partition(|name| *name == EGRESS_SERVICE);
    if proxy.is_empty() { vec![Vec::new()] } else { vec![others, proxy] }
}

fn compose_file() -> Result<String> {
    fs::read_to_string(Path::new(DIR).join("compose.yaml")).context("read compose.yaml")
}

/// The services of a compose file this installer wrote.
fn service_names(compose: &str) -> Vec<&str> {
    let services =
        compose.lines().skip_while(|line| *line != "services:").skip(1).take_while(|line| line.is_empty() || line.starts_with(' '));
    services.filter_map(|line| line.strip_prefix("  ")?.strip_suffix(':')).filter(|name| !name.starts_with([' ', '#'])).collect()
}

/// Takes the containers of a service of mikan's project away, whether compose.yaml still has it or
/// not. Each has its own grace period to end by itself; limit is for all of it.
pub fn remove_service(name: &str, limit: Duration) -> Result<()> {
    let label = |key: &str, value: &str| format!("label=com.docker.compose.{key}={value}");
    let filters = [label("project", PROJECT), label("service", name)];
    let out = run(&["ps", "--all", "--quiet", "--filter", &filters[0], "--filter", &filters[1]], ASK_LIMIT)?;
    let text = String::from_utf8_lossy(&out.stdout);
    let ids: Vec<&str> = text.split_whitespace().collect();
    if ids.is_empty() {
        return Ok(());
    }
    run(&[&["stop"][..], &ids].concat(), limit)?;
    run(&[&["rm", "--force"][..], &ids].concat(), limit).map(drop)
}

/// The longest `mikan admin …`: most answer at once; the longest are a scan of the REALITY
/// sites and the copy of a large SQLite database for a backup.
const ADMIN_LIMIT: Duration = Duration::from_secs(30 * 60);

/// `mikan admin …` in the running panel. stdin is fed to the command when given.
pub fn admin(args: &[&str], stdin: Option<&str>) -> Result<Output> {
    let mut full = vec!["exec", "-T", "panel", "mikan", "admin"];
    full.extend_from_slice(args);
    with_stdin(compose(&full), stdin, ADMIN_LIMIT)
}

/// `mikan admin …` in a one-off panel container, before the panel runs (bootstrap).
pub fn admin_once(args: &[&str], stdin: Option<&str>) -> Result<Output> {
    let mut full = vec!["run", "--rm", "--no-deps", "-T", "panel", "admin"];
    full.extend_from_slice(args);
    with_stdin(compose(&full), stdin, ADMIN_LIMIT)
}

/// The longest a database command may take: importing a large SQLite or dumping a large
/// database takes minutes, and one that hangs must not hold the update unit for good.
const DATABASE_LIMIT: Duration = Duration::from_secs(60 * 60);

/// What the names of the containers of database commands begin with.
const DATABASE_CONTAINER: &str = "mikan-database-";

/// Database administration while the panel is stopped: no bot, API or statistics writer.
pub fn database(args: &[&str]) -> Result<Output> {
    database_within(args, DATABASE_LIMIT)
}

/// A database command that outlives limit is stopped with its container (killing `compose
/// run` alone leaves the container running); PostgreSQL rolls its transaction back.
fn database_within(args: &[&str], limit: Duration) -> Result<Output> {
    let name = format!("{DATABASE_CONTAINER}{}-{}", std::process::id(), crate::clock::Utc::now().stamp());
    let mut full = vec!["run", "--rm", "--no-deps", "-T", "--name", name.as_str(), "panel", "database"];
    full.extend_from_slice(args);
    let what = format!("docker compose run panel database {}", args.join(" "));
    let child = compose(&full).stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| what.clone())?;
    match wait_within(child, limit)? {
        Some(out) => succeeded(&what, out),
        None => {
            // Whatever it answers: the error below says what happened.
            let _ = ask(docker(&["rm", "-f", &name]), ASK_LIMIT);
            bail!("{what} did not finish in {} minutes and was stopped", limit.as_secs() / 60)
        }
    }
}

/// Ends the database commands that are at work still though nobody waits for them: Ctrl+C and kill -9 end the
/// client, and its container goes on. PostgreSQL rolls back what it has not committed. The caller holds the
/// shared lock, so none of them is another command's.
pub fn end_database() -> Result<()> {
    let left = database_containers()?;
    if left.is_empty() {
        return Ok(());
    }
    let args: Vec<&str> = ["rm", "-f"].into_iter().chain(left.iter().map(String::as_str)).collect();
    match run(&args, ASK_LIMIT) {
        // It may have ended by itself meanwhile.
        Err(e) if !database_containers()?.is_empty() => Err(e),
        _ => Ok(()),
    }
}

fn database_containers() -> Result<Vec<String>> {
    let filter = format!("name={DATABASE_CONTAINER}");
    let out = run(&["ps", "--all", "--filter", &filter, "--format", "{{.Names}}"], ASK_LIMIT)?;
    Ok(named_for_the_database(&String::from_utf8_lossy(&out.stdout)))
}

/// Docker's filter takes a name that has the word anywhere.
fn named_for_the_database(names: &str) -> Vec<String> {
    names.lines().map(str::trim).filter(|name| name.starts_with(DATABASE_CONTAINER)).map(str::to_owned).collect()
}

pub fn postgres_ready() -> Result<()> {
    compose_run(&["up", "-d", "--wait", "--wait-timeout", "120", "postgres"])?;
    Ok(())
}

/// Pulls the database's image unless the engine has it: before an update stops anything,
/// with the progress and the silence limit of every pull, not inside `compose up`.
pub fn pull_postgres(progress: impl FnMut(f64)) -> Result<()> {
    if image_present(POSTGRES_IMAGE) {
        return Ok(());
    }
    pull(POSTGRES_IMAGE, progress)
}

/// Where a volume of the engine keeps its files; None when there is no such volume. An error
/// when the engine does not answer in time: a volume it did not tell of may be there.
pub fn volume_mountpoint(name: &str) -> Result<Option<std::path::PathBuf>> {
    let out = output_within(docker(&["volume", "inspect", "--format", "{{.Mountpoint}}", name]), ASK_LIMIT)?;
    let path = String::from_utf8_lossy(&out.stdout).trim().to_owned();
    Ok((out.status.success() && !path.is_empty()).then(|| path.into()))
}

/// The panel answers on its port (the container's own health check).
pub fn panel_healthy() -> bool {
    panel_healthy_within(ASK_LIMIT)
}

/// panel_healthy, given up after limit.
pub fn panel_healthy_within(limit: Duration) -> bool {
    ask(compose(&["exec", "-T", "panel", "mikan", "health"]), limit).is_some_and(|o| o.status.success())
}

#[derive(Deserialize, Debug, Clone, Default)]
pub struct Service {
    #[serde(rename = "ID", default)]
    pub id: String,
    #[serde(rename = "Service", default)]
    pub name: String,
    #[serde(rename = "State", default)]
    pub state: String,
    #[serde(rename = "Status", default)]
    pub status: String,
}

/// The containers of the compose project.
pub fn services() -> Result<Vec<Service>> {
    let out = ask(compose(&["ps", "--all", "--format", "json"]), ASK_LIMIT).context("docker compose ps did not answer")?;
    let out = check(out)?;
    parse_services(&String::from_utf8_lossy(&out.stdout))
}

/// Compose prints a JSON array (older versions) or one object per line.
fn parse_services(text: &str) -> Result<Vec<Service>> {
    let text = text.trim();
    if text.starts_with('[') {
        return Ok(serde_json::from_str(text)?);
    }
    text.lines().filter(|l| !l.trim().is_empty()).map(|l| Ok(serde_json::from_str(l)?)).collect()
}

#[derive(Deserialize, Debug, Clone, Default)]
pub struct Stats {
    #[serde(rename = "Name", default)]
    pub name: String,
    #[serde(rename = "CPUPerc", default)]
    pub cpu: String,
    #[serde(rename = "MemUsage", default)]
    pub mem: String,
}

/// CPU and memory of the running ones of services (what services() listed: no second
/// `compose ps`).
pub fn stats(services: &[Service]) -> Vec<Stats> {
    let ids: Vec<&str> = services.iter().filter(|s| s.state == "running" && !s.id.is_empty()).map(|s| s.id.as_str()).collect();
    if ids.is_empty() {
        return Vec::new();
    }
    let mut cmd = Command::new("docker");
    cmd.args(["stats", "--no-stream", "--format", "{{json .}}"]).args(ids);
    ask(cmd, ASK_LIMIT)
        .filter(|o| o.status.success())
        .map(|o| String::from_utf8_lossy(&o.stdout).lines().filter_map(|l| serde_json::from_str(l).ok()).collect())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;

    #[test]
    fn postgres_is_private_persistent_and_password_authenticated() {
        let pg = PANEL_COMPOSE.split("\n  postgres:").nth(1).unwrap().split("\nvolumes:").next().unwrap();
        assert!(pg.contains("network_mode: none"));
        assert!(!pg.contains("ports:") && !pg.contains("network_mode: host"));
        assert!(pg.contains("pg-data:/var/lib/postgresql"));
        assert!(pg.contains("--auth-local=scram-sha-256"));
        assert!(pg.contains("listen_addresses="));
        assert!(!NODE_COMPOSE.contains("postgres"), "standalone nodes must not create a database");
        // one pinned image for compose and the pull before an update
        assert!(pg.contains(&format!("image: {POSTGRES_IMAGE}\n")), "{pg}");
        assert!(
            POSTGRES_IMAGE.starts_with("postgres:18-alpine@sha256:") && POSTGRES_IMAGE.len() == "postgres:18-alpine@sha256:".len() + 64
        );
        assert!(pg.contains("cap_drop: [ALL]") && pg.contains("no-new-privileges:true"));
        assert!(pg.contains("stop_grace_period: 120s"), "a SIGKILL mid-checkpoint means crash recovery");
        let panel = PANEL_COMPOSE.split("\n  panel:").nth(1).unwrap().split("\n  postgres:").next().unwrap();
        assert!(panel.contains("pg-run:/run/postgresql:ro") && panel.contains("stop_grace_period: 45s"));
    }

    #[test]
    fn pull_progress() {
        let mut p = PullProgress::default();
        assert_eq!(p.feed("0.3.9: Pulling from miroshka000/mikan"), None);
        assert_eq!(p.feed("4f4fb700ef54: Pulling fs layer"), Some(0.0));
        assert_eq!(p.feed("a1b2c3d4e5f6: Already exists"), Some(0.5));
        assert_eq!(p.feed("4f4fb700ef54: Download complete"), Some(0.5));
        assert_eq!(p.feed("4f4fb700ef54: Pull complete"), Some(1.0));
        assert_eq!(p.feed("Digest: sha256:abc"), None);
    }

    // The node parses traffic from the internet: it must not see the panel's database and
    // keys, nor the panel the node's. The directories the programs use are the ones mounted.
    #[test]
    fn each_container_sees_only_its_own_data() {
        for (name, text) in [("panel", PANEL_COMPOSE), ("node", NODE_COMPOSE)] {
            assert!(!text.contains("./data:/data"), "{name}: all of ./data is mounted");
            assert!(text.contains("pids_limit"), "{name}: no limits");
        }
        let node = PANEL_COMPOSE.split("\n  node:").nth(1).unwrap().split("\n  panel:").next().unwrap();
        let panel = PANEL_COMPOSE.split("\n  panel:").nth(1).unwrap().split("\nvolumes:").next().unwrap();
        assert!(node.contains("./data/node:/data/node") && node.contains("MIKAN_DATA_DIR: /data/node"));
        assert!(!node.contains("data/panel"), "the node reaches the panel's data");
        assert!(panel.contains("./data/panel:/data/panel") && panel.contains("MIKAN_DATA_DIR: /data/panel"));
        assert!(!panel.contains("data/node"), "the panel reaches the node's data");
        // The panel's memory is bounded; a node's grows with its connections, and one killed
        // for it would drop every client, so it has none.
        assert!(panel.contains("mem_limit") && !node.contains("mem_limit") && !NODE_COMPOSE.contains("mem_limit"));
        assert!(NODE_COMPOSE.contains("./data/node:/data/node") && !NODE_COMPOSE.contains("data/panel"));
        // The node answers the CA for its own certificate, past a web server when told to.
        assert!(NODE_COMPOSE.contains("MIKAN_ACME_LISTEN: \"${MIKAN_ACME_LISTEN:-:80}\""));
        assert!(NODE_COMPOSE.contains("MIKAN_NODE_JOIN_FILE: /run/secrets/node_join") && !NODE_COMPOSE.contains("MIKAN_NODE_JOIN:"));
    }

    fn panel_config(d: &Path) -> Config {
        let mut c = Config::from_env_text(
            d,
            "MIKAN_IMAGE=ghcr.io/x@sha256:ab
PANEL_PORT=2053
MIKAN_POSTGRES_PASSWORD=pw123456
MIKAN_DATABASE_URL=postgresql://mikan:pw123456@localhost/mikan?host=/run/postgresql
",
        )
        .unwrap();
        c.set("MIKAN_VERSION", "0.5.1.1").unwrap();
        c
    }

    // A server installed by 0.4.3 has the old compose.yaml: it is replaced once, the old
    // text is kept for the caller's rollback and for the admin. The new one is made of the
    // settings, which go to config.json and secrets/ first.
    #[test]
    fn an_old_compose_is_replaced_once() {
        use std::os::unix::fs::PermissionsExt;
        let d = tmpdir("compose");
        let old = "name: mikan
services:
  panel:
    volumes: [\"./data:/data\"]
";
        fs::write(d.join("compose.yaml"), old).unwrap();
        let config = panel_config(&d);
        assert_eq!(ensure_compose(&d, &config).unwrap().as_deref(), Some(old));
        let text = fs::read_to_string(d.join("compose.yaml")).unwrap();
        assert_eq!(text, compose_text(&config).unwrap());
        assert!(d.join(crate::config::SECRETS).join("database_url").exists(), "the secrets come first");
        assert_eq!(fs::read_to_string(d.join("compose.yaml.old")).unwrap(), old);
        assert_eq!(fs::metadata(d.join("compose.yaml")).unwrap().permissions().mode() & 0o777, 0o600);
        assert_eq!(ensure_compose(&d, &config).unwrap(), None, "nothing to do the second time");
        // the rollback puts the old text back
        put_compose(&d, old).unwrap();
        assert_eq!(fs::read_to_string(d.join("compose.yaml")).unwrap(), old);
        // a node's compose is not a panel's
        let mut node = Config::new(&d);
        for (k, v) in [("MIKAN_MODE", "node"), ("MIKAN_IMAGE", "ghcr.io/x@sha256:ab"), ("MIKAN_NODE_JOIN", "mk1.join")] {
            node.set(k, v).unwrap();
        }
        assert!(ensure_compose(&d, &node).unwrap().is_some());
        assert_eq!(fs::read_to_string(d.join("compose.yaml")).unwrap(), compose_text(&node).unwrap());
        fs::remove_dir_all(&d).unwrap();
    }

    // The switch of support access is turned in a file of another release: the rest of it stays to the byte,
    // and a file it is not in, or is in twice, is left alone.
    #[test]
    fn one_line_of_a_compose_file_is_changed() {
        let compose = "services:\n  panel:\n    environment:\n      MIKAN_SUPPORT_ACCESS: \"on\"\n      # MIKAN_SUPPORT_ACCESS: old\n      MIKAN_SUPPORT_ACCESS_URL: x\n    x: 1";
        let off = compose.replace("ACCESS: \"on\"", "ACCESS: \"off\"");
        assert_eq!(with_setting(compose, "MIKAN_SUPPORT_ACCESS", "off").unwrap(), off);
        assert_eq!(with_setting(&off, "MIKAN_SUPPORT_ACCESS", "off").unwrap(), off);
        let from_env = compose.replace("\"on\"", "\"${MIKAN_SUPPORT_ACCESS:-on}\"");
        assert_eq!(with_setting(&from_env, "MIKAN_SUPPORT_ACCESS", "off").unwrap(), off, "a compose.yaml of .env");
        assert_eq!(with_setting("a: 1\nk: 2", "k", "3").unwrap(), "a: 1\nk: \"3\"");

        let d = tmpdir("patch");
        for bad in ["services: {}\n".to_owned(), format!("{compose}\n      MIKAN_SUPPORT_ACCESS: \"on\"\n")] {
            fs::write(d.join("compose.yaml"), &bad).unwrap();
            assert!(patch_setting(&d, "MIKAN_SUPPORT_ACCESS", "off").unwrap_err().to_string().contains("in one line"));
            assert_eq!(fs::read_to_string(d.join("compose.yaml")).unwrap(), bad);
        }
        assert!(with_setting(compose, "MIKAN_SUPPORT_ACCESS", "off\"\n    privileged: true").is_err());
        fs::remove_dir_all(&d).unwrap();
    }

    // The file compose reads holds the settings and no secret: the containers get the
    // secrets' paths, and a setting that is missing stops it being written.
    #[test]
    fn compose_holds_settings_and_no_secret() {
        let d = tmpdir("fill");
        let config = panel_config(&d);
        let text = compose_text(&config).unwrap();
        assert!(!text.contains("${"), "{text}");
        assert!(text.contains("image: ghcr.io/x@sha256:ab") && text.contains("MIKAN_PANEL_LISTEN: 0.0.0.0:2053"));
        assert!(text.contains("MIKAN_ACME_LISTEN: \":80\"") && text.contains("MIKAN_SUPPORT_ACCESS: \"on\""), "defaults: {text}");
        assert!(!text.contains("pw123456"), "a secret in compose.yaml");
        assert!(
            text.contains("MIKAN_DATABASE_URL_FILE: /run/secrets/database_url")
                && text.contains("POSTGRES_PASSWORD_FILE: /run/secrets/postgres_password")
        );
        assert!(text.contains("database_url: {file: ./secrets/database_url}"));
        let mut bare = Config::new(&d);
        bare.set("MIKAN_IMAGE", "x").unwrap();
        assert!(compose_text(&bare).unwrap_err().to_string().contains("PANEL_PORT"));
        // what goes in is plain whatever it came from, a default of the template too
        let e = fill("a: ${A:-x\n  b: y}\n", &bare).unwrap_err();
        assert!(e.to_string().contains("A: the value cannot go into compose.yaml"), "{e}");
        fs::remove_dir_all(&d).unwrap();
    }

    // The panel's tests run in CI and before a release on the PostgreSQL the installer runs,
    // pinned to the same digest: a new one here is a new one there.
    #[test]
    fn the_tests_run_on_the_installers_postgres() {
        let want = format!("image: mirror.gcr.io/library/{POSTGRES_IMAGE}");
        for (name, text) in [
            ("ci.yml", include_str!("../../.github/workflows/ci.yml")),
            ("release.yml", include_str!("../../.github/workflows/release.yml")),
        ] {
            let images: Vec<&str> =
                text.lines().map(str::trim).filter(|l| l.starts_with("image: mirror.gcr.io/library/postgres")).collect();
            assert_eq!(images, [want.as_str()], "{name}");
        }
    }

    fn with_addons(config: &mut Config) {
        for (key, value) in [
            (crate::config::ADDONS_V3, "on"),
            (crate::config::ADDONS_SUBNET, "10.9.8.0/24"),
            (crate::config::ADDONS_PORT, "41990"),
            (crate::config::EGRESS_PORT, "41991"),
            (ADDON_MASTER_KEY, "5ec2e7".repeat(11)[..64].as_ref()),
        ] {
            config.set(key, value).unwrap();
        }
    }

    // Without the switch compose.yaml is to the byte what it was, whatever else the settings say of
    // addons v3: the containers of a server that has none are not made anew.
    #[test]
    fn without_the_switch_of_addons_v3_the_compose_file_is_as_before() {
        let mut config = panel_config(Path::new("unused"));
        let before = fill(PANEL_COMPOSE, &config).unwrap();
        for value in ["", "off"] {
            with_addons(&mut config);
            config.set(crate::config::ADDONS_V3, value).unwrap();
            assert_eq!(compose_text(&config).unwrap(), before, "{value:?}");
        }
        assert!(!before.contains("egress") && !before.contains("ADDON"), "{before}");
        assert!(before.starts_with(&format!("name: {PROJECT}\n")) && NODE_COMPOSE.starts_with(&format!("name: {PROJECT}\n")));
    }

    // The volumes the proxy shares with the panel are emptied once neither runs.
    #[test]
    fn the_proxy_restarts_after_the_panel() {
        let mut config = panel_config(Path::new("unused"));
        assert_eq!(restart_order(&compose_text(&config).unwrap()), [Vec::<&str>::new()], "all at once without the proxy");
        with_addons(&mut config);
        assert_eq!(restart_order(&compose_text(&config).unwrap()), [vec!["node", "panel", "postgres"], vec!["egress"]]);
    }

    // The proxy has nothing of the server but its two directories, and the panel's key goes to the
    // panel alone. All else is the file of a panel without addons v3, with its node and without.
    #[test]
    fn the_egress_proxy_comes_with_addons_v3_and_has_nothing_of_the_panels() {
        for kind in ["on", "off"] {
            let mut config = panel_config(Path::new("unused"));
            config.set(crate::config::LOCAL_NODE, kind).unwrap();
            let before = compose_text(&config).unwrap();
            with_addons(&mut config);
            let text = compose_text(&config).unwrap();
            assert!(!text.contains("${") && !text.contains("5ec2e7"), "the key is in compose.yaml: {text}");

            let egress = text.split("\n  egress:\n").nth(1).unwrap().split("\nvolumes:").next().unwrap();
            for has in [
                "image: ghcr.io/x@sha256:ab\n",
                "entrypoint: [\"/usr/local/bin/mikan-egress\"]\n",
                "network_mode: host\n",
                "user: \"65533:65533\"\n",
                "cap_drop: [ALL]\n",
                "no-new-privileges:true",
                "read_only: true\n",
                "MIKAN_EGRESS_LISTEN: \"10.9.8.1:41991\"\n",
                "MIKAN_ADDONS_SUBNET: \"10.9.8.0/24\"\n",
                "volumes: [\"egress-policy:/run/mikan-egress/policy:ro\", \"egress-spool:/run/mikan-egress/spool\"]\n",
                "cpus: 0.5\n",
                "GOMEMLIMIT: 80MiB\n",
                "mem_limit: 256m\n",
                "pids_limit: 128\n",
                "test: [\"CMD\", \"/usr/local/bin/mikan-egress\", \"health\"]\n",
                "options: {max-size: \"10m\", max-file: \"3\"}\n",
            ] {
                assert!(egress.contains(has), "{has:?} is not in {egress}");
            }
            for not in ["secret", "cap_add", "/run/mikan\"", "pg-run", "./data", "docker.sock", "MIKAN_DEV", "<<:", "privileged:"] {
                assert!(!egress.contains(not), "{not:?} is in {egress}");
            }
            assert_eq!(text.matches("egress: ").count() + text.matches("egress, ").count(), 0, "nobody waits for the proxy");

            let panel = text.split("\n  panel:\n").nth(1).unwrap().split("\n  postgres:").next().unwrap();
            for has in [
                "MIKAN_ADDONS_LISTEN: \"10.9.8.1:41990\"\n",
                "MIKAN_ADDONS_SUBNET: \"10.9.8.0/24\"\n",
                "MIKAN_ADDON_MASTER_KEY_FILE: /run/secrets/addon_master_key\n",
                "secrets: [database_url, addon_master_key]\n",
                "\"egress-policy:/run/mikan-egress/policy\", \"egress-spool:/run/mikan-egress/spool\"]\n",
            ] {
                assert!(panel.contains(has), "{has:?} is not in {panel}");
            }
            assert_eq!(text.matches("addon_master_key").count(), 4, "the panel's path and grant, and the file it is of");
            assert!(text.contains("\n  addon_master_key: {file: ./secrets/addon_master_key}\n"));
            assert!(
                text.contains("o: \"size=4m,uid=65532,gid=65533,mode=0750\"")
                    && text.contains("o: \"size=64m,uid=65533,gid=65532,mode=0770\"")
            );

            // What was there is there still, but for the two lines of the panel that say more.
            let gone: Vec<&str> = before.lines().filter(|line| !text.lines().any(|other| other == *line)).collect();
            assert!(
                gone.len() == 2 && gone[0].contains("secrets: [database_url]") && gone[1].contains("pg-run:/run/postgresql:ro"),
                "{gone:?}"
            );
        }
    }

    // A file with half of it would leave the panel or compose without what they are told of.
    #[test]
    fn addons_v3_without_their_settings_make_no_compose_file() {
        for key in [ADDON_MASTER_KEY, crate::config::ADDONS_PORT, crate::config::EGRESS_PORT] {
            let mut config = panel_config(Path::new("unused"));
            with_addons(&mut config);
            config.remove(key);
            let e = format!("{:#}", compose_text(&config).unwrap_err());
            assert!(e.contains(key) && e.contains("mikan addon v3 on"), "{e}");
        }
    }

    // A restore takes the settings it knows from an archive and no other: every one the
    // compose files read is one of them.
    #[test]
    fn the_compose_files_read_known_settings() {
        let alone = panel_alone_compose().unwrap();
        for template in [PANEL_COMPOSE, alone.as_str(), NODE_COMPOSE] {
            let keys: Vec<&str> = template.split("${").skip(1).map(|part| part.split(['}', ':']).next().unwrap()).collect();
            assert!(keys.contains(&"MIKAN_IMAGE"), "{keys:?}");
            for key in keys {
                assert!(crate::config::KEYS.contains(&key), "{key} is not in config::KEYS");
            }
        }
    }

    // The panel alone runs no node: no service, no wait for it, no socket or volume they share,
    // and the panel is told so. Everything else is the panel's file of a panel with its node.
    #[test]
    fn a_panel_alone_has_no_node() {
        let alone = panel_alone_compose().unwrap();
        for gone in ["\n  node:\n", "mikan-node", "node: {condition", "MIKAN_NODE_SOCKET", "/run/mikan", "data/node", "\n  run: {}"] {
            assert!(!alone.contains(gone), "{gone:?} in {alone}");
        }
        let panel = |text: &str| text.split("\n  panel:\n").nth(1).unwrap().split("\n  postgres:").next().unwrap().to_owned();
        assert_eq!(
            panel(&alone),
            panel(PANEL_COMPOSE)
                .replace("      node: {condition: service_started}\n", "")
                .replace("      MIKAN_NODE_SOCKET: /run/mikan/node.sock\n", "      MIKAN_LOCAL_NODE: \"off\"\n")
                .replace("\"run:/run/mikan\", ", "")
        );
        assert!(panel(&alone).contains("    depends_on:\n      postgres: {condition: service_healthy}\n"), "{alone}");
        assert!(panel(&alone).contains("volumes: [\"./data/panel:/data/panel\", \"pg-run:/run/postgresql:ro\"]"), "{alone}");
        let from_postgres = |text: &str| text.split("\n  postgres:").nth(1).unwrap().to_owned();
        assert_eq!(from_postgres(&alone), from_postgres(PANEL_COMPOSE).replace("  run: {}\n", ""), "the database is the same");
        assert!(alone.ends_with("volumes:\n  pg-run: {}\n  pg-data: {}\n\nsecrets:\n  database_url: {file: ./secrets/database_url}\n  postgres_password: {file: ./secrets/postgres_password}\n"));
        assert!(alone.starts_with(&PANEL_COMPOSE[..PANEL_COMPOSE.find(NODE_SERVICE).unwrap()]), "the same head");
    }

    // The settings choose the file: "off" the panel alone, anything else the panel with its node
    // as it always was; going from one to the other rewrites compose.yaml.
    #[test]
    fn the_settings_choose_the_panels_compose_file() {
        let d = tmpdir("alone");
        let mut config = panel_config(&d);
        let with_node = compose_text(&config).unwrap();
        assert_eq!(with_node, fill(PANEL_COMPOSE, &config).unwrap());
        config.set(crate::config::LOCAL_NODE, "on").unwrap();
        assert_eq!(compose_text(&config).unwrap(), with_node, "only off takes the node away");
        config.set(crate::config::LOCAL_NODE, "off").unwrap();
        let alone = compose_text(&config).unwrap();
        assert!(!alone.contains("${") && alone.contains("MIKAN_LOCAL_NODE: \"off\"") && !alone.contains("node.sock"), "{alone}");
        assert!(alone.contains("MIKAN_PANEL_LISTEN: 0.0.0.0:2053") && alone.contains("image: ghcr.io/x@sha256:ab"), "{alone}");
        assert!(ensure_compose(&d, &config).unwrap().is_some());
        assert_eq!(fs::read_to_string(d.join("compose.yaml")).unwrap(), alone);
        assert!(fs::read_to_string(d.join(crate::config::FILE)).unwrap().contains("\"MIKAN_LOCAL_NODE\": \"off\""));
        config.remove(crate::config::LOCAL_NODE);
        assert_eq!(ensure_compose(&d, &config).unwrap().as_deref(), Some(alone.as_str()), "the node comes back");
        assert_eq!(fs::read_to_string(d.join("compose.yaml")).unwrap(), with_node);
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn a_command_is_found_on_the_path() {
        let sh = which("sh").expect("sh is on PATH");
        assert!(sh.is_absolute() && sh.ends_with("sh"), "{}", sh.display());
        assert_eq!(which("mikan-no-such-command"), None);
    }

    // Only a command of mikan's own is ended, whatever else has the word in its name.
    #[test]
    fn the_containers_of_database_commands_are_told_by_their_names() {
        let names = "mikan-database-4242-20261201-100000\nmy-mikan-database-1\nmikan-postgres-1\n";
        assert_eq!(named_for_the_database(names), ["mikan-database-4242-20261201-100000"]);
        assert!(named_for_the_database("").is_empty());
    }

    #[test]
    fn compose_ps_formats() {
        let lines = "{\"Service\":\"node\",\"State\":\"running\",\"Health\":\"\",\"Status\":\"Up 2 hours\"}\n{\"Service\":\"panel\",\"State\":\"running\",\"Health\":\"healthy\",\"Status\":\"Up 2 hours (healthy)\"}\n";
        let s = parse_services(lines).unwrap();
        assert_eq!((s.len(), s[1].name.as_str(), s[1].status.as_str()), (2, "panel", "Up 2 hours (healthy)"));
        let array = "[{\"Service\":\"node\",\"State\":\"exited\",\"Status\":\"Exited (1)\"}]";
        assert_eq!(parse_services(array).unwrap()[0].state, "exited");
        assert!(parse_services("").unwrap().is_empty());
    }
}
