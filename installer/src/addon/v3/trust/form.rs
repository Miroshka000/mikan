//! The forms of the texts in the documents of trust, by the patterns of spec/addons/trust/*.schema.json:
//! the twin of the regular expressions of v3trust.

use base64::Engine;
use base64::engine::general_purpose::STANDARD_NO_PAD;

use crate::addon::r#gen::FINGERPRINT_PREFIX;
use crate::clock::{Utc, parse_rfc3339};
use crate::release::is_sha256_hex;

/// The largest number every language reads exactly.
const SEQ_MAX: i64 = (1 << 53) - 1;
const VERSION_MAX: usize = 64;
const SCOPE_MAX: usize = 64;
const REPO_MAX: usize = 256;

pub fn is_seq(seq: i64) -> bool {
    (1..=SEQ_MAX).contains(&seq)
}

/// A time as the documents write it, 2026-12-15T12:00:00Z, in unix seconds; None for any other form
/// and for a day the calendar has not.
pub fn time(text: &str) -> Option<i64> {
    parse_rfc3339(text).filter(|secs| Utc::from_unix(*secs).rfc3339() == text)
}

fn lower(b: u8) -> bool {
    b.is_ascii_lowercase()
}

fn lower_or_digit(b: u8) -> bool {
    b.is_ascii_lowercase() || b.is_ascii_digit()
}

/// Whether text is one byte that first takes and then min to max bytes that rest takes.
fn is_word(text: &str, first: fn(u8) -> bool, rest: fn(u8) -> bool, min: usize, max: usize) -> bool {
    let bytes = text.as_bytes();
    bytes.split_first().is_some_and(|(head, tail)| first(*head) && (min..=max).contains(&tail.len()) && tail.iter().all(|b| rest(*b)))
}

fn slug(b: u8) -> bool {
    lower_or_digit(b) || b == b'-'
}

pub fn is_namespace(text: &str) -> bool {
    is_word(text, lower_or_digit, slug, 1, 38)
}

/// A ref, <ns>/<name>.
pub fn is_ref(text: &str) -> bool {
    text.split_once('/').is_some_and(|(ns, name)| is_namespace(ns) && is_word(name, lower, slug, 1, 31))
}

pub fn namespace_of(r#ref: &str) -> &str {
    r#ref.split_once('/').map_or(r#ref, |(ns, _)| ns)
}

pub fn is_iid(text: &str) -> bool {
    is_word(text, slug, slug, 0, 31)
}

/// The fingerprint of a key: the base64 of 32 bytes in its one form, which the decoder holds it to.
pub fn is_fingerprint(text: &str) -> bool {
    text.strip_prefix(FINGERPRINT_PREFIX).and_then(|sum| STANDARD_NO_PAD.decode(sum).ok()).is_some_and(|sum| sum.len() == 32)
}

pub fn is_language(text: &str) -> bool {
    let (language, part) = text.split_once('-').map_or((text, None), |(language, part)| (language, Some(part)));
    is_word(language, lower, lower, 1, 2)
        && part.is_none_or(|part| (2..=8).contains(&part.len()) && part.bytes().all(|b| b.is_ascii_alphanumeric()))
}

/// SemVer, but for zeros in front of a number of a pre-release.
pub fn is_version(text: &str) -> bool {
    let (version, build) = text.split_once('+').map_or((text, None), |(version, build)| (version, Some(build)));
    let (core, pre) = version.split_once('-').map_or((version, None), |(core, pre)| (core, Some(pre)));
    let number = |n: &str| n == "0" || is_word(n, |b| b.is_ascii_digit() && b != b'0', |b| b.is_ascii_digit(), 0, VERSION_MAX);
    let parts = |list: &str| list.split('.').all(|part| !part.is_empty() && part.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-'));
    text.len() <= VERSION_MAX
        && core.split('.').count() == 3
        && core.split('.').all(number)
        && pre.is_none_or(parts)
        && build.is_none_or(parts)
}

pub fn is_scope(text: &str) -> bool {
    let action = |b: u8| slug(b) || b == b'_' || b == b'.';
    text.len() <= SCOPE_MAX
        && text.split_once(':').is_some_and(|(area, right)| {
            area.split('.').all(|part| is_word(part, lower, slug, 0, SCOPE_MAX)) && is_word(right, lower, action, 0, SCOPE_MAX)
        })
}

/// A repository: a host and a path of two parts or more.
pub fn is_repo(text: &str) -> bool {
    let mut parts = text.split('/');
    let host = parts.next().is_some_and(|host| !host.is_empty() && host.bytes().all(|b| slug(b) || b == b'.'));
    let path = |part: &str| !part.is_empty() && part.bytes().all(|b| b.is_ascii_alphanumeric() || b"._-".contains(&b));
    text.len() <= REPO_MAX && host && parts.clone().count() >= 2 && parts.all(path)
}

pub fn is_commit(text: &str) -> bool {
    let hex = |b: u8| b.is_ascii_digit() || (b'a'..=b'f').contains(&b);
    is_sha256_hex(text) || text.len() == 40 && text.bytes().all(hex)
}

/// Whether a text for people has 1 to max characters.
pub fn is_text(text: &str, max: usize) -> bool {
    (1..=max).contains(&text.chars().count())
}
