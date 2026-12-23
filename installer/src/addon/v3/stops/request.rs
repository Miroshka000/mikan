//! A stop to carry out.

use std::path::Path;
use std::time::SystemTime;

use anyhow::{Result, bail};

use crate::addon::r#gen::{Stop, StopRequest, StoppedBy};
use crate::addon::v3::want::Want;
use crate::addon::validate::valid_id;
use crate::{clock, hostreq, setup};

/// How far ahead of both the clock and the last want.json a request of the panel's may be, in
/// milliseconds: by as much as the clock was set back since that file was written, which is hours
/// when it had the wrong time zone.
const AHEAD_MS: u64 = 24 * 60 * 60 * 1000;

/// A stop of one installation: who asks for it, and when. Its names are sound, as they go into a
/// path, into stops.json and to the panel's page.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Request {
    iid: String,
    id: String,
    by: StoppedBy,
    /// When it was asked for, unix milliseconds, by the asker's word.
    at: u64,
}

impl Request {
    /// The panel's, from stop/<iid>.
    pub fn of_panel(iid: &str, asked: &StopRequest) -> Result<Self> {
        Self::new(iid, asked.id.clone(), StoppedBy::Panel, asked.at)
    }

    /// The admin's on this server, mikan addon stop.
    pub fn of_admin(iid: &str) -> Result<Self> {
        Self::new(iid, own_id()?, StoppedBy::Cli, now())
    }

    /// The host's own, of an installation that keeps crashing.
    pub fn of_health(iid: &str) -> Result<Self> {
        Self::new(iid, own_id()?, StoppedBy::Health, now())
    }

    /// The one that made the mark of iid, for what is left of it.
    pub(super) fn of_mark(iid: &str, mark: &Stop) -> Self {
        Self { iid: iid.to_owned(), id: mark.id.clone(), by: mark.by, at: mark.at }
    }

    fn new(iid: &str, id: String, by: StoppedBy, at: u64) -> Result<Self> {
        if !valid_id(iid) {
            bail!("{iid:?} is no addon's id");
        }
        if !hostreq::valid_id(&id) {
            bail!("the stop of {iid} has an id that is none: {id:?}");
        }
        Ok(Self { iid: iid.to_owned(), id, by, at })
    }

    pub fn iid(&self) -> &str {
        &self.iid
    }

    /// The mark of the installation once this stop is made, from the one that is there. A request of
    /// the panel's counts as one of latest when it is of a later time.
    pub(super) fn mark(&self, there: Option<Stop>, latest: u64) -> Stop {
        let stopped = there.unwrap_or_else(|| Stop {
            id: self.id.clone(),
            by: self.by,
            at: now(),
            nft: false,
            container: false,
            req: String::new(),
            req_at: 0,
        });
        match self.by {
            // Its request is done, and the mark stays that of the first stop: the panel asks again
            // before a removal, for one.
            StoppedBy::Panel => Stop { req: self.id.clone(), req_at: self.at.min(latest), ..stopped },
            // The admin's own is a new stop though nothing runs: a start may be on its way that takes
            // off the mark the panel has seen, and nobody there has seen this one.
            StoppedBy::Cli => Stop { id: self.id.clone(), by: self.by, at: self.at, ..stopped },
            // The crashes of what somebody has stopped are no news.
            StoppedBy::Health => stopped,
        }
    }

    /// Whether mark says that this stop is made: it made the mark, or is the last request done.
    pub(super) fn made(&self, mark: &Stop) -> bool {
        mark.id == self.id || mark.req == self.id
    }
}

/// The latest time a request of the panel of the server at root may be of. The panel's times never go
/// back: when the clock does they count on from the last one, the gens of want.json among them, and so
/// tell which came first, a start or a stop (Marks::lift). A request ahead of the clock is left so:
/// cut to it, the stop would be of a time before the start it came after. One that is far ahead of
/// the last want.json too is cut, as no start would ever be later than it.
pub(super) fn latest(root: &Path) -> u64 {
    let last = Want::load(root).ok().flatten().map_or(0, |want| want.r#gen);
    now().max(last).saturating_add(AHEAD_MS)
}

fn now() -> u64 {
    clock::unix_ms(SystemTime::now())
}

/// An id for a stop of this host's, in the form of the panel's.
fn own_id() -> Result<String> {
    setup::token(32, b"0123456789abcdef")
}
