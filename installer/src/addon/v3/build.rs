//! What a build is run by (§11): runtime of its manifest, the one part of it the host reads. The
//! panel puts the manifest the admin approved beside want.json, under the sha256 of its bytes.

use std::collections::BTreeMap;
use std::path::Path;

use serde::Deserialize;

use super::compose::Limits;
use super::failure::{Failure, MANIFEST_MISMATCH, RUNTIME_UNSUPPORTED};
use super::image::{RunRef, run_ref};
use super::trust::strict::{Raw, decode};
use super::want::document;
use crate::addon::r#gen::{EXTERNAL_DIGEST_PREFIX, MANIFEST_DIR, MANIFEST_MAX_BYTES, RuntimeType};

/// A build of an installation, as the admin approved it.
#[derive(Debug, Clone, PartialEq)]
pub struct Build {
    pub digest: String,
    pub manifest_sha256: String,
    pub runtime: Runtime,
}

#[derive(Debug, Clone, PartialEq)]
pub enum Runtime {
    Container {
        image: RunRef,
        limits: Limits,
    },
    /// A process of the admin's on this server, which mikan neither starts nor stops.
    External,
}

/// runtime of the manifest, with the keys of every type of it (manifest.schema.json).
#[derive(Deserialize)]
struct Declared {
    r#type: RuntimeType,
    image: Option<String>,
    digest: Option<String>,
    mem_mb: Option<u32>,
    cpus: Option<f64>,
    module: Option<String>,
}

impl Build {
    /// The build of the manifest with this sha256, which has to be the one with this digest: want.json
    /// names both, and the panel admits the build by them.
    pub fn read(root: &Path, digest: &str, manifest_sha256: &str) -> Result<Self, Failure> {
        let mismatch = |error: String| Failure::new(MANIFEST_MISMATCH, error);
        let manifest = document(root, MANIFEST_DIR, manifest_sha256, MANIFEST_MAX_BYTES).map_err(|e| mismatch(format!("{e:#}")))?;
        let keys: BTreeMap<String, Raw> =
            decode(&manifest, manifest.len()).map_err(|fault| mismatch(format!("the manifest does not read: {fault}")))?;
        let runtime = keys.get("runtime").ok_or_else(|| mismatch("the manifest has no runtime".into()))?;
        let (runtime, of_manifest) = Runtime::read(runtime, manifest_sha256)?;
        if of_manifest != digest {
            return Err(mismatch(format!("want.json names the build {digest}, and its manifest {of_manifest}")));
        }
        Ok(Self { digest: digest.to_owned(), manifest_sha256: manifest_sha256.to_owned(), runtime })
    }
}

impl Runtime {
    /// Reads runtime of the manifest with this sha256, and the digest of the build it makes.
    fn read(runtime: &Raw, manifest_sha256: &str) -> Result<(Self, String), Failure> {
        let unsupported = |why: String| Failure::new(RUNTIME_UNSUPPORTED, format_args!("runtime of the manifest: {why}"));
        let declared: Declared = runtime.decode().map_err(|fault| unsupported(fault.to_string()))?;
        match declared {
            Declared { r#type: RuntimeType::Container, image: Some(image), digest: Some(digest), mem_mb, cpus, module: None } => {
                let limits = Limits::new(mem_mb, cpus).map_err(|e| unsupported(e.to_string()))?;
                let image = run_ref(&image, &digest).map_err(|e| unsupported(e.to_string()))?;
                Ok((Self::Container { image, limits }, digest))
            }
            Declared { r#type: RuntimeType::External, image: None, digest: None, mem_mb: None, cpus: None, module: None } => {
                Ok((Self::External, format!("{EXTERNAL_DIGEST_PREFIX}{manifest_sha256}")))
            }
            Declared { r#type: RuntimeType::Wasm, .. } => Err(unsupported("this mikan runs no wasm".into())),
            Declared { r#type, .. } => Err(unsupported(format!("it has not the keys of one of the type {type:?}"))),
        }
    }
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::path::PathBuf;

    use serde_json::{Value, json};

    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::release::sha256_hex;
    use crate::testdir::{file, tmpdir};

    /// Puts a manifest where the panel does, and gives the sha256 of it.
    fn put(root: &Path, manifest: &str) -> String {
        let sha256 = sha256_hex(manifest.as_bytes());
        file(root, &format!("{PANEL_DIR}/{MANIFEST_DIR}/{sha256}"), manifest);
        sha256
    }

    /// The build of a manifest with this runtime and digest.
    fn build(root: &Path, runtime: &Value) -> Result<Build, Failure> {
        let sha256 = put(root, &json!({"manifest": 3, "ref": "local/x", "runtime": runtime}).to_string());
        let external = format!("sha256:{sha256}");
        Build::read(root, runtime["digest"].as_str().unwrap_or(&external), &sha256)
    }

    fn digest(letter: &str) -> String {
        format!("sha256:{}", letter.repeat(64))
    }

    #[test]
    fn a_container_and_an_external_process() {
        let root = tmpdir("runtimes");
        let image = json!({"type": "container", "image": "ghcr.io/acme/x", "digest": digest("a"), "mem_mb": 256, "cpus": 0.5});
        let run = |mem_mb, cpus| Runtime::Container {
            image: run_ref("ghcr.io/acme/x", &digest("a")).unwrap(),
            limits: Limits::new(mem_mb, cpus).unwrap(),
        };
        assert_eq!(build(&root, &image).unwrap().runtime, run(Some(256), Some(0.5)));
        let usual = json!({"type": "container", "image": "ghcr.io/acme/x", "digest": digest("a")});
        assert_eq!(build(&root, &usual).unwrap().runtime, run(Some(128), Some(0.25)), "the defaults of the schema");
        let external = build(&root, &json!({"type": "external"})).unwrap();
        assert_eq!(external.runtime, Runtime::External);
        assert_eq!(external.digest, format!("sha256:{}", external.manifest_sha256), "a new manifest is a new build");
        fs::remove_dir_all(&root).unwrap();
    }

    // The manifests the panel takes, whatever else is in them: the host has nothing to say of that.
    #[test]
    fn the_manifests_of_the_panels_tests_are_read() {
        let root = tmpdir("valid");
        let valid = |name: &str| fs::read_to_string(format!("../testdata/addons-v3/manifests/valid/{name}.json")).unwrap();
        for (name, code) in [("full", None), ("referrals", None), ("local-external", None), ("wasm", Some(RUNTIME_UNSUPPORTED))] {
            let manifest = valid(name);
            let sha256 = put(&root, &manifest);
            let declared: Value = serde_json::from_str(&manifest).unwrap();
            let digest = declared["runtime"]["digest"].as_str().map_or(format!("sha256:{sha256}"), str::to_owned);
            let read = Build::read(&root, &digest, &sha256);
            assert_eq!(read.as_ref().err().map(|failure| failure.code), code, "{name}: {read:?}");
        }
        fs::remove_dir_all(&root).unwrap();
    }

    // The digest of an external process is one for the panel and for the host: want.json and state.json
    // of the shared examples have it.
    #[test]
    fn the_digest_of_an_external_process_is_the_panels() {
        let example = |name: &str| -> Value {
            serde_json::from_str(&fs::read_to_string(format!("../testdata/addons-v3/host/{name}.json")).unwrap()).unwrap()
        };
        for own_bot in [&example("want")["installs"]["own-bot"], &example("state")["installs"]["own-bot"]] {
            let runtime = Raw::of(r#"{"type":"external"}"#);
            let (_, digest) = Runtime::read(&runtime, own_bot["manifest_sha256"].as_str().unwrap()).unwrap();
            assert_eq!(own_bot["digest"], digest);
        }
    }

    // What this host would run otherwise than the admin approved, or not at all, it does not run.
    #[test]
    fn a_runtime_of_another_kind_is_not_run() {
        let root = tmpdir("unsupported");
        let with = |key: &str, value: Value| {
            let mut runtime = json!({"type": "container", "image": "ghcr.io/acme/x", "digest": digest("a")});
            runtime[key] = value;
            runtime
        };
        for (runtime, why) in [
            (json!({"type": "wasm", "module": digest("a"), "mem_mb": 16}), "this mikan runs no wasm"),
            (json!({"type": "python"}), "\"python\" is none of"),
            (json!({}), "missing field `type`"),
            (json!("container"), "want an object"),
            (json!({"type": "container"}), "it has not the keys of one of the type Container"),
            (json!({"type": "container", "image": "ghcr.io/acme/x"}), "of the type Container"),
            (json!({"type": "external", "mem_mb": 64}), "of the type External"),
            (json!({"type": "external", "image": "ghcr.io/acme/x"}), "of the type External"),
            (with("module", json!(digest("b"))), "of the type Container"),
            (with("privileged", json!(true)), "at \"/privileged\": unknown field"),
            (with("mem_mb", json!(0)), "runtime.mem_mb of the manifest is 0, not 64 to 512"),
            (with("mem_mb", json!(513)), "is 513, not 64 to 512"),
            (with("mem_mb", json!(64.5)), "at \"/mem_mb\""),
            (with("cpus", json!(0)), "runtime.cpus of the manifest is 0, not 0.1 to 1"),
            (with("cpus", json!(16)), "is 16, not 0.1 to 1"),
            (with("image", json!("--privileged")), "is no name of an image"),
            (with("image", json!("ghcr.io/acme/x:latest")), "is no name of an image"),
        ] {
            let failure = build(&root, &runtime).unwrap_err();
            assert_eq!(failure.code, RUNTIME_UNSUPPORTED, "{runtime}: {}", failure.error);
            assert!(failure.error.starts_with("runtime of the manifest: ") && failure.error.contains(why), "{runtime}: {}", failure.error);
        }
        // a number that Go's strconv took for 1 (testdata/addons-v3/strict-json.json)
        let cpus = format!("1{}e-100000", "0".repeat(10_000));
        let image = digest("a");
        let sha256 = put(&root, &format!(r#"{{"runtime":{{"type":"container","image":"a/b","digest":"{image}","cpus":{cpus}}}}}"#));
        assert_eq!(Build::read(&root, &image, &sha256).unwrap_err().code, RUNTIME_UNSUPPORTED);
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_manifest_of_another_build_is_none_of_this_one() {
        let root: PathBuf = tmpdir("mismatch");
        let refused = |manifest: &str, digest: &str, why: &str| {
            let failure = Build::read(&root, digest, &put(&root, manifest)).unwrap_err();
            assert_eq!(failure.code, MANIFEST_MISMATCH, "{}", failure.error);
            assert!(failure.error.contains(why), "{}", failure.error);
        };
        let container = json!({"runtime": {"type": "container", "image": "ghcr.io/acme/x", "digest": digest("a")}}).to_string();
        refused(&container, &digest("b"), &format!("want.json names the build {}, and its manifest {}", digest("b"), digest("a")));
        refused(r#"{"runtime": {"type": "external"}}"#, &digest("b"), "want.json names the build");
        refused("{}", &digest("a"), "the manifest has no runtime");
        refused("[]", &digest("a"), "the manifest does not read: want an object");
        refused("\u{feff}{}", &digest("a"), "byte-order mark");
        refused(r#"{"runtime": {"type": "external"}, "runtime": {"type": "external"}}"#, &digest("a"), "the key is repeated");
        refused(&format!("{{}}{}", " ".repeat(1 << 16)), &digest("a"), "is larger than 65536 bytes");
        let absent = Build::read(&root, &digest("a"), &"c".repeat(64)).unwrap_err();
        assert_eq!((absent.code, absent.error.contains("has put no v3/manifests/ccc")), (MANIFEST_MISMATCH, true));
        fs::remove_dir_all(&root).unwrap();
    }
}
