//! want.json applied on a server that is not there (runner::stand).

use std::fs;
use std::time::Duration;

use serde_json::{Value, json};

use crate::addon::archive::remember_loaded;
use crate::addon::r#gen::{LocalBuild, Outcome, Status};
use crate::addon::v3::compose;
use crate::addon::v3::runner::stand::{Stand, stop};
use crate::addon::v3::stops::{Marks, Request};
use crate::addon::{PANEL_DIR, ROOT_STATE};
use crate::testdir::file;

/// The outcome of iid: how it went, the code, and the rev and the letter of the build.
#[track_caller]
fn outcome(stand: &Stand, iid: &str) -> (Outcome, String, u64, char) {
    let last = stand.last(iid);
    (last.state, last.code, last.rev, last.digest.chars().nth(7).unwrap())
}

/// A stand whose crm runs the build a, which shakes hands.
#[track_caller]
fn with_crm(name: &str) -> (Stand, Value) {
    let stand = Stand::new(name);
    let a = stand.wanted("a", 1);
    stand.answers(&a);
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec!["up crm 1".into()]));
    stand.said();
    (stand, a)
}

/// b as an update of a.
fn update(b: &Value, a: &Value) -> Value {
    let mut wanted = b.clone();
    wanted["fallback"] = json!({"digest": a["digest"], "manifest_sha256": a["manifest_sha256"]});
    wanted
}

fn with(wanted: &Value, key: &str, value: Value) -> Value {
    let mut wanted = wanted.clone();
    wanted[key] = value;
    wanted
}

// The state has the epoch before the container is there (runner::stand holds every start to that), and
// says how it went once the panel has taken the handshake.
#[test]
fn a_build_is_started_and_shakes_hands() {
    let stand = Stand::new("first");
    let a = stand.wanted("a", 4);
    stand.answers(&a);
    let r#gen = stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!(stand.is("crm"), "running 1 a");
    let entry = stand.entry("crm").unwrap();
    assert_eq!((entry.addr.as_str(), entry.uid, entry.bot_token_sha256.as_str()), ("172.30.0.2", 60902, ""));
    let last = entry.last.unwrap();
    assert_eq!((last.r#gen, last.rev, last.state, last.code.as_str()), (r#gen, 4, Outcome::Done, ""));
    assert_eq!((json!(last.digest), json!(last.manifest_sha256)), (a["digest"].clone(), a["manifest_sha256"].clone()));
    assert_eq!(stand.said(), ["Starting crm 1.0.0-a", "crm 1.0.0-a runs."]);
    assert!(stand.time.passed() <= Duration::from_secs(1), "{:?}", stand.time.passed());
    // and again: nothing to do, whatever else the panel has written since
    stand.docker.calls();
    let state = stand.state();
    stand.apply().unwrap();
    assert_eq!((stand.state(), stand.docker.calls(), stand.said()), (state, vec![], vec![]));
    stand.want(&[("crm", &with(&a, "rev", json!(9)))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec![]), "a grant narrowed or raised");
}

// The record of an addon that stopped with the move to v3 holds its id for nobody: it goes once another addon
// has the id, or the admin has removed it.
#[test]
fn the_record_of_a_stopped_addon_makes_way() {
    let stand = Stand::new("stopped-before");
    let moved: Value = serde_json::from_str(include_str!("../../../../../testdata/addons-v3/migrate/transition/state-moved.json")).unwrap();
    let state = json!({"adapters": moved["adapters"]}).to_string();
    for path in [ROOT_STATE.to_owned(), format!("{PANEL_DIR}/state.json")] {
        file(&stand.root, &path, &state);
    }
    let a = stand.wanted("a", 1);
    stand.answers(&a);
    stand.want_with(&[("shop-bot", &a)], &["crm"]);
    stand.applied();
    assert_eq!(stand.is("shop-bot"), "running 1 a");
    assert_eq!(stand.state()["adapters"].as_object().unwrap().keys().collect::<Vec<_>>(), ["cryptobot"]);
}

#[test]
fn an_update_takes_the_place_of_the_build_before() {
    let (stand, a) = with_crm("update");
    let b = stand.wanted("b", 2);
    stand.answers(&b);
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm")), ("running 2 b".into(), (Outcome::Done, String::new(), 2, 'b')));
    assert_eq!(stand.docker.calls(), ["stop crm", "up crm 2"]);
    assert_eq!(stand.docker.containers(), ["crm 2 up"]);
    assert_eq!(stand.entry("crm").unwrap().addr, "172.30.0.2", "the place is the installation's");
}

// 60 seconds, once more with an epoch of its own, and then the build before: the panel has that as its
// current one still, and drops the update by the outcome.
#[test]
fn a_build_without_a_handshake_makes_way_for_the_one_before() {
    let (stand, a) = with_crm("fallback");
    let b = stand.wanted("b", 8);
    let r#gen = stand.want(&[("crm", &update(&b, &a))]);
    let began = stand.time.passed();
    stand.applied();
    assert_eq!(stand.docker.calls(), ["stop crm", "up crm 2", "stop crm", "up crm 3", "stop crm", "up crm 4"]);
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 4 a".into(), vec!["crm 4 up".to_owned()]));
    let last = stand.last("crm");
    assert_eq!(
        (last.r#gen, last.state, last.code.as_str(), last.error.as_str()),
        (r#gen, Outcome::Failed, "no_handshake", "no handshake in 60 s, 2 times")
    );
    assert_eq!((last.rev, json!(last.manifest_sha256)), (8, b["manifest_sha256"].clone()), "the build that was asked for");
    let took = stand.time.passed() - began;
    assert!((Duration::from_secs(120)..Duration::from_secs(122)).contains(&took), "{took:?}");
    assert_eq!(
        stand.said(),
        [
            "Starting crm 1.0.0-b",
            "crm 1.0.0-b did not come up: no handshake in 60 s. It is started once more",
            "crm 1.0.0-b did not come up: no handshake in 60 s, 2 times. Going back to the build before",
        ]
    );
    // the panel writes want.json for another reason before it has dropped the update
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 4 a".into(), vec![]));
    assert_eq!(outcome(&stand, "crm"), (Outcome::Failed, "no_handshake".into(), 8, 'b'));
    // it has, and what became of the update is no matter any more
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls(), stand.entry("crm").unwrap().last), ("running 4 a".into(), vec![], None));
}

// The start of the build before may have come to nothing as well, with a server that was out of something.
// The panel asks for the update still, or for the build before by now: that one is brought up.
#[test]
fn the_build_before_is_brought_up_when_it_is_down() {
    let (stand, a) = with_crm("fallback-down");
    let b = stand.wanted("b", 8);
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!(stand.is("crm"), "running 4 a");
    stand.docker.change("crm", |container| container.running = false);
    stand.docker.calls();
    stand.said();
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 5 a".into(), vec!["crm 5 up".to_owned()]));
    assert_eq!(stand.said(), ["crm is brought up again, with the build it went back to"]);
    assert_eq!(outcome(&stand, "crm"), (Outcome::Failed, "no_handshake".into(), 8, 'b'), "the update is over all the same");
}

#[test]
fn a_first_build_without_a_handshake_is_left_stopped() {
    let stand = Stand::new("nothing-before");
    let a = stand.wanted("a", 1);
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm")), ("failed 2 a".into(), (Outcome::Failed, "no_handshake".into(), 1, 'a')));
    assert_eq!(stand.docker.calls(), ["up crm 1", "stop crm", "up crm 2", "stop crm", "restart=no crm"]);
    let left = "crm 1.0.0-a did not come up: no handshake in 60 s, 2 times. It is left stopped, see docker logs mikan-addon-crm";
    assert_eq!(stand.said().last().unwrap(), left);
    assert_eq!(stand.docker.containers(), ["crm 2 ended"], "stopped, and there to be looked into");
    // not again for the same approval, until want.json has asked not to run it
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("failed 2 a".into(), vec![]));
    stand.want(&[("crm", &with(&a, "run", json!(false)))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls(), stand.entry("crm").unwrap().last), ("stopped 2 a".into(), vec![], None));
    stand.answers(&a);
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm").0), ("running 3 a".into(), Outcome::Done));
}

#[test]
fn a_new_approval_is_tried_again() {
    let stand = Stand::new("approved-again");
    let a = stand.wanted("a", 1);
    stand.want(&[("crm", &a)]);
    stand.applied();
    stand.docker.calls();
    stand.answers(&a);
    stand.want(&[("crm", &with(&a, "rev", json!(2)))]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm")), ("running 3 a".into(), (Outcome::Done, String::new(), 2, 'a')));
    assert_eq!(stand.docker.calls(), ["up crm 3"]);
}

// A container Docker does not even start is tried a second time at once: there is nothing to wait for.
#[test]
fn a_container_that_does_not_start() {
    let (stand, a) = with_crm("no-start");
    let b = stand.wanted("b", 2);
    stand.answers(&b);
    stand.docker.fail("up crm 2", 1, "docker compose up: exec format error");
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm").0), ("running 3 b".into(), Outcome::Done), "once is no outcome");
    let c = stand.wanted("c", 3);
    for epoch in [4, 5] {
        stand.docker.fail(&format!("up crm {epoch}"), 1, "docker compose up: exec format error");
    }
    stand.want(&[("crm", &update(&c, &b))]);
    let began = stand.time.passed();
    stand.applied();
    assert_eq!((stand.is("crm"), stand.time.passed()), ("running 6 b".into(), began));
    let last = stand.last("crm");
    assert_eq!(
        (last.state, last.code.as_str(), last.error.as_str()),
        (Outcome::Failed, "start_failed", "docker compose up: exec format error")
    );
}

// The update has failed by the time the build before is started, and is told of from then on: a command
// that ends there, or a stop that comes, leaves the panel an update it knows the end of.
#[test]
fn an_update_that_failed_is_told_of_before_the_way_back() {
    let (stand, a) = with_crm("told");
    let b = stand.wanted("b", 2);
    let (root, lock, mut kernel) = (stand.root.clone(), stand.lock(), stand.kernel.clone());
    let r#gen = stand.want(&[("crm", &update(&b, &a))]);
    stand.docker.during_up("crm 4", move || {
        let state: Value = serde_json::from_slice(&fs::read(root.join(PANEL_DIR).join("state.json")).unwrap()).unwrap();
        let crm = &state["installs"]["crm"];
        assert_eq!((crm["status"].as_str(), crm["last"]["state"].as_str()), (Some("running"), Some("failed")));
        stop(&root, &lock, &mut kernel, "crm", "r1", r#gen + 1);
    });
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("stopped 4 a".into(), vec!["crm 4 ended".to_owned()]));
    assert_eq!(outcome(&stand, "crm"), (Outcome::Failed, "no_handshake".into(), 2, 'b'));
}

// The way back may be closed as well. Both are told of, and nothing runs.
#[test]
fn nothing_runs_when_the_build_before_does_not_either() {
    let (stand, a) = with_crm("both");
    let b = stand.wanted("b", 2);
    stand.docker.fail("up crm 4", 1, "docker compose up: no space left on device");
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!(stand.is("crm"), "failed 4 a");
    let last = stand.last("crm");
    assert_eq!((last.code.as_str(), last.rev), ("no_handshake", 2));
    assert_eq!(
        last.error,
        "no handshake in 60 s, 2 times; the build before did not start again: docker compose up: no space left on device"
    );
}

// Docker loses all it knows of a container when the next one takes its place, and what the panel has
// written instead of a handshake is no secret either.
#[test]
fn an_outcome_says_what_is_known_of_the_container() {
    let stand = Stand::new("why");
    let a = stand.wanted("a", 1);
    stand.want(&[("crm", &a)]);
    let docker = stand.docker.clone();
    stand.time.after(100, move || docker.change("crm", |container| (container.restarts, container.oom_killed) = (6, true)));
    stand.applied();
    let error = stand.last("crm").error;
    assert_eq!(error, "no handshake in 60 s, 2 times; its container restarted 6 times; it ran out of memory");
    file(&stand.root, &format!("{PANEL_DIR}/v3/handshakes/crm.json"), r#"{"format":2}"#);
    stand.want(&[("crm", &with(&a, "rev", json!(2)))]);
    stand.applied();
    let error = stand.last("crm").error;
    assert!(error.starts_with("no handshake in 60 s, 2 times; v3/handshakes/crm.json of the panel does not read: "), "{error}");
}

// Every one has its own 60 seconds, and one that is slow or silent holds up no other.
#[test]
fn several_builds_are_waited_for_at_once() {
    let stand = Stand::new("several");
    let (a, b, c) = (stand.wanted("a", 1), stand.wanted("b", 1), stand.wanted("c", 1));
    stand.answers(&b);
    let (root, late) = (stand.root.clone(), c.clone());
    stand.time.after(40, move || {
        let word = json!({"format": 1, "epoch": 1, "digest": late["digest"], "manifest_sha256": late["manifest_sha256"], "at": 5});
        file(&root, &format!("{PANEL_DIR}/v3/handshakes/late.json"), &word.to_string());
    });
    stand.want(&[("silent", &a), ("quick", &b), ("late", &c)]);
    stand.applied();
    assert_eq!(
        (stand.is("quick"), stand.is("late"), stand.is("silent")),
        ("running 1 b".into(), "running 1 c".into(), "failed 2 a".into())
    );
    assert!(stand.time.passed() < Duration::from_secs(122), "{:?}", stand.time.passed());
    let addrs: Vec<String> = ["late", "quick", "silent"].iter().map(|iid| stand.entry(iid).unwrap().addr).collect();
    assert_eq!(addrs, ["172.30.0.2", "172.30.0.3", "172.30.0.4"]);
}

// Only a snapshot that says so changes anything: an empty one stops all and takes nothing away, and one
// that is not there, does not read or is an older one is none.
#[test]
fn nothing_changes_without_a_snapshot() {
    let (stand, a) = with_crm("no-want");
    let state = stand.state();
    let want = stand.root.join(PANEL_DIR).join("v3/want.json");
    fs::remove_file(&want).unwrap();
    stand.apply().unwrap();
    stand.want_text("{");
    assert!(stand.apply().unwrap_err().to_string().contains("does not read"));
    stand.want_text(r#"{"format":1,"gen":5,"installs":{}}"#);
    stand.apply().unwrap();
    assert_eq!(stand.said(), ["The panel's want.json is older than the one this server runs by already: it changes nothing"]);
    assert_eq!((stand.state(), stand.docker.calls(), stand.docker.containers()), (state, vec![], vec!["crm 1 up".to_owned()]));

    stand.want(&[]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("stopped 1 a".into(), vec!["stop crm".into(), "restart=no crm".into()]));
    assert_eq!((stand.docker.containers(), stand.said()), (vec!["crm 1 ended".to_owned()], vec!["crm is stopped.".to_owned()]));
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.entry("crm").unwrap().addr), ("running 2 a".into(), "172.30.0.2".into()), "its place was kept");
}

// A removed installation leaves nothing: neither its container and its files, nor its mark, which would
// drop whoever gets its address next.
#[test]
fn what_is_removed_is_gone() {
    let (stand, a) = with_crm("removed");
    let mailer = stand.wanted("b", 1);
    stand.answers(&mailer);
    stand.want(&[("crm", &a), ("mailer", &mailer)]);
    stand.applied();
    stand.docker.calls();
    stand.stop("crm", "r1", 5);
    assert!(stand.credentials().join("crm/bootstrap").exists());
    stand.want_with(&[("mailer", &mailer)], &["crm", "never-here", "../x", "mailer"]);
    stand.applied();
    assert_eq!((stand.docker.calls(), stand.docker.containers()), (vec!["rm crm".to_owned()], vec!["mailer 1 up".to_owned()]));
    assert!(stand.entry("crm").is_none() && stand.marks().is_empty() && !stand.credentials().join("crm").exists());
    assert_eq!(stand.is("mailer"), "running 1 b", "one that is wanted as well is not removed");
    assert_eq!(stand.said().last().unwrap(), "crm is removed.");
    // for the thirty days it is named it costs nothing
    let state = stand.state();
    stand.apply().unwrap();
    assert_eq!((stand.state(), stand.docker.calls(), stand.said()), (state, vec![], vec![]));
}

// What cannot be taken away is not said to be: the address stays taken, and the panel wakes the host
// again.
#[test]
fn what_is_not_gone_is_not_free() {
    let (stand, _) = with_crm("not-gone");
    let applied = stand.state()["want_gen"].clone();
    stand.want_with(&[], &["crm"]);
    stand.docker.fail("rm crm", 1, "Cannot connect to the Docker daemon");
    assert_eq!(format!("{:#}", stand.apply().unwrap_err()), "remove crm: Cannot connect to the Docker daemon");
    assert_eq!((stand.is("crm"), &stand.state()["want_gen"]), ("running 1 a".into(), &applied));
    assert!(stand.credentials().join("crm/bootstrap").exists());
    // the drop of a stop that cannot be taken off keeps the address as well
    stand.stop("crm", "r1", 5);
    stand.kernel.refuse(Some("mikan_addons_stop"));
    assert!(format!("{:#}", stand.apply().unwrap_err()).starts_with("remove crm: nft"));
    assert_eq!((stand.is("crm"), &stand.state()["want_gen"]), ("running 1 a".into(), &applied));
    stand.kernel.refuse(None);
    stand.applied();
    assert!(stand.entry("crm").is_none());
}

#[test]
fn a_stop_that_fails_is_asked_for_again() {
    let (stand, a) = with_crm("no-stop");
    let applied = stand.state()["want_gen"].clone();
    stand.want(&[("crm", &with(&a, "run", json!(false)))]);
    stand.docker.fail("stop crm", 1, "Cannot connect to the Docker daemon");
    assert_eq!(format!("{:#}", stand.apply().unwrap_err()), "stop crm: Cannot connect to the Docker daemon");
    assert_eq!((stand.is("crm"), &stand.state()["want_gen"]), ("running 1 a".into(), &applied));
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("stopped 1 a".into(), vec!["crm 1 ended".to_owned()]));
}

// The mark of a stop holds until the admin's Start names it, and the panel sees it gone before it sees
// the epoch of the start.
#[test]
fn a_mark_holds_until_a_start_names_it() {
    let (stand, a) = with_crm("marks");
    stand.stop("crm", "r1", 5);
    for lift in ["", "r0"] {
        stand.want(&[("crm", &with(&a, "lift", json!(lift)))]);
        stand.applied();
        assert_eq!((stand.is("crm"), stand.docker.containers()), ("stopped 1 a".into(), vec!["crm 1 ended".to_owned()]), "{lift:?}");
    }
    assert_eq!(stand.marks().len(), 1);
    stand.docker.calls();
    stand.want(&[("crm", &with(&a, "lift", json!("r1")))]);
    let root = stand.root.clone();
    stand.docker.during_up("crm 2", move || {
        let stops = fs::read_to_string(root.join(PANEL_DIR).join("v3/stops.json")).unwrap();
        assert!(!stops.contains("crm"), "{stops}");
    });
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 2 a".into(), vec!["up crm 2".into()]));
    assert!(stand.marks().is_empty());
}

// A stop asked for after want.json was made is not taken off by it, whatever id it has.
#[test]
fn a_start_takes_off_no_later_stop() {
    let (stand, a) = with_crm("later-stop");
    stand.stop("crm", "r1", 5);
    let r#gen = stand.want(&[("crm", &with(&a, "lift", json!("r1")))]);
    stand.stop("crm", "r2", r#gen + 1);
    stand.docker.calls();
    stand.applied();
    assert_eq!((stand.is("crm"), stand.marks()["crm"].as_str()), ("stopped 1 a".into(), "r1"));
    assert!(!stand.docker.calls().iter().any(|call| call.starts_with("up")));
    assert_eq!(stand.said().last().unwrap(), "crm is held stopped: it is not started");
}

// The emergency stop waits for no apply. It may come while the container is being made, or later, while
// its handshake is waited for: then the start gives way, and nothing is said of the build.
#[test]
fn a_stop_during_a_start_wins() {
    let (stand, a) = with_crm("stop-during");
    let b = stand.wanted("b", 2);
    let asked = |id: &'static str, at: u64| {
        let (root, lock, mut kernel) = (stand.root.clone(), stand.lock(), stand.kernel.clone());
        move || stop(&root, &lock, &mut kernel, "crm", id, at)
    };
    let r#gen = stand.want(&[("crm", &update(&b, &a))]);
    stand.docker.during_up("crm 2", asked("r1", r#gen + 1));
    stand.applied();
    assert_eq!((stand.is("crm"), stand.entry("crm").unwrap().last), ("stopped 2 b".into(), None));
    assert_eq!(stand.docker.calls(), ["stop crm", "up crm 2", "stop crm", "restart=no crm"]);

    let r#gen = stand.want(&[("crm", &with(&update(&b, &a), "lift", json!("r1")))]);
    let began = stand.time.passed();
    stand.time.after(70, asked("r2", r#gen + 1));
    stand.applied();
    assert_eq!((stand.is("crm"), stand.entry("crm").unwrap().last), ("stopped 4 b".into(), None), "in its second try");
    assert!(stand.time.passed() - began < Duration::from_secs(72), "nobody waits any longer");
    assert_eq!((stand.docker.containers(), stand.marks()["crm"].as_str()), (vec!["crm 4 ended".to_owned()], "r2"));
    // the build has all its tries again when the admin starts it
    stand.answers(&b);
    stand.want(&[("crm", &with(&update(&b, &a), "lift", json!("r2")))]);
    stand.applied();
    assert_eq!((stand.is("crm"), outcome(&stand, "crm").0), ("running 5 b".into(), Outcome::Done));
}

#[test]
fn a_container_that_kept_crashing_says_so() {
    let (stand, a) = with_crm("crashloop");
    Marks::of(&stand.root, &stand.lock(), &mut stand.kernel.clone()).mark_all(&[Request::of_health("crm").unwrap()]).unwrap();
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.entry("crm").unwrap().status, stand.docker.containers()), (Status::Crashloop, vec!["crm 1 ended".to_owned()]));
    stand.want(&[("crm", &with(&a, "run", json!(false)))]);
    stand.applied();
    assert_eq!(stand.entry("crm").unwrap().status, Status::Crashloop);
}

// What this host does not run it refuses by itself, each with its code, and the others go on.
#[test]
fn a_build_that_is_refused_holds_up_no_other() {
    let stand = Stand::new("refused");
    let taken: Value = serde_json::from_str(include_str!("../../../../../testdata/addons-v3/host/state.json")).unwrap();
    file(&stand.root, "addons/state.json", &json!({"adapters": taken["adapters"]}).to_string());
    let good = stand.wanted("a", 1);
    stand.answers(&good);
    let external = stand.wanted_external("e", 1);
    let wasm = stand.wanted_as(
        "d",
        1,
        &format!("sha256:{}", "d".repeat(64)),
        &json!({"type": "wasm", "module": format!("sha256:{}", "d".repeat(64))}),
    );
    let changed = stand.wanted("b", 1);
    file(&stand.root, &format!("{PANEL_DIR}/v3/manifests/{}", changed["manifest_sha256"].as_str().unwrap()), "{}");
    stand.docker.lose("f", Some(3 << 30));
    let cases = [
        ("yookassa", good.clone(), "iid_taken", "an addon of protocol 1 or 2 has the id yookassa on this server"),
        ("catalog", with(&good, "source_kind", json!("catalog")), "chain_unchecked", "the panel gave none for local/x"),
        ("registry", with(&good, "source_kind", json!("registry")), "chain_unchecked", "the panel gave none for local/x"),
        ("changed", changed, "manifest_mismatch", "are others"),
        ("other-digest", with(&good, "digest", json!(format!("sha256:{}", "c".repeat(64)))), "manifest_mismatch", "and its manifest"),
        ("wasm", wasm, "runtime_unsupported", "runs no wasm"),
        ("not-local", with(&external, "tier", json!("community")), "runtime_unsupported", "only an addon of the admin's own"),
        ("large", stand.wanted("f", 1), "image_size", "the layers of the image are 3072 MiB, over the limit of 2048"),
        (
            "no-way-back",
            with(&good, "fallback", json!({"digest": good["digest"], "manifest_sha256": "9".repeat(64)})),
            "manifest_mismatch",
            "the build to go back to: ",
        ),
        ("unread", with(&good, "region", json!("eu")), "want_invalid", "at \"/region\": unknown field"),
    ];
    let mut installs: Vec<(&str, &Value)> = cases.iter().map(|(iid, wanted, ..)| (*iid, wanted)).collect();
    installs.push(("good", &good));
    installs.push(("NOT-AN-ID", &good));
    let r#gen = stand.want(&installs);
    stand.applied();
    assert_eq!(stand.is("good"), "running 1 a");
    for (iid, wanted, code, why) in &cases {
        let entry = stand.entry(iid).unwrap();
        let last = entry.last.clone().unwrap();
        assert_eq!((entry.status, last.state, last.code.as_str(), last.r#gen), (Status::Failed, Outcome::Refused, *code, r#gen), "{iid}");
        assert!(last.error.contains(why), "{iid}: {}", last.error);
        assert_eq!(
            (json!(last.digest), json!(last.manifest_sha256), last.rev),
            (wanted["digest"].clone(), wanted["manifest_sha256"].clone(), 1),
            "{iid}"
        );
        assert_eq!(entry.addr.is_empty(), *iid != "large", "{iid}");
    }
    assert!(stand.entry("NOT-AN-ID").is_none());
    assert_eq!(stand.docker.calls(), ["up good 1"], "nothing was pulled or started for the others");
    // nor is any of it tried again
    let state = stand.state();
    stand.said();
    stand.apply().unwrap();
    assert_eq!((stand.state(), stand.docker.calls()), (state, vec![]));
    assert_eq!(stand.said(), ["want.json has an installation \"NOT-AN-ID\", which is no addon's id: it is passed over"]);
    // and once want.json asks for none of them, those that never had anything here are forgotten
    stand.want(&[("good", &good)]);
    stand.applied();
    let left: Vec<String> = stand.state()["installs"].as_object().unwrap().keys().cloned().collect();
    assert_eq!(left, ["good", "large"]);
    assert_eq!((stand.is("large"), stand.entry("large").unwrap().last), ("stopped 1 f".into(), None));
}

// An image under the name of this server's own runs only if mikan built it: docker load gives any image
// any name.
#[test]
fn a_local_image_runs_when_mikan_has_built_it() {
    let stand = Stand::new("local-image");
    let id = format!("sha256:{}", "e".repeat(64));
    let wanted = stand.wanted_local(&id, 1);
    stand.answers(&wanted);
    stand.want(&[("crm", &wanted)]);
    stand.applied();
    let last = stand.last("crm");
    assert_eq!((last.state, last.code.as_str(), stand.docker.calls()), (Outcome::Refused, "image_unavailable", vec![]));
    assert!(last.error.contains("none that mikan addon build made"), "{}", last.error);
    let build = LocalBuild {
        r#ref: "local/crm".into(),
        context_sha256: "a".repeat(64),
        from: vec!["FROM a".into()],
        external: Vec::new(),
        built_at: 1,
    };
    stand.run(|runner, _| {
        runner.host.v3.builds.insert(id.clone(), build);
        runner.save().unwrap();
    });
    stand.want(&[("crm", &with(&wanted, "rev", json!(2)))]);
    stand.applied();
    assert_eq!((stand.last("crm").state, stand.docker.calls().last().map(String::as_str)), (Outcome::Done, Some("up crm 2")));
}

// A server without its registry: the image came in an archive, and Docker knows it by its ID. What the
// panel is told is the digest the admin approved.
#[test]
fn a_loaded_image_runs_by_its_id() {
    let stand = Stand::new("loaded-image");
    let (a, id) = (stand.wanted("a", 1), format!("sha256:{}", "c".repeat(64)));
    stand.docker.load("a", &id);
    remember_loaded(&stand.root, a["digest"].as_str().unwrap(), &id).unwrap();
    stand.answers(&a);
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec!["up crm 1".to_owned()]));
    let compose: Value = serde_json::from_slice(&fs::read(stand.root.join(compose::FILE)).unwrap()).unwrap();
    assert_eq!(compose["services"]["crm"]["image"], id.as_str());
}

// An update that is refused costs the build that runs nothing.
#[test]
fn what_runs_goes_on_when_its_update_is_refused() {
    let (stand, a) = with_crm("refused-update");
    stand.docker.lose("b", None);
    let b = stand.wanted("b", 2);
    for (wanted, code) in [(update(&b, &a), "image_unavailable"), (with(&a, "region", json!("eu")), "want_invalid")] {
        stand.want(&[("crm", &wanted)]);
        stand.applied();
        assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec![]), "{code}");
        assert_eq!((stand.last("crm").state, stand.last("crm").code.as_str()), (Outcome::Refused, code));
    }
    // the entry reads again: that it did not is forgotten
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.entry("crm").unwrap().last), ("running 1 a".into(), None));
}

// Without the bridge or a table no container starts. That is not the build's doing: there is no outcome,
// what runs is not touched, and the next apply does it.
#[test]
fn nothing_starts_without_its_isolation() {
    let (stand, a) = with_crm("no-ground");
    let applied = stand.state()["want_gen"].clone();
    let (b, own) = (stand.wanted("b", 2), stand.wanted_external("e", 1));
    stand.answers(&b);
    stand.want(&[("crm", &update(&b, &a)), ("own-bot", &own)]);
    stand.no_bridge.set(Some("the network mikan-addons-v3 is not the one mikan makes"));
    assert_eq!(format!("{:#}", stand.apply().unwrap_err()), "start crm: the network mikan-addons-v3 is not the one mikan makes");
    assert_eq!((stand.is("crm"), stand.docker.calls(), &stand.state()["want_gen"]), ("running 1 a".into(), vec![], &applied));
    assert_eq!(stand.last("crm").state, Outcome::Done);
    assert_eq!(stand.entry("own-bot").unwrap().status, Status::Running, "a process of the admin's is not on the bridge");
    stand.no_bridge.set(None);
    stand.kernel.flush();
    stand.kernel.refuse(Some("bridge mikan_addons"));
    assert!(format!("{:#}", stand.apply().unwrap_err()).starts_with("start crm: the table bridge mikan_addons: nft"));
    assert_eq!((stand.is("crm"), stand.docker.calls()), ("running 1 a".into(), vec![]));
    stand.kernel.refuse(None);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.kernel.names().len()), ("running 2 b".into(), 4));
}

// Nor is it the build's doing when the server has no place for its tokens. The one before has ended by
// then, and either of them is started by the next apply.
#[test]
fn a_build_is_not_given_up_for_tokens_that_cannot_be_written() {
    let (stand, a) = with_crm("no-tokens");
    let (b, credentials) = (stand.wanted("b", 2), stand.credentials());
    stand.answers(&b);
    fs::remove_dir_all(&credentials).unwrap();
    fs::write(&credentials, "").unwrap();
    stand.want(&[("crm", &update(&b, &a))]);
    let e = format!("{:#}", stand.apply().unwrap_err());
    assert!(e.starts_with("start crm: ") && e.contains("run/mikan-addons"), "{e}");
    assert_eq!((stand.is("crm"), stand.last("crm").state), ("running 1 a".into(), Outcome::Done));
    assert_eq!(stand.docker.containers(), ["crm 1 ended"]);
    fs::remove_file(&credentials).unwrap();
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("running 2 b".into(), vec!["crm 2 up".to_owned()]));
}

// What came up without a word and does not stop either is stopped by the next apply, and is not tried again.
#[test]
fn a_build_that_failed_and_does_not_stop_is_stopped_later() {
    let stand = Stand::new("no-halt");
    let a = stand.wanted("a", 1);
    stand.want(&[("crm", &a)]);
    let docker = stand.docker.clone();
    stand.time.after(100, move || docker.fail("stop crm", 1, "Cannot connect to the Docker daemon"));
    assert_eq!(format!("{:#}", stand.apply().unwrap_err()), "stop crm: Cannot connect to the Docker daemon");
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("failed 2 a".into(), vec!["crm 2 up".to_owned()]));
    stand.applied();
    assert_eq!((stand.is("crm"), stand.docker.containers()), ("failed 2 a".into(), vec!["crm 2 ended".to_owned()]));
    assert_eq!(stand.last("crm").code, "no_handshake");
}

// A disk that takes no state is found out before the container that runs is stopped for another one.
#[test]
fn nothing_is_touched_when_the_state_cannot_be_written() {
    let (stand, a) = with_crm("no-disk");
    let b = stand.wanted("b", 2);
    stand.want(&[("crm", &update(&b, &a))]);
    let copy = stand.root.join(PANEL_DIR).join("state.json");
    fs::remove_file(&copy).unwrap();
    fs::create_dir_all(copy.join("in-the-way")).unwrap();
    assert!(stand.apply().is_err());
    assert_eq!((stand.docker.calls(), stand.docker.containers()), (vec![], vec!["crm 1 up".to_owned()]));
    fs::remove_dir_all(&copy).unwrap();
    stand.answers(&b);
    stand.applied();
    assert_eq!(stand.is("crm"), "running 2 b");
}

#[test]
fn a_docker_that_does_not_answer_changes_nothing() {
    let (stand, _) = with_crm("no-docker");
    let state = stand.state();
    stand.want_with(&[], &["crm"]);
    stand.docker.fail("inspect", 1, "Cannot connect to the Docker daemon");
    assert_eq!(stand.apply().unwrap_err().to_string(), "Cannot connect to the Docker daemon");
    assert_eq!(stand.state(), state);
}

// The state is what the last command knew. A container that is gone, or of another epoch than its
// tokens, and a start nobody has seen the end of are made anew.
#[test]
fn what_is_not_as_the_state_says_is_started_anew() {
    let (stand, a) = with_crm("heals");
    let spoil: [(&str, &dyn Fn()); 4] = [
        ("gone", &|| stand.docker.clear()),
        ("ended", &|| stand.docker.change("crm", |container| container.running = false)),
        ("of another epoch", &|| stand.docker.change("crm", |container| container.epoch = 77)),
        ("cut short", &|| {
            let mut state = stand.state();
            state["installs"]["crm"]["status"] = json!("starting");
            state["installs"]["crm"].as_object_mut().unwrap().remove("last");
            for path in ["addons/state.json", "data/panel/addons/state.json"] {
                file(&stand.root, path, &serde_json::to_string_pretty(&state).unwrap());
            }
        }),
    ];
    for (n, (what, spoil)) in spoil.into_iter().enumerate() {
        spoil();
        stand.want(&[("crm", &a)]);
        stand.applied();
        assert_eq!(stand.is("crm"), format!("running {} a", n + 2), "{what}");
        assert_eq!((stand.docker.containers(), stand.last("crm").state), (vec![format!("crm {} up", n + 2)], Outcome::Done), "{what}");
    }
}

// The build that holds the bot gets its token, and the one it goes back to only if it held it before:
// want.json says that of the build it asks for alone.
#[test]
fn the_bots_token_goes_with_the_build_that_holds_it() {
    let (stand, a) = with_crm("holder");
    let holds = |stand: &Stand| {
        let (entry, file) = (stand.entry("crm").unwrap(), stand.credentials().join("crm/bot_token").exists());
        assert_eq!(!entry.bot_token_sha256.is_empty(), file);
        file
    };
    assert!(!holds(&stand));
    let b = with(&stand.wanted("b", 2), "holder", json!(true));
    stand.want(&[("crm", &update(&b, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), holds(&stand)), ("running 4 a".into(), false));
    let holder = with(&a, "holder", json!(true));
    stand.want(&[("crm", &holder)]);
    stand.applied();
    assert_eq!((stand.is("crm"), holds(&stand)), ("running 5 a".into(), true), "the bot is given to a build that runs");
    let c = stand.wanted("c", 3);
    stand.want(&[("crm", &update(&c, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), holds(&stand)), ("running 8 a".into(), true));
    stand.want(&[("crm", &a)]);
    stand.applied();
    assert_eq!((stand.is("crm"), holds(&stand)), ("running 9 a".into(), false), "and taken from it");
}

// mikan starts no process of the admin's: it says what build the panel is to take it for. The epoch
// stays, and the tokens with it, as the process goes on running.
#[test]
fn an_external_process_is_told_of_and_not_started() {
    let stand = Stand::new("external");
    let own = stand.wanted_external("a", 3);
    stand.want(&[("own-bot", &own)]);
    stand.applied();
    let entry = stand.entry("own-bot").unwrap();
    assert_eq!((entry.addr.as_str(), entry.uid, entry.epoch, entry.owner.as_str()), ("127.0.0.1", 0, 1, ""));
    assert_eq!((entry.status, json!(entry.digest), entry.bootstrap_sha256.as_str()), (Status::Running, own["digest"].clone(), ""));
    assert_eq!((stand.last("own-bot").state, stand.time.passed()), (Outcome::Done, Duration::ZERO), "nobody waits for it");
    assert_eq!(stand.said(), ["own-bot 1.0.0-a is installed, its process is yours to start."]);

    // the admin gives it its credentials, and approves another manifest later
    let mut state = stand.state();
    state["installs"]["own-bot"]["owner"] = json!("1001");
    state["installs"]["own-bot"]["bootstrap_sha256"] = json!("c".repeat(64));
    file(&stand.root, "addons/state.json", &state.to_string());
    let next = stand.wanted_external("b", 4);
    stand.want(&[("own-bot", &next)]);
    stand.applied();
    let entry = stand.entry("own-bot").unwrap();
    assert_eq!((json!(entry.digest), entry.owner.as_str()), (next["digest"].clone(), "1001"));
    // its files are not there, as after a reboot: it gets new ones, for the same user
    assert_eq!(entry.epoch, 2);
    assert!(entry.bootstrap_sha256 != "c".repeat(64) && stand.credentials().join("own-bot/bootstrap").exists());

    stand.stop("own-bot", "r1", 5);
    stand.want(&[("own-bot", &next)]);
    stand.applied();
    assert_eq!(stand.entry("own-bot").unwrap().status, Status::Stopped, "for the panel, which lets it in no more");
    stand.want(&[("own-bot", &with(&next, "lift", json!("r1")))]);
    stand.applied();
    let after = stand.entry("own-bot").unwrap();
    assert_eq!(
        (after.status, after.epoch, after.bootstrap_sha256),
        (Status::Running, 2, entry.bootstrap_sha256),
        "it goes on with its tokens"
    );
    assert!(stand.marks().is_empty() && stand.docker.calls().is_empty());
    stand.want_with(&[], &["own-bot"]);
    stand.applied();
    assert!(stand.entry("own-bot").is_none() && !stand.credentials().join("own-bot").exists());
}

// One installation may be a container in one version and the admin's process in the next.
#[test]
fn a_runtime_may_change_with_an_update() {
    let (stand, a) = with_crm("runtime");
    let own = stand.wanted_external("e", 2);
    stand.want(&[("crm", &update(&own, &a))]);
    stand.applied();
    let entry = stand.entry("crm").unwrap();
    assert_eq!((entry.addr.as_str(), entry.uid, entry.epoch, entry.bootstrap_sha256.as_str()), ("127.0.0.1", 0, 2, ""));
    assert_eq!((stand.docker.calls(), stand.docker.containers()), (vec!["stop crm".to_owned(), "rm crm".to_owned()], vec![]));
    assert!(!stand.credentials().join("crm").exists(), "the files were a container's");
    // and back: a container that does not come up makes way for the process, whose tokens are gone
    let b = stand.wanted("b", 3);
    stand.want(&[("crm", &update(&b, &own))]);
    stand.applied();
    let entry = stand.entry("crm").unwrap();
    assert_eq!((entry.addr.as_str(), entry.status, json!(entry.digest)), ("127.0.0.1", Status::Running, own["digest"].clone()));
    assert_eq!((entry.epoch, outcome(&stand, "crm").0), (5, Outcome::Failed));
    assert_eq!(stand.docker.containers(), [""; 0]);
}

// An update of mikan looks for this once it is done: the panel's wake-up may have been lost behind it.
#[test]
fn a_newer_snapshot_is_something_to_do() {
    let (stand, a) = with_crm("pending");
    let newer = || super::is_newer(&stand.root).unwrap();
    assert!(!newer(), "it is applied");
    stand.want(&[("crm", &a)]);
    assert!(newer());
    stand.applied();
    assert!(!newer());
    stand.want_text(r#"{"format":1,"gen":5,"installs":{}}"#);
    assert!(!newer(), "an older one changes nothing");
    stand.want_text("{");
    assert!(super::is_newer(&stand.root).is_err());
    fs::remove_file(stand.root.join(PANEL_DIR).join("v3/want.json")).unwrap();
    assert!(!newer());
    stand.want(&[]);
    file(&stand.root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
    assert!(!newer(), "a server without addons v3 has nothing to do");
}

// Switched off, the state has no key of v3 (addon::save_in). The admin gave the tokens to a user of the
// server, and he gets new ones when the addons are on again; not so for an installation that was removed.
#[test]
fn off_and_on_an_external_process_keeps_its_user() {
    let stand = Stand::new("external-off");
    let settings = fs::read_to_string(stand.root.join(crate::config::FILE)).unwrap();
    let off = || {
        file(&stand.root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        crate::addon::tell_version(&stand.root).unwrap();
        assert!(stand.state().get("installs").is_none());
        file(&stand.root, crate::config::FILE, &settings);
    };
    let own = with(&stand.wanted_external("a", 3), "holder", json!(true));
    stand.want(&[("own-bot", &own)]);
    stand.applied();
    let mut state = stand.state();
    state["installs"]["own-bot"]["owner"] = json!("1001");
    for path in ["addons/state.json", "data/panel/addons/state.json"] {
        file(&stand.root, path, &state.to_string());
    }
    for _ in 0..2 {
        off();
        let before = stand.credentials().join("own-bot/bootstrap");
        let before = fs::read(before).ok();
        stand.said();
        stand.applied();
        let entry = stand.entry("own-bot").unwrap();
        assert_eq!((entry.owner.as_str(), entry.status), ("1001", Status::Running));
        assert!(!entry.bot_token_sha256.is_empty(), "it holds the bot");
        let now = fs::read(stand.credentials().join("own-bot/bootstrap")).unwrap();
        assert_ne!(before, Some(now));
        assert!(stand.said().iter().any(|line| line.contains("own-bot has new tokens for 1001")));
    }
    off();
    stand.want_with(&[], &["own-bot"]);
    stand.applied();
    stand.want(&[("own-bot", &own)]);
    stand.applied();
    assert_eq!(stand.entry("own-bot").unwrap().owner, "", "another installation of that name");
}

/// The images of the letters c and d, as Docker is asked for them.
fn image(letter: &str) -> String {
    format!("ghcr.io/acme/{letter}@sha256:{}", letter.repeat(64))
}

// A registry is an author's own. Whoever has his image here is started before any is asked, what is known by
// then is on the disk, and all the pulls of a command have half an hour together: what is left is for the
// next one, which begins with it.
#[test]
fn a_slow_registry_holds_up_no_other_start() {
    let stand = Stand::new("slow");
    let [good, bad, slow, late] = ["a", "b", "c", "d"].map(|letter| stand.wanted(letter, 1));
    for wanted in [&good, &slow, &late] {
        stand.answers(wanted);
    }
    stand.docker.lose("b", None);
    stand.docker.lose("c", Some(1000));
    stand.docker.lose("d", Some(1000));
    let (root, passes) = (stand.root.clone(), stand.time.passing());
    stand.docker.during_pull("c", move || {
        let state: Value = serde_json::from_slice(&fs::read(root.join(PANEL_DIR).join("state.json")).unwrap()).unwrap();
        let installs = &state["installs"];
        assert_eq!((&installs["good"]["status"], &installs["bad"]["last"]["code"]), (&json!("running"), &json!("image_unavailable")));
        passes(Duration::from_secs(1));
        false
    });
    stand.want(&[("bad", &bad), ("good", &good), ("late", &slow), ("later", &late)]);
    let e = format!("{:#}", stand.apply().unwrap_err());
    assert_eq!(e, "start later: the pulls have taken 30 min, and the image is left for the next time");
    assert_eq!(stand.docker.calls(), ["up good 1".to_owned(), format!("cut {}", image("c"))]);
    let last = stand.last("late");
    assert_eq!(
        (last.code.as_str(), last.error.as_str()),
        ("image_unavailable", "its registry did not give the image in 30 min (it was stopped)")
    );
    assert!(stand.entry("later").is_none() && stand.state()["want_gen"] == Value::Null);
    assert!(stand.time.passed() < Duration::from_secs(31 * 60), "{:?}", stand.time.passed());
    stand.applied();
    assert_eq!(
        (stand.is("later"), stand.docker.calls()),
        ("running 1 d".into(), vec![format!("pull {}", image("d")), "up later 1".into()])
    );
}

// Nobody could end the pull otherwise. The mark the start is to take off is there all the while, and is no
// stop of it.
#[test]
fn a_stop_ends_the_pull() {
    let (stand, a) = with_crm("stop-pull");
    let c = stand.wanted("c", 2);
    stand.answers(&c);
    stand.docker.lose("c", Some(1000));
    let (root, lock, mut kernel) = (stand.root.clone(), stand.lock(), stand.kernel.clone());
    let mut asked = false;
    stand.docker.during_pull("c", move || {
        if !std::mem::replace(&mut asked, true) {
            stop(&root, &lock, &mut kernel, "crm", "r1", 5);
        }
        false
    });
    stand.want(&[("crm", &update(&c, &a))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.last("crm").state), ("stopped 1 a".into(), Outcome::Done));
    assert_eq!(stand.docker.calls(), [format!("cut {}", image("c")), "stop crm".into(), "restart=no crm".into()]);
    let mut seconds = 0;
    stand.docker.during_pull("c", move || {
        seconds += 1;
        seconds == 3
    });
    stand.want(&[("crm", &with(&update(&c, &a), "lift", json!("r1")))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.marks().len()), ("running 2 c".into(), 0));
}

// Docker is restarted by an update of its package at any moment. It says nothing of the build: no outcome, and
// the next apply starts it.
#[test]
fn a_docker_that_does_not_answer_is_no_word_of_the_image() {
    let down = "Cannot connect to the Docker daemon";
    for call in ["image_present", "image_volumes", "pull"] {
        let (stand, a) = with_crm(&format!("down-{call}"));
        let c = stand.wanted("c", 2);
        stand.answers(&c);
        if call == "pull" {
            stand.docker.lose("c", Some(1000));
            stand.docker.fail(&format!("pull {}", image("c")), 1, "unexpected EOF");
            let docker = stand.docker.clone();
            stand.docker.during_pull("c", move || {
                docker.fail("image_present", 1, "Cannot connect to the Docker daemon");
                true
            });
        } else {
            stand.docker.fail(call, 1, down);
        }
        let applied = stand.state()["want_gen"].clone();
        stand.want(&[("crm", &update(&c, &a))]);
        assert_eq!(format!("{:#}", stand.apply().unwrap_err()), format!("start crm: {down}"), "{call}");
        assert_eq!((stand.is("crm"), stand.last("crm").state), ("running 1 a".into(), Outcome::Done), "{call}");
        assert_eq!(stand.state()["want_gen"], applied, "{call}");
        stand.applied();
        assert_eq!(stand.is("crm"), "running 2 c", "{call}");
    }
}

// The stamps of the panel never go back, so after a clock that was ahead they stay so for hours. A stop asked
// for after the Start is later than it all the same.
#[test]
fn a_stop_is_later_than_a_start_whatever_the_clock_says() {
    let (stand, a) = with_crm("clock");
    stand.stop("crm", "r1", 5);
    stand.stamps_ahead(Duration::from_secs(3 * 60 * 60));
    let r#gen = stand.want(&[("crm", &with(&a, "lift", json!("r1")))]);
    stand.stop("crm", "r2", r#gen + 1);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.marks().len()), ("stopped 1 a".into(), 1));
    stand.want(&[("crm", &with(&a, "lift", json!("r1")))]);
    stand.applied();
    assert_eq!((stand.is("crm"), stand.marks().len()), ("running 2 a".into(), 0), "a Start after it");
}
