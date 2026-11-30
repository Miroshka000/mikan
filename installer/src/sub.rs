//! The external subscription relay mode of the host installer.

use std::fs::{self, DirBuilder, OpenOptions};
use std::io::Write;
use std::os::unix::fs::DirBuilderExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail, ensure};

use crate::setup::Options;
use crate::system::{self, Proto, run_quiet};
use crate::{acme, config, docker, lock, net, release};

const CONTAINER: &str = "mikan-sub";
const STATE: &str = "/etc/mikan-sub";
const WEBROOT: &str = "/var/www/mikan-sub";
const PORT: u16 = 18080;

pub fn install(opts: &Options) -> Result<()> {
    ensure!(system::is_root(), "run mikan install --sub with sudo");
    let domain = opts.domain.as_deref().context("--sub needs --domain")?.trim().to_ascii_lowercase();
    ensure!(net::valid_domain(&domain), "--domain must be a DNS name");
    let upstream = opts.sub_upstream.as_deref().context("--sub needs --sub-upstream")?;
    let origin = upstream.parse::<ureq::http::Uri>().context("invalid --sub-upstream")?;
    ensure!(
        origin.scheme_str() == Some("https")
            && origin.host().is_some()
            && !upstream.contains('@')
            && origin.path() == "/"
            && origin.query().is_none(),
        "--sub-upstream must be the panel's HTTPS origin with no path"
    );
    let path = opts.sub_path.as_deref().context("--sub needs --sub-path")?;
    ensure!(
        (8..=64).contains(&path.len()) && path.bytes().all(|b| b.is_ascii_alphanumeric() || b"_-".contains(&b)),
        "--sub-path must be the first segment of a subscription link"
    );
    let version = opts.sub_release.as_deref().unwrap_or_else(|| crate::version());
    let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
    run_quiet("docker", &["info"]).context("a running Docker installation is required")?;
    ensure!(
        Path::new(STATE).symlink_metadata().is_err() && !system::succeeds("docker", &["container", "inspect", CONTAINER]),
        "mikan-sub is already present; inspect its configuration before trying a new install"
    );
    for port in [80, 443, PORT] {
        if let Some(owner) = system::port_owner(port, Proto::Tcp)
            && (port == PORT || owner != "nginx")
        {
            bail!("TCP port {port} is already held by {owner}");
        }
    }
    let site = acme::new_nginx_site(&domain)?;
    let token = match std::env::var("MIKAN_SUB_TOKEN") {
        Ok(token) => token,
        Err(_) if !opts.yes => prompt("Mikan API key (Subscriptions): ")?,
        Err(_) => bail!("set MIKAN_SUB_TOKEN when running --sub with --yes"),
    };
    ensure!(
        token.strip_prefix("mk_").is_some_and(|s| s.len() == 40 && s.bytes().all(|b| b.is_ascii_alphanumeric())),
        "invalid Subscriptions API key format"
    );
    check_key(upstream.trim_end_matches('/'), path, &token)?;
    crate::out("The panel accepted the subscription key.");

    let cert = format!("/etc/letsencrypt/live/{domain}");
    let chain = format!("{cert}/fullchain.pem");
    let key_file = format!("{cert}/privkey.pem");
    let usable_cert = Path::new(&chain).is_file()
        && Path::new(&key_file).is_file()
        && system::succeeds("openssl", &["x509", "-checkend", "0", "-noout", "-in", &chain]);
    let email = if usable_cert {
        None
    } else {
        run_quiet("certbot", &["--version"]).context("Certbot is required to issue a certificate")?;
        let email = match opts.email.clone() {
            Some(email) => email,
            None if !opts.yes => prompt("Email for Let's Encrypt: ")?,
            None => bail!("pass --email when a certificate is needed and --yes is set"),
        };
        ensure!(net::valid_email(&email), "enter an email address for Let's Encrypt");
        Some(email)
    };
    let image = release::at_version(version)?.reference();
    crate::out(&format!("Pulling the signed release image for mikan {version}."));
    docker::pull(&image, |_| {})?;

    let critical = crate::signals::critical();
    DirBuilder::new().mode(0o700).create(STATE)?;
    let mut install = Pending { site, wrote_site: false, container: false, done: false };
    config::write_private(Path::new(STATE).join("relay.env").as_path(), format!("MIKAN_SUB_TOKEN={token}\n").as_bytes())?;
    drop(token);
    run_quiet(
        "docker",
        &[
            "create",
            "--name",
            CONTAINER,
            "--restart",
            "unless-stopped",
            "--network",
            "host",
            "--read-only",
            "--cap-drop",
            "ALL",
            "--security-opt",
            "no-new-privileges:true",
            "--env-file",
            "/etc/mikan-sub/relay.env",
            "--entrypoint",
            "/usr/local/bin/mikan-sub",
            &image,
            "-http",
            "-listen",
            &format!("127.0.0.1:{PORT}"),
            "-upstream",
            upstream,
            "-path",
            path,
            "-trusted-proxies",
            "127.0.0.1/32",
        ],
    )?;
    install.container = true;
    run_quiet("docker", &["start", CONTAINER])?;

    fs::create_dir_all(format!("{WEBROOT}/.well-known/acme-challenge"))?;
    let mut site = OpenOptions::new().write(true).create_new(true).open(&install.site)?;
    install.wrote_site = true;
    write!(
        site,
        "server {{\n    listen 80;\n    server_name {domain};\n    access_log off;\n    location ^~ /.well-known/acme-challenge/ {{ root {WEBROOT}; }}\n    location / {{ return 301 https://{domain}$request_uri; }}\n}}\n"
    )?;
    if let Some(email) = email {
        reload()?;
        run_quiet(
            "certbot",
            &[
                "certonly",
                "--webroot",
                "-w",
                WEBROOT,
                "--cert-name",
                &domain,
                "-d",
                &domain,
                "--email",
                &email,
                "--agree-tos",
                "--non-interactive",
                "--deploy-hook",
                "nginx -t && nginx -s reload",
            ],
        )
        .context("certificate issuance failed; check the domain's A record and TCP port 80")?;
    }
    writeln!(
        site,
        "server {{
    listen 443 ssl;
    server_name {domain};
    ssl_certificate {chain};
    ssl_certificate_key {key_file};
    access_log off;
    location / {{
        proxy_pass http://127.0.0.1:{PORT};
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto https;
        proxy_set_header X-Forwarded-For $remote_addr;
    }}
}}"
    )?;
    reload()?;
    ensure!(local_status(&domain, &format!("/{path}/tg"))? == "200", "the new HTTPS subscription endpoint did not return HTTP 200");
    install.done = true;
    drop(critical);
    crate::out(&format!("HTTPS and the relay are working locally on {domain}."));

    if !opts.yes
        && let Ok(sample) = prompt("Test subscription URL from this panel (Enter to skip): ")
        && !sample.is_empty()
    {
        let token = sample
            .split_once("://")
            .and_then(|(_, rest)| rest.split_once('/'))
            .map(|(_, p)| p)
            .and_then(|p| p.strip_prefix(&format!("{path}/")));
        if let Some(token) = token.filter(|s| s.len() == 24 && s.bytes().all(|b| b.is_ascii_alphanumeric())) {
            match local_status(&domain, &format!("/{path}/{token}/info")) {
                Ok(code) if code == "200" => {
                    crate::out("Test subscription verified on this server.");
                    return Ok(());
                }
                Ok(code) => crate::out(&format!("The test subscription returned HTTP {code}.")),
                Err(_) => crate::out("Could not reach the test subscription over HTTPS."),
            }
        } else {
            crate::out("The test link does not match the subscription path.");
        }
    }
    crate::out("Verify a test subscription before switching client links.");
    Ok(())
}

fn prompt(label: &str) -> Result<String> {
    let script = r#"IFS= read -rs -p "$1" value </dev/tty || exit 1; printf '\n' >/dev/tty; printf '%s' "$value""#;
    let out = Command::new("bash").args(["-c", script, "mikan", label]).stderr(Stdio::inherit()).output()?;
    ensure!(out.status.success(), "an interactive terminal is required");
    Ok(String::from_utf8(out.stdout)?.trim().to_owned())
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

fn local_status(domain: &str, path: &str) -> Result<String> {
    let mut child = Command::new("curl")
        .args([
            "-q",
            "-s",
            "--noproxy",
            "*",
            "--resolve",
            &format!("{domain}:443:127.0.0.1"),
            "--retry",
            "2",
            "--retry-connrefused",
            "--max-time",
            "15",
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
    // For a real test subscription, the URL contains the user's token. Keep it out of argv.
    writeln!(child.stdin.take().context("curl stdin")?, "url = \"https://{domain}{path}\"")?;
    let out = child.wait_with_output()?;
    ensure!(out.status.success(), "local HTTPS verification failed");
    Ok(String::from_utf8(out.stdout)?)
}

fn reload() -> Result<()> {
    run_quiet("nginx", &["-t"])?;
    run_quiet("nginx", &["-s", "reload"])
}

struct Pending {
    site: PathBuf,
    wrote_site: bool,
    container: bool,
    done: bool,
}

impl Drop for Pending {
    fn drop(&mut self) {
        if self.done {
            return;
        }
        if self.wrote_site {
            let _ = fs::remove_file(&self.site);
            let _ = reload();
        }
        if self.container {
            let _ = run_quiet("docker", &["rm", "-f", CONTAINER]);
        }
        let _ = fs::remove_file(Path::new(STATE).join("relay.env"));
        let _ = fs::remove_dir(STATE);
    }
}
