//! The keys trust v3 is signed with (§2.3): the twin of addontrust's ParsePublisherKey and
//! Fingerprint.

use anyhow::{Context, Result, bail};
use base64::Engine;
use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD};
use ed25519_dalek::VerifyingKey;
use sha2::{Digest, Sha256};

use crate::addon::r#gen::{FINGERPRINT_PREFIX, KEY_PREFIX, KEY_SPKI_PREFIX};

/// A key of a publisher, a source, the catalog, its freshness or the registry: a point the panel
/// takes for one, encoded canonically and not of small order.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Key(VerifyingKey);

impl Key {
    /// Reads a key as the documents write it, publisher.key and the keys of the catalog's root
    /// alike: "ed25519:" and the standard base64, with padding, of the 44-byte DER of its
    /// SubjectPublicKeyInfo. Any other form of the DER or of base64 is refused, so no two
    /// readers take one text for two keys.
    pub fn parse(text: &str) -> Result<Self> {
        let Some(der) = text.strip_prefix(KEY_PREFIX) else {
            bail!("a key starts with {KEY_PREFIX}");
        };
        let der = STANDARD.decode(der).context("the key is not base64")?;
        let raw = der.strip_prefix(&KEY_SPKI_PREFIX).and_then(|raw| raw.try_into().ok());
        Self::from_raw(raw.context("a key is the SubjectPublicKeyInfo of an Ed25519 key")?)
    }

    /// Takes the 32 bytes of a key. VerifyingKey::from_bytes takes a y that is not below p and a
    /// sign of an x that is 0, which RFC 8032 (5.1.3) and the panel refuse: a point that encodes
    /// to other bytes than it came from is no key.
    pub fn from_raw(raw: &[u8; 32]) -> Result<Self> {
        let key = VerifyingKey::from_bytes(raw).context("the key is no point of the curve")?;
        if key.to_edwards().compress().as_bytes() != raw {
            bail!("the key is not encoded canonically");
        }
        if key.is_weak() {
            bail!("the key is of small order: anyone can sign under it");
        }
        Ok(Self(key))
    }

    /// How an admin sees the key and how revocations name it: "SHA256:" and base64 without
    /// padding of sha256 over its 32 bytes.
    pub fn fingerprint(&self) -> String {
        format!("{FINGERPRINT_PREFIX}{}", STANDARD_NO_PAD.encode(Sha256::digest(self.0.as_bytes())))
    }

    pub(super) fn verifying_key(&self) -> &VerifyingKey {
        &self.0
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// p of edwards25519 (RFC 8032, 5.1), 2^255 - 19, as an encoding holds it.
    fn field_prime() -> [u8; 32] {
        let mut p = [0xff; 32];
        p[0] = 0xed;
        p[31] = 0x7f;
        p
    }

    // VerifyingKey::from_bytes takes the points among these: the encoding is all that is wrong.
    #[test]
    fn a_y_that_is_not_below_p_is_no_key() {
        let mut taken_by_dalek = 0;
        for above in 0..19 {
            for sign in [0, 0x80] {
                let mut raw = field_prime();
                raw[0] += above;
                raw[31] |= sign;
                assert!(Key::from_raw(&raw).is_err(), "y = p + {above}, sign {sign:#x}");
                taken_by_dalek += usize::from(VerifyingKey::from_bytes(&raw).is_ok_and(|key| !key.is_weak()));
            }
        }
        assert!(taken_by_dalek > 0, "from_bytes refuses them too: the case proves nothing");
    }

    // x is 0 at y = 1 and y = p - 1, and has no sign (RFC 8032, 5.1.3).
    #[test]
    fn a_sign_of_zero_is_no_key() {
        let mut one = [0; 32];
        one[0] = 1;
        let mut minus_one = field_prime();
        minus_one[0] -= 1;
        for mut raw in [one, minus_one] {
            raw[31] |= 0x80;
            let refused = Key::from_raw(&raw).unwrap_err().to_string();
            assert!(refused.contains("canonical"), "{refused}");
        }
    }
}
