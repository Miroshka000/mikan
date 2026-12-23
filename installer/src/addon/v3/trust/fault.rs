//! Why a chain of trust does not hold: the words of internal/panel/addons/v3trust, which the shared
//! verdicts of testdata/addons-v3/chains.json are written in.

use std::fmt;

use super::strict::DecodeError;
use crate::addon::r#gen::TrustDocument;

pub type Result<T> = std::result::Result<T, Refused>;

/// What is wrong with a document of a chain.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Fault {
    /// No key that may sign it has signed these bytes as this kind of document.
    Signature,
    /// A format this mikan does not read.
    Format,
    /// Not strict JSON, or it breaks its schema or a rule of the contract.
    Malformed,
    /// Older than the newest one seen or than the root the build knows, or another one under the same
    /// seq.
    RolledBack,
    /// It ends further ahead than its kind may, or is of a time to come: a wrong clock of the server
    /// looks the same.
    Term,
    /// The bytes are not those the document above it names.
    Hash,
    /// The freshness of another root.
    OtherRoot,
    /// It has not been given.
    Incomplete,
}

/// A version the chain does not vouch for.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Refused {
    /// A document of the chain is not taken, so nothing it says counts.
    Document { document: &'static str, fault: Fault, reason: String },
    /// The root has no such addon, or its doc no such version.
    Unlisted(String),
    /// The chain is sound and speaks against the version, or is out of date: a code of errors.yaml
    /// with its value.
    Build { code: &'static str, value: String, reason: String },
}

impl Refused {
    pub fn document(kind: &TrustDocument, fault: Fault, reason: impl fmt::Display) -> Self {
        Self::Document { document: kind.name, fault, reason: reason.to_string() }
    }

    pub fn malformed(kind: &TrustDocument, reason: impl fmt::Display) -> Self {
        Self::document(kind, Fault::Malformed, reason)
    }

    pub fn build(code: &'static str, value: impl Into<String>, reason: impl fmt::Display) -> Self {
        Self::Build { code, value: value.into(), reason: reason.to_string() }
    }

    /// Whether the version is refused with this code of errors.yaml.
    pub fn is_code(&self, wanted: &str) -> bool {
        matches!(self, Self::Build { code, .. } if *code == wanted)
    }

    /// Whether a document the check needs is not there, or another one is in its place.
    pub fn is_missing(&self) -> bool {
        matches!(self, Self::Document { fault: Fault::Incomplete | Fault::Hash, .. })
    }
}

impl fmt::Display for Refused {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Document { document, fault, reason } => {
                let fault = match fault {
                    Fault::Signature => "its signature does not hold",
                    Fault::Format => "its format is unknown",
                    Fault::Malformed => "it is malformed",
                    Fault::RolledBack => "it is older than one seen before",
                    Fault::Term => "a time of it is out of bounds",
                    Fault::Hash => "it is not the one the document above names",
                    Fault::OtherRoot => "it is of another root",
                    Fault::Incomplete => "it is missing",
                };
                write!(f, "{document}: {fault}: {reason}")
            }
            Self::Unlisted(reason) | Self::Build { reason, .. } => f.write_str(reason),
        }
    }
}

/// A flaw of a value: which rule of its schema or of the contract it breaks.
pub type Check = std::result::Result<(), String>;

pub fn need(ok: bool, what: &str) -> Check {
    if ok { Ok(()) } else { Err(what.to_owned()) }
}

pub fn malformed_json(kind: &TrustDocument) -> impl Fn(DecodeError) -> Refused {
    move |fault| Refused::malformed(kind, fault)
}
