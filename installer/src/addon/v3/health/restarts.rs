//! The restarts of the containers in the last ten minutes. Docker counts those of a container since it
//! was made, so what each check finds is kept for the next one, in a file of root's own.

use std::collections::BTreeMap;
use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

use crate::addon::r#gen::{CRASHLOOP_RESTARTS, HANDSHAKE_WAIT_SECS, HEALTH_WINDOW_MINS, Outcome, StateInstall, Status};
use crate::addon::v3::engine::Container;
use crate::panelfs;

/// Below DIR, in no backup.
const FILE: &str = "addons/v3/restarts.json";

const WINDOW_MS: u64 = HEALTH_WINDOW_MINS * 60_000;

/// How long the container of a start is not judged: the apply that waits for its handshake is done with
/// it by then, one way or the other.
const TRIAL_MS: u64 = 2 * HANDSHAKE_WAIT_SECS * 1000;

#[derive(Debug, Default, Serialize, Deserialize)]
pub struct Restarts {
    /// The last check, unix milliseconds.
    at: u64,
    installs: BTreeMap<String, Seen>,
}

/// What the last check saw of an installation.
#[derive(Debug, Serialize, Deserialize)]
struct Seen {
    /// Its container, by Docker's id, since when that has been there, and its count of restarts.
    id: String,
    since: u64,
    restarts: u32,
    /// The build, by its manifest: the crashes of one are not those of the next.
    build: String,
    /// The apply that brought it up, by the gen of its want.json. None while a start is waited for, and
    /// for a build that nobody waited for.
    came_up: Option<u64>,
    crashes: Vec<Crashes>,
}

/// The restarts between two checks.
#[derive(Debug, Serialize, Deserialize)]
struct Crashes {
    at: u64,
    restarts: u32,
    /// Those that were for want of memory, as far as is known: Docker tells it of the last one.
    oom: u32,
}

impl Restarts {
    /// Those of the server at root. Without a file that reads, the count begins anew.
    pub fn load(root: &Path) -> Self {
        let read = || -> Result<Self> {
            match fs::read(root.join(FILE)) {
                Ok(text) => serde_json::from_slice(&text).context("it is malformed"),
                Err(e) if e.kind() == ErrorKind::NotFound => Ok(Self::default()),
                Err(e) => Err(e.into()),
            }
        };
        read().unwrap_or_else(|e| {
            crate::warn(&format!("mikan: {FILE} is not used, and the restarts of the addons are counted anew: {e:#}"));
            Self::default()
        })
    }

    pub fn save(&self, root: &Path) -> Result<()> {
        panelfs::write_root(&root.join(FILE), &serde_json::to_vec(self)?)
    }

    /// Takes in what a check at now has found. After a check that was too long ago, or with a clock that
    /// went back, nobody knows when the restarts were: they are not counted.
    pub fn count(&mut self, now: u64, containers: &BTreeMap<String, Container>, entries: &BTreeMap<String, StateInstall>) {
        let known = now.checked_sub(self.at).is_some_and(|since| since < WINDOW_MS);
        let mut before = std::mem::take(&mut self.installs);
        if !known {
            before.clear();
        }
        for (iid, entry) in entries {
            let mut seen = before.remove(iid);
            if let Some(seen) = &mut seen {
                seen.crashes.retain(|crashes| now - crashes.at < WINDOW_MS && seen.build == entry.manifest_sha256);
            }
            let next = match containers.get(iid) {
                Some(container) => Some(Seen::of(container, entry, seen, known, now)),
                // It may be on its way to be made anew.
                None => seen,
            };
            self.installs.extend(next.map(|next| (iid.clone(), next)));
        }
        self.at = now;
    }

    /// The restarts of iid in the window, and how many of them were for want of memory.
    pub fn of(&self, iid: &str) -> (u32, u32) {
        let crashes = self.installs.get(iid).map_or(&[][..], |seen| &seen.crashes);
        crashes.iter().fold((0, 0), |(restarts, oom), more| (restarts.saturating_add(more.restarts), oom.saturating_add(more.oom)))
    }

    /// Whether iid is to be stopped for its restarts. Its build has to be over the time of its start.
    pub fn keeps_crashing(&self, iid: &str, entry: &StateInstall, now: u64) -> bool {
        let tried = |seen: &Seen| entry.status != Status::Starting || now.saturating_sub(seen.since) >= TRIAL_MS;
        self.of(iid).0 >= CRASHLOOP_RESTARTS && self.installs.get(iid).is_some_and(tried)
    }

    /// Lets the restarts of iid be: a stop holds it, and its next start is a new beginning.
    pub fn forget(&mut self, iid: &str) {
        if let Some(seen) = self.installs.get_mut(iid) {
            seen.crashes.clear();
        }
    }
}

impl Seen {
    /// What a check at now sees, after what the one before saw; known: that one was not long ago.
    fn of(container: &Container, entry: &StateInstall, before: Option<Self>, known: bool, now: u64) -> Self {
        let (id, build) = (container.id.clone(), entry.manifest_sha256.clone());
        let same = before.as_ref().filter(|seen| seen.id == container.id);
        let since = same.map_or(now, |seen| seen.since);
        // A container made since the last check has all its restarts since, and so has one that Docker has
        // begun to count anew.
        let more = same.and_then(|seen| container.restarts.checked_sub(seen.restarts)).unwrap_or(container.restarts);
        // While a start is on its way the container may still be the one of the build before.
        let of_entry = container.epoch == entry.epoch;
        let had_come_up = before.as_ref().and_then(|seen| seen.came_up);
        let came_up = if of_entry { came_up(entry) } else { had_come_up };
        let mut crashes = before.map(|seen| seen.crashes).unwrap_or_default();
        if came_up.is_some() && came_up != had_come_up {
            // It has shaken hands since the last check. What it did until then, in this container or in one
            // of the tries before, was the start's to judge.
            crashes.clear();
        } else if known && more > 0 && of_entry {
            crashes.push(Crashes { at: now, restarts: more, oom: container.oom_killed.into() });
        }
        Self { id, since, restarts: container.restarts, build, came_up, crashes }
    }
}

/// Which apply has seen the build of entry come up (Seen::came_up). New tokens and a boot start the
/// build in another container and leave this as it is.
fn came_up(entry: &StateInstall) -> Option<u64> {
    entry.last.as_ref().filter(|last| entry.status == Status::Running && last.state == Outcome::Done).map(|last| last.r#gen)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::fixture;
    use crate::testdir::tmpdir;

    const MINUTE: u64 = 60_000;
    const T0: u64 = 1_797_930_960_000;

    /// What a check finds of crm: its container, by the id, with so many restarts.
    fn container(id: &str, restarts: u32) -> Container {
        Container {
            iid: "crm".into(),
            epoch: 1,
            id: id.into(),
            running: true,
            restarting: false,
            restarts,
            oom_killed: false,
            started_at: 1,
        }
    }

    fn entry(build: &str) -> StateInstall {
        let place = Place { addr: "172.30.0.2".parse().unwrap(), uid: 70002 };
        StateInstall { manifest_sha256: build.into(), ..fixture::container(place, 1) }
    }

    fn check(restarts: &mut Restarts, at: u64, found: Option<Container>, entry: StateInstall) -> (u32, u32) {
        restarts.count(
            at,
            &found.map(|container| ("crm".to_owned(), container)).into_iter().collect(),
            &[("crm".to_owned(), entry)].into(),
        );
        restarts.of("crm")
    }

    #[test]
    fn restarts_are_counted_over_ten_minutes() {
        let mut restarts = Restarts::default();
        // minute, container, its restarts, all in the window
        for (minute, id, count, want) in [
            (0, "a", 40, 0), // when those were nobody knows
            (1, "a", 42, 2),
            (2, "a", 42, 2),
            (3, "b", 1, 3), // made anew: none is lost and none counted twice
            (4, "b", 1, 3),
            (5, "b", 0, 3), // Docker counts anew after docker start
            (6, "b", 1, 4),
            (10, "b", 1, 4),
            (11, "b", 1, 2), // those of minute 1 are ten minutes old
            (13, "b", 1, 1),
            (40, "b", 9, 0), // no check for so long
            (41, "b", 10, 1),
            (30, "b", 12, 0), // the clock went back
        ] {
            assert_eq!(check(&mut restarts, T0 + minute * MINUTE, Some(container(id, count)), entry("x")).0, want, "minute {minute}");
        }
    }

    #[test]
    fn the_crashes_of_a_build_are_its_own() {
        let mut restarts = Restarts::default();
        check(&mut restarts, T0, Some(container("a", 0)), entry("x"));
        assert_eq!(check(&mut restarts, T0 + 1, Some(Container { oom_killed: true, ..container("a", 3) }), entry("x")), (3, 1));
        assert_eq!(check(&mut restarts, T0 + 2, None, entry("x")), (3, 1), "between two containers");
        // the state has the build that is about to start, and Docker still the container before
        let next = StateInstall { epoch: 2, ..entry("y") };
        assert_eq!(check(&mut restarts, T0 + 3, Some(container("a", 7)), next.clone()), (0, 0));
        assert_eq!(check(&mut restarts, T0 + 4, Some(Container { epoch: 2, ..container("b", 1) }), next), (1, 0));
        restarts.forget("crm");
        assert_eq!(restarts.of("crm"), (0, 0));
    }

    #[test]
    fn the_count_is_kept_from_one_check_to_the_next() {
        let root = tmpdir("restarts");
        let mut restarts = Restarts::load(&root);
        check(&mut restarts, T0, Some(container("a", 0)), entry("x"));
        check(&mut restarts, T0 + 1, Some(container("a", 5)), entry("x"));
        restarts.save(&root).unwrap();
        assert_eq!(Restarts::load(&root).of("crm"), (5, 0));
        fs::write(root.join(FILE), "{").unwrap();
        assert_eq!(Restarts::load(&root).of("crm"), (0, 0));
        fs::remove_dir_all(&root).unwrap();
    }
}
