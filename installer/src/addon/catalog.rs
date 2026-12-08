//! The marketplace's catalog: taken only under its signature and never older than one taken
//! before, and of it only the entries this host can run.

use std::collections::BTreeMap;
use std::path::Path;

use anyhow::{Context, Result};
use ed25519_dalek::VerifyingKey;
use serde::Deserialize;

use super::validate::{plain_payment, shape_2_ok, valid_digest, valid_id, valid_image};
use super::{PROTOCOL, PROTOCOL_2};
use crate::{net, release};

pub const CATALOG_URL: &str = "https://github.com/getmikan/marketplace/releases/latest/download/index.json";

#[derive(Deserialize, Debug, Clone)]
pub struct Entry {
    pub id: String,
    pub version: String,
    pub protocol: u32,
    /// Protocol 2: bot | ui | generic; protocol 1 is a payment adapter.
    #[serde(default)]
    pub kind: String,
    /// Protocol 2: http (serves /v2/*) | client (only calls the panel).
    #[serde(default)]
    pub mode: String,
    #[serde(default)]
    pub permissions: Vec<String>,
    #[serde(default)]
    pub resources: Resources,
    pub image: String,
    pub digest: String,
    #[serde(default)]
    pub min_panel: String,
    #[serde(default)]
    pub name: BTreeMap<String, String>,
}

#[derive(Deserialize, Debug, Clone, Default)]
pub struct Resources {
    #[serde(default)]
    pub mem_mb: u32,
}

impl Entry {
    /// Fills what protocol 1 leaves out and tells whether this host can run the entry: the
    /// right kind for its protocol, a known mode, known permissions, sane memory. The panel
    /// checks the same (Entry.normalize in internal/panel/addons).
    fn normalize(&mut self) -> bool {
        match self.protocol {
            PROTOCOL => {
                let plain = plain_payment(&self.kind, &self.mode, &self.permissions, self.resources.mem_mb);
                self.kind = "payment".into();
                self.mode = "http".into();
                plain
            }
            PROTOCOL_2 => {
                if self.mode.is_empty() {
                    self.mode = "http".into();
                }
                shape_2_ok(&self.kind, &self.mode, &self.permissions, self.resources.mem_mb)
            }
            _ => false,
        }
    }
}

#[derive(Deserialize)]
struct Catalog {
    adapters: Vec<Entry>,
}

/// Checks the signature of the catalog's key over its exact bytes, in the catalog's context,
/// then keeps what this panel can run: a protocol it knows, an image by digest on ghcr.io, a
/// panel new enough.
pub fn parse_catalog(data: &[u8], sig: &str, key: &VerifyingKey, panel: &str) -> Result<Vec<Entry>> {
    release::verify_in(release::CATALOG_CONTEXT, data, sig, key, "catalog")?;
    let c: Catalog = serde_json::from_slice(data).context("the catalog is malformed")?;
    Ok(c.adapters
        .into_iter()
        .filter_map(|mut e| e.normalize().then_some(e))
        .filter(|e| valid_id(&e.id) && valid_image(&e.image) && valid_digest(&e.digest))
        .filter(|e| e.min_panel.is_empty() || panel == "dev" || !release::newer(&e.min_panel, panel))
        .collect())
}

pub fn catalog(panel: &str) -> Result<Vec<Entry>> {
    let data = net::get(CATALOG_URL, 1 << 20).context("download the marketplace catalog")?;
    let sig = net::get(&format!("{CATALOG_URL}{}", release::SIG_SUFFIX), 4096).context("download the catalog's signature")?;
    let entries = parse_catalog(&data, &String::from_utf8_lossy(&sig), &release::catalog_key()?, panel)?;
    release::not_older(Path::new(CATALOG_SEEN), &data, "updated", "the marketplace's catalog")?;
    Ok(entries)
}

/// The newest catalog this server has accepted ("updated" of the signed index).
const CATALOG_SEEN: &str = "/opt/mikan/addons/catalog-updated";

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;
    use base64::Engine;
    use base64::engine::general_purpose::STANDARD;
    use ed25519_dalek::{Signer, SigningKey};
    use std::fs;

    fn entry(id: &str, protocol: u32, image: &str, digest: &str, min: &str) -> String {
        format!(
            r#"{{"id":"{id}","version":"1.0.0","protocol":{protocol},"image":"{image}","digest":"{digest}","min_panel":"{min}","name":{{"en":"X"}},"homepage":"h"}}"#
        )
    }

    /// A catalog of these entries and its signature.
    fn signed(signer: &SigningKey, entries: &[String]) -> (Vec<u8>, String) {
        let data = format!(r#"{{"version":1,"updated":"2026-10-11T00:00:00Z","adapters":[{}]}}"#, entries.join(",")).into_bytes();
        let sig = STANDARD.encode(signer.sign(&[release::CATALOG_CONTEXT.as_bytes(), &data].concat()).to_bytes());
        (data, sig)
    }

    #[test]
    fn signed_catalog_only() {
        let signer = SigningKey::from_bytes(&[9; 32]);
        let key = signer.verifying_key();
        let d = format!("sha256:{}", "c".repeat(64));
        let (data, sig) = signed(
            &signer,
            &[
                entry("yookassa", 1, "ghcr.io/getmikan/adapter-yookassa", &d, "0.4.3"),
                entry("future", 2, "ghcr.io/getmikan/adapter-future", &d, ""),
                entry("hub", 1, "docker.io/someone/adapter", &d, ""),
                entry("tagged", 1, "ghcr.io/getmikan/adapter-x", "latest", ""),
                entry("Bad", 1, "ghcr.io/getmikan/adapter-x", &d, ""),
                entry("newer", 1, "ghcr.io/getmikan/adapter-x", &d, "9.0.0"),
            ],
        );
        let got = parse_catalog(&data, &format!("{sig}\n"), &key, "0.4.3").unwrap();
        assert_eq!(got.iter().map(|e| e.id.as_str()).collect::<Vec<_>>(), ["yookassa"]);
        assert!(parse_catalog(&data, &sig, &key, "0.4.2").unwrap().is_empty());
        let mut tampered = data.clone();
        tampered[20] ^= 1;
        assert!(parse_catalog(&tampered, &sig, &key, "0.4.3").is_err());
        assert!(parse_catalog(&data, &sig, &SigningKey::from_bytes(&[8; 32]).verifying_key(), "0.4.3").is_err());
    }

    #[test]
    fn an_old_catalog_is_not_taken_again() {
        let d = tmpdir("catalog-seen");
        let seen = d.join("addons/catalog-updated");
        let cat = |u: &str| format!(r#"{{"version":1,"updated":"{u}","adapters":[]}}"#).into_bytes();
        let not_older = |doc: &[u8]| release::not_older(&seen, doc, "updated", "the catalog");
        not_older(&cat("2026-10-01T17:01:18Z")).unwrap();
        not_older(&cat("2026-10-01T17:01:18Z")).unwrap();
        not_older(&cat("2026-10-02T00:00:00Z")).unwrap();
        assert!(not_older(&cat("2026-10-01T17:01:18Z")).is_err(), "a rollback to a catalog of the day before");
        assert_eq!(fs::read_to_string(&seen).unwrap(), "2026-10-02T00:00:00Z");
        not_older(b"{}").unwrap();
        fs::remove_dir_all(&d).unwrap();
    }

    // Protocol 2 brings the other kinds, each with a mode, known permissions and sane memory;
    // a payment adapter stays protocol 1 and carries none of it. Same rules as the panel's
    // TestParseCatalogProtocol2.
    #[test]
    fn protocol_2_entries() {
        let signer = SigningKey::from_bytes(&[9; 32]);
        let d = format!("sha256:{}", "c".repeat(64));
        let e = |id: &str, protocol: u32, extra: &str| {
            format!(r#"{{"id":"{id}","version":"1.0.0","protocol":{protocol},"image":"ghcr.io/getmikan/{id}","digest":"{d}"{extra}}}"#)
        };
        let entries = [
            e("telegram", 2, r#","kind":"bot","mode":"http","permissions":["bot","kv"],"resources":{"mem_mb":128}"#),
            e("script", 2, r#","kind":"bot","mode":"client""#),
            e("page", 2, r#","kind":"ui""#),
            e("yookassa", 1, ""),
            e("no-kind", 2, ""),
            e("pay-v2", 2, r#","kind":"payment""#),
            e("odd-mode", 2, r#","kind":"bot","mode":"socket""#),
            e("root", 2, r#","kind":"bot","permissions":["admin"]"#),
            e("twice", 2, r#","kind":"bot","permissions":["kv","kv"]"#),
            e("greedy", 2, r#","kind":"bot","resources":{"mem_mb":4096}"#),
            e("tiny", 2, r#","kind":"bot","resources":{"mem_mb":8}"#),
            e("v1-bot", 1, r#","kind":"bot""#),
            e("v1-perms", 1, r#","permissions":["kv"]"#),
            e("v3", 3, r#","kind":"bot""#),
        ];
        let (data, sig) = signed(&signer, &entries);
        let got = parse_catalog(&data, &sig, &signer.verifying_key(), "dev").unwrap();
        assert_eq!(got.iter().map(|e| e.id.as_str()).collect::<Vec<_>>(), ["telegram", "script", "page", "yookassa"]);
        assert_eq!(got[2].mode, "http", "a protocol 2 entry without a mode serves HTTP");
        assert_eq!((got[3].kind.as_str(), got[3].mode.as_str()), ("payment", "http"));
    }
}
