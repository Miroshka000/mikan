//! The one root of the stand in place of Mozilla's (../Cargo.toml).

#![no_std]

use pki_types::{Der, TrustAnchor};

pub const TLS_SERVER_ROOTS: &[TrustAnchor<'static>] = &[TrustAnchor {
    subject: Der::from_slice(include_bytes!("../subject.der")),
    subject_public_key_info: Der::from_slice(include_bytes!("../spki.der")),
    name_constraints: None,
}];
