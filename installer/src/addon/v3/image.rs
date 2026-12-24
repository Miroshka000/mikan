//! The image of a container of addons v3 (§11.1): what the container is run by, how much a pull of it
//! takes, and the paths of its VOLUMEs. The admin approved a digest, not a size, and its config is
//! the author's word: a layer may be of any size, and for each VOLUME Docker would make a volume on
//! the server's disk that a read-only root does not cover and nothing limits. The disk is the one
//! PostgreSQL writes to.
//!
//! Nothing here runs the image. run_ref, size, room and volumes stand on their own, for who has the
//! image already or only asks what it would take; ready is all of them, before a start.

#![cfg_attr(not(test), expect(dead_code, reason = "installations are started by later parts of step 6 (§19)"))]

use std::collections::BTreeSet;
use std::fmt;
use std::path::Path;

use anyhow::{Result, bail};

use super::engine::{Engine, taken};
use super::sound::one_line;
use crate::addon::archive::loaded;
use crate::addon::r#gen::{
    CONTAINER_VOLUMES_MAX, CREDENTIALS_DIR, IMAGE_DISK_FACTOR, IMAGE_DISK_SPARE_MIB, IMAGE_MAX_MIB, LOCAL_IMAGE_PREFIX,
};
use crate::addon::validate::{valid_digest, valid_reference};
use crate::text;

pub(super) const MIB: u64 = 1 << 20;

/// The longest path of a VOLUME, in bytes, and how much of one an error shows.
const VOLUME_PATH_MAX: usize = 255;
const SHOWN_MAX: usize = 100;

/// The free disk at which a pull or a build is stopped, in MiB. An honest image may take a little of what was to
/// stay free: some unpack to more than IMAGE_DISK_FACTOR counts on.
pub(super) const DISK_FLOOR_MIB: u64 = IMAGE_DISK_SPARE_MIB as u64 / 2;

/// The one directory of /dev that is a container's own, in memory whoever mounts it.
const SHM: &str = "/dev/shm";

/// The name docker takes for an image, that of the bytes the admin approved and no other: image@digest
/// for one of a registry, and the ID for one built on this server, which no registry has. An image
/// loaded from an archive goes by its ID as well where Docker has no digest of it (on_server).
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RunRef {
    Registry { image: String, digest: String },
    Local { id: String },
    Loaded { id: String },
}

/// What the build of a manifest is run by. Every name of an image is made here, for the compose file,
/// docker pull and docker image inspect alike.
pub fn run_ref(image: &str, digest: &str) -> Result<RunRef> {
    if !valid_reference(image) {
        bail!("{image:?} is no name of an image");
    }
    if !valid_digest(digest) {
        bail!("{digest:?} is no digest of an image");
    }
    if image.starts_with(LOCAL_IMAGE_PREFIX) {
        return Ok(RunRef::Local { id: digest.to_owned() });
    }
    Ok(RunRef::Registry { image: image.to_owned(), digest: digest.to_owned() })
}

/// What an image is run by on the server at root, which may have it from an archive (mikan addon load):
/// Docker's older image store knows a loaded image by its ID alone. Whoever sizes, pulls or runs an image
/// asks this first. One that is not here at all is left as it is, for its registry to give.
pub fn on_server(engine: &dyn Engine, root: &Path, image: &RunRef) -> Result<RunRef, ImageFault> {
    if let RunRef::Registry { digest, .. } = image
        && let Some(id) = loaded(root, digest)
        && !engine.image_present(image).map_err(of_docker)?
    {
        let by_id = RunRef::Loaded { id };
        if engine.image_present(&by_id).map_err(of_docker)? {
            return Ok(by_id);
        }
    }
    Ok(image.clone())
}

impl RunRef {
    /// Another image of the same repository: the one an index has for a platform.
    pub(super) fn sibling(&self, digest: &str) -> Result<Self> {
        match self {
            Self::Registry { image, .. } => run_ref(image, digest),
            Self::Local { id } | Self::Loaded { id } => bail!("{id} is an image of this server, and no registry is asked for it"),
        }
    }
}

impl fmt::Display for RunRef {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Registry { image, digest } => write!(f, "{image}@{digest}"),
            Self::Local { id } | Self::Loaded { id } => f.write_str(id),
        }
    }
}

/// Why a container is not started for its image. The text is last.error of state.json.
#[derive(Debug)]
pub enum ImageFault {
    /// The registry does not give the image, or has none for this server's platform.
    Unavailable(String),
    /// The image is over the limit, or the disk has too little room for it.
    Size(String),
    /// The image has a VOLUME that cannot be held in memory, or too many of them.
    Volume(String),
    /// Nothing of the image's: Docker did not do what it was asked, or this host ended the pull.
    Server(String),
}

impl ImageFault {
    /// last.code of state.json, a name of outcome_codes of host.yaml; None when nothing is to be told of the
    /// image.
    pub fn code(&self) -> Option<&'static str> {
        match self {
            Self::Unavailable(_) => Some("image_unavailable"),
            Self::Size(_) => Some("image_size"),
            Self::Volume(_) => Some("image_volume"),
            Self::Server(_) => None,
        }
    }

    /// The same fault, with more to say of it.
    fn and(mut self, more: &str) -> Self {
        let (Self::Unavailable(why) | Self::Size(why) | Self::Volume(why) | Self::Server(why)) = &mut self;
        why.push_str(more);
        self
    }
}

impl fmt::Display for ImageFault {
    /// One short line, whoever is told of it: docker repeats what a registry answers, and that may be
    /// anything.
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        let (Self::Unavailable(why) | Self::Size(why) | Self::Volume(why) | Self::Server(why)) = self;
        f.write_str(&one_line(why))
    }
}

impl std::error::Error for ImageFault {}

/// A VOLUME of an image that a tmpfs of the container can take the place of.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub struct VolumePath(String);

impl VolumePath {
    /// Reads a VOLUME as Docker does, which mounts it at its clean path: a tmpfs under any other
    /// spelling, such as /data/ for /data, would leave the volume on top of it. None for a path no
    /// tmpfs can take: one that is not absolute, or the root; one with a character that ends the path
    /// for Docker or compose (a colon, a comma, a dollar), or that is not plain to a reader; one of the
    /// kernel's own; and one below the credentials, which are mounted read-only.
    pub(super) fn parse(text: &str) -> Option<Self> {
        let plain = |b: u8| b.is_ascii_alphanumeric() || b"/._-+@".contains(&b);
        if text.len() > VOLUME_PATH_MAX || !text.starts_with('/') || !text.bytes().all(plain) {
            return None;
        }
        let mut parts = Vec::new();
        for part in text.split('/') {
            match part {
                "" | "." => {}
                ".." => {
                    parts.pop();
                }
                name => parts.push(name),
            }
        }
        let path = format!("/{}", parts.join("/"));
        let kernels = ["proc", "sys", "dev"].contains(parts.first()?) && path != SHM;
        let credentials = path.strip_prefix(CREDENTIALS_DIR).is_some_and(|below| below.starts_with('/'));
        (!kernels && !credentials).then_some(Self(path))
    }

    pub fn as_str(&self) -> &str {
        &self.0
    }
}

/// The compressed layers of the image together, in bytes, as its registry has them.
pub fn size(engine: &dyn Engine, image: &RunRef) -> Result<u64, ImageFault> {
    let bytes = engine.manifest_size(image).map_err(|e| ImageFault::Unavailable(format!("the size of the image is not known: {e:#}")))?;
    if bytes > u64::from(IMAGE_MAX_MIB) * MIB {
        let mib = bytes.div_ceil(MIB);
        return Err(ImageFault::Size(format!("the layers of the image are {mib} MiB, over the limit of {IMAGE_MAX_MIB}")));
    }
    Ok(bytes)
}

/// The free disk a pull needs for compressed layers of so many bytes, of one image or of several.
pub fn disk_needed(bytes: u64) -> u64 {
    bytes.saturating_mul(IMAGE_DISK_FACTOR.into()).saturating_add(u64::from(IMAGE_DISK_SPARE_MIB) * MIB)
}

/// What is free on the disks, each of which has the room for a pull of so many bytes.
pub fn room(engine: &dyn Engine, bytes: u64) -> Result<Vec<u64>, ImageFault> {
    let free = engine.disks_free().map_err(of_docker)?;
    let (needed, least) = (disk_needed(bytes), least(&free));
    if least < needed {
        let (needed, least) = (needed.div_ceil(MIB), least / MIB);
        return Err(ImageFault::Size(format!("a pull of the image needs {needed} MiB of free disk, and {least} are free")));
    }
    Ok(free)
}

/// What is free on the fullest of the disks.
pub(super) fn least(free: &[u64]) -> u64 {
    free.iter().copied().min().unwrap_or_default()
}

/// The paths of the image's VOLUMEs, for the compose file to put a tmpfs at each.
pub fn volumes(engine: &dyn Engine, image: &RunRef) -> Result<Vec<VolumePath>, ImageFault> {
    let declared = engine.image_volumes(image).map_err(of_docker)?;
    if declared.len() > CONTAINER_VOLUMES_MAX as usize {
        let count = declared.len();
        return Err(ImageFault::Volume(format!("the image has {count} VOLUME paths, over the limit of {CONTAINER_VOLUMES_MAX}")));
    }
    let mut paths = BTreeSet::new();
    for path in &declared {
        let refused =
            || ImageFault::Volume(format!("the image has a VOLUME the host cannot hold in memory: {:?}", text::head(path, SHOWN_MAX)));
        paths.insert(VolumePath::parse(path).ok_or_else(refused)?);
    }
    Ok(paths.into_iter().collect())
}

/// Why a pull is not to go on, asked before it and every second of it; None as long as it may.
pub type Cut<'c> = &'c mut dyn FnMut() -> Option<ImageFault>;

/// Has the image here, pulled if it was not, and gives its VOLUME paths. One that goes by its ID is here
/// or nowhere.
pub fn ready(engine: &dyn Engine, image: &RunRef, cut: Cut, say: &mut dyn FnMut(&str)) -> Result<Vec<VolumePath>, ImageFault> {
    if !engine.image_present(image).map_err(of_docker)? {
        match image {
            RunRef::Registry { .. } => {}
            RunRef::Local { id } => {
                return Err(ImageFault::Unavailable(format!(
                    "the image {id} was built with mikan addon build and is not on this server: it was removed, or the server is another one. Build it again and install what comes out"
                )));
            }
            // It was here a moment ago (on_server), and the next time its registry is asked.
            RunRef::Loaded { id } => {
                return Err(ImageFault::Server(format!("the image {id}, loaded with mikan addon load, has just been removed")));
            }
        }
        let pulled = fetch(engine, image, cut, say);
        if matches!(pulled, Err(ImageFault::Unavailable(_))) {
            // A Docker that has gone in the middle of it fails as a registry does.
            engine.image_present(image).map_err(of_docker)?;
        }
        pulled?;
    }
    volumes(engine, image)
}

fn of_docker(error: anyhow::Error) -> ImageFault {
    ImageFault::Server(format!("{error:#}"))
}

/// The disk a pull may take, in bytes: free is what there was on each disk before it, most is what an
/// image of the size its registry told needs.
struct Budget {
    free: Vec<u64>,
    most: u64,
}

impl Budget {
    /// What is wrong with disks that have so many bytes free by now, if anything.
    fn overrun(&self, free: &[u64]) -> Option<ImageFault> {
        let (taken, least) = (taken(&self.free, free), least(free));
        let when = if least < DISK_FLOOR_MIB * MIB {
            format!("at {} MiB of free disk", least / MIB)
        } else if taken > self.most {
            format!("after {} MiB of disk, with {} counted for it", taken / MIB, self.most.div_ceil(MIB))
        } else {
            return None;
        };
        Some(ImageFault::Size(format!(
            "the pull was stopped {when}: the image is larger than its registry says, or something else fills the disk"
        )))
    }
}

fn fetch(engine: &dyn Engine, image: &RunRef, cut: Cut, say: &mut dyn FnMut(&str)) -> Result<(), ImageFault> {
    if let Some(fault) = cut() {
        return Err(fault);
    }
    let bytes = size(engine, image)?;
    let free = room(engine, bytes)?;
    say(&format!("Pulling {image}"));
    pull(engine, image, &Budget { free, most: disk_needed(bytes) }, cut)
}

/// Pulls the image for as long as it may and the disk is as it should be. The sizes in a manifest are
/// what its author wrote, Docker's older image store takes a layer of any size for them, and nobody has
/// said what a layer unpacks to: so the disk is watched, and not only asked before.
fn pull(engine: &dyn Engine, image: &RunRef, budget: &Budget, cut: Cut) -> Result<(), ImageFault> {
    let mut ended = None;
    let pulled = engine.pull(image, &mut || {
        let fault = match engine.disks_free() {
            Ok(free) => budget.overrun(&free),
            // Nobody would see the disk fill up.
            Err(e) => Some(ImageFault::Server(format!("the pull was stopped: {e:#}"))),
        };
        ended = fault.or_else(&mut *cut);
        ended.is_none()
    });
    match (ended, pulled) {
        // What Docker says of a pull it was made to end is what it has left on the disk.
        (Some(fault), Err(e)) => Err(fault.and(&format!(" ({e:#})"))),
        (Some(fault), Ok(())) => Err(fault),
        (None, pulled) => pulled.map_err(|e| ImageFault::Unavailable(format!("{e:#}"))),
    }
}

#[cfg(test)]
mod tests {
    use super::super::engine::fake::FakeEngine;
    use super::*;
    use crate::testdir::{file, tmpdir};

    const GIB: u64 = 1 << 30;

    fn bot() -> RunRef {
        run_ref("ghcr.io/acme/bot", &format!("sha256:{}", "a".repeat(64))).unwrap()
    }

    /// An engine whose registry has the image, of so many bytes and with these VOLUMEs, and whose disk
    /// has room.
    fn engine(bytes: u64, volumes: &[&str]) -> FakeEngine {
        FakeEngine::with_registry(&bot(), bytes, volumes)
    }

    fn quiet(_: &str) {}

    fn ready_paths(engine: &FakeEngine) -> Result<Vec<String>, ImageFault> {
        ready(engine, &bot(), &mut || None, &mut quiet).map(|paths| paths.iter().map(|path| path.as_str().to_owned()).collect())
    }

    #[test]
    fn an_image_goes_by_its_digest() {
        let digest = format!("sha256:{}", "a".repeat(64));
        assert_eq!(run_ref("ghcr.io/acme/bot", &digest).unwrap().to_string(), format!("ghcr.io/acme/bot@{digest}"));
        assert_eq!(
            run_ref("registry.example.com:5000/a/b", &digest).unwrap().to_string(),
            format!("registry.example.com:5000/a/b@{digest}")
        );
        for image in
            ["", "-v", "--help", "ghcr.io/acme/bot:latest", "ghcr.io/acme/bot@sha256", "ghcr.io/../bot", "Acme/bot", "acme/bot ", "acme/$X"]
        {
            let e = run_ref(image, &digest).unwrap_err().to_string();
            assert_eq!(e, format!("{image:?} is no name of an image"));
        }
        for bad in ["", "latest", "sha256:abc", &digest.to_uppercase(), &format!("{digest}\n"), &digest["sha256:".len()..]] {
            let e = run_ref("ghcr.io/acme/bot", bad).unwrap_err().to_string();
            assert_eq!(e, format!("{bad:?} is no digest of an image"));
        }
        let other = format!("sha256:{}", "b".repeat(64));
        assert_eq!(bot().sibling(&other).unwrap().to_string(), format!("ghcr.io/acme/bot@{other}"));
        assert!(bot().sibling("latest").is_err());
    }

    // One built here goes by its ID, and no registry is asked for it: somebody else may have its name.
    #[test]
    fn a_local_image_is_never_pulled() {
        let id = format!("sha256:{}", "a".repeat(64));
        let image = run_ref("mikan-local/crm", &id).unwrap();
        assert_eq!(image.to_string(), id);
        assert!(image.sibling(&id).is_err());
        let engine = FakeEngine::with_registry(&image, MIB, &["/data"]);
        let fault = ready(&engine, &image, &mut || None, &mut quiet).unwrap_err();
        assert_eq!(fault.code(), Some("image_unavailable"));
        assert!(fault.to_string().contains("is not on this server"), "{fault}");
        assert_eq!(engine.calls(), [format!("image_present {id}")]);
        assert_eq!(ready(&engine.pulled(), &image, &mut || None, &mut quiet).unwrap(), [VolumePath("/data".into())]);
    }

    // Docker's older image store keeps no digest of what docker load brought.
    #[test]
    fn a_loaded_image_goes_by_its_id_where_docker_has_no_digest_of_it() {
        let root = tmpdir("loaded");
        let id = format!("sha256:{}", "c".repeat(64));
        let loaded = RunRef::Loaded { id: id.clone() };
        assert_eq!(loaded.to_string(), id);
        assert!(loaded.sibling(&id).is_err());
        let by = |engine: &FakeEngine| on_server(engine, &root, &bot()).unwrap();
        let has_id = || FakeEngine::with_registry(&loaded, MIB, &["/data"]);
        let quick = has_id().pulled();
        assert_eq!((by(&quick), quick.calls()), (bot(), vec![]), "nothing was loaded, so Docker is not asked");
        file(&root, "addons/loaded.json", &format!("{{\"sha256:{}\": \"{id}\"}}", "a".repeat(64)));
        assert_eq!(by(&has_id().pulled()), loaded);
        assert_eq!(volumes(&has_id().pulled(), &loaded).unwrap(), [VolumePath("/data".into())]);
        assert_eq!(by(&engine(MIB, &[]).pulled()), bot(), "Docker knows its digest");
        assert_eq!(by(&engine(MIB, &[])), bot(), "it was removed, and its registry has it");
        let own = run_ref("mikan-local/crm", &format!("sha256:{}", "a".repeat(64))).unwrap();
        assert_eq!(on_server(&has_id().pulled(), &root, &own).unwrap(), own);
        let docker = has_id().failing("image_present", "Cannot connect to the Docker daemon");
        assert_eq!(on_server(&docker, &root, &bot()).unwrap_err().code(), None);
        // removed since: no registry is asked for an ID, and the build is not to blame
        let gone = has_id();
        assert_eq!(ready(&gone, &loaded, &mut || None, &mut quiet).unwrap_err().code(), None);
        assert_eq!(gone.calls(), [format!("image_present {id}")]);
        std::fs::remove_dir_all(&root).unwrap();
    }

    // Everything is known before the first byte comes, and what the image declares before a container.
    #[test]
    fn a_pull_comes_after_the_checks() {
        let engine = engine(5 * MIB, &["/data"]);
        let mut said = Vec::new();
        let paths = ready(&engine, &bot(), &mut || None, &mut |line| said.push(line.to_owned())).unwrap();
        assert_eq!(paths, [VolumePath("/data".into())]);
        let image = bot();
        assert_eq!(
            engine.calls(),
            [
                format!("image_present {image}"),
                format!("manifest_size {image}"),
                "disk_free".into(),
                format!("pull {image}"),
                "disk_free".into(),
                format!("image_volumes {image}")
            ]
        );
        assert_eq!(said, [format!("Pulling {image}")]);
        // it is here now: the registry is not asked again
        assert_eq!(ready_paths(&engine).unwrap(), ["/data"]);
        assert_eq!(engine.calls()[6..], [format!("image_present {image}"), format!("image_volumes {image}")]);
    }

    #[test]
    fn an_image_over_the_limit_is_not_pulled() {
        let limit = 2 * GIB;
        assert_eq!(size(&engine(limit, &[]), &bot()).unwrap(), limit);
        for bytes in [limit + 1, 50 * GIB, u64::MAX] {
            let engine = engine(bytes, &[]);
            let fault = ready_paths(&engine).unwrap_err();
            assert_eq!(fault.code(), Some("image_size"));
            assert_eq!(fault.to_string(), format!("the layers of the image are {} MiB, over the limit of 2048", bytes.div_ceil(MIB)));
            assert!(!engine.calls().iter().any(|call| call.starts_with("pull") || call == "disk_free"), "{:?}", engine.calls());
        }
    }

    // The compressed layers, three times over for what they unpack to, and a gibibyte that stays free.
    #[test]
    fn an_image_the_disk_has_no_room_for_is_not_pulled() {
        assert_eq!((disk_needed(0), disk_needed(100 * MIB), disk_needed(u64::MAX)), (GIB, 300 * MIB + GIB, u64::MAX));
        let need = 300 * MIB + GIB;
        assert_eq!(room(&engine(0, &[]).with_disk(&[need]), 100 * MIB).unwrap(), [need]);
        let engine = engine(100 * MIB, &[]).with_disk(&[need - 1]);
        let fault = ready_paths(&engine).unwrap_err();
        assert_eq!(
            (fault.code(), fault.to_string().as_str()),
            (Some("image_size"), "a pull of the image needs 1324 MiB of free disk, and 1323 are free")
        );
        assert!(!engine.calls().iter().any(|call| call.starts_with("pull")), "{:?}", engine.calls());
    }

    // The sizes in a manifest are what its author wrote, and a layer unpacks to whatever it holds.
    #[test]
    fn a_pull_that_takes_more_than_was_counted_is_stopped() {
        // 1 MiB of layers: 3 MiB for what they unpack to, and the gibibyte beside it
        let most = 3 * MIB + GIB;
        for (free, last, when) in [
            (20 * GIB, 20 * GIB - most, None),
            (20 * GIB, 20 * GIB - most - 1, Some("after 1027 MiB of disk, with 1027 counted for it")),
            (20 * GIB, 511 * MIB, Some("at 511 MiB of free disk")),
            (most, 512 * MIB, None),
            (most, 512 * MIB - 1, Some("at 511 MiB of free disk")),
        ] {
            let engine = engine(MIB, &[]).with_disk(&[free, free, last]);
            let ready = ready_paths(&engine);
            assert_eq!(engine.image_present(&bot()).unwrap(), when.is_none(), "{free} to {last}");
            let Some(when) = when else {
                assert!(ready.is_ok(), "{free} to {last}: {ready:?}");
                continue;
            };
            let fault = ready.unwrap_err();
            assert_eq!(fault.code(), Some("image_size"));
            assert_eq!(
                fault.to_string(),
                format!(
                    "the pull was stopped {when}: the image is larger than its registry says, or something else fills the disk (stopped)"
                )
            );
        }
    }

    // Docker's disk is as it was, and containerd's, which has more free, takes the image.
    #[test]
    fn a_pull_is_counted_on_the_disk_it_fills() {
        let budget = Budget { free: vec![10 * GIB, 100 * GIB], most: 5 * GIB };
        let overrun = |free: &[u64]| budget.overrun(free).map(|fault| fault.to_string());
        let stopped = |when: &str| {
            Some(format!("the pull was stopped {when}: the image is larger than its registry says, or something else fills the disk"))
        };
        assert_eq!(overrun(&[10 * GIB, 95 * GIB]), None);
        assert_eq!(overrun(&[10 * GIB, 80 * GIB]), stopped("after 20480 MiB of disk, with 5120 counted for it"));
        assert_eq!(overrun(&[10 * GIB, 100 * MIB]), stopped("at 100 MiB of free disk"));
    }

    #[test]
    fn what_the_registry_does_not_give_is_unavailable() {
        let engine = FakeEngine::default();
        let fault = ready_paths(&engine).unwrap_err();
        assert_eq!(
            (fault.code(), fault.to_string().as_str()),
            (Some("image_unavailable"), "the size of the image is not known: manifest unknown")
        );
        let engine = self::engine(MIB, &[]).failing("pull", "Error response from daemon: denied:\r\n\u{1b}[2Jpaid only");
        let fault = ready_paths(&engine).unwrap_err();
        assert_eq!(
            (fault.code(), fault.to_string().as_str()),
            (Some("image_unavailable"), "Error response from daemon: denied:   [2Jpaid only")
        );
        for call in ["image_present", "disk_free", "image_volumes"] {
            let engine = self::engine(MIB, &[]).failing(call, "Cannot connect to the Docker daemon");
            let fault = ready_paths(&engine).unwrap_err();
            assert_eq!((fault.code(), fault.to_string().as_str()), (None, "Cannot connect to the Docker daemon"), "{call}");
        }
    }

    #[test]
    fn the_codes_are_of_the_contract() {
        let contract = include_str!("../../../../spec/addons/host.yaml");
        for fault in [ImageFault::Unavailable, ImageFault::Size, ImageFault::Volume] {
            let code = fault(String::new()).code().unwrap();
            assert!(contract.lines().any(|line| line == format!("  {code}:")), "{code}");
        }
    }

    fn paths(declared: &[&str]) -> Result<Vec<String>, ImageFault> {
        let engine = engine(MIB, declared).pulled();
        volumes(&engine, &bot()).map(|paths| paths.iter().map(|path| path.as_str().to_owned()).collect())
    }

    // Docker mounts a VOLUME at its clean path, and a tmpfs under another spelling of it would leave
    // the volume on top.
    #[test]
    fn a_volume_is_covered_at_the_path_docker_mounts_it() {
        assert_eq!(paths(&[]).unwrap(), [""; 0]);
        for (declared, want) in [
            ("/data", "/data"),
            ("/data/", "/data"),
            ("//var///lib/x//", "/var/lib/x"),
            ("/var/./lib/x/.", "/var/lib/x"),
            ("/var/tmp/../lib/x", "/var/lib/x"),
            ("/../data", "/data"),
            ("/home/node/.n8n", "/home/node/.n8n"),
            ("/a_b/C-d/e@f+1.2", "/a_b/C-d/e@f+1.2"),
            ("/dev/shm", "/dev/shm"),
            ("/tmp", "/tmp"),
            ("/run", "/run"),
            ("/run/mikan/", "/run/mikan"),
            ("/run/mikan-db", "/run/mikan-db"),
            ("/process", "/process"),
        ] {
            assert_eq!(paths(&[declared]).unwrap(), [want], "{declared}");
        }
        assert_eq!(paths(&["/data/", "/cache", "/data", "/data/."]).unwrap(), ["/cache", "/data"], "each once");
    }

    // A path with a colon would bring options of its own to the tmpfs, one with a dollar a variable of
    // compose's; the kernel's own directories and the credentials are not the image's to mount at.
    #[test]
    fn a_volume_no_tmpfs_can_cover_is_refused() {
        let long = format!("/{}", "x".repeat(255));
        for bad in [
            "",
            "/",
            "//",
            "/..",
            "/data/..",
            ".",
            "data",
            "./data",
            "../data",
            "/data:/etc",
            "/data:exec,size=9g",
            "/data,exec",
            "/$HOME",
            "/${X}",
            "/da ta",
            "/da\nta",
            "/da\\ta",
            "/\"x\"",
            "/данные",
            "/da\0ta",
            "/proc",
            "/proc/",
            "/proc/self",
            "/sys",
            "/sys/fs/cgroup",
            "/dev",
            "/dev/x",
            "/dev/shm/x",
            "/x/../proc",
            "/run/mikan/bootstrap",
            "/run/mikan/x/y",
            &long,
        ] {
            let fault = paths(&["/data", bad]).unwrap_err();
            assert_eq!(fault.code(), Some("image_volume"), "{bad:?}");
            assert!(fault.to_string().starts_with("the image has a VOLUME the host cannot hold in memory: \""), "{bad:?}: {fault}");
            assert!(fault.to_string().len() < 300 && !fault.to_string().contains(['\n', '\0']), "{bad:?}: {fault}");
        }
    }

    #[test]
    fn an_image_has_so_many_volumes_and_no_more() {
        let many: Vec<String> = (0..17).map(|n| format!("/v{n}")).collect();
        let many: Vec<&str> = many.iter().map(String::as_str).collect();
        assert_eq!(paths(&many[..16]).unwrap().len(), 16);
        let fault = paths(&many).unwrap_err();
        assert_eq!(
            (fault.code(), fault.to_string().as_str()),
            (Some("image_volume"), "the image has 17 VOLUME paths, over the limit of 16")
        );
    }
}
