//! What an image says of itself (its version, a node's API port and host), asked in a
//! sandbox: no network, no capabilities, nothing of the host, and a time limit.

use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Result, bail};

use crate::docker;

/// How an image is run before the server has decided to use it: it is code from a
/// registry, so no network, no capabilities but the one its binary needs, a read-only root,
/// the panel's user and small limits.
const SANDBOX: [&str; 17] = [
    "run",
    "--rm",
    "--network",
    "none",
    "--cap-drop",
    "ALL",
    // The image's binary carries a file capability (it binds low ports): with an empty
    // bounding set the kernel refuses to run it at all (the compose files do the same).
    "--cap-add",
    "NET_BIND_SERVICE",
    "--security-opt",
    "no-new-privileges:true",
    "--read-only",
    "--user",
    "65532:65532",
    "--pids-limit",
    "64",
    "--memory",
    "128m",
];

fn sandboxed() -> Command {
    let mut cmd = Command::new("docker");
    cmd.args(SANDBOX).stdin(Stdio::null());
    cmd
}

/// How long a sandboxed run of a pulled image may take: it starts and prints one line.
const SANDBOX_LIMIT: Duration = Duration::from_secs(120);

/// The version the image reports.
pub fn image_version(image: &str) -> Result<String> {
    let mut cmd = sandboxed();
    cmd.args([image, "version"]);
    let out = docker::output_within(cmd, SANDBOX_LIMIT)?;
    let v = String::from_utf8_lossy(&out.stdout).trim().to_owned();
    if !out.status.success() || v.is_empty() {
        bail!("the image does not start: {}", String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(v)
}

/// The node's address as the panel has it, from the join key; None for a key of an older
/// panel, or an image that does not tell.
pub(super) fn node_host(image: &str, key: &str) -> Option<String> {
    let mut cmd = sandboxed();
    cmd.env("MIKAN_NODE_JOIN", key).args(["-e", "MIKAN_NODE_JOIN", "--entrypoint", "/usr/local/bin/mikan-node", image, "key-host"]);
    let out = docker::output_within(cmd, SANDBOX_LIMIT).ok()?;
    let host = String::from_utf8_lossy(&out.stdout).trim().to_owned();
    (out.status.success() && !host.is_empty() && !host.contains(char::is_whitespace)).then_some(host)
}

/// The image checks a node's join key and names the port the panel will connect to. The
/// key goes through the environment, not the command line.
pub fn node_port(image: &str, key: &str) -> Result<u16> {
    let mut cmd = sandboxed();
    cmd.env("MIKAN_NODE_JOIN", key).args(["-e", "MIKAN_NODE_JOIN", "--entrypoint", "/usr/local/bin/mikan-node", image, "key-port"]);
    let out = docker::output_within(cmd, SANDBOX_LIMIT)?;
    let port = String::from_utf8_lossy(&out.stdout).trim().parse().ok();
    match port {
        Some(p) if out.status.success() => Ok(p),
        _ => bail!("the join key does not fit: copy it from the panel's Servers page again"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // An image from a registry runs with nothing it does not need; the one capability is
    // what lets its setcap'd binary start (found by running it: without, exec fails).
    #[test]
    fn registry_images_run_in_a_sandbox() {
        let has = |pair: [&str; 2]| SANDBOX.windows(2).any(|w| w == pair);
        for pair in [
            ["--network", "none"],
            ["--cap-drop", "ALL"],
            ["--cap-add", "NET_BIND_SERVICE"],
            ["--user", "65532:65532"],
            ["--security-opt", "no-new-privileges:true"],
        ] {
            assert!(has(pair), "{pair:?}");
        }
        assert!(SANDBOX.contains(&"--read-only") && SANDBOX.contains(&"--rm"));
        assert!(SANDBOX.contains(&"--pids-limit") && SANDBOX.contains(&"--memory"));
        assert!(!SANDBOX.contains(&"--privileged"));
        let cmd = format!("{:?}", sandboxed());
        assert!(cmd.starts_with("\"docker\" \"run\""), "{cmd}");
    }
}
