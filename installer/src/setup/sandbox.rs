//! What an image says of itself (its version, a node's API port and host, the addon that is in it),
//! asked in a sandbox: no network, no capabilities, nothing of the host, and a time limit.

use std::process::{Command, Output, Stdio};
use std::time::Duration;

use anyhow::{Result, anyhow, bail};
use serde::Deserialize;

use crate::addon::v3::trust::strict::decode;
use crate::{docker, system, text};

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

/// What the image of an addon v3 says is in it, which the manifest its publisher signed says too.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct SelfCheck {
    pub r#ref: String,
    pub version: String,
    /// The range of the addon API it is made for.
    pub addon_api: String,
}

/// The argument an addon answers with a SelfCheck, as one line of JSON of at most so many bytes, and ends.
const SELF_CHECK: &str = "--mikan-self-check";
const SELF_CHECK_MAX: usize = 4 << 10;

/// The most of what an image has said that an error repeats.
const SAID_MAX: usize = 300;

/// Asks the image of an addon, which is on this server, what is in it.
pub fn self_check(image: &str) -> Result<SelfCheck> {
    let name = format!("mikan-self-check-{}", std::process::id());
    let mut cmd = sandboxed();
    // One that has gone since is not to be pulled here, where nothing watches the disk.
    cmd.args(["--pull", "never", "--name", &name, image, SELF_CHECK]);
    self_check_by(cmd, SANDBOX_LIMIT, || {
        // Whatever it answers: the error of the command says what happened.
        let _ = docker::run(&["rm", "-f", &name], docker::ASK_LIMIT);
    })
}

/// self_check by a command of so much time. The end of docker run does not end its container: stop does.
fn self_check_by(cmd: Command, limit: Duration, stop: impl FnOnce()) -> Result<SelfCheck> {
    let out = docker::output_within(cmd, limit).inspect_err(|_| stop())?;
    read_self_check(&out)
}

fn read_self_check(out: &Output) -> Result<SelfCheck> {
    if !out.status.success() || out.stdout.is_empty() {
        let said = String::from_utf8_lossy(&out.stderr);
        let why = system::last_line(&said).unwrap_or("it says nothing");
        bail!("the image does not say what is in it ({}): {}", out.status, shown(why));
    }
    let line = out.stdout.strip_suffix(b"\n").unwrap_or(&out.stdout);
    if line.contains(&b'\n') {
        bail!("the image says more than one line of what is in it");
    }
    decode(line, SELF_CHECK_MAX).map_err(|fault| anyhow!("what the image says is in it does not read: {}", shown(&fault.to_string())))
}

fn shown(said: &str) -> String {
    text::head(&text::plain(said), SAID_MAX).to_owned()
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

    /// What is made of the answer of an image that is this shell script, and whether its container is stopped.
    fn asked(script: &str, limit: Duration) -> (Result<SelfCheck>, bool) {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        let mut stopped = false;
        (self_check_by(cmd, limit, || stopped = true), stopped)
    }

    #[test]
    fn an_addon_says_what_is_in_its_image() {
        const LINE: &str = r#"{"ref":"getmikan/yookassa","version":"3.0.0","addon_api":">=3.0 <4"}"#;
        let limit = Duration::from_secs(20);
        let said = SelfCheck { r#ref: "getmikan/yookassa".into(), version: "3.0.0".into(), addon_api: ">=3.0 <4".into() };
        for script in [format!("echo '{LINE}'; echo noise >&2"), format!("printf %s '{LINE}'")] {
            let (check, stopped) = asked(&script, limit);
            assert_eq!((check.unwrap(), stopped), (said.clone(), false), "{script}");
        }
        for (script, why) in [
            (format!("echo '{LINE}'; echo '{LINE}'"), "more than one line"),
            (format!("echo '{LINE}'; exit 1"), "exit status: 1"),
            (
                "echo 'mikan: the manifest in the program: no ref' >&2".to_owned(),
                "(exit status: 0): mikan: the manifest in the program: no ref",
            ),
            ("true".to_owned(), "it says nothing"),
            (r#"echo '{"ref":"a/b","version":"3.0.0","addon_api":">=3.0","more":1}'"#.to_owned(), "does not read"),
            (r#"echo '{"ref":"a/b","version":"3.0.0"}'"#.to_owned(), "does not read"),
            (format!("echo '{LINE}'; head -c 5000 /dev/zero | tr '\\0' ' '"), "more than one line"),
            (format!("printf '%s%5000s' '{LINE}' ''"), "over its limit of 4096"),
            (r"printf '\033[2Jboom\n' >&2; exit 2".to_owned(), "(exit status: 2): [2Jboom"),
        ] {
            let (check, stopped) = asked(&script, limit);
            let e = format!("{:#}", check.unwrap_err());
            assert!(e.contains(why) && !stopped, "{script}: {e}");
        }
    }

    // The client that is killed for its time leaves the container at work.
    #[test]
    fn an_addon_that_does_not_answer_is_stopped() {
        let (check, stopped) = asked("exec sleep 30", Duration::from_millis(100));
        assert!(format!("{:#}", check.unwrap_err()).contains("did not finish"));
        assert!(stopped);
    }
}
