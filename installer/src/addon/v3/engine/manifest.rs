//! The manifests of a registry, as docker manifest inspect prints them: of an image, with the size
//! of each of its compressed layers, or an index of the images there are for each platform. docker
//! has checked that they are the bytes of the digest; what they say is their author's word.

use anyhow::{Context, Result, bail};
use serde::Deserialize;
use serde_json::Value;

use crate::addon::v3::image::RunRef;

/// How many images of an index may be for one platform: variants of a processor. Each costs a
/// question to the registry.
const VARIANTS_MAX: usize = 4;

#[derive(Deserialize)]
struct Manifest {
    layers: Option<Vec<Layer>>,
    manifests: Option<Vec<Listed>>,
}

#[derive(Deserialize)]
struct Layer {
    #[serde(default)]
    size: Value,
}

/// An image of an index.
#[derive(Deserialize)]
struct Listed {
    digest: String,
    #[serde(default)]
    platform: Platform,
}

#[derive(Deserialize, Default)]
struct Platform {
    #[serde(default)]
    os: String,
    #[serde(default)]
    architecture: String,
}

/// The bytes of the compressed layers of image together, for linux on arch; of several variants,
/// those of the largest. ask gives the manifest of an image.
pub fn layers_size(image: &RunRef, arch: &str, ask: &mut dyn FnMut(&RunRef) -> Result<Vec<u8>>) -> Result<u64> {
    let listed = match Kind::read(&ask(image)?)? {
        Kind::Image(layers) => return total(&layers),
        Kind::Index(listed) => listed,
    };
    let ours = listed.iter().filter(|image| image.platform.os == "linux" && image.platform.architecture == arch);
    let variants: Vec<&Listed> = ours.collect();
    if variants.is_empty() {
        bail!("the image has no build for linux/{arch}");
    }
    if variants.len() > VARIANTS_MAX {
        bail!("the index has {} images for linux/{arch}", variants.len());
    }
    let mut largest = 0;
    for variant in variants {
        match Kind::read(&ask(&image.sibling(&variant.digest)?)?)? {
            Kind::Image(layers) => largest = largest.max(total(&layers)?),
            Kind::Index(_) => bail!("the index has another index for linux/{arch}"),
        }
    }
    Ok(largest)
}

/// What a manifest is of.
enum Kind {
    Image(Vec<Layer>),
    Index(Vec<Listed>),
}

impl Kind {
    /// Reads a manifest. One that has the fields of both is neither: docker may take it for the
    /// other.
    fn read(text: &[u8]) -> Result<Self> {
        const NO_KIND: &str = "the registry's manifest is of no kind docker runs";
        let manifest: Manifest = serde_json::from_slice(text).context(NO_KIND)?;
        match (manifest.layers, manifest.manifests) {
            (Some(layers), None) => Ok(Self::Image(layers)),
            (None, Some(listed)) => Ok(Self::Index(listed)),
            _ => bail!(NO_KIND),
        }
    }
}

/// The bytes of the layers together. A layer whose size is 0 or none is one of any size: Docker's
/// older image store pulls it whatever it is.
fn total(layers: &[Layer]) -> Result<u64> {
    let add = |sum: u64, layer: &Layer| layer.size.as_u64().filter(|size| *size > 0).and_then(|size| sum.checked_add(size));
    layers.iter().try_fold(0, add).context("the registry does not tell the size of every layer")
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use super::*;
    use crate::addon::v3::image::run_ref;

    fn digest(digit: &str) -> String {
        format!("sha256:{}", digit.repeat(64))
    }

    fn image(digit: &str) -> RunRef {
        run_ref("ghcr.io/acme/bot", &digest(digit)).unwrap()
    }

    /// The size of image "1" where the registry has these manifests, by the digit of their digests,
    /// and what was asked.
    fn size(manifests: &[(&str, &str)]) -> (Result<u64>, Vec<String>) {
        let registry: BTreeMap<String, &str> = manifests.iter().map(|(digit, text)| (image(digit).to_string(), *text)).collect();
        let mut asked = Vec::new();
        let size = layers_size(&image("1"), "amd64", &mut |image| {
            asked.push(image.to_string());
            registry.get(&image.to_string()).map(|text| text.as_bytes().to_vec()).context("manifest unknown")
        });
        (size, asked)
    }

    fn refused(manifests: &[(&str, &str)]) -> String {
        format!("{:#}", size(manifests).0.unwrap_err())
    }

    /// As docker manifest inspect of Docker 29 prints an image.
    const IMAGE: &str = r#"{
	"schemaVersion": 2,
	"mediaType": "application/vnd.oci.image.manifest.v1+json",
	"config": {
		"mediaType": "application/vnd.oci.image.config.v1+json",
		"digest": "sha256:6c8935424bc319f0ae3c34b165e5fcd15f2621d624bad4854eb50ff9a090ea07",
		"size": 100
	},
	"layers": [
		{
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
			"digest": "sha256:0000000000000000000000000000000000000000000000000000000000000001",
			"size": 10
		},
		{
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
			"digest": "sha256:0000000000000000000000000000000000000000000000000000000000000002",
			"size": 20
		}
	]
}"#;

    /// An index of images by (architecture, os, digit), with what docker buildx puts beside them.
    fn index(images: &[(&str, &str, &str)]) -> String {
        let listed: Vec<String> = images
            .iter()
            .chain([&("unknown", "unknown", "e")])
            .map(|(arch, os, digit)| {
                format!(
                    r#"{{"mediaType": "application/vnd.oci.image.manifest.v1+json", "size": 580, "digest": "{}", "platform": {{"architecture": "{arch}", "os": "{os}", "variant": "v8"}}}}"#,
                    digest(digit)
                )
            })
            .collect();
        format!(r#"{{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": [{}]}}"#, listed.join(", "))
    }

    #[test]
    fn the_size_of_an_image_is_that_of_its_layers() {
        let (bytes, asked) = size(&[("1", IMAGE)]);
        assert_eq!((bytes.unwrap(), asked), (30, vec![image("1").to_string()]));
        assert_eq!(size(&[("1", r#"{"layers": []}"#)]).0.unwrap(), 0, "an image of its config alone");
    }

    // The one for this server's platform is asked about by its own digest, and the others, with the
    // attestations of buildx among them, are not.
    #[test]
    fn an_index_has_an_image_for_each_platform() {
        let list = index(&[("arm64", "linux", "2"), ("amd64", "linux", "3"), ("amd64", "windows", "4")]);
        let (bytes, asked) = size(&[("1", &list), ("2", r#"{"layers": [{"size": 7}]}"#), ("3", IMAGE)]);
        assert_eq!((bytes.unwrap(), asked), (30, vec![image("1").to_string(), image("3").to_string()]));
        // docker takes the variant that suits the processor: whichever it is, the largest is no smaller
        let list = index(&[("amd64", "linux", "2"), ("amd64", "linux", "3")]);
        assert_eq!(size(&[("1", &list), ("2", r#"{"layers": [{"size": 99}]}"#), ("3", IMAGE)]).0.unwrap(), 99);
        assert_eq!(refused(&[("1", &index(&[("arm64", "linux", "2")]))]), "the image has no build for linux/amd64");
        assert_eq!(refused(&[("1", &index(&[]))]), "the image has no build for linux/amd64");
        assert_eq!(refused(&[("1", &list)]), "manifest unknown");
    }

    // A layer of no size is one whose size its author hides: Docker takes 0 for unknown, and pulls it
    // whatever it is.
    #[test]
    fn a_size_that_is_not_told_is_no_size() {
        for layer in
            [r#"{"size": 0}"#, "{}", r#"{"size": null}"#, r#"{"size": -1}"#, r#"{"size": 1.5}"#, r#"{"size": "9"}"#, r#"{"size": 1e30}"#]
        {
            let e = refused(&[("1", &format!(r#"{{"layers": [{{"size": 5}}, {layer}]}}"#))]);
            assert!(e.starts_with("the registry does not tell the size of every layer"), "{layer}: {e}");
        }
        let most = u64::MAX;
        let e = refused(&[("1", &format!(r#"{{"layers": [{{"size": {most}}}, {{"size": {most}}}]}}"#))]);
        assert!(e.starts_with("the registry does not tell the size of every layer"), "{e}");
    }

    #[test]
    fn what_is_neither_an_image_nor_an_index_of_them_is_refused() {
        for text in ["", "[]", "null", "{}", "manifest unknown", r#"{"layers": null}"#, r#"{"schemaVersion": 1, "fsLayers": []}"#] {
            assert!(refused(&[("1", text)]).starts_with("the registry's manifest is of no kind docker runs"), "{text:?}");
        }
        // one that is both is read one way here and maybe another way by docker
        let both = r#"{"layers": [{"size": 1}], "manifests": []}"#;
        assert!(refused(&[("1", both)]).starts_with("the registry's manifest is of no kind docker runs"));
        let nested = index(&[("amd64", "linux", "2")]);
        assert_eq!(refused(&[("1", &nested), ("2", &nested)]), "the index has another index for linux/amd64");
        let odd = r#"{"manifests": [{"digest": "latest", "platform": {"os": "linux", "architecture": "amd64"}}]}"#;
        assert_eq!(refused(&[("1", odd)]), "\"latest\" is no digest of an image");
        let many = [("amd64", "linux", "2"); 5];
        assert_eq!(size(&[("1", &index(&many[1..])), ("2", IMAGE)]).0.unwrap(), 30);
        let (bytes, asked) = size(&[("1", &index(&many)), ("2", IMAGE)]);
        assert_eq!((format!("{:#}", bytes.unwrap_err()).as_str(), asked.len()), ("the index has 5 images for linux/amd64", 1));
    }
}
