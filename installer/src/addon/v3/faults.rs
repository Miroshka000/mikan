//! Steps that are each done whatever became of the others: a stop drops the network of an addon
//! whose mark could not be written, and the other way round.

use anyhow::{Result, bail};

/// What went wrong of them.
#[derive(Default)]
pub(super) struct Faults(Vec<String>);

impl Faults {
    /// What a step gave; the error of one that failed is kept, and told once when several fail of it.
    pub(super) fn take<T>(&mut self, step: Result<T>) -> Option<T> {
        step.map_err(|e| self.keep(format!("{e:#}"))).ok()
    }

    fn keep(&mut self, fault: String) {
        if !self.0.contains(&fault) {
            self.0.push(fault);
        }
    }

    /// The errors of all of them as one.
    pub(super) fn settle(self) -> Result<()> {
        if self.0.is_empty() {
            return Ok(());
        }
        bail!("{}", self.0.join("; "))
    }
}
