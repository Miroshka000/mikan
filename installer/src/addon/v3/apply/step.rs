//! What is to be done about an installation: what want.json asks of it against what there is.

use crate::addon::r#gen::{Last, Outcome, RuntimeType, StateInstall, Status, Stop, StoppedBy, WantInstall};
use crate::addon::v3::engine::Container;
use crate::addon::v3::runner::{holds_bot, is_to_run};
use crate::addon::v3::sound::WANT_INVALID;

/// What there is of an installation on this server.
#[derive(Debug, Clone, Copy, Default)]
pub struct Found<'a> {
    /// What the state has of it.
    pub entry: Option<&'a StateInstall>,
    /// Its container as Docker has it.
    pub container: Option<&'a Container>,
    /// The mark that holds it stopped.
    pub mark: Option<&'a Stop>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Step {
    /// Nothing: it runs as asked, or runs on without the build that did not come up.
    Keep,
    /// It is not to run, and has this status from now on.
    Rest(Status),
    /// The build is to be started, in an epoch of its own.
    Start,
    /// The build that runs in the place of one that did not come up is down, and is to be brought up again.
    Raise,
}

pub fn step(wanted: &WantInstall, found: Found) -> Step {
    if !wanted.run {
        return Step::Rest(at_rest(found.mark));
    }
    if let Some(mark) = found.mark {
        // A start that names the mark is one the admin asked for after the stop: whatever became of the
        // build before that is no matter.
        return if mark.id == wanted.lift { Step::Start } else { Step::Rest(at_rest(Some(mark))) };
    }
    let Some(entry) = found.entry else { return Step::Start };
    if failed_before(wanted, entry.last.as_ref()) {
        // The build before runs in its place, also when its own start was cut short; or else nothing is to run.
        return match is_to_run(entry) {
            true if is_up(entry, found.container) => Step::Keep,
            true => Step::Raise,
            false => Step::Rest(Status::Failed),
        };
    }
    if runs(wanted, entry, found.container) { Step::Keep } else { Step::Start }
}

/// Whether last is of a start of this very build that is not to be tried again: a want.json that is
/// written anew before the panel has dropped the build asks for nothing new (rev of want_install in
/// host.yaml).
pub fn failed_before(wanted: &WantInstall, last: Option<&Last>) -> bool {
    last.is_some_and(|last| {
        last.state != Outcome::Done
            && last.code != WANT_INVALID
            && (last.rev, &last.manifest_sha256) == (wanted.rev, &wanted.manifest_sha256)
    })
}

/// The status of an installation that rests, by the mark that holds it.
pub fn at_rest(mark: Option<&Stop>) -> Status {
    if mark.is_some_and(|mark| mark.by == StoppedBy::Health) { Status::Crashloop } else { Status::Stopped }
}

/// Whether the build that is wanted runs already, by a container with the tokens it is to have.
fn runs(wanted: &WantInstall, entry: &StateInstall, container: Option<&Container>) -> bool {
    let same = (&entry.digest, &entry.manifest_sha256) == (&wanted.digest, &wanted.manifest_sha256);
    if !same || entry.status != Status::Running {
        return false;
    }
    entry.runtime == Some(RuntimeType::External) || holds_bot(entry) == wanted.holder && is_up(entry, container)
}

/// Whether the build of entry runs, by a container of its epoch. The admin's own process is his to run.
fn is_up(entry: &StateInstall, container: Option<&Container>) -> bool {
    entry.runtime == Some(RuntimeType::External) || container.is_some_and(|container| container.running && container.epoch == entry.epoch)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::r#gen::{SourceKind, Tier};
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::failure::{Failure, NO_HANDSHAKE, done};
    use crate::addon::v3::fixture::container;

    fn build(letter: &str) -> (String, String) {
        (format!("sha256:{}", letter.repeat(64)), letter.repeat(64))
    }

    fn wanted(letter: &str, rev: u64) -> WantInstall {
        let (digest, manifest_sha256) = build(letter);
        WantInstall {
            r#ref: "local/crm".into(),
            version: "1.0.0".into(),
            tier: Tier::Local,
            source_kind: SourceKind::Local,
            source: None,
            digest,
            manifest_sha256,
            rev,
            holder: false,
            run: true,
            lift: String::new(),
            fallback: None,
            docs: Vec::new(),
        }
    }

    /// The entry of a container that runs this build in epoch 7.
    fn entry(letter: &str) -> StateInstall {
        let place = Place { addr: "172.30.0.2".parse().unwrap(), uid: 60902 };
        let (digest, manifest_sha256) = build(letter);
        StateInstall { digest, manifest_sha256, ..container(place, 7) }
    }

    fn up(epoch: u64) -> Container {
        Container {
            iid: "crm".into(),
            epoch,
            id: "c1".into(),
            running: true,
            restarting: false,
            restarts: 0,
            oom_killed: false,
            started_at: 1,
        }
    }

    fn mark(id: &str, by: StoppedBy) -> Stop {
        Stop { id: id.into(), by, at: 1, nft: true, container: true, req: String::new(), req_at: 0 }
    }

    #[track_caller]
    fn is(want: Step, wanted: &WantInstall, entry: Option<&StateInstall>, container: Option<&Container>, mark: Option<&Stop>) {
        assert_eq!(step(wanted, Found { entry, container, mark }), want);
    }

    #[test]
    fn what_runs_as_asked_is_left_alone() {
        let (wanted, there) = (wanted("a", 1), entry("a"));
        is(Step::Keep, &wanted, Some(&there), Some(&up(7)), None);
        is(Step::Keep, &wanted, Some(&there), Some(&Container { restarting: true, restarts: 3, ..up(7) }), None);
        // a grant that was narrowed or raised is of the same build
        is(Step::Keep, &WantInstall { rev: 9, ..wanted.clone() }, Some(&there), Some(&up(7)), None);
        is(Step::Start, &wanted, None, None, None);
    }

    // Another build, another manifest of the same image, and the bot given or taken are new epochs: the
    // tokens and the limits of the container are another's.
    #[test]
    fn what_has_changed_is_started_anew() {
        let there = entry("a");
        let same = wanted("a", 1);
        for (what, wanted) in [
            ("another build", wanted("b", 2)),
            ("another manifest", WantInstall { manifest_sha256: "b".repeat(64), ..same.clone() }),
            ("another image", WantInstall { digest: build("b").0, ..same.clone() }),
            ("the bot", WantInstall { holder: true, ..same.clone() }),
        ] {
            assert_eq!(step(&wanted, Found { entry: Some(&there), container: Some(&up(7)), mark: None }), Step::Start, "{what}");
        }
        let holds = StateInstall { bot_token_sha256: "d".repeat(64), ..there.clone() };
        is(Step::Start, &same, Some(&holds), Some(&up(7)), None);
        is(Step::Keep, &WantInstall { holder: true, ..same }, Some(&holds), Some(&up(7)), None);
    }

    // The state is not all there is: a container may be gone, or be of another epoch than its credentials,
    // and a command that was cut short leaves a start nobody has seen the end of.
    #[test]
    fn what_the_state_only_says_is_started_anew() {
        let (wanted, there) = (wanted("a", 1), entry("a"));
        is(Step::Start, &wanted, Some(&there), None, None);
        is(Step::Start, &wanted, Some(&there), Some(&Container { running: false, ..up(7) }), None);
        is(Step::Start, &wanted, Some(&there), Some(&up(6)), None);
        for status in [Status::Starting, Status::Stopped, Status::Crashloop, Status::Failed] {
            is(Step::Start, &wanted, Some(&StateInstall { status, ..there.clone() }), Some(&up(7)), None);
        }
    }

    #[test]
    fn what_is_not_to_run_rests() {
        let wanted = WantInstall { run: false, lift: "r1".into(), ..wanted("a", 1) };
        let there = entry("a");
        is(Step::Rest(Status::Stopped), &wanted, Some(&there), Some(&up(7)), None);
        is(Step::Rest(Status::Stopped), &wanted, None, None, None);
        for (by, status) in [(StoppedBy::Panel, Status::Stopped), (StoppedBy::Cli, Status::Stopped), (StoppedBy::Health, Status::Crashloop)]
        {
            is(Step::Rest(status), &wanted, Some(&there), Some(&up(7)), Some(&mark("r1", by)));
        }
    }

    // A mark holds until a start that names it, whatever runs or does not.
    #[test]
    fn a_mark_holds_until_it_is_named() {
        let there = entry("a");
        let named = |lift: &str| WantInstall { lift: lift.into(), ..wanted("a", 1) };
        let held = mark("r2", StoppedBy::Panel);
        for lift in ["", "r1"] {
            is(Step::Rest(Status::Stopped), &named(lift), Some(&there), Some(&up(7)), Some(&held));
            is(Step::Rest(Status::Stopped), &named(lift), None, None, Some(&held));
        }
        is(Step::Start, &named("r2"), Some(&there), Some(&up(7)), Some(&held));
        is(Step::Start, &named("r2"), None, None, Some(&held));
        is(Step::Keep, &named("r2"), Some(&there), Some(&up(7)), None);
        let crashed = mark("h1", StoppedBy::Health);
        is(Step::Rest(Status::Crashloop), &named("r2"), Some(&there), None, Some(&crashed));
    }

    // The panel writes want.json for many reasons, and until it has dropped a build that did not come up
    // every one of them asks for that build again.
    #[test]
    fn a_build_that_did_not_come_up_is_not_tried_again() {
        let next = wanted("b", 8);
        let failed = Failure::new(NO_HANDSHAKE, "x").last(5, &next);
        let refused = Failure::new("image_size", "x").last(5, &next);
        for last in [failed.clone(), refused] {
            // the build before runs on, and is brought up again when it does not
            let before = StateInstall { last: Some(last.clone()), ..entry("a") };
            is(Step::Keep, &next, Some(&before), Some(&up(7)), None);
            is(Step::Keep, &next, Some(&StateInstall { runtime: Some(RuntimeType::External), ..before.clone() }), None, None);
            for container in [None, Some(&up(6)), Some(&Container { running: false, ..up(7) })] {
                is(Step::Raise, &next, Some(&before), container, None);
                is(Step::Raise, &next, Some(&StateInstall { status: Status::Starting, ..before.clone() }), container, None);
            }
            // nothing to go back to, or no start at all
            let nothing = StateInstall { status: Status::Failed, last: Some(last), ..entry("b") };
            is(Step::Rest(Status::Failed), &next, Some(&nothing), Some(&up(7)), None);
            is(Step::Rest(Status::Failed), &next, Some(&nothing), None, None);
            for (what, again) in [
                ("another approval", WantInstall { rev: 9, ..next.clone() }),
                ("another manifest", WantInstall { manifest_sha256: "c".repeat(64), ..next.clone() }),
            ] {
                assert_eq!(step(&again, Found { entry: Some(&nothing), ..Found::default() }), Step::Start, "{what}");
            }
            // the admin has stopped it and starts it again: the snapshot in between may never have been read
            let lifted = WantInstall { lift: "r1".into(), ..next.clone() };
            is(Step::Start, &lifted, Some(&nothing), None, Some(&mark("r1", StoppedBy::Panel)));
        }
        // the outcome of a build that came up says nothing against it
        let stopped = StateInstall { status: Status::Stopped, last: Some(done(5, &next)), ..entry("b") };
        is(Step::Start, &next, Some(&stopped), None, None);
        // nor does that of an entry the host could not read: it can now
        let invalid = Last { code: WANT_INVALID.into(), state: Outcome::Refused, ..failed };
        is(Step::Start, &next, Some(&StateInstall { status: Status::Failed, last: Some(invalid), ..entry("b") }), None, None);
    }

    // mikan does not start the admin's own process, and has nothing to look at: the state says what it is.
    #[test]
    fn an_external_process_has_no_container() {
        let there = StateInstall { runtime: Some(RuntimeType::External), uid: 0, addr: "127.0.0.1".into(), ..entry("a") };
        is(Step::Keep, &wanted("a", 1), Some(&there), None, None);
        is(Step::Keep, &WantInstall { holder: true, ..wanted("a", 1) }, Some(&there), None, None);
        is(Step::Start, &wanted("b", 2), Some(&there), None, None);
        is(Step::Start, &wanted("a", 1), Some(&StateInstall { status: Status::Stopped, ..there.clone() }), None, None);
        is(Step::Rest(Status::Stopped), &WantInstall { run: false, ..wanted("a", 1) }, Some(&there), None, None);
    }
}
