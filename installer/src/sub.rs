//! Install the external subscription relay with its own HTTPS listener.

use std::fs::{self, DirBuilder};
use std::io::{IsTerminal, Write};
use std::os::unix::fs::{DirBuilderExt, chown};
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail, ensure};

use crate::system::{self, Proto, run_quiet};
use crate::{config, docker, lock, net, ops, release};

const CONTAINER: &str = "mikan-sub";
const STATE: &str = "/etc/mikan-sub";
const ACME_DIR: &str = "/etc/mikan-sub/acme";
const ENV_FILE: &str = "/etc/mikan-sub/relay.env";
const REINSTALL: &str = "To reinstall, run 'docker rm -f mikan-sub' if the container exists, move /etc/mikan-sub to an unused backup path, then rerun the installer.";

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
    check_host()?;
    let interactive = std::io::stdin().is_terminal();
    let prompt = "Mikan API key (Subscriptions): ";
    let token = match std::env::var("MIKAN_SUB_TOKEN") {
        Ok(token) => token,
        Err(_) if interactive => rpassword::prompt_password(prompt).context("read the subscription key from the terminal")?,
        Err(_) => ops::read_install_input(prompt)?,
    };
    let token = token.trim();
    ensure!(valid_key(token), "paste a Subscriptions API key or set MIKAN_SUB_TOKEN");
    check_key(upstream, &opts.path, token)?;
    crate::out("The panel accepted the subscription key.");

    let email = match opts.email {
        Some(email) => email,
        None if interactive => ops::read_install_input("Email for Let's Encrypt (optional): ")?,
        None => String::new(),
    };
    let email = email.trim();
    ensure!(email.is_empty() || net::valid_email(email), "--email must be an email address");
    let image = release::at_version(version)?.reference();
    crate::out(&format!("Pulling the signed release image for mikan {version}."));
    docker::pull(&image, |_| {})?;
    start_relay(&image, &domain, email, upstream, &opts.path, token)?;

    verify(&domain, &format!("/{}/tg", opts.path)).with_context(|| {
        format!("mikan-sub remains running. Check DNS, TCP ports 80 and 443, and 'docker logs mikan-sub', then retry the subscription URL.\n{REINSTALL}")
    })?;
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

fn check_host() -> Result<()> {
    run_quiet("curl", &["--version"]).context("install curl to verify the relay over HTTPS")?;
    run_quiet("docker", &["info"]).context("a running Docker installation is required")?;
    ensure!(
        Path::new(STATE).symlink_metadata().is_err() && !system::succeeds("docker", &["container", "inspect", CONTAINER]),
        "mikan-sub is already present. Check 'docker logs mikan-sub' and try the subscription URL.\n{REINSTALL}"
    );
    for port in [80, 443] {
        if let Some(owner) = system::port_owner(port, Proto::Tcp) {
            bail!("TCP port {port} is already held by {owner}");
        }
    }
    Ok(())
}

fn start_relay(image: &str, domain: &str, email: &str, upstream: &str, path: &str, token: &str) -> Result<()> {
    let _critical = crate::signals::critical();
    DirBuilder::new().mode(0o700).create(STATE)?;
    let result = (|| {
        DirBuilder::new().mode(0o700).create(ACME_DIR)?;
        chown(ACME_DIR, Some(65532), Some(65532))?;
        config::write_private(Path::new(ENV_FILE), format!("MIKAN_SUB_TOKEN={token}\n").as_bytes())?;
        run_quiet("docker", &relay_args(image, domain, email, upstream, path))?;
        if let Err(e) = run_quiet("docker", &["start", CONTAINER]) {
            if run_quiet("docker", &["rm", "-f", CONTAINER]).is_err() {
                return Err(e.context("the failed container could not be removed; its configuration was kept"));
            }
            return Err(e);
        }
        Ok(())
    })();
    if result.is_err() && !system::succeeds("docker", &["container", "inspect", CONTAINER]) {
        let _ = fs::remove_file(ENV_FILE);
        let _ = fs::remove_dir(ACME_DIR);
        let _ = fs::remove_dir(STATE);
    }
    result
}

fn relay_args<'a>(image: &'a str, domain: &'a str, email: &'a str, upstream: &'a str, path: &'a str) -> Vec<&'a str> {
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
        "128m",
        "--mount",
        "type=bind,src=/etc/mikan-sub/acme,dst=/data/acme",
        "--env-file",
        ENV_FILE,
        "--entrypoint",
        "/usr/local/bin/mikan-sub",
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
        "/data/acme",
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
            ["--memory", "128m"],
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
}
