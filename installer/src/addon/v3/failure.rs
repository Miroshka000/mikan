//! Why a build does not run here, in the words the panel is told it by (last of state.json).

use std::fmt::Display;

use super::alloc::SubnetFull;
use super::image::ImageFault;
use super::sound::one_line;
use crate::addon::r#gen::{Last, Outcome, WantInstall};

/// The names of outcome_codes of host.yaml, but for those of an image (ImageFault::code) and of an
/// entry of want.json that is not in its form (sound::WANT_INVALID).
pub const NO_HANDSHAKE: &str = "no_handshake";
pub const START_FAILED: &str = "start_failed";
pub const MANIFEST_MISMATCH: &str = "manifest_mismatch";
pub const RUNTIME_UNSUPPORTED: &str = "runtime_unsupported";
pub const CHAIN_UNCHECKED: &str = "chain_unchecked";
pub const SOURCE_KEY_CHANGED: &str = "source_key_changed";
pub const IID_TAKEN: &str = "iid_taken";
pub const SUBNET_FULL: &str = "subnet_full";

/// A build that was not started, or did not come up.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Failure {
    /// Of outcome_codes, or for the chain of trust of errors.yaml.
    pub code: &'static str,
    /// One line for the admin, without a token.
    pub error: String,
}

impl Failure {
    pub fn new(code: &'static str, error: impl Display) -> Self {
        Self { code, error: one_line(&error.to_string()) }
    }

    /// Docker did not start the container.
    pub fn of_start(error: &anyhow::Error) -> Self {
        Self::new(START_FAILED, format_args!("{error:#}"))
    }

    /// How the build of wanted went, which the want.json of this gen asked for. It was tried and has
    /// failed, or the host would not try it at all.
    pub fn last(&self, r#gen: u64, wanted: &WantInstall) -> Last {
        let tried = [NO_HANDSHAKE, START_FAILED].contains(&self.code);
        let state = if tried { Outcome::Failed } else { Outcome::Refused };
        Last { state, code: self.code.to_owned(), error: self.error.clone(), ..done(r#gen, wanted) }
    }
}

impl From<ImageFault> for Failure {
    fn from(fault: ImageFault) -> Self {
        Self::new(fault.code(), &fault)
    }
}

impl From<SubnetFull> for Failure {
    fn from(full: SubnetFull) -> Self {
        Self::new(SUBNET_FULL, full)
    }
}

/// The outcome of a build that runs as the want.json of this gen asked for.
pub fn done(r#gen: u64, wanted: &WantInstall) -> Last {
    Last {
        r#gen,
        rev: wanted.rev,
        digest: wanted.digest.clone(),
        manifest_sha256: wanted.manifest_sha256.clone(),
        state: Outcome::Done,
        code: String::new(),
        error: String::new(),
    }
}

#[cfg(test)]
mod tests {
    use anyhow::anyhow;

    use super::super::sound::WANT_INVALID;
    use super::*;

    #[test]
    fn the_codes_are_of_the_contract() {
        let contract = include_str!("../../../../spec/addons/host.yaml");
        for code in [
            NO_HANDSHAKE,
            START_FAILED,
            MANIFEST_MISMATCH,
            RUNTIME_UNSUPPORTED,
            CHAIN_UNCHECKED,
            SOURCE_KEY_CHANGED,
            IID_TAKEN,
            SUBNET_FULL,
            WANT_INVALID,
        ] {
            assert!(contract.lines().any(|line| line == format!("  {code}:")), "{code}");
        }
    }

    // failed is a build that was started, refused one that was not: the panel tells the admin which.
    #[test]
    fn an_outcome_is_of_the_build_that_was_asked_for() {
        let want: serde_json::Value = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/want.json")).unwrap();
        let wanted: WantInstall = serde_json::from_value(want["installs"]["referrals"].clone()).unwrap();
        let state: serde_json::Value = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/state.json")).unwrap();
        let example: Last = serde_json::from_value(state["installs"]["referrals"]["last"].clone()).unwrap();
        let failure = Failure::new(NO_HANDSHAKE, "no handshake in 60 s, twice");
        assert_eq!(failure.last(1_797_930_900_123, &wanted), example);
        let failed = Failure::of_start(&anyhow!("exec format error\n").context("docker compose up")).last(7, &wanted);
        assert_eq!(
            (failed.state, failed.code.as_str(), failed.error.as_str()),
            (Outcome::Failed, "start_failed", "docker compose up: exec format error")
        );
        for code in [MANIFEST_MISMATCH, RUNTIME_UNSUPPORTED, CHAIN_UNCHECKED, IID_TAKEN, SUBNET_FULL] {
            assert_eq!(Failure::new(code, "x").last(7, &wanted).state, Outcome::Refused, "{code}");
        }
        for (fault, state) in [(ImageFault::Size("x".into()), Outcome::Refused), (ImageFault::Engine("x".into()), Outcome::Failed)] {
            assert_eq!(Failure::from(fault).last(7, &wanted).state, state);
        }
        let last = done(9, &wanted);
        assert_eq!((last.r#gen, last.rev, last.state, last.code.as_str()), (9, 8, Outcome::Done, ""));
        assert_eq!((&last.digest, &last.manifest_sha256), (&wanted.digest, &wanted.manifest_sha256));
    }
}
