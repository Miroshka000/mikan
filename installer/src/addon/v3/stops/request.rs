//! A stop to carry out.

use std::time::SystemTime;

use anyhow::{Result, bail};

use crate::addon::r#gen::{Stop, StopRequest, StoppedBy};
use crate::addon::validate::valid_id;
use crate::{clock, hostreq, setup};

/// A stop of one installation: who asks for it, and when. Its names are sound, as they go into a
/// path, into stops.json and to the panel's page.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Request {
    iid: String,
    id: String,
    by: StoppedBy,
    /// When it was asked for, unix milliseconds: not later than now, whatever the asker's clock.
    at: u64,
}

impl Request {
    /// The panel's, from stop/<iid>.
    pub fn of_panel(iid: &str, asked: &StopRequest) -> Result<Self> {
        Self::new(iid, asked.id.clone(), StoppedBy::Panel, asked.at.min(now()))
    }

    /// The admin's on this server, mikan addon stop.
    pub fn of_admin(iid: &str) -> Result<Self> {
        Self::new(iid, own_id()?, StoppedBy::Cli, now())
    }

    /// The host's own, of an installation that keeps crashing.
    pub fn of_health(iid: &str) -> Result<Self> {
        Self::new(iid, own_id()?, StoppedBy::Health, now())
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

    /// The mark of the installation once this stop is done, from the one it has.
    pub(super) fn mark(&self, there: Option<Stop>) -> Stop {
        match (there, self.by) {
            // The panel asks again, before a removal for one: the mark is that of the first stop, and
            // says this request is done as well.
            (Some(mark), StoppedBy::Panel) => Stop { req: self.id.clone(), req_at: self.at, ..mark },
            // A new stop, though nothing runs: a start may be on its way that takes off the mark the
            // panel has seen, and the panel has not seen this one (§4.9).
            (Some(mark), StoppedBy::Cli) => Stop { id: self.id.clone(), by: self.by, at: self.at, ..mark },
            // Somebody has stopped it before: the crashes are no news.
            (Some(mark), StoppedBy::Health) => mark,
            (None, by) => {
                let asked = if by == StoppedBy::Panel { (self.id.clone(), self.at) } else { Default::default() };
                Stop { id: self.id.clone(), by, at: now(), nft: false, container: false, req: asked.0, req_at: asked.1 }
            }
        }
    }

    /// Whether mark says that this stop is done, and no later one has come since.
    pub(super) fn made(&self, mark: &Stop) -> bool {
        mark.id == self.id || mark.req == self.id
    }
}

fn now() -> u64 {
    clock::unix_ms(SystemTime::now())
}

/// An id for a stop of this host's, in the form of the panel's.
fn own_id() -> Result<String> {
    setup::token(32, b"0123456789abcdef")
}
