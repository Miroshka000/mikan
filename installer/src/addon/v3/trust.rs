//! What trust v3 of the addons signs, as the host reads and checks it (§2.3): strict JSON, the
//! keys of publishers and catalogs with their fingerprints, and Ed25519 signatures in the
//! context of a kind of document. It is the twin of sdk/addon-go/addontrust, which the panel
//! and the SDK's tools share: both run testdata/addons-v3/{strict-json,signatures}.json, so the
//! admin never approves bytes this host would read otherwise.
//!
//! On these stands the chain of trust of a version (chain), the twin of internal/panel/addons/v3trust:
//! both give the verdicts of testdata/addons-v3/chains.json.
//!
//! The contexts and limits of the documents and the form of keys are in addon/gen.rs, generated
//! from spec/addons/trust.yaml.

pub mod chain;
pub mod docs;
pub mod fault;
pub mod form;
pub mod key;
pub mod link;
pub mod pins;
mod rotate;
pub mod seen;
pub mod sig;
pub mod strict;
pub mod verdict;

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use ed25519_dalek::{Signature, Verifier, VerifyingKey};
    use serde::Deserialize;

    use super::key::Key;
    use super::sig;
    use crate::addon::r#gen::{TRUST_DOCUMENTS, TrustDocument};

    /// testdata/addons-v3/signatures.json: the tests of addontrust write it and run it too.
    #[derive(Deserialize)]
    struct SignatureVectors {
        contexts: BTreeMap<String, String>,
        keys: Vec<KeyCase>,
        sigs: Vec<SigCase>,
        verify: Vec<VerifyCase>,
    }

    #[derive(Deserialize)]
    struct KeyCase {
        name: String,
        key: String,
        #[serde(default)]
        raw: String,
        #[serde(default)]
        fp: String,
        #[serde(default)]
        error: bool,
    }

    #[derive(Deserialize)]
    struct SigCase {
        name: String,
        form: String,
        text: String,
        #[serde(default)]
        hex: String,
        #[serde(default)]
        error: bool,
    }

    #[derive(Deserialize)]
    struct VerifyCase {
        name: String,
        r#pub: String,
        context: String,
        msg: String,
        sig: String,
        valid: bool,
        plain: bool,
    }

    fn vectors() -> SignatureVectors {
        let v: SignatureVectors = serde_json::from_str(include_str!("../../../../testdata/addons-v3/signatures.json")).unwrap();
        assert!(!v.keys.is_empty() && !v.sigs.is_empty() && !v.verify.is_empty(), "signatures.json has an empty table");
        v
    }

    fn hex(bytes: &[u8]) -> String {
        bytes.iter().map(|b| format!("{b:02x}")).collect()
    }

    fn from_hex<const N: usize>(text: &str) -> [u8; N] {
        let bytes: Vec<u8> = (0..text.len()).step_by(2).map(|i| u8::from_str_radix(&text[i..i + 2], 16).unwrap()).collect();
        bytes.try_into().unwrap()
    }

    fn document(name: &str) -> &'static TrustDocument {
        TRUST_DOCUMENTS.iter().find(|d| d.name == name).unwrap()
    }

    #[test]
    fn the_contexts_are_those_of_the_vectors() {
        let signed = TRUST_DOCUMENTS.iter().filter(|d| !d.context.is_empty());
        assert_eq!(signed.map(|d| (d.name.to_owned(), d.context.to_owned())).collect::<BTreeMap<_, _>>(), vectors().contexts);
    }

    #[test]
    fn key_vectors() {
        for case in vectors().keys {
            let key = Key::parse(&case.key);
            assert_eq!(key.is_err(), case.error, "{}: {key:?}", case.name);
            let Ok(key) = key else { continue };
            assert_eq!(key, Key::from_raw(&from_hex(&case.raw)).unwrap(), "{}", case.name);
            assert_eq!(key.fingerprint(), case.fp, "{}", case.name);
        }
    }

    #[test]
    fn signature_text_vectors() {
        for case in vectors().sigs {
            let sig = match case.form.as_str() {
                "field" => sig::parse(&case.text),
                "file" => sig::parse_file(case.text.as_bytes()),
                form => panic!("{}: unknown form {form}", case.name),
            };
            assert_eq!(sig.is_err(), case.error, "{} as a {}: {sig:?}", case.name, case.form);
            if let Ok(sig) = sig {
                assert_eq!(hex(&sig.to_bytes()), case.hex, "{} as a {}", case.name, case.form);
            }
        }
    }

    // valid is what this host says, plain what ed25519-dalek's verify says of the same bytes: a
    // version of the crate that changed its mind about either would show here.
    #[test]
    fn verify_vectors() {
        for case in vectors().verify {
            let raw = from_hex(&case.r#pub);
            let sig = sig::parse(&case.sig).unwrap();
            let kind = document(&case.context);
            let strict = Key::from_raw(&raw).and_then(|key| sig::verify(kind, &key, case.msg.as_bytes(), &sig));
            assert_eq!(strict.is_ok(), case.valid, "{}: {strict:?}", case.name);
            assert_eq!(plain_verify(&raw, &format!("{}{}", kind.context, case.msg), &sig), case.plain, "{}", case.name);
        }
    }

    fn plain_verify(raw: &[u8; 32], signed: &str, sig: &Signature) -> bool {
        VerifyingKey::from_bytes(raw).is_ok_and(|key| key.verify(signed.as_bytes(), sig).is_ok())
    }
}
