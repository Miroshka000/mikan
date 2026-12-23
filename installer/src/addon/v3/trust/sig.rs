//! Ed25519 signatures in the context of a kind of document (§2.3): the twin of addontrust's
//! ParseSig, ParseSigFile and Verify.

use anyhow::{Context, Result, bail};
use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use ed25519_dalek::Signature;

use super::key::Key;
use crate::addon::r#gen::TrustDocument;

/// What a .sig file may hold after its signature: a file ends in a newline, and an editor may
/// leave a CR, spaces or tabs.
const SIG_FILE_END: [char; 4] = [' ', '\t', '\r', '\n'];

/// Reads a signature as a document's field holds it, manifest_sig and rotations[].sig: the
/// standard base64, with padding, of its 64 bytes and nothing else. A .sig file is
/// parse_file's.
pub fn parse(text: &str) -> Result<Signature> {
    let raw = STANDARD.decode(text).context("the signature is not base64")?;
    let Ok(raw) = raw.as_slice().try_into() else {
        bail!("a signature is {} bytes, not {}", Signature::BYTE_SIZE, raw.len());
    };
    Ok(Signature::from_bytes(raw))
}

/// Reads a .sig file next to a document: the signature as parse reads it, and after it spaces,
/// tabs, CR and LF, which are dropped. str::trim_end would drop more, such as a no-break space,
/// and take a file the panel refuses.
pub fn parse_file(bytes: &[u8]) -> Result<Signature> {
    let text = std::str::from_utf8(bytes).context("the signature is not text")?;
    parse(text.trim_end_matches(SIG_FILE_END))
}

/// Checks that sig signs doc as a document of this kind under key: Ed25519 over the context line
/// and then the document's bytes as they are. verify_strict refuses what the panel refuses, an R
/// of small order or not encoded canonically and an S not below the order of the group; the key
/// passed the same checks when it was read. A document without a context is not signed itself: a
/// hash in the document above it holds it, and a signature over the bare bytes is one every kind
/// would share.
pub fn verify(kind: &TrustDocument, key: &Key, doc: &[u8], sig: &Signature) -> Result<()> {
    if kind.context.is_empty() {
        bail!("the {} has no signature of its own", kind.name);
    }
    let signed = [kind.context.as_bytes(), doc].concat();
    key.verifying_key().verify_strict(&signed, sig).with_context(|| format!("the signature of the {} does not hold", kind.name))
}

#[cfg(test)]
mod tests {
    use ed25519_dalek::{Signer, SigningKey};

    use super::*;
    use crate::addon::r#gen::{TRUST_ADDON_DOC, TRUST_DOCUMENTS, TRUST_SOURCE_INDEX};

    const DOC: &[u8] = br#"{"format": 3}"#;

    fn signer() -> SigningKey {
        SigningKey::from_bytes(&[9; 32])
    }

    fn key(signer: &SigningKey) -> Key {
        Key::from_raw(signer.verifying_key().as_bytes()).unwrap()
    }

    fn sign(signer: &SigningKey, context: &str, doc: &[u8]) -> Signature {
        signer.sign(&[context.as_bytes(), doc].concat())
    }

    // One kind of document never passes for another, whoever holds which key.
    #[test]
    fn a_signature_holds_in_its_own_context_alone() {
        let signer = signer();
        let signed = || TRUST_DOCUMENTS.iter().filter(|d| !d.context.is_empty());
        for made_as in signed() {
            let sig = sign(&signer, made_as.context, DOC);
            for read_as in signed() {
                let verdict = verify(read_as, &key(&signer), DOC, &sig);
                assert_eq!(verdict.is_ok(), read_as == made_as, "signed as {}, read as {}: {verdict:?}", made_as.name, read_as.name);
            }
        }
    }

    // A document with no context of its own is held by a hash above it: a signature over bare
    // bytes is one every kind would share.
    #[test]
    fn a_document_that_is_not_signed_takes_no_signature() {
        let signer = signer();
        let bare = sign(&signer, "", DOC);
        assert!(verify(&TRUST_ADDON_DOC, &key(&signer), DOC, &bare).is_err());
        assert!(verify(&TRUST_SOURCE_INDEX, &key(&signer), DOC, &bare).is_err());
    }

    #[test]
    fn a_change_of_the_key_the_document_or_the_signature_is_refused() {
        let signer = signer();
        let sig = sign(&signer, TRUST_SOURCE_INDEX.context, DOC);
        verify(&TRUST_SOURCE_INDEX, &key(&signer), DOC, &sig).unwrap();
        let other = SigningKey::from_bytes(&[8; 32]);
        assert!(verify(&TRUST_SOURCE_INDEX, &key(&other), DOC, &sig).is_err());
        assert!(verify(&TRUST_SOURCE_INDEX, &key(&signer), br#"{"format": 4}"#, &sig).is_err());
        for i in 0..Signature::BYTE_SIZE {
            let mut bytes = sig.to_bytes();
            bytes[i] ^= 1;
            assert!(verify(&TRUST_SOURCE_INDEX, &key(&signer), DOC, &Signature::from_bytes(&bytes)).is_err(), "byte {i}");
        }
    }

    // What str::trim drops and the panel does not (addontrust.ParseSigFile).
    #[test]
    fn a_sig_file_ends_in_spaces_tabs_cr_and_lf_alone() {
        use base64::Engine;
        let text = base64::engine::general_purpose::STANDARD.encode(sign(&signer(), "", DOC).to_bytes());
        assert!(parse_file(format!("{text} \t\r\n\n").as_bytes()).is_ok());
        for end in ["\u{a0}", "\u{2003}", "\u{85}", "\u{2028}", "\u{feff}", "\u{b}", "\u{c}", "\0", "\n\u{a0}\n", "#"] {
            assert!(parse_file(format!("{text}{end}").as_bytes()).is_err(), "{end:?}");
        }
        assert!(parse_file(&[text.as_bytes(), b"\xff\n"].concat()).is_err(), "a byte that is no UTF-8");
    }
}
