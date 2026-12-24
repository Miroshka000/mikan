//! What the plan and the mark have in common: how their texts are read, and the rules of their values. The
//! twin of contract.go of v3migrate.

use std::collections::BTreeSet;
use std::net::Ipv4Addr;

use anyhow::{Result, anyhow, bail};
use serde::de::DeserializeOwned;

use crate::addon::v3::trust::strict::decode;
use crate::addon::valid_id;
use crate::text;

/// The format of both files.
pub const FORMAT: u32 = 1;

/// The longest reason a document of the panel's is refused with, in bytes: it may quote the document.
const REASON_MAX: usize = 300;

/// Reads a document of at most limit bytes by the strict rules.
pub fn read<T: DeserializeOwned>(document: &[u8], limit: u64) -> Result<T> {
    let limit = usize::try_from(limit)?;
    decode(document, limit).map_err(|fault| anyhow!("{}", text::head(&fault.to_string(), REASON_MAX)))
}

/// Holds the value at a JSON pointer to its rule.
pub fn hold(sound: bool, at: &str, want: &str) -> Result<()> {
    if !sound {
        bail!("at {:?}: want {want}", text::head(at, REASON_MAX));
    }
    Ok(())
}

/// Holds an id to its form and to being the only one of its kind.
pub fn once<'a>(met: &mut BTreeSet<&'a str>, iid: &'a str, at: &str) -> Result<()> {
    hold(valid_id(iid), at, "the id of an addon")?;
    hold(met.insert(iid), at, "an id once")
}

/// Whether value is not there, or has its form.
pub fn or_none(value: &str, form: impl Fn(&str) -> bool) -> bool {
    value.is_empty() || form(value)
}

fn is_word(text: &str, max: usize, sound: impl Fn(u8) -> bool) -> bool {
    (1..=max).contains(&text.len()) && text.bytes().all(sound)
}

pub fn is_plan_id(text: &str) -> bool {
    text.len() == 32 && text.bytes().all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

/// Why something did not go: a word for the admin's language, no text.
pub fn is_code(text: &str) -> bool {
    text.starts_with(|c: char| c.is_ascii_lowercase()) && is_word(text, 64, |b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'_')
}

/// A name of host_features.yaml, by its form alone: the panel may not know what a newer host can do.
pub fn is_host_feature(text: &str) -> bool {
    !text.starts_with('-') && is_word(text, 64, |b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-')
}

/// What a version of protocols 1 and 2 may be made of.
pub fn is_v2_version(text: &str) -> bool {
    is_word(text, 32, |b| b.is_ascii_alphanumeric() || b".-+".contains(&b))
}

/// An IPv4 network in its one form. A prefix below 8 is no bridge of Docker's, and the panel turns off
/// webhooks by it.
pub fn is_bridge(text: &str) -> bool {
    let Some((network, bits)) = text.split_once('/') else { return false };
    let (Ok(network), Ok(bits)) = (network.parse::<Ipv4Addr>(), bits.parse::<u32>()) else { return false };
    (8..=32).contains(&bits) && u32::from(network).checked_shl(bits).unwrap_or_default() == 0 && format!("{network}/{bits}") == text
}
