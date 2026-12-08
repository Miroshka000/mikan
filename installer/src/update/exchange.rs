//! What the panel, or a node's container, and this command tell each other through the
//! update directory (data/panel/update, data/node/update): the request, the status the panel
//! shows, and the policy with its channel. Everything read from there is the container's,
//! so it is small plain-file data taken through panelfs and trusted with nothing more.

use std::path::Path;

use anyhow::{Context, Result};
use serde::Serialize;

use crate::DIR;
use crate::hostreq::{self, Taken};
use crate::ops::Install;
use crate::panelfs::Dir;
use crate::release::{self, Channel};
use crate::{clock, text};

/// The directory the panel's container, or a node's, owns for this (below /opt/mikan).
fn update_rel(node: bool) -> &'static str {
    if node { "data/node/update" } else { "data/panel/update" }
}

/// Where the panel and the host updater talk; the panel sees it as /data/panel/update. A
/// node's is /data/node/update.
pub(super) fn update_dir(node: bool, create: bool) -> Result<Option<Dir>> {
    Dir::open(Path::new(DIR), update_rel(node), create)
}

/// How the update stands, as the panel shows it.
#[derive(Clone, Copy, Serialize, Debug, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub(super) enum Phase {
    Running,
    Ok,
    Failed,
}

/// Tells the panel how the update went; a node's panel reads it through the node API.
pub(super) fn report(install: &Install, phase: Phase, version: &str, from: &str, error: &str) {
    let body = status(phase, version, from, error);
    let sent = update_dir(install.node, true).and_then(|d| {
        d.with_context(|| format!("{} is not there", update_rel(install.node)))?.write("status.json", body.as_bytes(), 0o644)
    });
    if let Err(e) = sent {
        crate::warn(&format!("mikan: cannot tell the panel how the update went: {e:#}"));
    }
}

/// The most of status.json a node reads for its panel (internal/node: maxUpdateStatus); a
/// larger file is no status at all.
const STATUS_MAX: usize = 16 << 10;

/// status.json, with the error cut between characters until the whole fits STATUS_MAX: an
/// error of any length from any command (the panel shows its first line).
fn status(phase: Phase, version: &str, from: &str, error: &str) -> String {
    let at = clock::rfc3339();
    let mut keep = error.len();
    loop {
        let error = text::head(error, keep);
        let body = serde_json::json!({"state": phase, "version": version, "from": from, "error": error, "at": at}).to_string();
        if body.len() <= STATUS_MAX || error.is_empty() {
            return body;
        }
        // In proportion, and by a byte at least: JSON writes some characters longer.
        keep = (error.len() * STATUS_MAX / body.len()).min(error.len() - 1);
    }
}

/// Whether the daily check may update: a node asks its .env, and only an explicit
/// MIKAN_AUTO_UPDATE=1 there lets it move ahead of its panel (it follows the panel
/// otherwise); a panel asks its policy file.
pub(super) fn auto_on(install: &Install) -> bool {
    if install.node {
        return install.config.get("MIKAN_AUTO_UPDATE") == Some("1");
    }
    policy_on()
}

/// Whether the panel's settings turned automatic updates on, for the menu.
pub fn policy_on() -> bool {
    update_dir(false, false).ok().flatten().and_then(|d| d.read("policy.json", 4096).ok().flatten()).is_some_and(|b| policy_says_on(&b))
}

fn policy_says_on(data: &[u8]) -> bool {
    serde_json::from_slice::<serde_json::Value>(data).is_ok_and(|v| v["auto"] == true)
}

/// The channel of releases this server takes. A node has no panel on its host: its .env
/// says (MIKAN_UPDATE_CHANNEL), stable unless it says beta. A panel's comes from the
/// panel's policy file, which the panel writes and so is not trusted with more than the
/// two exact words: anything else there, or no file, is stable.
pub fn channel(install: &Install) -> Channel {
    if install.node {
        return install.config.get("MIKAN_UPDATE_CHANNEL").and_then(Channel::parse).unwrap_or(Channel::Stable);
    }
    update_dir(false, false)
        .ok()
        .flatten()
        .and_then(|d| d.read("policy.json", 4096).ok().flatten())
        .map_or(Channel::Stable, |b| policy_channel(&b))
}

fn policy_channel(data: &[u8]) -> Channel {
    serde_json::from_slice::<serde_json::Value>(data)
        .ok()
        .and_then(|v| v.get("channel").and_then(|c| c.as_str()).and_then(Channel::parse))
        .unwrap_or(Channel::Stable)
}

/// This server's channel; stable on a server mikan is not installed on yet.
pub fn channel_here() -> Channel {
    Install::load().map_or(Channel::Stable, |i| channel(&i))
}

/// What the panel, or a node's container, put at update/request.
#[derive(Debug, PartialEq, Eq)]
pub(super) enum Asked {
    Nothing,
    /// The panel's Update button: the newest release.
    Update,
    /// This release and no further: the one a node's panel asked for, or the one the panel's
    /// own page showed when its Update button was pressed.
    Version(String),
    /// The adapters ({"do": "addons"}), not an update.
    Addons,
    /// Not a request: a link, a directory, a FIFO, a file of a size nobody writes, or
    /// (for a node) one that does not name a release version.
    Garbage(String),
}

/// Takes the request: whatever it is, it goes first, so the unit that watches for it does
/// not fire again and again. node says whose request it is: a node's must name a release,
/// {"version": "X"}, the only thing taken from it, and is nothing else; the panel's is any
/// small file except the adapters' {"do": "addons"}, and the release it names, when it names
/// a valid one, is the one its page showed.
pub(super) fn take_request(dir: &Dir, node: bool) -> Result<Asked> {
    Ok(match hostreq::take_file(dir)? {
        Taken::Bytes(data) if node => match requested_version(&data) {
            Ok(v) => Asked::Version(v),
            Err(why) => Asked::Garbage(why),
        },
        Taken::Bytes(data) => match serde_json::from_slice::<serde_json::Value>(&data) {
            Ok(v) if v["do"] == "addons" => Asked::Addons,
            _ => requested_version(&data).map_or(Asked::Update, Asked::Version),
        },
        Taken::Nothing => Asked::Nothing,
        Taken::Bad(why) => Asked::Garbage(why),
    })
}

/// The release version a node's request names: {"version": "X"} with X a version of a
/// release, nothing else of it is read.
fn requested_version(data: &[u8]) -> std::result::Result<String, String> {
    let v: serde_json::Value = serde_json::from_slice(data).map_err(|e| format!("not JSON ({e})"))?;
    let version = v.as_object().and_then(|o| o.get("version")).and_then(|x| x.as_str()).ok_or("no version in it")?;
    if !release::valid_version(version) {
        return Err("the version is not a release version".into());
    }
    Ok(version.to_owned())
}

/// update/ itself may be what the panel (or a node) replaced (a link, a file): the request
/// inside it would stay for ever and the path unit would start this command again and
/// again. The stand-in goes; the panel makes its directory again.
pub(super) fn clear_update_dir(node: bool, say: &mut dyn FnMut(&str)) {
    let rel = update_rel(node);
    let Ok(Some(owner)) = Dir::open(Path::new(DIR), rel.trim_end_matches("/update"), false) else { return };
    if owner.exists("update") {
        match owner.discard("update") {
            Ok(()) => say(&format!("{rel} was not a directory: removed it")),
            Err(e) => say(&format!("cannot remove {rel}: {e:#}")),
        }
    }
}

/// Whether the status the panel reads is an ending (ok, failed): the upgraded command an
/// update handed over to has told it how it went, in its own words.
pub(super) fn status_ended(node: bool) -> bool {
    update_dir(node, false)
        .ok()
        .flatten()
        .and_then(|d| d.read("status.json", 64 << 10).ok().flatten())
        .and_then(|b| serde_json::from_slice::<serde_json::Value>(&b).ok())
        .is_some_and(|v| v["state"] == "ok" || v["state"] == "failed")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::Config;
    use crate::testdir::tmpdir;
    use std::fs;
    use std::os::unix::fs::symlink;

    fn open(d: &Path) -> Dir {
        Dir::open(d, ".", false).unwrap().unwrap()
    }

    // The panel's Update button writes {"at": …} and the release its page showed; its adapters
    // write {"do": "addons"}. A version that is not one is no version.
    #[test]
    fn the_panels_requests() {
        let d = tmpdir("requests");
        let dir = open(&d);
        assert_eq!(take_request(&dir, false).unwrap(), Asked::Nothing);
        for (body, want) in [
            (r#"{"at":"2026-10-01T00:00:00Z"}"#, Asked::Update),
            (r#"{"at":"2026-10-01T00:00:00Z","version":"0.5.1.1-rc.9"}"#, Asked::Version("0.5.1.1-rc.9".into())),
            (r#"{"at":"2026-10-01T00:00:00Z","version":"latest"}"#, Asked::Update),
            (r#"{"do":"addons"}"#, Asked::Addons),
            ("not json", Asked::Update),
        ] {
            fs::write(d.join("request"), body).unwrap();
            assert_eq!(take_request(&dir, false).unwrap(), want, "{body}");
            assert!(!d.join("request").exists(), "the request must go at once");
        }
        fs::remove_dir_all(&d).unwrap();
    }

    // What the panel may plant instead of a request: it is removed and logged, never
    // followed, never waited for, and the next look finds nothing (so the path unit that
    // watches the file has nothing to fire on).
    #[test]
    fn a_planted_request_is_removed_not_obeyed() {
        planted_request(false);
    }

    // A node's container plants the same things in its own directory, and its request is
    // read the same way.
    #[test]
    fn a_planted_node_request_is_removed_not_obeyed() {
        planted_request(true);
    }

    fn planted_request(node: bool) {
        let d = tmpdir(if node { "planted-node" } else { "planted" });
        let dir = open(&d);
        let secret = d.join("secret");
        fs::write(&secret, "root's").unwrap();
        type Plant<'a> = Box<dyn Fn(&Path) + 'a>;
        let plant: [(&str, Plant<'_>); 5] = [
            ("a directory", Box::new(|p| fs::create_dir_all(p.join("inner")).unwrap())),
            ("a link", Box::new(|p| symlink(d.join("secret"), p).unwrap())),
            ("a link to /dev/zero", Box::new(|p| symlink("/dev/zero", p).unwrap())),
            (
                "a FIFO",
                Box::new(|p| {
                    rustix::fs::mknodat(rustix::fs::CWD, p, rustix::fs::FileType::Fifo, rustix::fs::Mode::from_raw_mode(0o600), 0).unwrap()
                }),
            ),
            ("a big file", Box::new(|p| fs::write(p, vec![b'x'; 1 << 20]).unwrap())),
        ];
        for (what, make) in plant {
            let p = d.join("request");
            make(&p);
            let got = take_request(&dir, node).unwrap();
            assert!(matches!(got, Asked::Garbage(_)), "{what}: {got:?}");
            assert!(fs::symlink_metadata(&p).is_err(), "{what} stayed");
            assert_eq!(take_request(&dir, node).unwrap(), Asked::Nothing, "{what}: it is looked at again");
        }
        assert_eq!(fs::read_to_string(&secret).unwrap(), "root's");
        fs::remove_dir_all(&d).unwrap();
    }

    // Reports are plain files for the panel, written through the directory handle: a link
    // at status.json is replaced, and the contract's field names are what the panel reads.
    #[test]
    fn the_report_is_written_for_the_panel_and_replaces_a_link() {
        let d = tmpdir("report");
        let target = d.join("etc-passwd");
        fs::write(&target, "root:x:0:0").unwrap();
        symlink(&target, d.join("status.json")).unwrap();
        let dir = open(&d);
        dir.write("status.json", status(Phase::Failed, "0.4.4", "0.4.3", "x").as_bytes(), 0o644).unwrap();
        assert_eq!(fs::read_to_string(&target).unwrap(), "root:x:0:0", "the link's target stays");
        let v: serde_json::Value = serde_json::from_slice(&fs::read(d.join("status.json")).unwrap()).unwrap();
        assert_eq!((v["state"].as_str(), v["from"].as_str(), v["error"].as_str()), (Some("failed"), Some("0.4.3"), Some("x")));
        for p in [Phase::Running, Phase::Ok] {
            assert!(serde_json::to_string(&p).unwrap().chars().all(|c| c == '"' || c.is_ascii_lowercase()));
        }
        // the panel's Go side reads these names
        let go = fs::read_to_string("../internal/panel/updates/updates.go").unwrap();
        for tag in ["`json:\"state\"", "`json:\"version\"`", "`json:\"from\"`", "`json:\"error\"`", "`json:\"at\""] {
            assert!(go.contains(tag), "the panel has no {tag}");
        }
        assert!(go.contains("enum:\"running,ok,failed\""));
        // and the node's, which carries the same file in its health
        let node = fs::read_to_string("../internal/nodeapi/types.go").unwrap();
        for tag in ["`json:\"state\"", "`json:\"version\"`", "`json:\"from\"`", "`json:\"error,omitempty\"`", "`json:\"at\""] {
            assert!(node.contains(tag), "the node has no {tag}");
        }
        assert!(node.contains("enum:\"running,ok,failed\""));
        fs::remove_dir_all(&d).unwrap();
    }

    // A node gives its panel status.json of STATUS_MAX bytes at most: an error of any length,
    // control characters that JSON writes six bytes long included, is cut to fit, between
    // characters, and keeps its start (the panel shows the first line).
    #[test]
    fn the_status_fits_what_a_node_reads() {
        let node = fs::read_to_string("../internal/node/update.go").unwrap();
        assert!(node.contains("maxUpdateStatus = 16 << 10"), "the node reads another size");
        for error in ["ошибка \"x\"\n".repeat(10_000), "\u{1}".repeat(20_000), "y".repeat(STATUS_MAX)] {
            let body = status(Phase::Failed, "0.5.2.1", "0.5.2.0", &error);
            assert!(body.len() <= STATUS_MAX, "{} bytes", body.len());
            let v: serde_json::Value = serde_json::from_str(&body).unwrap();
            let kept = v["error"].as_str().unwrap();
            assert!(kept.len() > STATUS_MAX / 8 && error.starts_with(kept), "{} bytes kept", kept.len());
        }
    }

    // The node's request is {"version": "X"} with X a release version, and nothing else of
    // it is read; whatever else is in the file, it is gone at once.
    #[test]
    fn a_nodes_request_names_a_release_and_nothing_else() {
        let d = tmpdir("node-requests");
        let dir = open(&d);
        let ask = |body: &str| {
            fs::write(d.join("request"), body).unwrap();
            let got = take_request(&dir, true).unwrap();
            assert!(!d.join("request").exists(), "{body}: the request must go at once");
            got
        };
        assert_eq!(take_request(&dir, true).unwrap(), Asked::Nothing);
        for ok in ["0.5.0.2", "0.5.0.2-rc.1", "1.2.3", "0.4.5"] {
            assert_eq!(ask(&format!(r#"{{"version":"{ok}"}}"#)), Asked::Version(ok.into()));
        }
        assert_eq!(ask(r#"{"version":"0.5.0.2","image":"evil/image@sha256:0","url":"http://evil"}"#), Asked::Version("0.5.0.2".into()));
        let long = format!(r#"{{"version":"0.5.0.2-{}"}}"#, "x".repeat(80));
        for bad in [
            "",
            "not json",
            "[]",
            "null",
            r#""0.5.0.2""#,
            "{}",
            r#"{"version":null}"#,
            r#"{"version":5}"#,
            r#"{"version":["0.5.0.2"]}"#,
            r#"{"version":""}"#,
            r#"{"version":"dev"}"#,
            r#"{"version":"v0.5.0.2"}"#,
            r#"{"version":"latest"}"#,
            r#"{"version":"0.5.0.2 "}"#,
            r#"{"version":"0.5.0.2\n"}"#,
            r#"{"version":"0.5"}"#,
            r#"{"version":"0.5.0.2.1"}"#,
            r#"{"version":"0.5.0.2/../x"}"#,
            r#"{"version":"ghcr.io/x/y@sha256:aa"}"#,
            r#"{"at":"2026-10-04T00:00:00Z"}"#,
            r#"{"do":"addons"}"#,
            long.as_str(),
        ] {
            assert!(matches!(ask(bad), Asked::Garbage(_)), "{bad}");
        }
        let big = format!(r#"{{"version":"0.5.0.2","pad":"{}"}}"#, "x".repeat(8192));
        assert!(matches!(ask(&big), Asked::Garbage(_)), "larger than any request");
        fs::remove_dir_all(&d).unwrap();
    }

    // Each side talks in the directory its container owns; the directory above it is what a
    // stand-in for it is cleared from (clear_update_dir).
    #[test]
    fn a_nodes_directory_is_not_the_panels() {
        assert_eq!(update_rel(false), "data/panel/update");
        assert_eq!(update_rel(true), "data/node/update");
        assert_eq!(update_rel(true).trim_end_matches("/update"), "data/node");
        assert_eq!(update_rel(false).trim_end_matches("/update"), "data/panel");
    }

    // The panel writes the channel; only the two exact words get through, and nothing the
    // panel plants instead of the file (a link, a FIFO, a huge file) is followed or waited for.
    #[test]
    fn the_channel_from_the_panel_is_untrusted() {
        for (body, want) in [
            (r#"{"auto":true,"channel":"beta"}"#, Channel::Beta),
            (r#"{"auto":true,"channel":"stable"}"#, Channel::Stable),
            (r#"{"auto":true}"#, Channel::Stable),
            (r#"{"channel":"Beta"}"#, Channel::Stable),
            (r#"{"channel":"beta "}"#, Channel::Stable),
            (r#"{"channel":["beta"]}"#, Channel::Stable),
            (r#"{"channel":true}"#, Channel::Stable),
            (r#"{"channel":"nightly"}"#, Channel::Stable),
            (r#"{"channel":"stable","channel":"beta"}"#, Channel::Beta),
            ("not json", Channel::Stable),
            ("", Channel::Stable),
        ] {
            assert_eq!(policy_channel(body.as_bytes()), want, "{body}");
        }
        let d = tmpdir("channel");
        let dir = open(&d);
        let read = |dir: &Dir| dir.read("policy.json", 4096).ok().flatten().map_or(Channel::Stable, |b| policy_channel(&b));
        fs::write(d.join("beta.json"), r#"{"channel":"beta"}"#).unwrap();
        symlink(d.join("beta.json"), d.join("policy.json")).unwrap();
        assert_eq!(read(&dir), Channel::Stable, "a link is no policy");
        fs::remove_file(d.join("policy.json")).unwrap();
        fs::write(d.join("policy.json"), format!(r#"{{"channel":"beta","x":"{}"}}"#, "x".repeat(8192))).unwrap();
        assert_eq!(read(&dir), Channel::Stable, "a file larger than the panel writes");
        fs::remove_file(d.join("policy.json")).unwrap();
        rustix::fs::mknodat(rustix::fs::CWD, d.join("policy.json"), rustix::fs::FileType::Fifo, rustix::fs::Mode::from_raw_mode(0o600), 0)
            .unwrap();
        assert_eq!(read(&dir), Channel::Stable, "a FIFO is not waited for");
        fs::remove_file(d.join("policy.json")).unwrap();
        fs::write(d.join("policy.json"), r#"{"auto":false,"channel":"beta"}"#).unwrap();
        assert_eq!(read(&dir), Channel::Beta);
        fs::remove_dir_all(&d).unwrap();
    }

    // A node has no panel: its .env says, stable unless it says beta exactly.
    #[test]
    fn a_node_takes_its_channel_from_its_env() {
        let node = |env: &str| Install { config: Config::from_env_text("x", &format!("MIKAN_MODE=node\n{env}")).unwrap(), node: true };
        assert_eq!(channel(&node("")), Channel::Stable);
        assert_eq!(channel(&node("MIKAN_UPDATE_CHANNEL=beta\n")), Channel::Beta);
        assert_eq!(channel(&node("MIKAN_UPDATE_CHANNEL=Beta\n")), Channel::Stable);
    }

    #[test]
    fn auto_update_only_follows_the_policy_file() {
        let d = tmpdir("policy");
        fs::write(d.join("policy.json"), r#"{"auto": true}"#).unwrap();
        let dir = open(&d);
        let on = |dir: &Dir| {
            dir.read("policy.json", 4096)
                .ok()
                .flatten()
                .and_then(|b| serde_json::from_slice::<serde_json::Value>(&b).ok())
                .is_some_and(|v| v["auto"] == true)
        };
        assert!(on(&dir));
        fs::remove_file(d.join("policy.json")).unwrap();
        symlink("/etc/hostname", d.join("policy.json")).unwrap();
        assert!(!on(&dir), "a link is no policy");
        fs::remove_dir_all(&d).unwrap();
    }
}
