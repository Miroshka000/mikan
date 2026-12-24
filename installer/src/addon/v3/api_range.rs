//! The range of the addon API a manifest names in engines.addon-api (§14.2): the twin of
//! sdk/addon-go/manifest/engines.go. testdata/addons-v3/api-ranges.json holds both to one reading.

use anyhow::{Result, bail};

use crate::addon::r#gen::{ADDON_API, PROTOCOL};

/// The blanks a range may have between an operator and its version.
const BLANKS: [char; 5] = [' ', '\t', '\n', '\r', '\x0c'];

/// Whether the addon API of this build is in range. A range no panel takes is an error.
pub fn takes(range: &str) -> Result<bool> {
    let [_, minor, _] = read_version(ADDON_API)?;
    Ok(oldest_minor(range)? <= minor)
}

/// The lowest N of the versions 3.N in range: comparisons that all must hold. >=, > and ^, which is >= with
/// <4, bound it from below, <4 from above. 3.x only adds, so any other bound from above, a version without an
/// operator included, is refused whatever the panel's version is.
fn oldest_minor(range: &str) -> Result<u32> {
    let mut rest = range.trim();
    if rest.is_empty() {
        bail!("want a range of the addon API such as >=3.0 <4");
    }
    let mut oldest = 0;
    while !rest.is_empty() {
        let (operator, after) = leading(rest, "<>=^~");
        let (version, after) = leading(after.trim_start_matches(BLANKS), "0123456789.");
        oldest = oldest.max(lowest_of(operator, version)?);
        rest = after.trim_start();
    }
    Ok(oldest)
}

/// Splits text after the characters of set it starts with.
fn leading<'t>(text: &'t str, set: &str) -> (&'t str, &'t str) {
    text.split_at(text.find(|c: char| !set.contains(c)).unwrap_or(text.len()))
}

/// The lowest N of 3.N one comparison takes.
fn lowest_of(operator: &str, version: &str) -> Result<u32> {
    let [major, minor, patch] = read_version(version)?;
    match operator {
        "<" if [major, minor, patch] == [PROTOCOL + 1, 0, 0] => return Ok(0),
        ">=" | ">" | "^" => {}
        _ => bail!("the only upper bound of the addon API is <{}", PROTOCOL + 1),
    }
    if major != PROTOCOL {
        bail!("the versions of the addon API are {PROTOCOL}.N");
    }
    if operator == ">" && !version.contains('.') {
        bail!("name the minor: >{PROTOCOL} reads as above {PROTOCOL}.0 and as above every {PROTOCOL}.N");
    }
    // The API has no patches: 3.N+1 is the first version above 3.N, and above 3.N.P.
    Ok(if operator == ">" || patch > 0 { minor + 1 } else { minor })
}

/// Reads 3, 3.N or 3.N.P; a part left out is 0.
fn read_version(text: &str) -> Result<[u32; 3]> {
    let mut version = [0; 3];
    let number = |part: &str| part.parse::<u32>().ok().filter(|n| *n <= i32::MAX.cast_unsigned() && n.to_string() == part);
    let read: Option<Vec<u32>> = text.split('.').map(number).collect();
    match read {
        Some(read) if read.len() <= version.len() => version[..read.len()].copy_from_slice(&read),
        _ => bail!("{text:?}: want {PROTOCOL}.N or {PROTOCOL}.N.P in decimal, without zeros in front"),
    }
    Ok(version)
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use serde::Deserialize;

    use super::*;

    // An addon the SDK lets its author publish for a version of the API is one for the host too.
    #[test]
    fn the_ranges_are_read_as_the_sdk_reads_them() {
        #[derive(Deserialize)]
        struct Table {
            ranges: BTreeMap<String, Option<u32>>,
        }
        let table: Table = serde_json::from_str(include_str!("../../../../testdata/addons-v3/api-ranges.json")).unwrap();
        assert!(!table.ranges.is_empty());
        for (range, want) in table.ranges {
            assert_eq!(oldest_minor(&range).ok(), want, "{range:?}");
        }
    }

    #[test]
    fn a_range_is_held_to_the_api_of_this_build() {
        let [_, minor, _] = read_version(ADDON_API).unwrap();
        assert!(takes(&format!(">=3.{minor} <4")).unwrap());
        assert!(!takes(&format!(">=3.{} <4", minor + 1)).unwrap());
        assert!(takes(">=3.0 <3.2").is_err());
    }
}
