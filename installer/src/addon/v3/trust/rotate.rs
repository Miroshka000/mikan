//! The changes of a publisher's key (§2.6): each is a document of its own that the key before has signed.
//! The twin of rotate.go of v3trust.

use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use ed25519_dalek::Signature;
use serde::Deserialize;

use super::docs::{Document, not_ahead, read};
use super::fault::{Fault, Refused, Result};
use super::form::{is_fingerprint, is_namespace, is_seq, time};
use super::key::Key;
use super::sig;
use super::verdict::{PUBLISHER_MISMATCH, PUBLISHER_REVOKED, missing};
use crate::addon::r#gen::{TRUST_PUBLISHER_DOC, TRUST_PUBLISHER_ROTATE};

/// The base64 of the 4 KiB a rotation may have.
const DOC_MAX: usize = 5464;

/// A change as the publisher's doc holds it: the document in base64 and its signature.
#[derive(Deserialize)]
pub struct RotationForm {
    doc: String,
    sig: String,
}

#[derive(Deserialize)]
struct RotateForm {
    #[serde(rename = "format")]
    _format: u32,
    ns: String,
    old_fp: String,
    new_key: String,
    seq: i64,
    at: String,
}

/// A change of a key: the one with the fingerprint old_fp signed body, which names the next.
#[derive(Debug)]
pub struct Rotation {
    old_fp: String,
    pub next: Key,
    body: Vec<u8>,
    sig: Signature,
}

fn malformed(i: usize, what: impl std::fmt::Display) -> Refused {
    Refused::malformed(&TRUST_PUBLISHER_ROTATE, format_args!("rotation {i}: {what}"))
}

/// Reads the changes of the key of the publisher ns, oldest first: each is signed by the key before it,
/// their seq grows and no key comes twice. Of the first key they have the fingerprint alone, so its
/// signature is checked once somebody brings the key (Document::rotation_of).
pub fn read_all(forms: &[RotationForm], ns: &str, now: i64) -> Result<Vec<Rotation>> {
    let mut rotations: Vec<Rotation> = Vec::with_capacity(forms.len());
    let mut met: Vec<String> = Vec::new();
    let mut last_seq = 0;
    for (i, form) in forms.iter().enumerate() {
        let (rotation, of, seq) = read_one(i, form, now)?;
        let next = rotation.next.fingerprint();
        if i == 0 {
            met.push(rotation.old_fp.clone());
        }
        if of != ns {
            return Err(malformed(i, format_args!("it is of {of}, not of {ns}")));
        }
        if seq <= last_seq {
            return Err(malformed(i, format_args!("its seq is {seq} after {last_seq}")));
        }
        if let Some(before) = rotations.last()
            && before.next.fingerprint() != rotation.old_fp
        {
            return Err(malformed(i, format_args!("it goes from {}, which is not the key before it", rotation.old_fp)));
        }
        if met.contains(&next) {
            return Err(malformed(i, format_args!("it goes back to {next}")));
        }
        if let Some(before) = rotations.last() {
            rotation.signed_by(&before.next).map_err(|e| Refused::document(&TRUST_PUBLISHER_ROTATE, Fault::Signature, e))?;
        }
        met.push(next);
        last_seq = seq;
        rotations.push(rotation);
    }
    Ok(rotations)
}

/// Reads one change without its signature: with it the publisher and the seq it names.
fn read_one(i: usize, form: &RotationForm, now: i64) -> Result<(Rotation, String, i64)> {
    let kind = &TRUST_PUBLISHER_ROTATE;
    if form.doc.len() > DOC_MAX {
        return Err(malformed(i, "it is over 4 KiB"));
    }
    let body = STANDARD.decode(&form.doc).map_err(|e| malformed(i, e))?;
    let sig = sig::parse(&form.sig).map_err(|e| Refused::document(kind, Fault::Signature, format_args!("{e:#}")))?;
    let doc: RotateForm = read(kind, &body)?;
    let at = time(&doc.at).filter(|_| is_namespace(&doc.ns) && is_fingerprint(&doc.old_fp) && is_seq(doc.seq));
    let at = at.ok_or_else(|| malformed(i, "a field of it is not in its form"))?;
    let next = Key::parse(&doc.new_key).map_err(|e| malformed(i, format_args!("{e:#}")))?;
    not_ahead(kind, at, now)?;
    Ok((Rotation { old_fp: doc.old_fp, next, body, sig }, doc.ns, doc.seq))
}

impl Rotation {
    fn signed_by(&self, key: &Key) -> std::result::Result<(), String> {
        sig::verify(&TRUST_PUBLISHER_ROTATE, key, &self.body, &self.sig).map_err(|e| format!("{e:#}"))
    }
}

impl Document {
    /// The place among the rotations of the one that key signed: it is a former key of the publisher.
    /// The rest of the signatures were checked by the keys the chain names itself.
    pub fn rotation_of(&self, key: &Key) -> Result<usize> {
        if !self.whole {
            return Err(missing(&TRUST_PUBLISHER_DOC, &self.r#ref));
        }
        let fp = key.fingerprint();
        let mismatch = |reason: String| Refused::build(PUBLISHER_MISMATCH, "", reason);
        let place = self.rotations.iter().position(|rotation| rotation.old_fp == fp);
        let place = place.ok_or_else(|| mismatch(format!("{fp} is no key of the publisher of {}", self.r#ref)))?;
        self.rotations[place].signed_by(key).map_err(|e| mismatch(format!("{fp} has not signed its rotation: {e}")))?;
        Ok(place)
    }

    /// The fingerprints of key and of the keys after it, the publisher's current one last: each has signed
    /// the change to the next, and revoked names none that did.
    pub fn successors(&self, key: &Key, revoked: impl Fn(&str) -> bool) -> Result<Vec<String>> {
        let mut fps = vec![key.fingerprint()];
        if self.key == *key {
            return Ok(fps);
        }
        for rotation in &self.rotations[self.rotation_of(key)?..] {
            if revoked(&rotation.old_fp) {
                let reason = format_args!("{} is revoked and hands its place to no key", rotation.old_fp);
                return Err(Refused::build(PUBLISHER_REVOKED, "", reason));
            }
            fps.push(rotation.next.fingerprint());
        }
        Ok(fps)
    }
}
