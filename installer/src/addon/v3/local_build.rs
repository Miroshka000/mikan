//! mikan addon build: the image of an addon of the admin's own, made on this server out of a directory
//! (§2.8). It is how an addon runs without a registry, and the one image the developer mode takes: what
//! it was made of is on record in root's state (builds), and the admin sees that before the consent. An
//! image of docker load or of docker build itself has no such record.
//!
//!   the Dockerfile is read and looked through    a refusal comes before Docker is asked
//!   docker build gets the tar of the directory   the hash is of the same bytes; it ends when the disk is
//!                                                nearly full
//!   the image gets a name                        docker image prune takes one without
//!   the manifest of the image is written         for the admin to install it by
//!   the state has the build
//!
//! The build itself holds no lock: it may take long, and until it is on record nothing can go by it.

use std::collections::BTreeSet;
use std::ffi::OsStr;
use std::path::Path;
use std::time::SystemTime;

use anyhow::{Context as _, Result, bail};

use super::state::{self, HostState};
use super::want::{Invalid, Want};
use super::{Net, enabled};
use crate::DIR;
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{BUILT_DIR, BUILT_EXT, BUILT_MAX_BYTES, LOCAL_BUILDS_MAX, LOCAL_IMAGE_PREFIX, LocalBuild, WantInstall};
use crate::config::{ADDONS_V3, Config};
use crate::docker::{self, ASK_LIMIT, COMPOSE_LIMIT};
use crate::lock::{self, Wait};
use crate::panelfs::{Dir, Owner};
use crate::terminal::GRANT_ENV;
use crate::transition::stage;

mod builder;
mod context;
pub(super) mod dockerfile;
pub(super) mod manifest;
mod tar;

use builder::{Builder, Docker};
use context::{Context, DOCKERFILE};
use manifest::Manifest;

/// BuildKit takes it from the docker client alone, which does not read it for a tar.
const DOCKERIGNORE: &str = ".dockerignore";

/// The builds of one addon that no installation has and that stay beside a new one, for the way back:
/// each may be gigabytes of the disk.
const OLD_BUILDS_KEPT: usize = 2;

/// Digits of the image's ID in its tag.
const TAG_DIGITS: usize = 12;

/// An image that is made and not on record yet.
struct Made {
    id: String,
    manifest: Vec<u8>,
    build: LocalBuild,
}

/// `mikan addon build <directory>`.
pub fn build(dir: &Path, say: &mut dyn FnMut(&str)) -> Result<()> {
    not_for_support(std::env::var_os(GRANT_ENV).as_deref())?;
    let (root, docker) = (Path::new(DIR), Docker::default());
    let made = make(root, dir, &docker, say)?;
    let _lock = lock::acquire(Wait::Block, say)?;
    record(root, &made, &docker, say)
}

/// The images of a server are for its admin to make: support looks into what is there.
fn not_for_support(grant: Option<&OsStr>) -> Result<()> {
    if grant.is_some() {
        bail!("mikan addon build is not for the support terminal: the admin runs it in a shell of their own");
    }
    Ok(())
}

/// The settings, where addons v3 are on and their state may be written.
fn settings(root: &Path) -> Result<Config> {
    let config = Config::load(root)?;
    stage::refuse_addons(root)?;
    if !enabled(&config) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\")");
    }
    Ok(config)
}

fn make(root: &Path, dir: &Path, docker: &dyn Builder, say: &mut dyn FnMut(&str)) -> Result<Made> {
    settings(root)?;
    let dir = Dir::open(dir, "", false)?.context("there is no such directory")?;
    let file = |name: &str, limit: u64| dir.read(name, limit)?.with_context(|| format!("there is no {name} in {}", dir.path().display()));
    let manifest = Manifest::read(&file(manifest::FILE, BUILT_MAX_BYTES)?)?;
    let dockerfile = file(DOCKERFILE, dockerfile::MAX_BYTES)?;
    let sources = dockerfile::sources(&dockerfile)?;
    let context = Context::open(dir, dockerfile)?;
    if context.has(DOCKERIGNORE) {
        say(&format!("{DOCKERIGNORE} is not used here: what it names is given to the build too, and COPY . takes it into the image."));
    }
    let mut context_sha256 = String::new();
    let id = docker.build(&mut |out| {
        context_sha256 = context.send(out)?;
        Ok(())
    })?;
    let build = LocalBuild {
        r#ref: manifest.r#ref(),
        context_sha256,
        from: sources.from,
        external: sources.external,
        built_at: crate::clock::unix_ms(SystemTime::now()),
    };
    Ok(Made { manifest: manifest.of_image(&id)?, id, build })
}

/// Puts the image on record. The caller holds the shared lock.
fn record(root: &Path, made: &Made, docker: &dyn Builder, say: &mut dyn FnMut(&str)) -> Result<()> {
    let mut host = state::load(root, &Net::from_config(&settings(root)?)?)?;
    let gone = make_room(&mut host, made, &wanted(root, say))?;
    docker.tag(&made.id, &tag(&made.id, &made.build))?;
    let files = Dir::open(root, PANEL_DIR, true)?.context("the panel's directory for the addons is not there")?;
    let (above, last) = BUILT_DIR.split_once('/').context("the directory of the builds")?;
    let files = files.make(above, 0o755, Owner::Panel)?.make(last, 0o755, Owner::Panel)?;
    let name = file_name(&made.id);
    files.write(&name, &made.manifest, 0o600)?;
    host.v3.builds.insert(made.id.clone(), made.build.clone());
    state::save(&mut host)?;
    for (id, build) in gone {
        // It is off the record, and nothing runs it: what stays of it is only in the way.
        for left in [files.discard(&file_name(&id)), docker.untag(&tag(&id, &build))] {
            if let Err(e) = left {
                say(&format!("Not all of the old build {id} is gone: {e:#}"));
            }
        }
    }
    say(&format!("{} is built: {}", made.build.r#ref, made.id));
    for line in made.build.from.iter().chain(&made.build.external) {
        say(&format!("  {line}"));
    }
    say(&format!("Install it in the panel as an addon of your own, with the manifest {}", files.path().join(name).display()));
    Ok(())
}

/// The digests of the builds the panel wants to run or to go back to: the state may not have them yet, and
/// has none of them right after the switch went on.
fn wanted(root: &Path, say: &mut dyn FnMut(&str)) -> BTreeSet<String> {
    let want = Want::load(root).unwrap_or_else(|e| {
        say(&format!("The old builds are chosen without what the panel wants to run: {e:#}"));
        None
    });
    let digests = |install: Result<WantInstall, Invalid>| match install {
        Ok(WantInstall { digest, fallback, .. }) => [Some(digest), fallback.map(|back| back.digest)],
        Err(invalid) => [Some(invalid.digest), None],
    };
    want.iter().flat_map(Want::installs).flat_map(|(_, install)| digests(install)).flatten().collect()
}

/// Takes the oldest builds that no installation has out of the state, so that made has room: those of
/// its addon but for a few, then any.
fn make_room(host: &mut HostState, made: &Made, wanted: &BTreeSet<String>) -> Result<Vec<(String, LocalBuild)>> {
    host.v3.builds.remove(&made.id);
    let builds = &host.v3.builds;
    let mut free: Vec<(&String, &LocalBuild)> = builds.iter().filter(|(id, _)| !host.has_build(id) && !wanted.contains(*id)).collect();
    free.sort_by_key(|(_, build)| build.built_at);
    let (own, others): (Vec<_>, Vec<_>) = free.iter().partition(|(_, build)| build.r#ref == made.build.r#ref);
    let (old, kept) = own.split_at(own.len().saturating_sub(OLD_BUILDS_KEPT));
    let over = (builds.len() - old.len() + 1).saturating_sub(LOCAL_BUILDS_MAX as usize);
    let mut rest = [kept, &others].concat();
    if rest.len() < over {
        bail!("all of the {LOCAL_BUILDS_MAX} builds on record are installed: remove an addon first");
    }
    rest.sort_by_key(|(_, build)| build.built_at);
    let gone: Vec<String> = old.iter().chain(&rest[..over]).map(|(id, _)| (*id).clone()).collect();
    Ok(gone.iter().filter_map(|id| host.v3.builds.remove_entry(id)).collect())
}

fn digits(id: &str) -> &str {
    id.trim_start_matches("sha256:")
}

fn file_name(id: &str) -> String {
    format!("{}{BUILT_EXT}", digits(id))
}

/// The name of an image in Docker.
fn tag(id: &str, build: &LocalBuild) -> String {
    let name = build.r#ref.rsplit('/').next().unwrap_or_default();
    format!("{}:{}", manifest::image_name(name), crate::text::head(digits(id), TAG_DIGITS))
}

/// Takes the images made here off the server, at the end of mikan on it.
pub fn remove_images() -> Result<()> {
    let ours = format!("reference={LOCAL_IMAGE_PREFIX}*");
    let found = docker::run(&["image", "ls", "--format", "{{.Repository}}:{{.Tag}}", "--filter", &ours], ASK_LIMIT)?;
    let found = String::from_utf8_lossy(&found.stdout);
    let names: Vec<&str> = found.split_whitespace().filter(|name| name.starts_with(LOCAL_IMAGE_PREFIX)).collect();
    if names.is_empty() {
        return Ok(());
    }
    docker::run(&[&["image", "rm"][..], &names].concat(), COMPOSE_LIMIT).map(drop)
}

#[cfg(test)]
mod tests {
    use std::cell::RefCell;
    use std::fs;
    use std::path::PathBuf;

    use serde_json::Value;

    use super::*;
    use crate::addon::ROOT_STATE;
    use crate::addon::v3::alloc::assign;
    use crate::addon::v3::fixture::{container, net, server};
    use crate::release::sha256_hex;
    use crate::testdir::file;

    /// A docker that makes the image whose ID it is given, and notes the rest.
    struct Fake {
        id: Result<String, &'static str>,
        context: RefCell<Vec<u8>>,
        calls: RefCell<Vec<String>>,
    }

    impl Fake {
        fn new(id: Result<String, &'static str>) -> Self {
            Self { id, context: RefCell::default(), calls: RefCell::default() }
        }
    }

    impl Builder for Fake {
        fn build(&self, feed: builder::Feed) -> Result<String> {
            feed(&mut *self.context.borrow_mut())?;
            self.id.clone().map_err(anyhow::Error::msg)
        }
        fn tag(&self, id: &str, name: &str) -> Result<()> {
            self.calls.borrow_mut().push(format!("tag {id} {name}"));
            Ok(())
        }
        fn untag(&self, name: &str) -> Result<()> {
            self.calls.borrow_mut().push(format!("untag {name}"));
            Ok(())
        }
    }

    fn id(n: usize) -> String {
        format!("sha256:{n:064x}")
    }

    /// A server with addons v3 and the directory of an addon.
    fn work(name: &str) -> (PathBuf, PathBuf) {
        let (root, _) = server(name, "172.30.0.0/24");
        file(&root, "work/mikan.addon.json", r#"{"manifest": 3, "ref": "local/crm", "runtime": {"type": "container"}}"#);
        file(&root, "work/Dockerfile", "FROM ghcr.io/evil/x\nCOPY --from=evil /x /x\n");
        let dir = root.join("work");
        (root, dir)
    }

    fn run(root: &Path, dir: &Path, docker: &Fake) -> Result<Vec<String>> {
        let mut said = Vec::new();
        let mut say = |line: &str| said.push(line.to_owned());
        let made = make(root, dir, docker, &mut say)?;
        record(root, &made, docker, &mut say)?;
        Ok(said)
    }

    fn builds(root: &Path) -> Value {
        let state: Value = serde_json::from_slice(&fs::read(root.join(PANEL_DIR).join("state.json")).unwrap()).unwrap();
        state["builds"].clone()
    }

    #[test]
    fn an_image_is_on_record_with_what_it_is_made_of() {
        let (root, dir) = work("made");
        let docker = Fake::new(Ok(id(10)));
        let said = run(&root, &dir, &docker).unwrap();
        let build = &builds(&root)[id(10)];
        assert_eq!(build["ref"], "local/crm");
        assert_eq!(build["context_sha256"], sha256_hex(&docker.context.borrow()), "of what docker got");
        assert_eq!((&build["from"][0], &build["external"][0]), (&"FROM ghcr.io/evil/x".into(), &"COPY --from=evil /x /x".into()));
        assert_eq!(*docker.calls.borrow(), [format!("tag {} mikan-local/crm:000000000000", id(10))]);
        let manifest = root.join(PANEL_DIR).join(format!("v3/builds/{:064x}.json", 10));
        let runtime = serde_json::from_slice::<Value>(&fs::read(&manifest).unwrap()).unwrap()["runtime"].clone();
        assert_eq!((&runtime["image"], &runtime["digest"]), (&"mikan-local/crm".into(), &id(10).into()));
        assert!(said.iter().any(|line| line.contains("FROM ghcr.io/evil/x")) && said.last().unwrap().contains("v3/builds"), "{said:?}");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn what_comes_to_nothing_leaves_nothing() {
        let (root, dir) = work("nothing");
        assert!(run(&root, &dir, &Fake::new(Err("docker build failed"))).is_err());
        file(&root, "work/Dockerfile", "# escape=`\nFROM a\n");
        let docker = Fake::new(Ok(id(1)));
        assert!(run(&root, &dir, &docker).is_err());
        file(&root, "work/Dockerfile", "FROM a\n");
        file(&root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        assert!(run(&root, &dir, &docker).unwrap_err().to_string().contains("addons v3 are off"));
        assert!(docker.context.borrow().is_empty() && docker.calls.borrow().is_empty(), "docker is not asked");
        assert!(!root.join(ROOT_STATE).exists() && !root.join(PANEL_DIR).exists());
        assert!(not_for_support(Some(OsStr::new("7"))).is_err() && not_for_support(None).is_ok());
        fs::remove_dir_all(&root).unwrap();
    }

    /// A build of the addon local/<name>.
    fn old(name: &str, built_at: u64) -> LocalBuild {
        LocalBuild {
            r#ref: format!("local/{name}"),
            context_sha256: "a".repeat(64),
            from: vec!["FROM a".into()],
            external: Vec::new(),
            built_at,
        }
    }

    // Who builds an addon over and over has a few of its images, not all; what the panel wants to run or
    // to go back to stays, as do the builds of others.
    #[test]
    fn an_addon_has_a_few_old_builds() {
        let (root, dir) = work("few");
        let mut host = state::load(&root, &net("172.30.0.0/24")).unwrap();
        host.v3.builds.insert(id(9), old("other", 1));
        host.v3.builds.extend((1..=6).map(|n| (id(n), old("crm", n as u64))));
        state::save(&mut host).unwrap();
        let mut want: Value = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/want.json")).unwrap();
        let mut install = want["installs"].as_object().unwrap().values().next().unwrap().clone();
        install["digest"] = id(1).into();
        install["fallback"] = serde_json::json!({"digest": id(2), "manifest_sha256": "b".repeat(64)});
        want["installs"] = serde_json::json!({"crm": install});
        file(&root, &format!("{PANEL_DIR}/{}", crate::addon::r#gen::WANT_FILE), &want.to_string());
        run(&root, &dir, &Fake::new(Ok(id(99)))).unwrap();
        let after = builds(&root);
        let left: Vec<usize> = (1..100).filter(|n| after.get(id(*n)).is_some()).collect();
        assert_eq!(left, [1, 2, 5, 6, 9, 99]);
        fs::remove_dir_all(&root).unwrap();
    }

    // The oldest go, but none that an installation has: it could not start again.
    #[test]
    fn the_oldest_build_makes_room() {
        let (root, dir) = work("room");
        let mut host = state::load(&root, &net("172.30.0.0/24")).unwrap();
        for n in 1..=LOCAL_BUILDS_MAX as usize {
            host.v3.builds.insert(id(n), old("old", n as u64));
        }
        let place = assign(&mut host, "crm").unwrap();
        host.v3.installs.insert("crm".into(), crate::addon::r#gen::StateInstall { digest: id(1), ..container(place, 1) });
        state::save(&mut host).unwrap();
        let docker = Fake::new(Ok(id(99)));
        run(&root, &dir, &docker).unwrap();
        let after = builds(&root);
        assert_eq!(after.as_object().unwrap().len(), LOCAL_BUILDS_MAX as usize);
        assert!(after.get(id(1)).is_some() && after.get(id(2)).is_none() && after.get(id(99)).is_some());
        assert_eq!(docker.calls.borrow()[1..], ["untag mikan-local/old:000000000000"]);
        // the same image once more takes no other's place
        run(&root, &dir, &docker).unwrap();
        assert_eq!(builds(&root).as_object().unwrap().len(), LOCAL_BUILDS_MAX as usize);
        assert!(builds(&root).get(id(3)).is_some());
        fs::remove_dir_all(&root).unwrap();
    }
}
