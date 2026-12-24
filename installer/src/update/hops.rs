//! How an update gets to its release: hop by hop through the releases that must come between,
//! never past the one asked for, and through the installer of the release when that one is
//! newer than this one.

use std::fs;
use std::process::Command;
use std::time::Duration;

use anyhow::{Result, bail};

use super::{Attempt, Target};
use crate::release::{self, Channel};
use crate::transition::confirm::Answer;
use crate::{host, lock, net};

/// How many releases one `mikan update` goes through at most, one after another.
const MAX_HOPS: u32 = 5;

/// Which hop of an update this command is (0 for the first): set by the update that
/// started it.
const HOP_ENV: &str = "MIKAN_UPDATE_HOP";

/// The release a hop chain asked for by the panel ends at: set by the update that started
/// it, so that no hop goes past it. A name, nothing else: the release is looked up in the
/// signed index again by each hop.
const UPTO_ENV: &str = "MIKAN_UPDATE_UPTO";

/// What this command was asked to stop at: the release the node's panel asked for, or the
/// one the hop that started this command was going to. Only a valid version counts.
pub(super) fn upto_from_env() -> Option<String> {
    std::env::var(UPTO_ENV).ok().filter(|v| release::valid_version(v))
}

/// What comes after a hop to a release that is not the newest one.
#[derive(Debug, PartialEq, Eq)]
enum After {
    /// The newest release is here: nothing more.
    Done,
    /// The next hop, with its number.
    Next(u32),
    /// As many hops as one update makes: the rest waits for the next one.
    Stop,
}

/// What comes after hop number hop, when newest is still ahead (None: it is not).
fn after_hop(newest: Option<&str>, hop: u32) -> After {
    match newest {
        None => After::Done,
        Some(_) if hop + 1 >= MAX_HOPS => After::Stop,
        Some(_) => After::Next(hop + 1),
    }
}

fn hop_number() -> u32 {
    std::env::var(HOP_ENV).ok().and_then(|v| v.parse().ok()).unwrap_or(0)
}

/// Goes on to the next release after a hop. The command on the disk does it: the newer one
/// when this hop replaced it, so a chain survives each handover to a newer installer. It
/// chooses again from the version now running, under this command's lock, and tells the
/// panel how it went itself.
pub(super) fn next_hop(newest: Option<&str>, daily: bool, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<()> {
    let hop = match after_hop(newest, hop_number()) {
        After::Done => return Ok(()),
        After::Stop => {
            let more = format!("mikan {} is out still: run mikan update again to go on.", newest.unwrap_or_default());
            say(&more);
            // The panel waits for the release it asked for: this is not the end it expects.
            if at.upto.is_some() {
                at.skipped = Some(more);
            }
            return Ok(());
        }
        After::Next(n) => n,
    };
    say(&format!("mikan {} runs; going on towards mikan {}.", at.version, newest.unwrap_or_default()));
    let mut child = Command::new(host::BIN);
    child.arg("update").env(lock::HELD_ENV, "1").env(HOP_ENV, hop.to_string());
    if let Some(upto) = &at.upto {
        child.env(UPTO_ENV, upto);
    }
    if daily {
        child.arg("--auto");
    }
    at.handed_off = true;
    if !child.status()?.success() {
        bail!("mikan {} runs, the update to the next release did not finish; retry mikan update", at.version);
    }
    Ok(())
}

/// Hands the update to the installer of the release when that one is newer than this one,
/// and tells whether it did (the update is over then: the new installer prepared the
/// infrastructure and ran it). An installer too old for the release, which could not be
/// upgraded, stops the update.
///
/// answer is what the admin has said of the addons that stop with the move to v3: the new installer does not
/// ask again.
pub(super) fn hand_off(target: &Target, daily: bool, answer: Answer, at: &mut Attempt, say: &mut dyn FnMut(&str)) -> Result<bool> {
    let Some(m) = &target.manifest else { return Ok(false) };
    if self_update(m, say) {
        // The new installer must prepare infrastructure before the image starts.
        // The signed image was already verified above; hand off under our lock.
        at.handed_off = true;
        let status = hand_off_command(&target.image, daily, answer).status()?;
        if !status.success() {
            bail!("the upgraded installer could not finish the update; retry mikan update");
        }
        return Ok(true);
    }
    if !m.min_installer.is_empty() && release::newer(&m.min_installer, crate::version()) {
        bail!(
            "this release requires installer {}; its verified upgrade failed. Run the signed one-line installer again before updating",
            m.min_installer
        );
    }
    Ok(false)
}

/// The new installer's run of the update to the image checked here: named by its flag, and
/// from /, so that nothing in the directory the admin ran this in is read for it. The new
/// installer is this one or newer (self_update never goes back), so it knows the flags.
fn hand_off_command(image: &str, daily: bool, answer: Answer) -> Command {
    let mut child = Command::new(host::BIN);
    child.args(["update", "--image", image]).env(lock::HELD_ENV, "1").current_dir("/");
    if daily {
        // so that it, too, leaves a move it has no room for to a later night
        child.arg("--auto");
    }
    child.args(answer.flags());
    child
}

/// What a request for the release upto means for a server running current.
#[derive(Debug, PartialEq, Eq)]
pub(super) enum Step {
    /// An older release: never.
    Refuse(String),
    /// It runs already.
    Already,
    Go,
}

pub(super) fn upto_step(current: &str, upto: &str) -> Step {
    if release::newer(current, upto) {
        Step::Refuse(format!("mikan {upto} is older than the mikan {current} this server runs: a server does not go back"))
    } else if release::newer(upto, current) {
        Step::Go
    } else {
        Step::Already
    }
}

/// The channel a request for upto is looked up in: the server's, and beta for a
/// pre-release, which the panel runs and the admin chose.
/// How often the index is read again for a release it does not list yet, and how long apart:
/// GitHub serves an old copy of index.json for a few minutes after a release, while the
/// panel that asked may already have the new one.
pub(super) const INDEX_TRIES: u32 = 4;
pub(super) const INDEX_WAIT: Duration = Duration::from_secs(15);

/// find, again after wait while the index refuses upto (an old copy of it), at most tries
/// times; the last refusal says what to do.
pub(super) fn retry_refused<T>(
    tries: u32,
    wait: &mut dyn FnMut(),
    say: &mut dyn FnMut(&str),
    upto: &str,
    mut find: impl FnMut() -> Result<T>,
) -> Result<T> {
    let mut left = tries.max(1);
    loop {
        left -= 1;
        match find() {
            Err(e) if release::refused(&e) && left > 0 => {
                say(&format!(
                    "The release index here does not list mikan {upto} yet: GitHub may still serve an old copy. Reading it again in {} s.",
                    INDEX_WAIT.as_secs()
                ));
                wait();
            }
            Err(e) if release::refused(&e) => {
                return Err(e.context(format!(
                    "GitHub still serves this server an old release index without mikan {upto}: press Update again in a few minutes"
                )));
            }
            r => return r,
        }
    }
}

pub(super) fn upto_channel(channel: Channel, upto: &str) -> Channel {
    if release::is_prerelease(upto) { Channel::Beta } else { channel }
}

/// Replaces this command with the release's installer when it differs; true when it did.
pub(super) fn self_update(m: &release::Manifest, say: &mut dyn FnMut(&str)) -> bool {
    let Some(asset) = m.installer() else { return false };
    // Never back to an older command: a release older than this one (a rollback of the
    // release, an old signed manifest served again, a build from a branch) is not an update.
    if release::newer(crate::version(), &m.version) {
        return false;
    }
    if fs::read(host::BIN).map(|b| release::sha256_hex(&b)).ok().as_deref() == Some(asset.sha256.as_str()) {
        return false;
    }
    let result = net::get(&asset.url, 64 << 20).and_then(|data| {
        if release::sha256_hex(&data) != asset.sha256 {
            bail!("the downloaded installer does not match the release manifest");
        }
        host::replace_bin(&data, Some(&m.version))
    });
    match result {
        Ok(()) => {
            say(&format!("The mikan command is {} now too.", m.version));
            true
        }
        Err(e) => {
            say(&format!("The mikan command stays as it is: {e:#}"));
            false
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::Config;
    use crate::ops::Install;
    use crate::update::exchange::auto_on;
    use crate::update::{Named, UpdateArgs};
    use std::path::Path;

    // A reference pinned to a digest is an image, whatever file of its name the current
    // directory holds: the hand-off ran `mikan update <reference>` in the admin's directory,
    // and a file /tmp/ghcr.io/…@sha256:<digest> anyone could make there was loaded instead of
    // the image whose signature was checked.
    #[test]
    fn a_pinned_image_is_never_a_file() {
        use clap::Parser;
        let d = std::env::temp_dir().join(format!("update-named-{}", std::process::id()));
        let _ = fs::remove_dir_all(&d);
        fs::create_dir_all(d.join("ghcr.io/miroshka000")).unwrap();
        let pinned = d.join("ghcr.io/miroshka000/mikan@sha256:ab12").display().to_string();
        let archive = d.join("mikan.tar.gz").display().to_string();
        for f in [&pinned, &archive] {
            fs::write(f, "a file").unwrap();
        }
        let target = |t: &str| UpdateArgs { target: Some(t.to_owned()), ..Default::default() };
        assert_eq!(target(&pinned).named(), Some(Named::Image(pinned.as_str())), "a file of the reference's name is not read");
        assert_eq!(target(&archive).named(), Some(Named::Archive(archive.as_str())));
        assert_eq!(target("ghcr.io/miroshka000/mikan:0.5.2.0").named(), Some(Named::Image("ghcr.io/miroshka000/mikan:0.5.2.0")));
        let image = UpdateArgs { image: Some(archive.clone()), ..Default::default() };
        assert_eq!(image.named(), Some(Named::Image(archive.as_str())), "--image is never a file");
        let tar = UpdateArgs { image_tar: Some(archive.clone()), ..Default::default() };
        assert_eq!(tar.named(), Some(Named::Archive(archive.as_str())));
        assert_eq!(UpdateArgs::default().named(), None);

        // the hand-off names the image by its flag, from /, and the new installer reads it so
        let child = hand_off_command("ghcr.io/miroshka000/mikan@sha256:ab12", true, Answer::default());
        assert_eq!(child.get_args().collect::<Vec<_>>(), ["update", "--image", "ghcr.io/miroshka000/mikan@sha256:ab12", "--auto"]);
        assert_eq!(child.get_current_dir(), Some(Path::new("/")));
        #[derive(Parser)]
        struct Cli {
            #[command(flatten)]
            args: UpdateArgs,
        }
        let parsed = Cli::try_parse_from(["update", "--image", "ghcr.io/miroshka000/mikan@sha256:ab12", "--auto"]).unwrap().args;
        assert_eq!(parsed.named(), Some(Named::Image("ghcr.io/miroshka000/mikan@sha256:ab12")));
        assert!(parsed.auto && parsed.asks && parsed.answer == Answer::default());
        assert!(Cli::try_parse_from(["update", "x", "--image", "y"]).is_err(), "a target and --image");
        assert!(Cli::try_parse_from(["update", "--image", "x", "--image-tar", "y"]).is_err());
        fs::remove_dir_all(&d).unwrap();
    }

    // What an older command, the units and the menu run this one with, and the answer that goes with it.
    #[test]
    fn the_lines_of_older_commands_read_and_an_answer_goes_on() {
        use crate::transition::confirm::Meanwhile;
        use clap::Parser;
        #[derive(Parser)]
        struct Cli {
            #[command(flatten)]
            args: UpdateArgs,
        }
        let read = |line: &str| Cli::try_parse_from(line.split_whitespace()).map(|cli| cli.args);
        for line in ["update", "update --image X --auto", "update X@sha256:ab12", "update --requested", "update --auto", "update --check"] {
            let args = read(line).unwrap();
            assert!(args.asks && args.answer == Answer::default(), "{line}");
        }
        assert!(crate::takes_command("post-update") && crate::takes_command("install --stop-addons --bot none"));
        assert!(!UpdateArgs::default().asks, "mikan install and the menu ask by themselves or not at all");

        let answer = Answer { stop_addons: true, bot: Some(Meanwhile::None) };
        let child = hand_off_command("X", false, answer);
        let line: Vec<&str> = child.get_args().map(|arg| arg.to_str().unwrap()).collect();
        assert_eq!(line, ["update", "--image", "X", "--stop-addons", "--bot", "none"]);
        assert_eq!(read(&line.join(" ")).unwrap().answer, answer);
        for bad in ["update --bot x", "update --stop-addons --check", "update --check --bot none"] {
            assert!(read(bad).is_err(), "{bad}");
        }
    }

    // An old copy of the index (GitHub's cache after a release) is read again, a few times,
    // and the last refusal says to press Update again; anything else is not retried.
    #[test]
    fn an_old_index_is_read_again() {
        let refused = || -> Result<u32> { Err(release::refused_for_test("mikan 9.9.9 is not a release")) };
        let (mut waits, mut said) = (0, Vec::new());
        let mut calls = 0;
        let r = retry_refused(3, &mut || waits += 1, &mut |s| said.push(s.to_owned()), "9.9.9", || {
            calls += 1;
            if calls < 3 { refused() } else { Ok(calls) }
        });
        assert_eq!((r.unwrap(), waits, said.len()), (3, 2, 2), "found on the third read");

        let mut waits = 0;
        let r = retry_refused(3, &mut || waits += 1, &mut |_| {}, "9.9.9", refused);
        let e = r.unwrap_err();
        assert!(release::refused(&e) && format!("{e:#}").contains("press Update again") && waits == 2, "{e:#}");

        let mut calls = 0;
        let r: Result<u32> = retry_refused(3, &mut || {}, &mut |_| {}, "9.9.9", || {
            calls += 1;
            bail!("no network")
        });
        assert!(r.is_err() && calls == 1, "a failure to get the index is not retried here");
    }

    // What a request for a release means, and what the daily timer of a node may do.
    #[test]
    fn a_server_never_goes_back_and_a_node_follows_its_panel() {
        assert_eq!(upto_step("0.5.0.1", "0.5.0.2"), Step::Go);
        assert_eq!(upto_step("0.4.5", "0.5.0.2"), Step::Go);
        assert_eq!(upto_step("0.5.0.2", "0.5.0.2"), Step::Already);
        assert_eq!(upto_step("0.4.5", "0.4.5.0"), Step::Already, "three numbers and four are one version");
        assert_eq!(upto_step("0.5.0.2-rc.1", "0.5.0.2"), Step::Go);
        for (current, upto) in [("0.5.0.3", "0.5.0.2"), ("0.6.0.0", "0.5.0.2"), ("0.5.0.2", "0.5.0.2-rc.1"), ("1.0.0", "0.9.9.9")] {
            assert!(matches!(upto_step(current, upto), Step::Refuse(_)), "{current} to {upto}");
        }
        // a pre-release asked for is looked up on beta, whatever the node's channel says
        assert_eq!(upto_channel(Channel::Stable, "0.5.0.3-rc.1"), Channel::Beta);
        assert_eq!(upto_channel(Channel::Stable, "0.5.0.3"), Channel::Stable);
        assert_eq!(upto_channel(Channel::Beta, "0.5.0.3"), Channel::Beta);

        let node = |env: &str| Install { config: Config::from_env_text("x", &format!("MIKAN_MODE=node\n{env}")).unwrap(), node: true };
        assert!(!auto_on(&node("")), "a node follows its panel unless its .env says otherwise");
        assert!(!auto_on(&node("MIKAN_AUTO_UPDATE=0\n")));
        for not_one in ["true", "yes", "on", "2"] {
            assert!(!auto_on(&node(&format!("MIKAN_AUTO_UPDATE={not_one}\n"))), "{not_one:?}");
        }
        // with a space round it, it is not a setting at all
        for spaced in [" 1", "1 "] {
            assert!(Config::from_env_text("x", &format!("MIKAN_AUTO_UPDATE={spaced}\n")).is_err(), "{spaced:?}");
        }
        assert!(auto_on(&node("MIKAN_AUTO_UPDATE=1\n")));
    }

    // The chain a request makes: each hop chooses again from the version the last one left,
    // never past the release asked for (see hop_by_hop_to_the_newest for the same chain
    // without a limit).
    #[test]
    fn a_requested_chain_stops_at_the_release_asked_for() {
        let signer = ed25519_dalek::SigningKey::from_bytes(&[7; 32]);
        let entry = |v: &str, channel: &str, from: &str| {
            format!(
                r#"{{"version":"{v}","channel":"{channel}","from":"{from}","manifest":"https://github.com/{}/releases/download/v{v}/manifest.json"}}"#,
                release::REPO
            )
        };
        let releases = [
            ("0.4.5", "stable", "0.4.0"),
            ("0.5.0.0", "stable", "0.4.5"),
            ("0.5.0.1", "stable", "0.4.5"),
            ("0.5.0.2", "stable", "0.5.0.1"),
            ("0.5.0.3-rc.1", "beta", "0.5.0.2"),
            ("0.6.0.0", "stable", "0.5.0.2"),
        ];
        let list: Vec<String> = releases.iter().map(|(v, c, from)| entry(v, c, from)).collect();
        let versions: Vec<&str> = releases.iter().map(|(v, ..)| *v).collect();
        let files = signed_files(&signer, &versions, &format!(r#"{{"schema":1,"releases":[{}]}}"#, list.join(",")));
        let fetch = |url: &str, _: u64| -> Result<Option<Vec<u8>>> { Ok(files.get(url).cloned()) };
        let key = signer.verifying_key();
        // from a version, towards upto: what the hop is and what comes after it
        let hop = |current: &str, upto: &str, channel: Channel| {
            release::find_upto_with(current, upto_channel(channel, upto), upto, &[key], &fetch)
                .map(|f| (f.manifest.version, f.newest, f.unreachable))
        };
        let step = |current: &str, upto: &str| hop(current, upto, Channel::Stable).unwrap();
        // directly, when it can be
        assert_eq!(step("0.5.0.1", "0.5.0.2"), ("0.5.0.2".into(), None, false));
        // the highest reachable one up to it, and on from there, one release at a time
        assert_eq!(step("0.4.5", "0.5.0.2"), ("0.5.0.1".into(), Some("0.5.0.2".into()), false));
        assert_eq!(step("0.5.0.1", "0.6.0.0"), ("0.5.0.2".into(), Some("0.6.0.0".into()), false));
        // never past it, though newer ones are out and reachable
        assert_eq!(step("0.5.0.1", "0.5.0.2").0, "0.5.0.2");
        assert_eq!(step("0.4.5", "0.5.0.0"), ("0.5.0.0".into(), None, false));
        assert_eq!(step("0.4.5", "0.5.0.1").0, "0.5.0.1");
        // a pre-release is asked for on beta whatever the node's channel is
        assert_eq!(step("0.5.0.2", "0.5.0.3-rc.1"), ("0.5.0.3-rc.1".into(), None, false));
        // not a release of the index, or of the channel: refused, and GitHub's latest is no way round it
        for (current, upto) in [("0.5.0.1", "0.5.0.9"), ("0.5.0.1", "0.4.4"), ("0.5.0.1", "0.5.0.3-rc.2"), ("0.5.0.1", "0.7.0.0")] {
            let err = hop(current, upto, Channel::Stable).unwrap_err();
            assert!(format!("{err:#}").contains("not a release of this server's channel"), "{current} to {upto}: {err:#}");
        }
        // one that no release in between leads to
        let (v, newest, unreachable) = step("0.3.9", "0.5.0.2");
        assert!(unreachable && newest.as_deref() == Some("0.5.0.2"), "{v} {newest:?}");
        // and the whole chain from 0.4.5 to 0.6.0.0, as the hops make it
        let mut current = "0.4.5".to_owned();
        let mut went = Vec::new();
        loop {
            let (version, newest, _) = step(&current, "0.6.0.0");
            went.push(version.clone());
            current = version;
            if newest.is_none() {
                break;
            }
        }
        assert_eq!(went, ["0.5.0.1", "0.5.0.2", "0.6.0.0"]);
    }

    // The index is gone: GitHub's latest release answers only when it is the release asked for.
    #[test]
    fn without_the_index_only_the_release_asked_for_will_do() {
        let signer = ed25519_dalek::SigningKey::from_bytes(&[7; 32]);
        let key = signer.verifying_key();
        let mut files = signed_files(&signer, &["0.5.0.2"], r#"{"schema":1,"releases":[]}"#);
        // no index at all, and a latest release
        files.retain(|url, _| !url.contains("/updates/"));
        let latest = release::latest_url();
        let manifest = files[&format!("https://github.com/{}/releases/download/v0.5.0.2/manifest.json", release::REPO)].clone();
        let sig = files[&format!("https://github.com/{}/releases/download/v0.5.0.2/manifest.json.sig", release::REPO)].clone();
        files.insert(latest.clone(), manifest);
        files.insert(format!("{latest}.sig"), sig);
        let fetch = |url: &str, _: u64| -> Result<Option<Vec<u8>>> { Ok(files.get(url).cloned()) };
        let got = release::find_upto_with("0.5.0.1", Channel::Stable, "0.5.0.2", &[key], &fetch).unwrap();
        assert_eq!(got.manifest.version, "0.5.0.2");
        assert!(got.fallback.is_some() && got.newest.is_none());
        for upto in ["0.5.0.3", "0.5.0.1.1", "0.6.0.0"] {
            let err = release::find_upto_with("0.5.0.1", Channel::Stable, upto, &[key], &fetch).unwrap_err();
            assert!(format!("{err:#}").contains("not the mikan"), "{upto}: {err:#}");
        }
        // an index that is there but says nothing of the release is a refusal, not a reason to look elsewhere
        let files = signed_files(&signer, &["0.5.0.2"], r#"{"schema":1,"releases":[]}"#);
        let fetch = |url: &str, _: u64| -> Result<Option<Vec<u8>>> { Ok(files.get(url).cloned()) };
        assert!(release::find_upto_with("0.5.0.1", Channel::Stable, "0.5.0.2", &[key], &fetch).is_err());
    }

    #[test]
    fn hops_are_bounded() {
        assert_eq!(after_hop(None, 0), After::Done);
        assert_eq!(after_hop(Some("0.6.0.0"), 0), After::Next(1));
        assert_eq!(after_hop(Some("0.6.0.0"), MAX_HOPS - 2), After::Next(MAX_HOPS - 1));
        assert_eq!(after_hop(Some("0.6.0.0"), MAX_HOPS - 1), After::Stop);
        assert_eq!(after_hop(None, MAX_HOPS + 3), After::Done);
    }

    /// A GitHub of signed files: the releases' manifests, the index and "latest".
    fn signed_files(signer: &ed25519_dalek::SigningKey, releases: &[&str], index: &str) -> std::collections::BTreeMap<String, Vec<u8>> {
        use base64::Engine;
        use ed25519_dalek::Signer;
        let mut files = std::collections::BTreeMap::new();
        let mut put = |url: String, data: Vec<u8>| {
            let sig = base64::engine::general_purpose::STANDARD.encode(signer.sign(&data).to_bytes());
            files.insert(format!("{url}.sig"), sig.into_bytes());
            files.insert(url, data);
        };
        for v in releases {
            let body = format!(
                r#"{{"version":"{v}","published":"2026-10-04T10:00:00Z","image":"ghcr.io/miroshka000/mikan","digest":"sha256:{}","installer":{{}}}}"#,
                "a".repeat(64)
            );
            put(format!("https://github.com/{}/releases/download/v{v}/manifest.json", release::REPO), body.into_bytes());
        }
        put(release::index_url(), index.as_bytes().to_vec());
        files
    }

    // The chain the hops make, each choosing again from the version the last one left
    // (as the command on the disk does after a handover): 0.4.4 goes through 0.4.5 and
    // 0.5.0.1 to 0.6.0.0, and a chain longer than MAX_HOPS stops for the next update.
    #[test]
    fn hop_by_hop_to_the_newest() {
        let signer = ed25519_dalek::SigningKey::from_bytes(&[7; 32]);
        let entry = |v: &str, from: &str| {
            format!(
                r#"{{"version":"{v}","channel":"stable","from":"{from}","manifest":"https://github.com/{}/releases/download/v{v}/manifest.json"}}"#,
                release::REPO
            )
        };
        let chain = |releases: &[(&str, &str)]| -> (Vec<String>, After) {
            let list: Vec<String> = releases.iter().map(|(v, from)| entry(v, from)).collect();
            let versions: Vec<&str> = releases.iter().map(|(v, _)| *v).collect();
            let files = signed_files(&signer, &versions, &format!(r#"{{"schema":1,"releases":[{}]}}"#, list.join(",")));
            let fetch = |url: &str, _: u64| -> Result<Option<Vec<u8>>> { Ok(files.get(url).cloned()) };
            let mut current = "0.4.4".to_owned();
            let mut went = Vec::new();
            for hop in 0.. {
                let found = release::find_with(Some(&current), Channel::Stable, &[signer.verifying_key()], &fetch).unwrap();
                assert!(found.fallback.is_none(), "{:?}", found.fallback);
                if !release::newer(&found.manifest.version, &current) {
                    return (went, After::Done);
                }
                current.clone_from(&found.manifest.version);
                went.push(current.clone());
                match after_hop(found.newest.as_deref(), hop) {
                    After::Next(n) => assert_eq!(n, hop + 1),
                    other => return (went, other),
                }
            }
            unreachable!()
        };
        let (went, end) = chain(&[("0.4.5", "0.4.0"), ("0.5.0.0", "0.4.5"), ("0.5.0.1", "0.4.5"), ("0.6.0.0", "0.5.0.1")]);
        assert_eq!(went, ["0.4.5", "0.5.0.1", "0.6.0.0"]);
        assert_eq!(end, After::Done);
        let steps: Vec<String> = (0..8).map(|i| format!("0.4.{}", 5 + i)).collect();
        let long: Vec<(&str, &str)> =
            steps.iter().enumerate().map(|(i, v)| (v.as_str(), if i == 0 { "0.4.0" } else { steps[i - 1].as_str() })).collect();
        let (went, end) = chain(&long);
        assert_eq!(went.len() as u32, MAX_HOPS, "{went:?}");
        assert_eq!(end, After::Stop);
    }
}
