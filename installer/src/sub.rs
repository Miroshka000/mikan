//! Install the external subscription relay with its own HTTPS listener.
//!
//! What it keeps in STATE (root's, 0700): acme/, the relay user's certificates, mounted at
//! ACME_MOUNT; and token, the Subscriptions key, a file the relay's user alone reads (0400),
//! mounted read-only at TOKEN_MOUNT, which MIKAN_SUB_TOKEN_FILE names in the container:
//! `docker inspect` shows the path, not the key. A relay set up before the key file had the
//! key in relay.env, passed with --env-file into its environment; a rerun reads the key from
//! there once and removes the file when the relay runs on the key file.

use std::fs::{self, DirBuilder};
use std::io::{ErrorKind, IsTerminal, Write};
use std::os::unix::fs::{DirBuilderExt, MetadataExt, chown};
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail, ensure};

use crate::panelfs::PANEL_UID;
use crate::system::{self, Proto, run_quiet};
use crate::{config, docker, lock, net, ops, release};

const CONTAINER: &str = "mikan-sub";
const BACKUP_CONTAINER: &str = "mikan-sub-before-update";
const STATE: &str = "/etc/mikan-sub";
/// The names in STATE.
const ACME: &str = "acme";
const TOKEN_FILE: &str = "token";
const LEGACY_ENV: &str = "relay.env";
const ACME_MOUNT: &str = "/data/acme";
const TOKEN_MOUNT: &str = "/run/secrets/mikan_sub_token";
const ENTRYPOINT: &str = "/usr/local/bin/mikan-sub";
/// The key given to this installer, and the key in a relay's environment of before.
const TOKEN_VAR: &str = "MIKAN_SUB_TOKEN";
/// Where the relay reads its key.
const TOKEN_FILE_VAR: &str = "MIKAN_SUB_TOKEN_FILE";
/// The first release whose relay reads its key from a file (TOKEN_FILE_VAR): an older one
/// takes it from its environment only, which this installer does not write any more.
const TOKEN_FILE_SINCE: &str = "0.5.2.1-rc.17";

#[derive(clap::Args)]
pub struct Options {
    /// Public subscription domain
    #[arg(long)]
    domain: String,
    /// HTTPS origin of the panel, including its port when needed
    #[arg(long)]
    upstream: String,
    /// First segment of the panel's subscription links
    #[arg(long)]
    path: String,
    /// Release running on the panel
    #[arg(long)]
    release: Option<String>,
    /// Optional ACME contact email
    #[arg(long)]
    email: Option<String>,
    /// Ask for a new Subscriptions key instead of the saved one, as after revoking it
    #[arg(long)]
    new_key: bool,
}

/// Where the relay's key comes from. A rerun keeps the saved key; MIKAN_SUB_TOKEN, or the
/// prompt with --new-key, replaces it, which is how a revoked key is replaced.
#[derive(Debug, PartialEq)]
enum Key {
    Saved(String),
    /// A new key: the one given, or None to ask for it.
    New(Option<String>),
}

fn key_source(saved: Option<String>, given: Option<String>, ask: bool) -> Key {
    match (given.filter(|key| !key.trim().is_empty()), saved) {
        (Some(key), _) => Key::New(Some(key)),
        (None, Some(saved)) if !ask => Key::Saved(saved),
        (None, _) => Key::New(None),
    }
}

pub fn install(opts: Options) -> Result<()> {
    ensure!(system::is_root(), "run mikan sub with sudo");
    let domain = opts.domain.trim().to_ascii_lowercase();
    ensure!(net::valid_domain(&domain), "--domain must be a DNS name");
    let upstream = upstream_origin(&opts.upstream)?;
    ensure!(valid_path(&opts.path), "--path must be the first segment of a subscription link");
    let version = opts.release.as_deref().unwrap_or_else(|| crate::version());
    ensure!(release::valid_version(version), "use a published Mikan release for --release");
    ensure!(
        reads_token_file(version),
        "the relay of mikan {version} takes its key only from its environment, where docker inspect shows it: install a relay of mikan {TOKEN_FILE_SINCE} or later (the panel's settings give the command of its own release)"
    );

    let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
    run_quiet("curl", &["--version"]).context("install curl to verify the relay over HTTPS")?;
    // A server for the relay alone often has no Docker yet: it gets Docker CE the way the
    // panel's server does (Ubuntu and Debian; elsewhere install() says to set it up by hand).
    if !system::succeeds("docker", &["--version"]) {
        crate::out("Installing Docker CE from Docker's apt repository.");
        docker::install(crate::out)?;
    }
    run_quiet("docker", &["info"]).context("a running Docker installation is required")?;
    let has_container = system::succeeds("docker", &["container", "inspect", CONTAINER]);
    ensure!(
        !system::succeeds("docker", &["container", "inspect", BACKUP_CONTAINER]),
        "Check 'docker ps -a': {BACKUP_CONTAINER} still exists from an earlier update. Recover or remove the backup before retrying."
    );
    let saved_token = saved_token(Path::new(STATE))?;
    let existing_email = if has_container {
        ensure!(saved_token.is_some(), "the installed relay configuration is missing");
        inspect_relay_email()?
    } else {
        check_ports()?;
        None
    };

    let interactive = std::io::stdin().is_terminal();
    let fresh = saved_token.is_none();
    let token = relay_key(saved_token, opts.new_key, interactive, upstream, &opts.path)?;

    let email = match opts.email.or(existing_email) {
        Some(email) => email,
        None if interactive && fresh => ops::read_install_input("Email for Let's Encrypt (optional): ")?,
        None => String::new(),
    };
    let email = email.trim();
    ensure!(email.is_empty() || net::valid_email(email), "--email must be an email address");
    let image = release::at_version(version)?.reference();
    crate::out(&format!("Pulling the signed release image for mikan {version}."));
    docker::pull(&image, |_| {})?;
    let args = relay_args(&image, &domain, email, upstream, &opts.path);
    let args: Vec<&str> = args.iter().map(String::as_str).collect();
    let check = || verify(&domain, &format!("/{}/tg", opts.path));
    put_relay(&args, &token, Here { has_container, fresh }, check)?;
    crate::out(&format!("HTTPS and the relay are working locally on {domain}."));
    if interactive {
        let sample = ops::read_install_input("Test subscription URL from this panel (Enter to skip): ")?;
        if !sample.trim().is_empty() {
            let path = test_path(sample.trim(), &opts.path).context("the test URL does not match the panel's subscription path")?;
            verify(&domain, &path)?;
            crate::out("Test subscription verified on this server.");
        }
    }
    Ok(())
}

/// The key the relay is to run with, accepted by the panel.
fn relay_key(saved: Option<String>, ask_new: bool, interactive: bool, upstream: &str, path: &str) -> Result<String> {
    let (token, new_key) = match key_source(saved, std::env::var(TOKEN_VAR).ok(), ask_new) {
        Key::Saved(token) => (token, false),
        Key::New(Some(token)) => (token, true),
        Key::New(None) => (read_key(interactive)?, true),
    };
    let token = token.trim().to_owned();
    ensure!(valid_key(&token), "paste a Subscriptions API key or set MIKAN_SUB_TOKEN");
    check_key(upstream, path, &token).map_err(|e| {
        if new_key {
            e
        } else {
            e.context("checking the saved key failed; if it was revoked, add --new-key to the command to enter a new one")
        }
    })?;
    crate::out("The panel accepted the subscription key.");
    Ok(token)
}

/// What there is of a relay on this server before the run.
#[derive(Clone, Copy)]
struct Here {
    has_container: bool,
    /// No saved key: nothing of a relay here.
    fresh: bool,
}

/// Starts the relay with args, or replaces the one there; check says whether it serves.
fn put_relay(args: &[&str], token: &str, here: Here, check: impl FnOnce() -> Result<()>) -> Result<()> {
    let state = Path::new(STATE);
    if !here.fresh {
        // The new container reads its key from the key file: the key the panel just accepted
        // replaces the saved one, and a relay of before the file gets one. A rollback brings
        // back the old container, which reads the file too, or has its key in its environment.
        write_token(state, token)?;
    }
    if here.has_container {
        update_relay(args, check)?;
    } else {
        start_relay(args, here.fresh.then_some(token))?;
        check().context(
            "mikan-sub remains running. Check DNS, TCP ports 80 and 443, and 'docker logs mikan-sub', then retry the subscription URL.",
        )?;
    }
    retire_legacy_env(state)
}

/// Whether the relay of version reads its key from the key file.
fn reads_token_file(version: &str) -> bool {
    !release::newer(TOKEN_FILE_SINCE, version)
}

/// The key file in state, for the relay's user alone.
fn write_token(state: &Path, token: &str) -> Result<()> {
    config::write_secret(&state.join(TOKEN_FILE), token.as_bytes(), PANEL_UID)
}

/// Removes the environment file of a relay set up before the key file, with the key in it,
/// once the relay runs on the key file.
fn retire_legacy_env(state: &Path) -> Result<()> {
    let env = state.join(LEGACY_ENV);
    match fs::remove_file(&env) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(e).with_context(|| format!("remove {}", env.display())),
        _ => Ok(()),
    }
}

fn https_uri(input: &str) -> Option<ureq::http::Uri> {
    let uri = input.parse::<ureq::http::Uri>().ok()?;
    let authority = uri.authority()?;
    (uri.scheme_str() == Some("https") && !authority.host().is_empty() && !authority.as_str().contains('@') && !input.contains('#'))
        .then_some(uri)
}

fn upstream_origin(input: &str) -> Result<&str> {
    let uri = https_uri(input).context("--upstream must be the panel's HTTPS origin")?;
    ensure!(uri.path() == "/" && uri.query().is_none(), "--upstream must have no path or query");
    Ok(input.trim_end_matches('/'))
}

fn valid_path(path: &str) -> bool {
    (8..=64).contains(&path.len()) && path.bytes().all(|b| b.is_ascii_alphanumeric() || b"_-".contains(&b))
}

fn valid_key(key: &str) -> bool {
    key.strip_prefix("mk_").is_some_and(|s| s.len() == 40 && s.bytes().all(|b| b.is_ascii_alphanumeric()))
}

fn test_path(sample: &str, path: &str) -> Option<String> {
    let url = https_uri(sample)?;
    let (prefix, token) = url.path().strip_prefix('/')?.split_once('/')?;
    if prefix != path || token.len() != 24 || !token.bytes().all(|b| b.is_ascii_alphanumeric()) {
        return None;
    }
    Some(format!("/{path}/{token}/info"))
}

fn read_key(interactive: bool) -> Result<String> {
    let prompt = "Mikan API key (Subscriptions): ";
    if !interactive {
        return ops::read_install_input(prompt);
    }
    ops::read_secret(prompt, "subscription key")
}

fn check_ports() -> Result<()> {
    for port in [80, 443] {
        if let Some(owner) = system::port_owner(port, Proto::Tcp) {
            bail!("TCP port {port} is already held by {owner}");
        }
    }
    Ok(())
}

/// The key of the relay set up on this server: its key file, or the environment file of a
/// relay set up before it. None when there is no relay here. state is this user's (root's)
/// and closed to others, and so are the files read from it.
fn saved_token(state: &Path) -> Result<Option<String>> {
    let meta = match fs::symlink_metadata(state) {
        Ok(meta) => meta,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e).context("read relay state directory"),
    };
    let me = rustix::process::geteuid().as_raw();
    ensure!(meta.is_dir() && meta.uid() == me && meta.mode() & 0o077 == 0, "{} must be a private root-owned directory", state.display());
    let acme = state.join(ACME);
    ensure!(fs::symlink_metadata(&acme)?.is_dir(), "{} must be a directory", acme.display());
    if let Some(token) = read_private(&state.join(TOKEN_FILE))? {
        return Ok(Some(token.trim().to_owned()));
    }
    let data = read_private(&state.join(LEGACY_ENV))?.context("the relay's subscription key is missing")?;
    let token = data
        .lines()
        .find_map(|line| line.strip_prefix(TOKEN_VAR)?.strip_prefix('='))
        .context("the relay environment file has no subscription key")?;
    Ok(Some(token.to_owned()))
}

/// A plain file nobody but its owner reads; None when it is not there.
fn read_private(path: &Path) -> Result<Option<String>> {
    let meta = match fs::symlink_metadata(path) {
        Ok(meta) => meta,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e).with_context(|| format!("read {}", path.display())),
    };
    ensure!(meta.is_file() && meta.mode() & 0o077 == 0, "{} must be a private file", path.display());
    fs::read_to_string(path).map(Some).with_context(|| format!("read {}", path.display()))
}

fn inspect_relay_email() -> Result<Option<String>> {
    let template = r#"{{.Path}}{{range .Mounts}}{{if and (eq .Type "bind") (eq .Destination "ACME_MOUNT")}} {{.Source}}{{end}}{{end}}
{{json .Config.Cmd}}"#
        .replace("ACME_MOUNT", ACME_MOUNT);
    let config = system::output("docker", &["container", "inspect", "--format", &template, CONTAINER])
        .context("inspect the installed mikan-sub container")?;
    let (layout, args) = config.split_once('\n').context("read installed relay arguments")?;
    ensure!(layout.trim_end() == format!("{ENTRYPOINT} {STATE}/{ACME}"), "{CONTAINER} was not created by this installer");
    let args: Vec<String> = serde_json::from_str(args).context("decode installed relay arguments")?;
    let (pairs, _) = args.as_chunks::<2>();
    Ok(pairs.iter().find(|pair| pair[0] == "-email").map(|pair| pair[1].clone()))
}

fn start_relay(args: &[&str], new_token: Option<&str>) -> Result<()> {
    let _critical = crate::signals::critical();
    let state = Path::new(STATE);
    if new_token.is_some() {
        DirBuilder::new().mode(0o700).create(state)?;
    }
    let result = (|| {
        if let Some(token) = new_token {
            DirBuilder::new().mode(0o700).create(state.join(ACME))?;
            chown(state.join(ACME), Some(PANEL_UID), Some(PANEL_UID))?;
            write_token(state, token)?;
        }
        create_relay(args, relay_docker)
    })();
    if new_token.is_some() && result.is_err() && !system::succeeds("docker", &["container", "inspect", CONTAINER]) {
        let _ = fs::remove_file(state.join(TOKEN_FILE));
        let _ = fs::remove_dir(state.join(ACME));
        let _ = fs::remove_dir(state);
    }
    result
}

/// Creates the relay's container and starts it; one that does not start is removed.
fn create_relay(args: &[&str], mut docker: impl FnMut(&[&str]) -> Result<()>) -> Result<()> {
    docker(args)?;
    if let Err(e) = docker(&["start", CONTAINER]) {
        let _back = crate::signals::steadfast();
        if docker(&["rm", "-f", CONTAINER]).is_err() {
            return Err(e.context("the failed container could not be removed; its configuration was kept"));
        }
        return Err(e);
    }
    Ok(())
}

fn update_relay(args: &[&str], verify_https: impl FnOnce() -> Result<()>) -> Result<()> {
    let _critical = crate::signals::critical();
    let running = system::output("docker", &["container", "inspect", "--format", "{{.State.Running}}", CONTAINER])
        .context("inspect the running state of mikan-sub")?;
    let was_running = running.trim() == "true";
    replace_relay(args, was_running, relay_docker, verify_https)
}

/// The longest one docker command of the relay may take: a create, start, stop, rename or rm
/// of one container. The way back of a replace ignores Ctrl+C (signals::steadfast), so a
/// wedged dockerd must not hold it for good.
const DOCKER_LIMIT: Duration = Duration::from_secs(5 * 60);

/// `docker args` within DOCKER_LIMIT.
fn relay_docker(args: &[&str]) -> Result<()> {
    docker::run(args, DOCKER_LIMIT).map(drop)
}

fn replace_relay(
    args: &[&str],
    was_running: bool,
    mut docker: impl FnMut(&[&str]) -> Result<()>,
    verify_https: impl FnOnce() -> Result<()>,
) -> Result<()> {
    docker(&["rename", CONTAINER, BACKUP_CONTAINER])?;
    let mut created = false;
    let mut stop_attempted = false;
    let result = (|| {
        docker(args)?;
        created = true;
        if was_running {
            stop_attempted = true;
            docker(&["stop", BACKUP_CONTAINER])?;
        }
        docker(&["start", CONTAINER])?;
        verify_https()
    })();
    if let Err(update_error) = result {
        // The old relay comes back whatever Ctrl+C says: one press more would leave none.
        let _back = crate::signals::steadfast();
        let rollback: Result<()> = (|| {
            if created {
                docker(&["rm", "-f", CONTAINER])?;
            }
            docker(&["rename", BACKUP_CONTAINER, CONTAINER])?;
            if stop_attempted {
                docker(&["start", CONTAINER])?;
            }
            Ok(())
        })();
        return match rollback {
            Ok(()) => Err(update_error.context("update failed; restored the previous mikan-sub container")),
            Err(e) => Err(update_error.context(format!("update failed and rollback did not finish: {e:#}. Check 'docker ps -a'"))),
        };
    }
    docker(&["rm", BACKUP_CONTAINER]).context("mikan-sub was updated; could not remove the stopped backup container")
}

/// `docker create` of the relay. Its key is a read-only file and the container's environment
/// holds the file's path only. CI runs the relay with these options (`test/subrelay/run.py`):
/// change them there too.
fn relay_args(image: &str, domain: &str, email: &str, upstream: &str, path: &str) -> Vec<String> {
    let acme_mount = format!("type=bind,src={STATE}/{ACME},dst={ACME_MOUNT}");
    let token_mount = format!("type=bind,src={STATE}/{TOKEN_FILE},dst={TOKEN_MOUNT},readonly");
    let token_env = format!("{TOKEN_FILE_VAR}={TOKEN_MOUNT}");
    // Inside the bridge namespace the relay can bind low ports as an unprivileged user.
    [
        "create",
        "--name",
        CONTAINER,
        "--restart",
        "unless-stopped",
        "--log-driver",
        "json-file",
        "--log-opt",
        "max-size=10m",
        "--log-opt",
        "max-file=3",
        "--network",
        "bridge",
        "--publish",
        "80:80",
        "--publish",
        "443:443",
        "--sysctl",
        "net.ipv4.ip_unprivileged_port_start=0",
        "--read-only",
        "--cap-drop",
        "ALL",
        "--security-opt",
        "no-new-privileges:true",
        "--pids-limit",
        "64",
        "--memory",
        "512m",
        "--mount",
        acme_mount.as_str(),
        "--mount",
        token_mount.as_str(),
        "--env",
        token_env.as_str(),
        "--entrypoint",
        ENTRYPOINT,
        image,
        "-domain",
        domain,
        "-email",
        email,
        "-upstream",
        upstream,
        "-path",
        path,
        "-data",
        ACME_MOUNT,
    ]
    .into_iter()
    .map(str::to_owned)
    .collect()
}

fn check_key(upstream: &str, path: &str, key: &str) -> Result<()> {
    let agent: ureq::Agent = ureq::Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(15)))
        .max_redirects(0)
        .http_status_as_error(false)
        .build()
        .into();
    let response = agent
        .get(format!("{upstream}/{path}/relay/tg"))
        .header("Authorization", format!("Bearer {key}"))
        .call()
        .context("cannot reach the panel over HTTPS")?;
    ensure!(
        response.headers().get("x-mikan-relay-authenticated").and_then(|v| v.to_str().ok()) == Some("1"),
        "the relay did not authenticate; check the Subscriptions key and the addresses it works from, panel origin, subscription path and any temporary IP block"
    );
    ensure!(response.status().as_u16() == 200, "the panel accepted the key but the subscription page did not answer with HTTP 200");
    Ok(())
}

fn verify(domain: &str, path: &str) -> Result<()> {
    let mut child = Command::new("curl")
        .args([
            "-q",
            "-sS",
            "--noproxy",
            "*",
            "--resolve",
            &format!("{domain}:443:127.0.0.1"),
            "--retry",
            "2",
            "--retry-connrefused",
            "--max-time",
            "50",
            "--config",
            "-",
            "-o",
            "/dev/null",
            "-w",
            "%{http_code}",
        ])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()?;
    // A real test subscription's token must stay out of process arguments.
    writeln!(child.stdin.take().context("curl stdin")?, "url = \"https://{domain}{path}\"")?;
    let out = child.wait_with_output()?;
    ensure!(out.status.success(), "local HTTPS verification failed");
    let status = String::from_utf8_lossy(&out.stdout);
    ensure!(status == "200", "local HTTPS verification returned HTTP {status}");
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;

    #[test]
    fn upstream_is_an_https_origin() {
        assert_eq!(upstream_origin("https://panel.example:8443/").unwrap(), "https://panel.example:8443");
        assert!(upstream_origin("https://[2001:db8::1]:8443").is_ok());
        for input in [
            "http://panel.example",
            "https://panel.example/admin",
            "https://u@panel.example",
            "https://:443",
            "https://panel.example/?x=1",
            "https://panel.example/#a",
            "panel.example",
        ] {
            assert!(upstream_origin(input).is_err(), "{input}");
        }
    }

    #[test]
    fn rerun_keeps_the_saved_key_unless_a_new_one_is_given() {
        let saved = || Some("mk_saved".to_owned());
        let given = || Some("mk_given".to_owned());
        assert_eq!(key_source(saved(), None, false), Key::Saved("mk_saved".to_owned()));
        // A revoked key is replaced by the environment or, with --new-key, at the prompt.
        assert_eq!(key_source(saved(), given(), false), Key::New(given()));
        assert_eq!(key_source(saved(), None, true), Key::New(None));
        assert_eq!(key_source(saved(), Some("  ".to_owned()), false), Key::Saved("mk_saved".to_owned()));
        // A first install has no key of its own.
        assert_eq!(key_source(None, given(), false), Key::New(given()));
        assert_eq!(key_source(None, None, false), Key::New(None));
    }

    #[test]
    fn subscription_path_is_a_single_segment() {
        assert!(valid_path("sub_path-123"));
        assert!(valid_path(&"a".repeat(64)));
        for input in ["short", "sub/path12", "sub%20path", "sub.path123", &"a".repeat(65)] {
            assert!(!valid_path(input), "{input}");
        }
    }

    #[test]
    fn subscription_key_requires_the_api_key_format() {
        let payload = "Ab12".repeat(10);
        assert!(valid_key(&format!("mk_{payload}")));
        assert!(!valid_key(&payload));
        assert!(!valid_key(&format!("mk_{payload}\n")));
        assert!(!valid_key(&format!("mk_{}_", &payload[1..])));
    }

    #[test]
    fn test_link_uses_only_the_matching_path_and_token() {
        let path = "sub_path-123";
        let token = "abcdefghijklmnopqrstuvwx";
        assert_eq!(test_path(&format!("https://old.example/{path}/{token}?x=1"), path), Some(format!("/{path}/{token}/info")));
        for link in [
            format!("https://old.example/different/{token}"),
            format!("https://old.example/{path}/{token}/info"),
            format!("http://old.example/{path}/{token}"),
            format!("https://old.example/{path}/short"),
            format!("https://old.example/{path}/{token}#fragment"),
        ] {
            assert!(test_path(&link, path).is_none(), "{link}");
        }
    }

    #[test]
    fn relay_uses_native_acme_with_resource_limits() {
        let args = relay_args("mikan:ci", "sub.example", "", "https://panel.example:8443", "subscriptions");
        for pair in [
            ["--network", "bridge"],
            ["--publish", "80:80"],
            ["--publish", "443:443"],
            ["--pids-limit", "64"],
            ["--memory", "512m"],
            ["--mount", "type=bind,src=/etc/mikan-sub/acme,dst=/data/acme"],
            ["--log-driver", "json-file"],
            ["--log-opt", "max-size=10m"],
            ["--log-opt", "max-file=3"],
            ["--cap-drop", "ALL"],
            ["--security-opt", "no-new-privileges:true"],
            ["-domain", "sub.example"],
            ["-data", "/data/acme"],
        ] {
            assert!(args.windows(2).any(|window| window == pair), "{pair:?}");
        }
        assert!(args.iter().any(|a| a == "--read-only"));
        assert!(!args.iter().any(|a| a == "-http"));
        assert!(!args.iter().any(|a| a == "--privileged"));
    }

    // docker inspect shows where the relay reads its key, never the key: the file is mounted
    // read-only, and nothing of the environment file of before is passed.
    #[test]
    fn the_relays_key_is_a_read_only_file() {
        let args = relay_args("mikan:ci", "sub.example", "", "https://panel.example:8443", "subscriptions");
        for pair in [
            ["--mount", "type=bind,src=/etc/mikan-sub/token,dst=/run/secrets/mikan_sub_token,readonly"],
            ["--env", "MIKAN_SUB_TOKEN_FILE=/run/secrets/mikan_sub_token"],
        ] {
            assert!(args.windows(2).any(|window| window == pair), "{pair:?}");
        }
        assert!(!args.iter().any(|a| a == "--env-file" || a.contains("MIKAN_SUB_TOKEN=") || a.contains(LEGACY_ENV)), "{args:?}");
    }

    fn state_dir(name: &str) -> std::path::PathBuf {
        use std::os::unix::fs::PermissionsExt;
        let d = tmpdir(name);
        fs::create_dir_all(d.join(ACME)).unwrap();
        fs::set_permissions(&d, fs::Permissions::from_mode(0o700)).unwrap();
        d
    }

    // The key file is the relay's user's alone; a rerun writes it again.
    #[test]
    fn the_key_file_is_the_relay_users_alone() {
        use std::os::unix::fs::PermissionsExt;
        let state = state_dir("token");
        let key = format!("mk_{}", "Ab12".repeat(10));
        write_token(&state, &key).unwrap();
        write_token(&state, &key).unwrap();
        let meta = fs::metadata(state.join(TOKEN_FILE)).unwrap();
        assert_eq!(meta.permissions().mode() & 0o777, 0o400);
        if system::is_root() {
            assert_eq!((meta.uid(), meta.gid()), (PANEL_UID, PANEL_UID), "the relay runs as {PANEL_UID}");
        }
        assert_eq!(fs::read_to_string(state.join(TOKEN_FILE)).unwrap(), key);
        fs::remove_dir_all(&state).unwrap();
    }

    // A relay set up before the key file has its key in relay.env: a rerun takes it from there,
    // and the file goes once the relay runs on the key file. Only private files are read.
    #[test]
    fn the_saved_key_moves_from_the_environment_file_to_the_key_file() {
        use std::os::unix::fs::{PermissionsExt, symlink};
        let state = state_dir("saved");
        assert!(saved_token(&state.join("none")).unwrap().is_none(), "no relay here");
        assert!(saved_token(&state).is_err(), "a state with neither file");
        let env = state.join(LEGACY_ENV);
        config::write_private(&env, b"MIKAN_SUB_TOKEN=mk_old\n").unwrap();
        assert_eq!(saved_token(&state).unwrap().as_deref(), Some("mk_old"));
        write_token(&state, "mk_old").unwrap();
        retire_legacy_env(&state).unwrap();
        retire_legacy_env(&state).unwrap();
        assert!(!env.exists());
        assert_eq!(saved_token(&state).unwrap().as_deref(), Some("mk_old"), "from the key file now");

        // Not a private plain file: refused, whatever it holds.
        let token = state.join(TOKEN_FILE);
        fs::set_permissions(&token, fs::Permissions::from_mode(0o444)).unwrap();
        assert!(saved_token(&state).is_err(), "readable by others");
        fs::remove_file(&token).unwrap();
        let elsewhere = std::env::temp_dir().join(format!("sub-elsewhere-{}", std::process::id()));
        config::write_private(&elsewhere, b"mk_link").unwrap();
        symlink(&elsewhere, &token).unwrap();
        assert!(saved_token(&state).is_err(), "a link");
        fs::remove_file(&elsewhere).unwrap();
        fs::remove_file(&token).unwrap();
        fs::set_permissions(&state, fs::Permissions::from_mode(0o755)).unwrap();
        write_token(&state, "mk_old").unwrap();
        assert!(saved_token(&state).is_err(), "a state directory others may read");
        fs::set_permissions(&state, fs::Permissions::from_mode(0o700)).unwrap();
        fs::remove_dir_all(&state).unwrap();
    }

    // An older relay reads its key from its environment only: this installer does not make one.
    #[test]
    fn a_relay_older_than_the_key_file_is_not_installed() {
        for ok in [TOKEN_FILE_SINCE, "0.5.2.1", "0.5.3.0", "1.0.0-rc.1"] {
            assert!(reads_token_file(ok), "{ok}");
        }
        for old in ["0.5.2.1-rc.16", "0.5.2.0", "0.5.1.3", "0.4.5"] {
            assert!(!reads_token_file(old), "{old}");
        }
    }

    /// The docker command a stand-in got, marked when a second Ctrl+C would not have stopped
    /// it: a command of the way back (signals::steadfast).
    fn step(args: &[&str]) -> String {
        let command = args.join(" ");
        if crate::signals::survives("INT") { format!("{command} (way back)") } else { command }
    }

    #[test]
    fn update_keeps_the_old_container_until_https_passes() {
        // The way back changes the process's signal actions (signals::steadfast).
        let _serial = crate::signals::SERIAL.lock().unwrap_or_else(std::sync::PoisonError::into_inner);
        // As update_relay runs it: Ctrl+C ends a step forward, and none of the way back.
        let _critical = crate::signals::critical();
        let mut commands = Vec::new();
        let result = replace_relay(
            &["create"],
            true,
            |args| {
                commands.push(step(args));
                Ok(())
            },
            || bail!("local HTTPS verification failed"),
        );
        assert!(result.unwrap_err().to_string().contains("restored the previous mikan-sub"));
        assert_eq!(
            commands,
            [
                "rename mikan-sub mikan-sub-before-update",
                "create",
                "stop mikan-sub-before-update",
                "start mikan-sub",
                "rm -f mikan-sub (way back)",
                "rename mikan-sub-before-update mikan-sub (way back)",
                "start mikan-sub (way back)",
            ]
        );
    }

    // A relay that does not start goes, whatever a second Ctrl+C says: left there, it would
    // keep its name from the next try.
    #[test]
    fn a_relay_that_does_not_start_goes_whatever_ctrl_c_says() {
        let _serial = crate::signals::SERIAL.lock().unwrap_or_else(std::sync::PoisonError::into_inner);
        let _critical = crate::signals::critical();
        let mut commands = Vec::new();
        let result = create_relay(&["create"], |args| {
            commands.push(step(args));
            if args[0] == "start" { bail!("port 443 is taken") } else { Ok(()) }
        });
        assert_eq!(result.unwrap_err().to_string(), "port 443 is taken");
        assert_eq!(commands, ["create", "start mikan-sub", "rm -f mikan-sub (way back)"]);
    }

    #[test]
    fn successful_update_removes_only_the_stopped_backup() {
        let mut commands = Vec::new();
        replace_relay(
            &["create"],
            true,
            |args| {
                commands.push(args.join(" "));
                Ok(())
            },
            || Ok(()),
        )
        .unwrap();
        assert_eq!(
            commands,
            [
                "rename mikan-sub mikan-sub-before-update",
                "create",
                "stop mikan-sub-before-update",
                "start mikan-sub",
                "rm mikan-sub-before-update"
            ]
        );
    }
}
