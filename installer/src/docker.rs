//! Docker and compose, through the docker command: what the server's admin would run by
//! hand, so nothing here needs the Docker socket's API.

use std::collections::{BTreeMap, VecDeque};
use std::fs;
use std::io::{BufRead, BufReader, ErrorKind, Read, Write};
use std::path::Path;
use std::process::{Child, Command, Output, Stdio};
use std::sync::mpsc;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};
use serde::Deserialize;

use crate::config::{Config, write_private};
use crate::dockerrepo::Repo;
use crate::system::output;
use crate::{DIR, text};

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

/// The compose project's volume that holds the database (compose prefixes the project).
pub const PG_VOLUME: &str = "mikan_pg-data";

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

/// The compose file of this installer for a panel or a node, with the server's settings
/// in it: ${KEY} and ${KEY:-default} take config's values (never a secret's).
pub fn compose_text(config: &Config) -> Result<String> {
    let node = config.get("MIKAN_MODE") == Some("node");
    fill(if node { NODE_COMPOSE } else { PANEL_COMPOSE }, config)
}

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

/// How long a question to the engine may take (a version, the containers, a health check):
/// a wedged dockerd must not hang `mikan doctor`, the menu's status or a wait for the panel.
pub const ASK_LIMIT: Duration = Duration::from_secs(20);

/// Runs a short docker command for up to limit; None when it failed to start or ran out of
/// time (then it is killed).
fn ask(cmd: Command, limit: Duration) -> Option<Output> {
    output_within(cmd, limit).ok()
}

/// Runs a command with no stdin and its output read, for up to limit; an error when it does
/// not start, or does not end in time (it is killed then). Every docker command on the way
/// of an update or of a task of the menu has a limit: a wedged dockerd would otherwise keep
/// the update's lock for hours, and the menu, which waits for its task, open.
pub fn output_within(mut cmd: Command, limit: Duration) -> Result<Output> {
    let what = command_line(&cmd);
    let child = cmd.stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {what}"))?;
    wait_within(child, limit)?.with_context(|| format!("{what} did not finish in {} s and was stopped", limit.as_secs()))
}

/// The program and its arguments, for a message: not the environment, which may carry a
/// key (setup's node_host).
fn command_line(cmd: &Command) -> String {
    std::iter::once(cmd.get_program()).chain(cmd.get_args()).map(|a| a.to_string_lossy()).collect::<Vec<_>>().join(" ")
}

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

/// Runs a command and hands each line of its output (stdout and stderr) to line.
pub fn stream(cmd: Command, line: impl FnMut(&str)) -> Result<()> {
    stream_with(cmd, None, None, line)
}

/// As stream, with text for the command's stdin and a limit on the silence: a command
/// that prints nothing for idle (a pull on a dead connection) is killed.
pub fn stream_with(mut cmd: Command, stdin: Option<Vec<u8>>, idle: Option<Duration>, mut line: impl FnMut(&str)) -> Result<()> {
    let name = format!("{cmd:?}");
    let input = if stdin.is_some() { Stdio::piped() } else { Stdio::null() };
    let mut child = cmd.stdin(input).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {name}"))?;
    if let (Some(data), Some(mut pipe)) = (stdin, child.stdin.take()) {
        // From a thread: a command that does not read it yet must not stall this one.
        thread::spawn(move || {
            let _ = pipe.write_all(&data);
        });
    }
    let (tx, rx) = mpsc::channel::<(bool, String)>();
    let readers = [
        forward(child.stdout.take().context("stdout")?, tx.clone(), |l| (false, l)),
        forward(child.stderr.take().context("stderr")?, tx, |l| (true, l)),
    ];
    let mut tail = Tail::default();
    let mut silent = false;
    loop {
        let next = match idle {
            Some(limit) => rx.recv_timeout(limit),
            None => rx.recv().map_err(|_| mpsc::RecvTimeoutError::Disconnected),
        };
        match next {
            Ok((err, l)) => {
                line(&l);
                tail.push(err, &l);
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {
                silent = true;
                let _ = child.kill();
                break;
            }
            Err(mpsc::RecvTimeoutError::Disconnected) => break,
        }
    }
    // After a kill the grandchildren may still hold the pipes: do not wait for them.
    if !silent {
        for r in readers {
            let _ = r.join();
        }
    }
    let status = child.wait()?;
    if silent {
        bail!("{name} printed nothing for {} minutes and was stopped", idle.map_or(0, |d| d.as_secs() / 60));
    }
    if !status.success() {
        // The panel shows an update's error by its first line: the command's last word goes
        // there ("Error response from daemon: ..."), the tail of its output after it.
        match tail.why() {
            Some(why) => bail!("{name} failed ({status}): {why}\n{}", tail.text()),
            None => bail!("{name} failed ({status})"),
        }
    }
    Ok(())
}

/// How many of a command's last lines its error keeps.
const TAIL_LINES: usize = 20;
/// The longest line in an error: the panel reads an update's status.json, the error in it,
/// up to 64 KiB.
const ERROR_LINE_MAX: usize = 512;

/// What a failed command's error keeps of its output: the last lines of both streams, and
/// the last line on stderr, where a command says why it failed (docker pull prints its
/// progress on stdout, and that may come last).
#[derive(Default)]
struct Tail {
    lines: VecDeque<String>,
    last_err: Option<String>,
}

impl Tail {
    fn push(&mut self, err: bool, line: &str) {
        let line = text::head(line, ERROR_LINE_MAX);
        if err && !line.trim().is_empty() {
            self.last_err = Some(line.trim().to_owned());
        }
        self.lines.push_back(line.to_owned());
        if self.lines.len() > TAIL_LINES {
            self.lines.pop_front();
        }
    }

    /// The command's last word: its last line on stderr, else its last line.
    fn why(&self) -> Option<&str> {
        self.last_err.as_deref().or_else(|| self.lines.iter().rev().map(|l| l.trim()).find(|l| !l.is_empty()))
    }

    fn text(&self) -> String {
        self.lines.iter().map(String::as_str).collect::<Vec<_>>().join("\n")
    }
}

/// Starts a command whose output lines come through the receiver; stopping the child is
/// the caller's.
pub fn follow(mut cmd: Command) -> Result<(Child, mpsc::Receiver<String>)> {
    let mut child = cmd.stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn()?;
    let (tx, rx) = mpsc::channel();
    forward(child.stdout.take().context("stdout")?, tx.clone(), |l| l);
    forward(child.stderr.take().context("stderr")?, tx, |l| l);
    Ok((child, rx))
}

/// The longest line of a command's output that is kept whole; the rest of a longer one is
/// dropped, so output with no line break (a binary dump) cannot fill the memory.
const LINE_MAX: usize = 4096;

/// Sends the lines of a pipe to tx, each made a message by wrap (see each_line).
fn forward<T: Send + 'static>(r: impl Read + Send + 'static, tx: mpsc::Sender<T>, wrap: fn(String) -> T) -> thread::JoinHandle<()> {
    thread::spawn(move || each_line(BufReader::new(r), |l| tx.send(wrap(l)).is_ok()))
}

/// Hands each line of r to each until r ends or each says stop. A line ends at \n or at \r
/// (a progress bar draws itself again after \r, with no \n for minutes); it is cut to
/// LINE_MAX bytes between characters, and bytes that are not UTF-8 do not stop it.
fn each_line(mut r: impl BufRead, mut each: impl FnMut(String) -> bool) {
    let mut line = Vec::new();
    let mut after_cr = false;
    loop {
        let chunk = match r.fill_buf() {
            Ok([]) => break,
            Ok(chunk) => chunk,
            Err(e) if e.kind() == ErrorKind::Interrupted => continue,
            Err(_) => break,
        };
        for &b in chunk {
            // \r\n is one line break, not two.
            let crlf = after_cr && b == b'\n';
            after_cr = b == b'\r';
            if b != b'\n' && b != b'\r' {
                // A character cut at LINE_MAX still has its bytes for the lossy decoding.
                if line.len() < LINE_MAX + 3 {
                    line.push(b);
                }
            } else if !crlf && !each(line_text(&mut line)) {
                return;
            }
        }
        let used = chunk.len();
        r.consume(used);
    }
    if !line.is_empty() {
        each(line_text(&mut line));
    }
}

/// The text of a line's bytes, at most LINE_MAX of them; the buffer is left empty.
fn line_text(line: &mut Vec<u8>) -> String {
    let text = text::head(String::from_utf8_lossy(line).trim_end(), LINE_MAX).to_owned();
    line.clear();
    text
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

/// out when its command succeeded; else an error that says why on its first line, where the
/// panel shows an update's error: the last line on stderr (compose prints its progress there
/// before the reason), the last lines after it. Each line is cut short.
fn succeeded(what: &str, out: Output) -> Result<Output> {
    if out.status.success() {
        return Ok(out);
    }
    let mut tail = Tail::default();
    each_line(out.stderr.as_slice(), |l| {
        tail.push(true, &l);
        true
    });
    match tail.why() {
        Some(why) => bail!("{what}: {why}\n{}", tail.text()),
        None => bail!("{what} failed ({})", out.status),
    }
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

/// Database administration while the panel is stopped: no bot, API or statistics writer.
pub fn database(args: &[&str]) -> Result<Output> {
    database_within(args, DATABASE_LIMIT)
}

/// A database command that outlives limit is stopped with its container (killing `compose
/// run` alone leaves the container running); PostgreSQL rolls its transaction back.
fn database_within(args: &[&str], limit: Duration) -> Result<Output> {
    let name = format!("mikan-database-{}-{}", std::process::id(), crate::clock::Utc::now().stamp());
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

/// Waits for a child with piped output for up to limit; None when it was killed for it.
fn wait_within(mut child: Child, limit: Duration) -> Result<Option<Output>> {
    let collect = |mut r: Box<dyn Read + Send>| {
        thread::spawn(move || {
            let mut buf = Vec::new();
            let _ = r.read_to_end(&mut buf);
            buf
        })
    };
    let stdout = collect(Box::new(child.stdout.take().context("stdout")?));
    let stderr = collect(Box::new(child.stderr.take().context("stderr")?));
    let start = Instant::now();
    loop {
        if let Some(status) = child.try_wait()? {
            let stdout = stdout.join().unwrap_or_default();
            let stderr = stderr.join().unwrap_or_default();
            return Ok(Some(Output { status, stdout, stderr }));
        }
        if start.elapsed() > limit {
            // Its children may still hold the pipes: the readers are not waited for.
            let _ = child.kill();
            let _ = child.wait();
            return Ok(None);
        }
        thread::sleep(Duration::from_millis(200));
    }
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

/// output_within with text for the command's stdin.
fn with_stdin(mut cmd: Command, stdin: Option<&str>, limit: Duration) -> Result<Output> {
    let what = command_line(&cmd);
    let mut child =
        cmd.stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().with_context(|| format!("run {what}"))?;
    let mut pipe = child.stdin.take().context("stdin")?;
    let data = stdin.unwrap_or_default().as_bytes().to_vec();
    // From a thread, so the limit holds for the write too: a command that reads nothing (a
    // wedged dockerd) blocks a write past the pipe's buffer for good. A write that fails
    // shows in what the command does with too little input.
    thread::spawn(move || {
        let _ = pipe.write_all(&data);
    });
    wait_within(child, limit)?.with_context(|| format!("{what} did not finish in {} s and was stopped", limit.as_secs()))
}

/// Fails with what the command said on stderr.
pub fn check(out: Output) -> Result<Output> {
    if out.status.success() {
        return Ok(out);
    }
    let err = String::from_utf8_lossy(&out.stderr);
    let msg = crate::system::last_line(&err).unwrap_or("failed").trim_start_matches("mikan: ");
    bail!("{msg}")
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
    fn a_command_past_its_limit_is_stopped_and_one_within_it_answers() {
        let child = |script: &str| {
            Command::new("sh").args(["-c", script]).stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().unwrap()
        };
        let started = Instant::now();
        assert!(wait_within(child("sleep 30"), Duration::from_millis(300)).unwrap().is_none());
        assert!(started.elapsed() < Duration::from_secs(10));
        let out = wait_within(child("echo out; echo err >&2; exit 3"), Duration::from_secs(10)).unwrap().unwrap();
        assert_eq!((out.status.code(), out.stdout.as_slice(), out.stderr.as_slice()), (Some(3), &b"out\n"[..], &b"err\n"[..]));
    }

    // A docker command that hangs (a wedged dockerd) is stopped at its limit with an error
    // that names it, stdin or not; one that answers in time gives its output.
    #[test]
    fn commands_with_a_limit_are_stopped_at_it() {
        let sh = |script: &str| {
            let mut cmd = Command::new("sh");
            cmd.args(["-c", script]).env("SECRET_KEY", "hidden");
            cmd
        };
        let started = Instant::now();
        let err = format!("{:#}", output_within(sh("sleep 30"), Duration::from_millis(300)).unwrap_err());
        assert!(err.contains("sh -c sleep 30 did not finish in 0 s and was stopped"), "{err}");
        assert!(!err.contains("hidden"), "no environment in the message: {err}");
        let err = format!("{:#}", with_stdin(sh("cat >/dev/null; sleep 30"), Some("x"), Duration::from_millis(300)).unwrap_err());
        assert!(err.contains("did not finish"), "{err}");
        assert!(started.elapsed() < Duration::from_secs(10));
        let out = with_stdin(sh("cat"), Some("piped"), Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"piped");
        let out = output_within(sh("read line || echo no-stdin"), Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"no-stdin\n");
        let out = with_stdin(sh("read line || echo no-stdin"), None, Duration::from_secs(10)).unwrap();
        assert_eq!(out.stdout, b"no-stdin\n", "no text is an empty stdin");
    }

    // A command that reads nothing (a wedged dockerd) cannot hold the write of its stdin past
    // the limit, however much there is: more than a pipe holds blocks the write.
    #[test]
    fn stdin_that_is_not_read_does_not_outlive_the_limit() {
        let mut cmd = Command::new("sleep");
        cmd.arg("30");
        let (tx, rx) = mpsc::channel();
        thread::spawn(move || {
            let big = "x".repeat(1 << 20);
            let _ = tx.send(with_stdin(cmd, Some(&big), Duration::from_millis(300)).map_err(|e| format!("{e:#}")));
        });
        let got = rx.recv_timeout(Duration::from_secs(10)).expect("the write of stdin outlived the limit");
        assert!(got.unwrap_err().contains("did not finish"));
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

    // A restore takes the settings it knows from an archive and no other: every one the
    // compose files read is one of them.
    #[test]
    fn the_compose_files_read_known_settings() {
        for template in [PANEL_COMPOSE, NODE_COMPOSE] {
            for part in template.split("${").skip(1) {
                let key = part.split(['}', ':']).next().unwrap();
                assert!(crate::config::KEYS.contains(&key), "{key} is not in config::KEYS");
            }
        }
    }

    #[test]
    fn a_silent_command_is_stopped_and_stdin_reaches_a_command() {
        let mut cmd = Command::new("sleep");
        cmd.arg("30");
        let started = std::time::Instant::now();
        let err = stream_with(cmd, None, Some(Duration::from_millis(300)), |_| {}).unwrap_err();
        assert!(format!("{err}").contains("printed nothing"), "{err}");
        assert!(started.elapsed() < Duration::from_secs(10));
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "cat"]);
        let mut got = Vec::new();
        stream_with(cmd, Some(b"one\ntwo\n".to_vec()), Some(Duration::from_secs(10)), |l| got.push(l.to_owned())).unwrap();
        assert_eq!(got, ["one", "two"]);
    }

    #[test]
    fn a_failed_command_says_why_on_its_first_line() {
        // The panel shows an update's error by its first line alone: the command's last word
        // goes there, its output's tail after it. One stream: two arrive in either order.
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "exec >&2; echo pulling; echo 'Error response from daemon: no space left on device'; echo; exit 1"]);
        let err = format!("{}", stream(cmd, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.ends_with("failed (exit status: 1): Error response from daemon: no space left on device"), "{err}");
        assert!(err.contains("\npulling\n"), "{err}");
        let mut quiet = Command::new("sh");
        quiet.args(["-c", "exit 3"]);
        let err = format!("{}", stream(quiet, |_| {}).unwrap_err());
        assert!(err.ends_with("failed (exit status: 3)"), "{err}");
    }

    #[test]
    fn a_command_is_found_on_the_path() {
        let sh = which("sh").expect("sh is on PATH");
        assert!(sh.is_absolute() && sh.ends_with("sh"), "{}", sh.display());
        assert_eq!(which("mikan-no-such-command"), None);
    }

    // docker pull says why on stderr and may print its progress on stdout after it: the
    // reason is stderr's last line, whatever came later, and it is short.
    #[test]
    fn the_reason_is_the_last_line_on_stderr_cut_short() {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", "echo 'Error response from daemon: manifest unknown' >&2; sleep 0.3; echo 'abc123: Download complete'; exit 1"]);
        let err = format!("{}", stream(cmd, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.ends_with("): Error response from daemon: manifest unknown"), "{err}");
        assert!(err.contains("\nabc123: Download complete"), "the tail keeps both streams: {err}");

        let mut long = Command::new("sh");
        long.args(["-c", "i=0; while [ $i -lt 400 ]; do printf 'ошибка '; i=$((i+1)); done >&2; echo >&2; exit 1"]);
        let err = format!("{}", stream(long, |_| {}).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.len() < ERROR_LINE_MAX + 200, "{} bytes", first.len());
        assert!(first.contains("): ошибка ошибка"), "{first}");
        assert!(err.len() < 2 * ERROR_LINE_MAX + 200, "{} bytes", err.len());
    }

    // compose up prints its progress on stderr before the reason: the error's first line is the
    // reason, the tail of the output follows, and every line is cut short.
    #[test]
    fn a_failed_compose_says_why_on_its_first_line() {
        let script = "i=0; while [ $i -lt 50 ]; do echo \" Container mikan-panel-$i  Starting\" >&2; i=$((i+1)); done; \
                      printf 'Error response from daemon: %0600d\\n' 0 >&2; exit 1";
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        let err = format!("{}", succeeded("docker compose up", output_within(cmd, Duration::from_secs(10)).unwrap()).unwrap_err());
        let first = err.lines().next().unwrap_or_default();
        assert!(first.starts_with("docker compose up: Error response from daemon: 000"), "{err}");
        assert!(first.len() <= "docker compose up: ".len() + ERROR_LINE_MAX, "{} bytes", first.len());
        assert!(err.lines().count() <= TAIL_LINES + 1, "{err}");
        assert!(err.contains("mikan-panel-49 ") && !err.contains("mikan-panel-30 "), "the last lines only: {err}");
        let mut quiet = Command::new("sh");
        quiet.args(["-c", "exit 3"]);
        let err = succeeded("docker load", output_within(quiet, Duration::from_secs(10)).unwrap()).unwrap_err();
        assert_eq!(format!("{err}"), "docker load failed (exit status: 3)");
    }

    fn lines_of(bytes: &[u8]) -> Vec<String> {
        let mut out = Vec::new();
        each_line(bytes, |l| {
            out.push(l);
            true
        });
        out
    }

    // A progress bar redraws itself after \r with no \n for minutes: every \r ends a line,
    // \r\n is one break, and a line with no end is kept to LINE_MAX bytes.
    #[test]
    fn output_lines_end_at_cr_and_have_a_size() {
        assert_eq!(lines_of(b"10%\r50%\r100%\r\ndone\n"), ["10%", "50%", "100%", "done"]);
        assert_eq!(lines_of(b"a\n\nb"), ["a", "", "b"]);
        assert_eq!(lines_of(b"\xff\xfeok\n"), ["\u{fffd}\u{fffd}ok"]);
        let endless = [b'x'; 3 * LINE_MAX];
        assert_eq!(lines_of(&endless), ["x".repeat(LINE_MAX)]);
        // Two-byte characters after one byte: the cut falls before the character it splits.
        let mut wide = b"x".to_vec();
        wide.extend("я".repeat(LINE_MAX).as_bytes());
        wide.extend(b"\nnext\n");
        let got = lines_of(&wide);
        assert_eq!(got.len(), 2, "{got:?}");
        assert_eq!(got[0].len(), LINE_MAX - 1);
        assert!(got[0].chars().skip(1).all(|c| c == 'я'));
        assert_eq!(got[1], "next");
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
