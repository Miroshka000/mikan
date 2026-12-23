//! A version's manifest held to the doc that lists it (§2.4): the twin of link.go of v3trust. The host
//! reads of a manifest what the chain goes by; the rest of it the panel has checked before the admin
//! approved these bytes.

use std::collections::BTreeMap;

use serde::Deserialize;

use super::docs::{Document, Listed, OFFICIAL, Root, held};
use super::fault::{Refused, Result};
use super::form::namespace_of;
use super::key::Key;
use super::sig;
use super::strict::{Raw, decode};
use super::verdict::PUBLISHER_MISMATCH;
use crate::addon::r#gen::{RuntimeType, SourceKind, TRUST_MANIFEST};

/// The codes of errors.yaml a manifest is refused with.
const MANIFEST_INVALID: &str = "manifest_invalid";
const MANIFEST_SIGNATURE: &str = "manifest_signature";
const TIER_DENIED: &str = "tier_denied";
const NS_RESERVED: &str = "ns_reserved";

/// The namespaces no author has: getmikan is the catalog's, local is of what the admin uploads
/// unsigned, the rest are nobody's (§2.1).
const RESERVED: [&str; 6] = [OFFICIAL, "local", "mikan", "core", "legacy", "x"];

/// What the chain goes by in a manifest.
#[derive(Debug)]
pub struct Manifest {
    r#ref: String,
    pub version: String,
    /// publisher.key; None for an unsigned manifest.
    pub signer: Option<Key>,
    runtime: RuntimeType,
    /// The image or the module it runs; None for an external process.
    digest: Option<String>,
    payment: bool,
}

#[derive(Deserialize)]
struct Publisher {
    ns: String,
    key: String,
}

fn invalid(pointer: &str, reason: impl std::fmt::Display) -> Refused {
    Refused::build(MANIFEST_INVALID, pointer, format_args!("the manifest at {pointer:?}: {reason}"))
}

/// The value at a key of an object of the manifest, whose pointer is at.
fn value<T: serde::de::DeserializeOwned>(fields: &BTreeMap<String, Raw>, at: &str) -> Result<Option<T>> {
    let key = at.rsplit('/').next().unwrap_or(at);
    let read = |raw: &Raw| raw.decode().map_err(|fault| invalid(&format!("{at}{}", fault.pointer()), &fault));
    fields.get(key).map(read).transpose()
}

fn required<T: serde::de::DeserializeOwned>(fields: &BTreeMap<String, Raw>, at: &str) -> Result<T> {
    value(fields, at)?.ok_or_else(|| invalid(at, "the field is required"))
}

impl Manifest {
    pub fn read(body: &[u8]) -> Result<Self> {
        let fields: BTreeMap<String, Raw> =
            decode(body, TRUST_MANIFEST.max_bytes as usize).map_err(|fault| invalid(fault.pointer(), &fault))?;
        let r#ref: String = required(&fields, "/ref")?;
        let publisher: Option<Publisher> = value(&fields, "/publisher")?;
        if let Some(publisher) = &publisher
            && publisher.ns != namespace_of(&r#ref)
        {
            return Err(invalid("/ref", "it lies outside of the publisher's namespace"));
        }
        let signer = publisher.map(|publisher| Key::parse(&publisher.key)).transpose();
        let runtime: BTreeMap<String, Raw> = required(&fields, "/runtime")?;
        let r#type = required(&runtime, "/runtime/type")?;
        let digest = match r#type {
            RuntimeType::Container => Some(required(&runtime, "/runtime/digest")?),
            RuntimeType::Wasm => Some(required(&runtime, "/runtime/module")?),
            RuntimeType::External => None,
        };
        let contributes: Option<BTreeMap<String, Raw>> = value(&fields, "/contributes")?;
        Ok(Self {
            r#ref,
            version: required(&fields, "/version")?,
            signer: signer.map_err(|e| invalid("/publisher/key", format_args!("{e:#}")))?,
            runtime: r#type,
            digest,
            payment: contributes.is_some_and(|contributes| contributes.contains_key("payment")),
        })
    }
}

/// Refuses a ref in a reserved namespace, but the catalog's own.
pub fn check_namespace(r#ref: &str, origin: SourceKind) -> Result<()> {
    let ns = namespace_of(r#ref);
    let own = origin == SourceKind::Catalog && ns == OFFICIAL;
    if own || !RESERVED.contains(&ns) {
        return Ok(());
    }
    Err(Refused::build(NS_RESERVED, ns, format_args!("{ns} is no author's namespace")))
}

/// Checks body, the manifest of version, by the doc of root that lists it, and gives the key that signed
/// it: the publisher's current one, or a former one that signed its own rotation. An official addon wants
/// the key of getmikan the build pins, or one it rotated to by a chain none of whose keys the catalog
/// revoked.
pub fn link(root: &Root, doc: &Document, version: &str, body: &[u8], pinned: Option<&Key>) -> Result<Key> {
    let listed = doc.versions.iter().find(|listed| listed.version == version);
    let listed = listed.ok_or_else(|| Refused::Unlisted(format!("the doc of {} no longer lists version {version}", doc.r#ref)))?;
    held(&TRUST_MANIFEST, body, &listed.manifest_sha256)?;
    let manifest = Manifest::read(body)?;
    let unsigned = |reason: String| Refused::build(MANIFEST_SIGNATURE, "", reason);
    let signer = manifest.signer.clone().ok_or_else(|| unsigned("the manifest names no publisher.key".into()))?;
    sig::parse(&listed.manifest_sig)
        .and_then(|sig| sig::verify(&TRUST_MANIFEST, &signer, body, &sig))
        .map_err(|e| unsigned(format!("{e:#}")))?;
    if root.origin == SourceKind::Catalog {
        check_official(root, doc, &signer, pinned)?;
    } else if doc.key != signer {
        doc.rotation_of(&signer)?;
    }
    check_listed(&manifest, doc, listed)?;
    if manifest.payment && root.origin != SourceKind::Catalog {
        return Err(Refused::build(TIER_DENIED, "contributes.payment", "payment providers come from the catalog alone"));
    }
    Ok(signer)
}

fn check_official(root: &Root, doc: &Document, signer: &Key, pinned: Option<&Key>) -> Result<()> {
    let mismatch = |reason: String| Refused::build(PUBLISHER_MISMATCH, "", reason);
    let pinned = pinned.ok_or_else(|| mismatch("this build of mikan pins no key of getmikan yet".into()))?;
    if pinned == signer {
        return Ok(());
    }
    let fp = signer.fingerprint();
    if !doc.successors(pinned, |fp| root.revoked_keys.contains_key(fp))?.contains(&fp) {
        return Err(mismatch(format!("{fp} is not the key of getmikan this build pins, nor one after it")));
    }
    Ok(())
}

/// Holds a manifest to the line of the doc that lists it.
fn check_listed(manifest: &Manifest, doc: &Document, listed: &Listed) -> Result<()> {
    if manifest.r#ref != doc.r#ref {
        return Err(invalid("/ref", format_args!("the doc of {} lists it", doc.r#ref)));
    }
    if manifest.version != listed.version {
        return Err(invalid("/version", format_args!("the doc lists it as {}", listed.version)));
    }
    if manifest.runtime == RuntimeType::External {
        return Err(invalid("/runtime/type", "a process of the admin's own is not listed anywhere"));
    }
    if manifest.digest.as_ref() != Some(&listed.digest) {
        return Err(invalid("/runtime/digest", format_args!("the doc has {} for it", listed.digest)));
    }
    Ok(())
}
