//! The checks of an installation's entry in the state of addons v3. The state is root's file, but a
//! restore may have brought it from somebody else's archive, and its values go to nftables, into
//! a compose file, to chown and to the admin's terminal: so an entry counts only when this host
//! could have written it for the bridge it has.

use std::net::Ipv4Addr;
use std::ops::RangeInclusive;

use super::Net;
use super::local_build::{dockerfile, manifest};
use crate::addon::r#gen::{
    CONTAINER_UID_BASE, EXTERNAL_ADDR, EXTERNAL_DIGEST_PREFIX, LOCAL_BUILD_LINE_MAX_BYTES, LOCAL_BUILD_LINES_MAX, Last, LocalBuild,
    Outcome, RuntimeType, StateInstall, Status,
};
use crate::addon::validate::{valid_digest, valid_id};
use crate::release::is_sha256_hex;
use crate::text;

/// Why an entry is not sound, as a sentence goes on after the installation's id and a colon.
type Fault = &'static str;

/// A number that is there: 0 stands for none, and the panel reads one into an int64.
pub(super) const NUMBER: RangeInclusive<u64> = 1..=i64::MAX.unsigned_abs();

/// The longest error of an outcome and the longest name of an external's user, in bytes.
const ERROR_MAX: usize = 300;
const OWNER_MAX: usize = 64;

/// The outcome of an entry of want.json that was not in its form: its build may be unknown.
pub(super) const WANT_INVALID: &str = "want_invalid";

fn hold(sound: bool, fault: Fault) -> Result<(), Fault> {
    if sound { Ok(()) } else { Err(fault) }
}

/// Whether entry is one this host writes for iid on the bridge net (types.state_install of
/// host.yaml), and if it is not, what is wrong with it.
pub fn sound_v3(net: &Net, iid: &str, entry: &StateInstall) -> Result<(), Fault> {
    hold(valid_id(iid), "this is no addon's id")?;
    if let Some(last) = &entry.last {
        sound_outcome(last)?;
    }
    if entry.addr.is_empty() {
        return hold(is_refusal(entry), "only a refused installation has no address, and nothing but the refusal with it");
    }
    sound_build(entry)?;
    match entry.runtime {
        Some(RuntimeType::Container) => sound_container(net, entry),
        Some(RuntimeType::External) => sound_external(entry),
        Some(RuntimeType::Wasm) | None => Err("its runtime is none of this host's"),
    }
}

/// An installation refused before it got an address: the entry says that and nothing else.
fn is_refusal(entry: &StateInstall) -> bool {
    entry.last.is_some() && *entry == refusal(entry.last.clone())
}

/// The entry of an installation that has nothing here, but for how its last build went.
pub(super) fn refusal(last: Option<Last>) -> StateInstall {
    StateInstall {
        runtime: None,
        uid: 0,
        owner: String::new(),
        addr: String::new(),
        epoch: 0,
        digest: String::new(),
        manifest_sha256: String::new(),
        bootstrap_sha256: String::new(),
        bot_token_sha256: String::new(),
        status: Status::Failed,
        last,
    }
}

fn sound_build(entry: &StateInstall) -> Result<(), Fault> {
    let hash = |text: &str| text.is_empty() || is_sha256_hex(text);
    hold(NUMBER.contains(&entry.epoch), "its epoch is out of range")?;
    hold(valid_digest(&entry.digest), "its digest is not sha256: and 64 hex digits")?;
    hold(is_sha256_hex(&entry.manifest_sha256), "its manifest_sha256 is not 64 hex digits")?;
    hold(hash(&entry.bootstrap_sha256) && hash(&entry.bot_token_sha256), "a hash of its credentials is not 64 hex digits")?;
    hold(entry.bot_token_sha256.is_empty() || !entry.bootstrap_sha256.is_empty(), "it has a bot token and no bootstrap")
}

fn sound_container(net: &Net, entry: &StateInstall) -> Result<(), Fault> {
    let number = entry.addr.parse::<Ipv4Addr>().ok().and_then(|addr| net.subnet.number(addr));
    let Some(number) = number.filter(|number| net.subnet.containers().contains(number)) else {
        return Err("its address is none of a container on this bridge");
    };
    hold(entry.uid == CONTAINER_UID_BASE + number, "its UID is not that of its address")?;
    hold(entry.owner.is_empty(), "it has an owner, which only an external one has")
}

fn sound_external(entry: &StateInstall) -> Result<(), Fault> {
    hold(entry.addr == EXTERNAL_ADDR, "it is external and its address is not 127.0.0.1")?;
    hold(entry.uid == 0, "it is external and has a container's UID")?;
    hold(entry.digest.strip_prefix(EXTERNAL_DIGEST_PREFIX) == Some(entry.manifest_sha256.as_str()), "its digest is not its manifest's")?;
    hold(entry.owner.is_empty() || is_user(&entry.owner), "its owner is neither a UID nor a user's name")
}

/// A UID or a user's name, as mikan addon credentials takes it: one word that no command reads as
/// an option.
pub(super) fn is_user(owner: &str) -> bool {
    owner.len() <= OWNER_MAX && !owner.starts_with('-') && owner.bytes().all(|b| b.is_ascii_alphanumeric() || b"._-$@".contains(&b))
}

fn sound_outcome(last: &Last) -> Result<(), Fault> {
    let known = |sound: bool, absent: bool| sound || (absent && last.code == WANT_INVALID);
    hold(NUMBER.contains(&last.r#gen), "the want.json of its last outcome is unknown")?;
    hold(
        known(NUMBER.contains(&last.rev), last.rev == 0)
            && known(valid_digest(&last.digest), last.digest.is_empty())
            && known(is_sha256_hex(&last.manifest_sha256), last.manifest_sha256.is_empty()),
        "the build of its last outcome is unknown",
    )?;
    let code = !last.code.is_empty()
        && last.code.len() <= 64
        && last.code.bytes().all(|b| b.is_ascii_lowercase() || b == b'_' || b.is_ascii_digit());
    hold(if last.state == Outcome::Done { last.code.is_empty() } else { code }, "the code of its last outcome is wrong")?;
    hold(last.error == one_line(&last.error), "the error of its last outcome is not one short line")
}

/// Whether build is what mikan addon build writes of the image with this ID (types.local_build of
/// host.yaml).
pub fn sound_local_build(id: &str, build: &LocalBuild) -> Result<(), Fault> {
    let shown = |line: &String| !line.is_empty() && line.len() <= LOCAL_BUILD_LINE_MAX_BYTES as usize && *line == dockerfile::plain(line);
    let lines = |lines: &[String]| lines.len() <= LOCAL_BUILD_LINES_MAX as usize && lines.iter().all(shown);
    hold(valid_digest(id), "this is no ID of an image")?;
    hold(manifest::name_of(&build.r#ref).is_some(), "its ref is not local/<name>")?;
    hold(is_sha256_hex(&build.context_sha256), "its context_sha256 is not 64 hex digits")?;
    hold(
        !build.from.is_empty() && lines(&build.from) && lines(&build.external),
        "its lines are none of a Dockerfile's as mikan writes them",
    )?;
    hold(NUMBER.contains(&build.built_at), "the time it was built at is out of range")
}

/// error as the state takes it: one line, cut to ERROR_MAX. An error may quote a document of the
/// panel's, whole and with whatever is in it.
pub(super) fn one_line(error: &str) -> String {
    let line: String = error.chars().map(|c| if c.is_control() { ' ' } else { c }).collect();
    text::head(line.trim(), ERROR_MAX).trim_end().to_owned()
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use super::*;
    use crate::addon::v3::fixture::net;

    /// The installations of the shared example, which the panel's tests read as well.
    fn examples() -> BTreeMap<String, StateInstall> {
        let state: serde_json::Value = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/state.json")).unwrap();
        serde_json::from_value(state["installs"].clone()).unwrap()
    }

    fn fault(iid: &str, entry: &StateInstall) -> Fault {
        sound_v3(&net("172.30.0.0/24"), iid, entry).unwrap_err()
    }

    #[test]
    fn the_examples_are_sound() {
        let examples = examples();
        assert_eq!(examples.len(), 6);
        for (iid, entry) in examples {
            assert_eq!(sound_v3(&net("172.30.0.0/24"), &iid, &entry), Ok(()), "{iid}");
        }
    }

    type Spoil = fn(&mut StateInstall);

    fn refused(iid: &str, cases: &[(&str, Spoil)]) {
        let entry = examples().remove(iid).unwrap();
        for (want, spoil) in cases {
            let mut entry = entry.clone();
            spoil(&mut entry);
            let fault = fault(iid, &entry);
            assert!(fault.contains(want), "{want}: {fault}");
        }
    }

    #[test]
    fn a_container_that_is_not_sound() {
        refused(
            "telegram",
            &[
                ("runtime", |e| e.runtime = None),
                ("runtime", |e| e.runtime = Some(RuntimeType::Wasm)),
                ("no address", |e| e.addr.clear()),
                ("address", |e| e.addr = "172.30.1.2".into()),
                ("address", |e| e.addr = "172.30.0.0".into()),
                ("address", |e| (e.addr, e.uid) = ("172.30.0.1".into(), 60901)),
                ("address", |e| (e.addr, e.uid) = ("172.30.0.254".into(), 61154)),
                ("address", |e| (e.addr, e.uid) = ("172.30.0.255".into(), 61155)),
                ("address", |e| (e.addr, e.uid) = ("127.0.0.1".into(), 0)),
                ("address", |e| e.addr = "172.30.0.2\n".into()),
                ("address", |e| e.addr = "172.30.0.2 } drop".into()),
                ("address", |e| e.addr = "::ffff:172.30.0.2".into()),
                ("UID", |e| e.uid = 60903),
                ("UID", |e| e.uid = 0),
                ("UID", |e| e.uid = 65532),
                ("owner", |e| e.owner = "root".into()),
                ("epoch", |e| e.epoch = 0),
                ("epoch", |e| e.epoch = u64::MAX),
                ("digest", |e| e.digest = "sha256:abc".into()),
                ("digest", |e| e.digest = e.digest.to_uppercase()),
                ("digest", |e| e.digest.push('\n')),
                ("digest", |e| e.digest.clear()),
                ("manifest_sha256", |e| e.manifest_sha256.clear()),
                ("manifest_sha256", |e| e.manifest_sha256.insert(0, '\n')),
                ("credentials", |e| e.bootstrap_sha256 = "mab_x".into()),
                ("credentials", |e| e.bot_token_sha256 = "0:mbt_x".into()),
                ("bot token and no bootstrap", |e| e.bootstrap_sha256.clear()),
            ],
        );
    }

    #[test]
    fn an_external_that_is_not_sound() {
        refused(
            "own-bot",
            &[
                ("127.0.0.1", |e| e.addr = "172.30.0.9".into()),
                ("127.0.0.1", |e| e.addr = "127.0.0.2".into()),
                ("UID", |e| e.uid = 60902),
                ("its manifest's", |e| e.digest = format!("sha256:{}", "a".repeat(64))),
                ("owner", |e| e.owner = "bot\nroot".into()),
                ("owner", |e| e.owner = "-u".into()),
                ("owner", |e| e.owner = "a b".into()),
                ("owner", |e| e.owner = "x".repeat(65)),
            ],
        );
        let mut entry = examples().remove("own-bot").unwrap();
        for owner in ["", "1000", "www-data", "svc.bot", "machine$"] {
            entry.owner = owner.into();
            assert_eq!(sound_v3(&net("172.30.0.0/24"), "own-bot", &entry), Ok(()), "{owner:?}");
        }
    }

    // The entry of an installation refused before it got an address says that alone, and an outcome
    // names its build, but for an entry of want.json that did not.
    #[test]
    fn an_outcome_that_is_not_sound() {
        fn last(entry: &mut StateInstall) -> &mut Last {
            entry.last.as_mut().unwrap()
        }
        refused(
            "exporter",
            &[
                ("no address", |e| e.last = None),
                ("no address", |e| e.status = Status::Stopped),
                ("no address", |e| e.epoch = 3),
                ("no address", |e| e.uid = 60902),
                ("no address", |e| e.runtime = Some(RuntimeType::Container)),
                ("build", |e| last(e).code = "iid_taken".into()),
                ("build", |e| last(e).digest = "x".into()),
            ],
        );
        refused(
            "referrals",
            &[
                ("want.json", |e| last(e).r#gen = 0),
                ("build", |e| last(e).rev = 0),
                ("build", |e| last(e).rev = u64::MAX),
                ("build", |e| last(e).digest.clear()),
                ("build", |e| last(e).manifest_sha256.clear()),
                ("code", |e| last(e).code.clear()),
                ("code", |e| last(e).code = "No handshake".into()),
                ("code", |e| last(e).code = "x".repeat(65)),
                ("code", |e| last(e).state = Outcome::Done),
                ("error", |e| last(e).error = "two\nlines".into()),
                ("error", |e| last(e).error = "\u{1b}[2J".into()),
                ("error", |e| last(e).error = "x".repeat(301)),
            ],
        );
    }

    #[test]
    fn an_id_goes_into_paths_and_names() {
        let entry = examples().remove("telegram").unwrap();
        for iid in ["", "-a", "A", "../x", "a/b", "a\nb", &"a".repeat(33)] {
            assert_eq!(fault(iid, &entry), "this is no addon's id", "{iid:?}");
        }
    }

    #[test]
    fn an_error_is_one_short_line() {
        assert_eq!(one_line("no handshake in 60 s, twice"), "no handshake in 60 s, twice");
        assert_eq!(one_line(" a\r\nb\u{1b}[31m\u{85}c \n"), "a  b [31m c");
        let long = one_line(&format!("{} {}", "é".repeat(149), "x".repeat(1 << 20)));
        assert_eq!(long, format!("{} x", "é".repeat(149)));
        assert_eq!(one_line(&long), long, "a line that was cut is one the state takes");
    }
}
