//! mikan.addon.json of a directory an image is built of: whose image it is, and the manifest the admin
//! installs the image by.

use std::collections::BTreeMap;

use anyhow::{Context, Result, anyhow, bail};

use crate::addon::r#gen::{BUILT_MAX_BYTES, LOCAL_IMAGE_PREFIX};
use crate::addon::v3::trust::strict::{Raw, decode};
use crate::addon::validate::{valid_id, valid_reference};

pub const FILE: &str = "mikan.addon.json";

/// What ref of an addon of the admin's own begins with.
const LOCAL: &str = "local/";

/// The author's manifest. Its values are kept as they are written: the panel checks them all.
#[derive(Debug)]
pub struct Manifest {
    keys: BTreeMap<String, Raw>,
    runtime: BTreeMap<String, Raw>,
    name: String,
}

impl Manifest {
    pub fn read(bytes: &[u8]) -> Result<Self> {
        let malformed = |fault: &dyn std::fmt::Display| anyhow!("{FILE} does not read: {fault}");
        let keys: BTreeMap<String, Raw> = decode(bytes, bytes.len()).map_err(|fault| malformed(&fault))?;
        let own: String = required(&keys, "ref")?.decode().map_err(|fault| malformed(&fault))?;
        let name = name_of(&own).with_context(|| format!("ref in {FILE} is {own:?}: an image is built for {LOCAL}<name> alone"))?;
        let runtime: BTreeMap<String, Raw> = required(&keys, "runtime")?.decode().map_err(|fault| malformed(&fault))?;
        let kind: String = runtime.get("type").and_then(|value| value.decode().ok()).unwrap_or_default();
        if kind != "container" {
            bail!("runtime.type in {FILE} is {kind:?}: an image is built for a container");
        }
        let name = name.to_owned();
        Ok(Self { keys, runtime, name })
    }

    pub fn r#ref(&self) -> String {
        format!("{LOCAL}{}", self.name)
    }

    /// The manifest of the image with this ID. Its bytes are not those a publisher signed, so it names
    /// none.
    pub fn of_image(&self, id: &str) -> Result<Vec<u8>> {
        let own = |text: String| Ok::<_, anyhow::Error>(serde_json::to_string(&text)?);
        let (image, digest) = (own(image_name(&self.name))?, own(id.to_owned())?);
        let mut runtime = texts(&self.runtime);
        runtime.extend([("image", image.as_str()), ("digest", digest.as_str())]);
        let runtime = object(&runtime)?;
        let mut keys = texts(&self.keys);
        keys.remove("publisher");
        keys.insert("runtime", &runtime);
        let manifest = object(&keys)?.into_bytes();
        if manifest.len() as u64 > BUILT_MAX_BYTES {
            bail!("{FILE} is over {BUILT_MAX_BYTES} bytes with the image in it");
        }
        Ok(manifest)
    }
}

fn required<'k>(keys: &'k BTreeMap<String, Raw>, key: &str) -> Result<&'k Raw> {
    keys.get(key).with_context(|| format!("{FILE} has no {key}"))
}

fn texts(keys: &BTreeMap<String, Raw>) -> BTreeMap<&str, &str> {
    keys.iter().map(|(key, value)| (key.as_str(), value.text())).collect()
}

/// The JSON of an object whose values are JSON already.
fn object(keys: &BTreeMap<&str, &str>) -> Result<String> {
    let members = keys.iter().map(|(key, value)| Ok(format!("{}: {value}", serde_json::to_string(key)?)));
    Ok(format!("{{{}}}", members.collect::<Result<Vec<_>>>()?.join(", ")))
}

/// The name in ref of an addon of the admin's own; None for another ref, and for a name Docker or the
/// schema of the manifest takes for no image.
pub fn name_of(r#ref: &str) -> Option<&str> {
    let name = r#ref.strip_prefix(LOCAL)?;
    let letter = name.starts_with(|c: char| c.is_ascii_lowercase());
    (letter && name.len() > 1 && valid_id(name) && !name.contains("--") && valid_reference(&image_name(name))).then_some(name)
}

/// The name of the images of the addon, without a tag.
pub fn image_name(name: &str) -> String {
    format!("{LOCAL_IMAGE_PREFIX}{name}")
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};

    use super::*;

    #[test]
    fn the_image_takes_the_place_of_the_authors() {
        let id = format!("sha256:{}", "a".repeat(64));
        let text = r#"{"manifest": 3, "ref": "local/crm", "publisher": {"ns": "x"}, "n": 1.10,
            "runtime": {"type": "container", "image": "ghcr.io/x/y", "digest": "sha256:0", "mem_mb": 256}}"#;
        let manifest = Manifest::read(text.as_bytes()).unwrap();
        assert_eq!(manifest.r#ref(), "local/crm");
        let built = manifest.of_image(&id).unwrap();
        let read: Value = serde_json::from_slice(&built).unwrap();
        let runtime = json!({"type": "container", "image": "mikan-local/crm", "digest": id, "mem_mb": 256});
        assert_eq!(read, json!({"manifest": 3, "ref": "local/crm", "n": 1.10, "runtime": runtime}));
        assert!(String::from_utf8(built).unwrap().contains("1.10"), "a number stays as it is written");
        // one that has not been built yet names no image
        let first = Manifest::read(br#"{"ref": "local/crm", "runtime": {"type": "container"}}"#).unwrap();
        assert!(first.of_image(&id).is_ok());
    }

    #[test]
    fn only_an_own_container_is_built() {
        for (text, why) in [
            (r#"{"ref": "acme/crm", "runtime": {"type": "container"}}"#, "local/<name> alone"),
            (r#"{"ref": "local/a--b", "runtime": {"type": "container"}}"#, "local/<name> alone"),
            (r#"{"ref": "local/../x", "runtime": {"type": "container"}}"#, "local/<name> alone"),
            (r#"{"ref": "local/crm", "runtime": {"type": "external"}}"#, "for a container"),
            (r#"{"ref": "local/crm"}"#, "has no runtime"),
            (r#"{"ref": "local/crm", "ref": "local/x"}"#, "does not read"),
        ] {
            let e = Manifest::read(text.as_bytes()).unwrap_err().to_string();
            assert!(e.contains(why), "{text}: {e}");
        }
    }
}
