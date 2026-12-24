//! `mikan addon load`: an addon's image from an archive for a server that cannot reach the
//! registry, taken only when every link of the archive hashes to the digest the signed catalog
//! pins, and named only under the marketplace's organization. The catalog is that of the addons this
//! mikan installs: a mikan with addons v3 on a panel from before them brings in what the update to v3
//! will start.

use std::collections::BTreeMap;
use std::fs;
use std::io::Read;
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::SystemTime;

use anyhow::{Context, Result, bail};

use super::catalog::{Entry, catalog};
use super::docker;
use super::v3::catalog::{self as catalog_v3, Ask, Wanted};
use super::validate::{IMAGE_PREFIX, valid_digest, valid_id};
use crate::lock::{self, Wait};
use crate::{DIR, clock, net, panelfs, release};

/// What `mikan addon load` took, below DIR: digest → the image ID to run it by. root's own.
const LOADED: &str = "addons/loaded.json";

/// The largest JSON taken out of an image archive (an index, a manifest).
const MEMBER_LIMIT: u64 = 4 << 20;

/// What an image archive holds, checked link by link from the digest its index.json names:
/// that blob hashes to it, and so does the manifest of this server's platform it leads to,
/// which names the config (the image's ID on the classic image store).
#[derive(Debug, PartialEq)]
struct Archived {
    digest: String,
    config: String,
}

fn archive_image(tar: &Path) -> Result<Archived> {
    let index: serde_json::Value =
        serde_json::from_slice(&tar_member(tar, "index.json")?).context("index.json in the archive is malformed")?;
    // `docker load` loads and names every image of the archive: one image, named only under
    // the marketplace's organization, so that it cannot put its own image under the name of
    // the panel's, the database's or another addon's.
    if index["manifests"].as_array().map_or(0, Vec::len) != 1 {
        bail!("the archive must hold exactly one image");
    }
    if !names_ours(&index["manifests"][0]["annotations"]) {
        bail!("the archive names its image outside {IMAGE_PREFIX}");
    }
    if let Ok(raw) = tar_member(tar, "manifest.json") {
        let docker: serde_json::Value = serde_json::from_slice(&raw).context("manifest.json in the archive is malformed")?;
        let entries = docker.as_array().map_or(&[][..], Vec::as_slice);
        let tags_ours = entries.iter().all(|e| {
            e["RepoTags"].as_array().is_none_or(|tags| tags.iter().all(|t| t.as_str().is_some_and(|t| t.starts_with(IMAGE_PREFIX))))
        });
        if entries.len() > 1 || !tags_ours {
            bail!("the archive must hold exactly one image, named only under {IMAGE_PREFIX}");
        }
    }
    let digest = index["manifests"][0]["digest"]
        .as_str()
        .filter(|d| valid_digest(d))
        .context("index.json in the archive names no image")?
        .to_owned();
    let top = blob(tar, &digest)?;
    let manifest = match top["manifests"].as_array() {
        // An index of platforms: the archive carries this server's only.
        Some(list) => {
            let arch = arch();
            let d = list
                .iter()
                .find(|m| m["platform"]["os"] == "linux" && m["platform"]["architecture"] == arch)
                .and_then(|m| m["digest"].as_str())
                .filter(|d| valid_digest(d))
                .with_context(|| format!("the archive has no image for linux/{arch}"))?;
            blob(tar, d)?
        }
        None => top,
    };
    let config =
        manifest["config"]["digest"].as_str().filter(|d| valid_digest(d)).context("the archive's manifest names no config")?.to_owned();
    Ok(Archived { digest, config })
}

/// A JSON blob of the archive, refused unless it hashes to its digest.
fn blob(tar: &Path, digest: &str) -> Result<serde_json::Value> {
    let hex = &digest["sha256:".len()..];
    let data = tar_member(tar, &format!("blobs/sha256/{hex}"))?;
    if release::sha256_hex(&data) != hex {
        bail!("{digest} in the archive does not match its content");
    }
    serde_json::from_slice(&data).with_context(|| format!("{digest} in the archive is not JSON"))
}

/// The names an archive's index gives its image, if any, are all under the marketplace's
/// organization (a bare tag, as `org.opencontainers.image.ref.name` may be, names nothing;
/// `postgres:18` would name an image).
fn names_ours(annotations: &serde_json::Value) -> bool {
    ["io.containerd.image.name", "org.opencontainers.image.ref.name"].iter().all(|k| match annotations[k].as_str() {
        None => true,
        Some(n) if !n.contains(['/', ':']) => *k == "org.opencontainers.image.ref.name",
        Some(n) => n.starts_with(IMAGE_PREFIX),
    })
}

/// One member of a tar (GNU tar reads a gzipped one too), at most MEMBER_LIMIT bytes.
fn tar_member(tar: &Path, name: &str) -> Result<Vec<u8>> {
    let mut child = Command::new("tar")
        .arg("-xOf")
        .arg(tar)
        .arg(name)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .context("tar")?;
    let mut data = Vec::new();
    child.stdout.take().context("tar has no output")?.take(MEMBER_LIMIT + 1).read_to_end(&mut data)?;
    if data.len() as u64 > MEMBER_LIMIT {
        let _ = child.kill();
        let _ = child.wait();
        bail!("{name} in the archive is larger than {MEMBER_LIMIT} bytes");
    }
    let out = child.wait_with_output()?;
    if !out.status.success() {
        bail!("no {name} in {}: {}", tar.display(), String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(data)
}

/// This server's platform as images name it.
pub(super) fn arch() -> &'static str {
    match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        a => a,
    }
}

/// A build of the marketplace: the id it is installed under, its version and its image.
#[derive(Debug)]
struct Pinned {
    id: String,
    version: String,
    image: String,
}

impl From<Entry> for Pinned {
    fn from(entry: Entry) -> Self {
        Self { id: entry.id, version: entry.version, image: entry.image }
    }
}

impl From<&catalog_v3::Build> for Pinned {
    fn from(build: &catalog_v3::Build) -> Self {
        Self { id: build.iid.clone(), version: build.version.clone(), image: build.image.clone() }
    }
}

/// The builds that have the image with this digest, by the catalog this mikan installs from: that of
/// addons v3 from release::FIRST_V3 on, also while the panel is still one from before it.
fn pinned(digest: &str, panel: &str) -> Result<Vec<Pinned>> {
    if !release::is_v3(crate::version()) {
        return Ok(catalog(panel)?.into_iter().filter(|e| e.digest == digest).map(Pinned::from).collect());
    }
    let ask = Ask { root: Path::new(DIR), fetch: &net::get_opt, now: clock::unix(SystemTime::now()), note: true };
    let catalog = catalog_v3::load(&ask, Wanted::Digest(digest))?;
    Ok(catalog.by_digest(digest).map(Pinned::from).into_iter().collect())
}

/// The addon an archive holds, of the builds pinned to the digest its index.json names.
fn pick(pinned: Vec<Pinned>, digest: &str, id: Option<&str>) -> Result<Pinned> {
    pinned.into_iter().find(|p| id.is_none_or(|id| p.id == id)).with_context(|| match id {
        Some(id) => format!("the archive holds {digest}: not the build of {id} the marketplace pins"),
        None => format!("the archive holds {digest}: no addon of the marketplace is pinned to it"),
    })
}

/// The ID mikan addon load noted for the image with this digest on the server at root.
pub(super) fn loaded(root: &Path, digest: &str) -> Option<String> {
    let m: BTreeMap<String, String> = serde_json::from_slice(&fs::read(root.join(LOADED)).ok()?).ok()?;
    m.get(digest).filter(|id| valid_digest(id)).cloned()
}

pub(super) fn remember_loaded(root: &Path, digest: &str, id: &str) -> Result<()> {
    let path = root.join(LOADED);
    let mut m: BTreeMap<String, String> = fs::read(&path).ok().and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default();
    m.insert(digest.to_owned(), id.to_owned());
    panelfs::write_root(&path, serde_json::to_string_pretty(&m)?.as_bytes())
}

/// `mikan addon load <tar>`: an addon's image from an archive (`docker save image@digest`;
/// the mikan release carries the official bot's) for a server that cannot reach the registry.
/// Taken only when the archive's index.json names the digest the signed catalog pins.
pub fn load(tar: &Path, id: Option<&str>, panel: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    if let Some(id) = id
        && !valid_id(id)
    {
        bail!("no addon {id:?}");
    }
    let _lock = lock::acquire(Wait::Block, say)?;
    let image = archive_image(tar)?;
    let addon = pick(pinned(&image.digest, panel)?, &image.digest, id)?;
    say(&format!("Loading {} {}", addon.id, addon.version));
    docker(&["load", "-i", &tar.to_string_lossy()])?;
    // The containerd image store knows a loaded image by the digest the archive names, the
    // classic one by its config only, and keeps no digest for it.
    let local = [&image.digest, &image.config]
        .into_iter()
        .find(|i| docker::image_present(i))
        .cloned()
        .context("docker load took the archive, but its image is not there under the digests the archive names")?;
    // A name keeps it from `docker image prune`; on the containerd store image@digest works then.
    let tag = format!("{}:loaded-{}", addon.image, &image.digest["sha256:".len()..][..12]);
    docker(&["tag", &local, &tag])?;
    remember_loaded(Path::new(DIR), &image.digest, &local)?;
    say(&format!("{} {} is loaded: installed now, it does not need the registry.", addon.id, addon.version));
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::{file, tmpdir};

    // `docker load` names what the archive names: nothing outside the marketplace's organization.
    #[test]
    fn archive_names() {
        use serde_json::json;
        for ok in [
            json!({}),
            json!({"org.opencontainers.image.ref.name": "0.5.1.0-rc.6"}),
            json!({"io.containerd.image.name": "ghcr.io/getmikan/tool-telegram:0.5.1.0"}),
        ] {
            assert!(names_ours(&ok), "{ok}");
        }
        for bad in [
            json!({"io.containerd.image.name": "postgres:18-alpine"}),
            json!({"io.containerd.image.name": "ghcr.io/miroshka000/mikan:latest"}),
            json!({"org.opencontainers.image.ref.name": "postgres:18"}),
            json!({"org.opencontainers.image.ref.name": "docker.io/library/postgres"}),
        ] {
            assert!(!names_ours(&bad), "{bad}");
        }
    }

    // An archive as `docker save image@digest` writes it, built here: index.json names the
    // digest, the blobs hash to theirs.
    fn archive(d: &Path, platforms: &[&str], corrupt: bool) -> (std::path::PathBuf, String, String) {
        let root = d.join("oci");
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(root.join("blobs/sha256")).unwrap();
        let put = |data: &str| {
            let sum = release::sha256_hex(data.as_bytes());
            fs::write(root.join(format!("blobs/sha256/{sum}")), if corrupt { format!("{data} ") } else { data.to_owned() }).unwrap();
            format!("sha256:{sum}")
        };
        let config = put(r#"{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}"#);
        let manifest = put(&format!(
            r#"{{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"{config}","size":1}},"layers":[]}}"#
        ));
        let top = if platforms.is_empty() {
            manifest
        } else {
            let list: Vec<String> = platforms
                .iter()
                .map(|a| format!(r#"{{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"{manifest}","size":1,"platform":{{"architecture":"{a}","os":"linux"}}}}"#))
                .collect();
            put(&format!(r#"{{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{}]}}"#, list.join(",")))
        };
        fs::write(root.join("index.json"), format!(r#"{{"schemaVersion":2,"manifests":[{{"digest":"{top}","size":1}}]}}"#)).unwrap();
        fs::write(root.join("oci-layout"), r#"{"imageLayoutVersion":"1.0.0"}"#).unwrap();
        let tar = d.join("image.tar");
        let ok =
            Command::new("tar").arg("-cf").arg(&tar).arg("-C").arg(&root).args(["index.json", "oci-layout", "blobs"]).status().unwrap();
        assert!(ok.success());
        (tar, top, config)
    }

    // `mikan addon load` takes an archive only for the digest the signed catalog pins, and
    // only when every link from that digest to the config hashes right.
    #[test]
    fn an_archive_is_checked_against_the_catalog() {
        let d = tmpdir("archive");
        let (tar, digest, config) = archive(&d, &[], false);
        assert_eq!(archive_image(&tar).unwrap(), Archived { digest: digest.clone(), config: config.clone() });
        let (tar, index, config2) = archive(&d, &["s390x", arch()], false);
        assert_eq!(archive_image(&tar).unwrap(), Archived { digest: index.clone(), config: config2 }, "the manifest of this platform");
        let (tar, ..) = archive(&d, &["s390x"], false);
        assert!(archive_image(&tar).is_err(), "no image for this platform");
        let (tar, ..) = archive(&d, &[arch()], true);
        assert!(archive_image(&tar).unwrap_err().to_string().contains("does not match"), "a blob changed after its digest was taken");
        fs::write(d.join("not.tar"), "x").unwrap();
        assert!(archive_image(&d.join("not.tar")).is_err());

        let telegram = || vec![Pinned { id: "telegram".into(), version: "1.0.0".into(), image: "ghcr.io/getmikan/tool-telegram".into() }];
        assert_eq!(pick(telegram(), &index, None).unwrap().id, "telegram");
        assert_eq!(pick(telegram(), &index, Some("telegram")).unwrap().id, "telegram");
        assert!(pick(telegram(), &index, Some("other")).is_err(), "the archive is not that addon's pinned build");
        let e = pick(Vec::new(), &digest, None).unwrap_err().to_string();
        assert!(e.contains("no addon of the marketplace is pinned to it"), "{e}");
        fs::remove_dir_all(&d).unwrap();
    }

    // `docker load` takes every image an archive has, under the names it gives them.
    #[test]
    fn an_archive_has_one_image_of_the_marketplaces() {
        use serde_json::json;
        let d = tmpdir("one-image");
        let one = json!({"digest": format!("sha256:{}", "a".repeat(64))});
        let foreign = json!({"digest": one["digest"], "annotations": {"io.containerd.image.name": "postgres:18"}});
        for (name, manifests, docker, want) in [
            ("two images", json!([one, one]), json!([]), "exactly one image"),
            ("no image", json!([]), json!([]), "exactly one image"),
            ("a foreign name", json!([foreign]), json!([]), "outside ghcr.io/getmikan/"),
            ("a foreign tag", json!([one]), json!([{"RepoTags": ["postgres:18"]}]), "named only under ghcr.io/getmikan/"),
            ("two images for docker", json!([one]), json!([{}, {}]), "exactly one image"),
        ] {
            file(&d, "index.json", &json!({"manifests": manifests}).to_string());
            file(&d, "manifest.json", &docker.to_string());
            let tar = d.join("image.tar");
            assert!(
                Command::new("tar")
                    .arg("-cf")
                    .arg(&tar)
                    .arg("-C")
                    .arg(&d)
                    .args(["index.json", "manifest.json"])
                    .status()
                    .unwrap()
                    .success()
            );
            let e = archive_image(&tar).unwrap_err().to_string();
            assert!(e.contains(want), "{name}: {e}");
        }
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn what_was_loaded_is_found_by_its_digest() {
        let d = tmpdir("loaded");
        let sha256 = |letter: &str| format!("sha256:{}", letter.repeat(64));
        let (old, new) = (sha256("a"), sha256("b"));
        assert_eq!(loaded(&d, &old), None);
        // as mikan has written it since there are archives
        file(&d, LOADED, &format!("{{\n  \"{old}\": \"{}\"\n}}", sha256("1")));
        assert_eq!(loaded(&d, &old), Some(sha256("1")));
        remember_loaded(&d, &new, &sha256("2")).unwrap();
        assert_eq!((loaded(&d, &old), loaded(&d, &new)), (Some(sha256("1")), Some(sha256("2"))));
        file(&d, LOADED, &format!("{{\"{old}\": \"--help\"}}"));
        assert_eq!(loaded(&d, &old), None, "no ID of an image");
        fs::remove_dir_all(&d).unwrap();
    }
}
