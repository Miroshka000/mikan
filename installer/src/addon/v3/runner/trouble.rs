//! What keeps a build from running, by whose it is.

use anyhow::{Error, anyhow};

use crate::addon::v3::alloc::SubnetFull;
use crate::addon::v3::failure::Failure;
use crate::addon::v3::image::ImageFault;

#[derive(Debug)]
pub enum Trouble {
    /// The build's own. The panel is told of it, and gives the build up.
    Build(Failure),
    /// The server's: a Docker that does not answer, a table nft does not take, a full disk. It says nothing
    /// of the build, which a later apply starts.
    Server(Error),
}

impl From<Failure> for Trouble {
    fn from(failure: Failure) -> Self {
        Self::Build(failure)
    }
}

impl From<ImageFault> for Trouble {
    fn from(fault: ImageFault) -> Self {
        match fault.code() {
            Some(code) => Self::Build(Failure::new(code, &fault)),
            None => Self::Server(anyhow!("{fault}")),
        }
    }
}

impl From<SubnetFull> for Trouble {
    fn from(full: SubnetFull) -> Self {
        Self::Build(full.into())
    }
}

impl From<Error> for Trouble {
    fn from(error: Error) -> Self {
        Self::Server(error)
    }
}

impl From<Trouble> for Error {
    fn from(trouble: Trouble) -> Self {
        match trouble {
            Trouble::Build(failure) => anyhow!(failure.error),
            Trouble::Server(error) => error,
        }
    }
}
