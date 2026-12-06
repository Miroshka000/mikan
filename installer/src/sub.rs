//! Install the external subscription relay with its own HTTPS listener.

use std::fs::{self, DirBuilder, OpenOptions};
use std::io::{ErrorKind, IsTerminal, Write};
use std::os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, chown};
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail, ensure};
use rustix::event::{PollFd, PollFlags, poll};
use rustix::io::{Errno, retry_on_intr};
use rustix::termios::{LocalModes, OptionalActions, tcgetattr, tcsetattr};

use crate::panelfs::PANEL_UID;
use crate::system::{self, Proto, run_quiet};
use crate::{config, docker, lock, net, ops, release};

const CONTAINER: &str = "mikan-sub";
const BACKUP_CONTAINER: &str = "mikan-sub-before-update";
const STATE: &str = "/etc/mikan-sub";
const ACME_DIR: &str = "/etc/mikan-sub/acme";
const ENV_FILE: &str = "/etc/mikan-sub/relay.env";
const ACME_MOUNT: &str = "/data/acme";
const ENTRYPOINT: &str = "/usr/local/bin/mikan-sub";
const TOKEN_VAR: &str = "MIKAN_SUB_TOKEN";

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

    let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
    run_quiet("curl", &["--version"]).context("install curl to verify the relay over HTTPS")?;
    run_quiet("docker", &["info"]).context("a running Docker installation is required")?;
    let has_container = system::succeeds("docker", &["container", "inspect", CONTAINER]);
    ensure!(
        !system::succeeds("docker", &["container", "inspect", BACKUP_CONTAINER]),
        "Check 'docker ps -a': {BACKUP_CONTAINER} still exists from an earlier update. Recover or remove the backup before retrying."
    );
    let saved_token = saved_token()?;
    let existing_email = if has_container {
        ensure!(saved_token.is_some(), "the installed relay configuration is missing");
        inspect_relay_email()?
    } else {
        check_ports()?;
        None
    };

    let interactive = std::io::stdin().is_terminal();
    let fresh = saved_token.is_none();
    let (token, new_key) = match key_source(saved_token, std::env::var(TOKEN_VAR).ok(), opts.new_key) {
        Key::Saved(token) => (token, false),
        Key::New(Some(token)) => (token, true),
        Key::New(None) => (read_key(interactive)?, true),
    };
    let token = token.trim();
    ensure!(valid_key(token), "paste a Subscriptions API key or set MIKAN_SUB_TOKEN");
    check_key(upstream, &opts.path, token).map_err(|e| {
        if new_key {
            e
        } else {
            e.context("checking the saved key failed; if it was revoked, add --new-key to the command to enter a new one")
        }
    })?;
    crate::out("The panel accepted the subscription key.");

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
    let acme_mount = format!("type=bind,src={ACME_DIR},dst={ACME_MOUNT}");
    let args = relay_args(&image, &domain, email, upstream, &opts.path, &acme_mount);
    let check = || verify(&domain, &format!("/{}/tg", opts.path));
    if new_key && !fresh {
        // The key the panel just accepted replaces the saved one before the new container
        // reads it. A rollback restores the old container with the key it was made with.
        config::write_private(Path::new(ENV_FILE), format!("{TOKEN_VAR}={token}\n").as_bytes())?;
    }
    if has_container {
        update_relay(&args, check)?;
    } else {
        start_relay(&args, fresh.then_some(token))?;
        check().context(
            "mikan-sub remains running. Check DNS, TCP ports 80 and 443, and 'docker logs mikan-sub', then retry the subscription URL.",
        )?;
    }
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
                    bail!("subscription key entry cancelled");
                }
                match retry_on_intr(|| rustix::io::read(&stdin, &mut line[..])) {
                    Err(Errno::AGAIN) => continue,
                    len => break len.context("read subscription key")?,
                }
            };
            Ok(std::str::from_utf8(&line[..len]).context("read subscription key as UTF-8")?.to_owned())
        })();

        let action = if key.is_ok() { OptionalActions::Now } else { OptionalActions::Flush };
        let restored = retry_on_intr(|| tcsetattr(&stdin, action, &original));
        let _ = writeln!(std::io::stderr());
        restored.context("restore terminal settings")?;
        key
    })
}

fn check_ports() -> Result<()> {
    for port in [80, 443] {
        if let Some(owner) = system::port_owner(port, Proto::Tcp) {
            bail!("TCP port {port} is already held by {owner}");
        }
    }
    Ok(())
}

fn saved_token() -> Result<Option<String>> {
    let state = match fs::symlink_metadata(STATE) {
        Ok(state) => state,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e).context("read relay state directory"),
    };
    ensure!(state.is_dir() && state.uid() == 0 && state.mode() & 0o077 == 0, "{STATE} must be a private root-owned directory");
    let env = fs::symlink_metadata(ENV_FILE).context("read relay environment file metadata")?;
    ensure!(env.is_file() && env.uid() == 0 && env.mode() & 0o077 == 0, "{ENV_FILE} must be a private root-owned file");
    ensure!(fs::symlink_metadata(ACME_DIR)?.is_dir(), "{ACME_DIR} must be a directory");
    let data = fs::read_to_string(ENV_FILE).context("read saved subscription key")?;
    let token = data
        .lines()
        .find_map(|line| line.strip_prefix("MIKAN_SUB_TOKEN="))
        .context("the relay environment file has no subscription key")?;
    Ok(Some(token.to_owned()))
}

fn inspect_relay_email() -> Result<Option<String>> {
    let template = r#"{{.Path}}{{range .Mounts}}{{if and (eq .Type "bind") (eq .Destination "ACME_MOUNT")}} {{.Source}}{{end}}{{end}}
{{json .Config.Cmd}}"#
        .replace("ACME_MOUNT", ACME_MOUNT);
    let config = system::output("docker", &["container", "inspect", "--format", &template, CONTAINER])
        .context("inspect the installed mikan-sub container")?;
    let (layout, args) = config.split_once('\n').context("read installed relay arguments")?;
    ensure!(layout.trim_end() == format!("{ENTRYPOINT} {ACME_DIR}"), "{CONTAINER} was not created by this installer");
    let args: Vec<String> = serde_json::from_str(args).context("decode installed relay arguments")?;
    let (pairs, _) = args.as_chunks::<2>();
    Ok(pairs.iter().find(|pair| pair[0] == "-email").map(|pair| pair[1].clone()))
}

fn start_relay(args: &[&str], new_token: Option<&str>) -> Result<()> {
    let _critical = crate::signals::critical();
    if new_token.is_some() {
        DirBuilder::new().mode(0o700).create(STATE)?;
    }
    let result = (|| {
        if let Some(token) = new_token {
            DirBuilder::new().mode(0o700).create(ACME_DIR)?;
            chown(ACME_DIR, Some(PANEL_UID), Some(PANEL_UID))?;
            config::write_private(Path::new(ENV_FILE), format!("{TOKEN_VAR}={token}\n").as_bytes())?;
        }
        run_quiet("docker", args)?;
        if let Err(e) = run_quiet("docker", &["start", CONTAINER]) {
            if run_quiet("docker", &["rm", "-f", CONTAINER]).is_err() {
                return Err(e.context("the failed container could not be removed; its configuration was kept"));
            }
            return Err(e);
        }
        Ok(())
    })();
    if new_token.is_some() && result.is_err() && !system::succeeds("docker", &["container", "inspect", CONTAINER]) {
        let _ = fs::remove_file(ENV_FILE);
        let _ = fs::remove_dir(ACME_DIR);
        let _ = fs::remove_dir(STATE);
    }
    result
}

fn update_relay(args: &[&str], verify_https: impl FnOnce() -> Result<()>) -> Result<()> {
    let _critical = crate::signals::critical();
    let running = system::output("docker", &["container", "inspect", "--format", "{{.State.Running}}", CONTAINER])
        .context("inspect the running state of mikan-sub")?;
    let was_running = running.trim() == "true";
    replace_relay(args, was_running, |args| run_quiet("docker", args), verify_https)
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

fn relay_args<'a>(image: &'a str, domain: &'a str, email: &'a str, upstream: &'a str, path: &'a str, acme_mount: &'a str) -> Vec<&'a str> {
    // Inside the bridge namespace the relay can bind low ports as an unprivileged user.
    vec![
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
        acme_mount,
        "--env-file",
        ENV_FILE,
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
        "the relay did not authenticate; check the Subscriptions key, panel origin, subscription path and any temporary IP block"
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
    use std::io::Read;
    use std::os::fd::FromRawFd;
    use std::os::unix::process::CommandExt;
    use std::time::Instant;

    #[test]
    fn key_prompt_restores_terminal_on_entry_and_cancellation() {
        const CHILD: &str = "MIKAN_TEST_KEY_PROMPT";
        const KEY: &str = "mk_1234567890123456789012345678901234567890";
        let signals = crate::signals::cancellation_set();
        if let Some(mode) = std::env::var_os(CHILD) {
            // SAFETY: only the prompt's thread needs the CLI's unblocked starting mask.
            assert_eq!(unsafe { libc::pthread_sigmask(libc::SIG_UNBLOCK, &signals, std::ptr::null_mut()) }, 0);
            let result = read_key(true);
            if mode == "entry" {
                assert!(result.unwrap().trim() == KEY);
            } else {
                assert_eq!(result.unwrap_err().to_string(), "subscription key entry cancelled");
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
                .args(["--exact", "sub::tests::key_prompt_restores_terminal_on_entry_and_cancellation", "--nocapture"])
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
                while !output.ends_with(b"Mikan API key (Subscriptions): ") {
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
        let mount = format!("type=bind,src={ACME_DIR},dst={ACME_MOUNT}");
        let args = relay_args("mikan:ci", "sub.example", "", "https://panel.example:8443", "subscriptions", &mount);
        for pair in [
            ["--network", "bridge"],
            ["--publish", "80:80"],
            ["--publish", "443:443"],
            ["--pids-limit", "64"],
            ["--memory", "512m"],
            ["--mount", mount.as_str()],
            ["--log-driver", "json-file"],
            ["--log-opt", "max-size=10m"],
            ["--log-opt", "max-file=3"],
            ["--cap-drop", "ALL"],
            ["--security-opt", "no-new-privileges:true"],
            ["--env-file", ENV_FILE],
            ["-domain", "sub.example"],
            ["-data", "/data/acme"],
        ] {
            assert!(args.windows(2).any(|window| window == pair), "{pair:?}");
        }
        assert!(args.contains(&"--read-only"));
        assert!(!args.contains(&"-http"));
        assert!(!args.contains(&"--privileged"));
    }

    #[test]
    fn update_keeps_the_old_container_until_https_passes() {
        let mut commands = Vec::new();
        let result = replace_relay(
            &["create"],
            true,
            |args| {
                commands.push(args.join(" "));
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
                "rm -f mikan-sub",
                "rename mikan-sub-before-update mikan-sub",
                "start mikan-sub",
            ]
        );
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
