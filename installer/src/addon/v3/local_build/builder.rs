//! docker build, for an image made on this server. The disk it writes to is the one PostgreSQL has, and a
//! RUN may write as much as it likes: so the disk is watched, as it is during a pull (v3/image.rs), and an
//! image may be no larger than one that is pulled.

use std::fs;
use std::io::{self, ErrorKind, Write};
use std::process::{Child, Command, ExitStatus, Stdio};
use std::thread;
use std::time::Duration;

use anyhow::{Context, Result, bail};
use rustix::process::{Pid, Signal, kill_process};

use crate::addon::r#gen::{IMAGE_DISK_FACTOR, IMAGE_MAX_MIB};
use crate::addon::v3::engine::{self, Engine};
use crate::addon::v3::image::{DISK_FLOOR_MIB, MIB, disk_needed, least};
use crate::addon::validate::valid_digest;
use crate::docker::{self, ASK_LIMIT};
use crate::scratch::Scratch;

/// How often the disk is looked at during a build.
const TICK: Duration = Duration::from_secs(1);

/// The largest image a build may leave, in MiB: what one of a registry may take on the disk.
const IMAGE_MAX_UNPACKED_MIB: u64 = IMAGE_MAX_MIB as u64 * IMAGE_DISK_FACTOR as u64;

/// What the admin may do for more room. mikan does not do it: the cache has their own builds as well.
const PRUNE: &str = "docker builder prune takes away what builds have left there";

/// Writes the context of a build where it is told to.
pub type Feed<'f> = &'f mut dyn FnMut(&mut dyn Write) -> Result<()>;

/// What a build asks of Docker; a test has its own.
pub trait Builder {
    /// Builds what feed writes, a tar, and gives the ID of the image, which is on this server.
    fn build(&self, feed: Feed) -> Result<String>;

    fn tag(&self, id: &str, name: &str) -> Result<()>;

    /// Takes a name off an image, and the image with its last one.
    fn untag(&self, name: &str) -> Result<()>;
}

/// The docker command.
pub struct Docker {
    /// It without its arguments; a test has its own.
    program: Box<dyn Fn() -> Command>,
    /// Tells what is free on the disks Docker writes to.
    disks: Box<dyn Engine>,
    tick: Duration,
}

impl Default for Docker {
    fn default() -> Self {
        Self { program: Box::new(|| Command::new("docker")), disks: Box::new(engine::cli::Docker::within(ASK_LIMIT)), tick: TICK }
    }
}

impl Docker {
    fn ask(&self, args: &[&str]) -> Result<String> {
        let mut cmd = (self.program)();
        cmd.args(args);
        let out = docker::check(docker::output_within(cmd, ASK_LIMIT)?).with_context(|| format!("docker {}", args.join(" ")))?;
        Ok(String::from_utf8_lossy(&out.stdout).trim().to_owned())
    }

    /// The bytes free on the fullest disk Docker writes to.
    fn free(&self) -> Result<u64> {
        Ok(least(&self.disks.disks_free()?))
    }

    /// Waits for docker build to end, and ends it when the disk fills up.
    fn watched(&self, child: &mut Child) -> Result<ExitStatus> {
        loop {
            if let Some(status) = child.try_wait()? {
                return Ok(status);
            }
            let fault = match self.free() {
                Ok(free) if free >= DISK_FLOOR_MIB * MIB => {
                    thread::sleep(self.tick);
                    continue;
                }
                Ok(free) => anyhow::anyhow!(
                    "docker build was stopped at {} MiB of free disk: it writes too much, or something else fills the disk ({PRUNE})",
                    free / MIB
                ),
                // Nobody would see the disk fill up.
                Err(e) => e.context("docker build was stopped, as the free disk is not known"),
            };
            stop(child);
            child.wait()?;
            return Err(fault);
        }
    }

    /// The ID of the image docker build named, once it is here and no larger than it may be.
    fn made(&self, named: &str) -> Result<String> {
        let here = self.ask(&["image", "inspect", "--format", "{{.Id}} {{.Size}} {{len .RepoTags}}", named]);
        let here = here.context("docker build left no image on this server: docker buildx ls shows where it builds")?;
        let told: Vec<&str> = here.split(' ').collect();
        let [id, size, names] = told[..] else { bail!("docker image inspect says {here:?} of the image") };
        if !valid_digest(id) {
            bail!("docker build made an image without an ID: {id:?}");
        }
        let mib = size.parse::<u64>().with_context(|| format!("the size of the image {id} is {size:?}"))?.div_ceil(MIB);
        if mib <= IMAGE_MAX_UNPACKED_MIB {
            return Ok(id.to_owned());
        }
        // One that has a name was here before, and is somebody's.
        let left = if names == "0" { self.ask(&["image", "rm", id]).err() } else { None };
        let left = left.map_or_else(String::new, |e| format!("; it is still on the disk: {e:#}"));
        bail!("the image is {mib} MiB, over the limit of {IMAGE_MAX_UNPACKED_MIB}{left}")
    }
}

/// Ends docker build at once. What builds is a plugin, a process of its own, and an older docker that is
/// killed leaves it at work.
fn stop(child: &mut Child) {
    let plugins = children(child.id());
    let _ = child.kill();
    for pid in plugins {
        let _ = kill_process(pid, Signal::TERM);
    }
}

/// The processes that pid has started, as far as the kernel tells.
fn children(pid: u32) -> Vec<Pid> {
    let threads = fs::read_dir(format!("/proc/{pid}/task")).into_iter().flatten().flatten();
    let listed = threads.filter_map(|thread| fs::read_to_string(thread.path().join("children")).ok());
    let pids = listed.flat_map(|pids| pids.split_whitespace().map(str::parse).collect::<Vec<_>>());
    pids.filter_map(|pid| Pid::from_raw(pid.ok()?)).collect()
}

impl Builder for Docker {
    /// The output goes to the admin's terminal, and it is for them to say that it takes too long.
    fn build(&self, feed: Feed) -> Result<String> {
        let (free, needed) = (self.free()?, disk_needed(0));
        if free < needed {
            bail!("a build needs {} MiB of free disk, and {} are free ({PRUNE})", needed / MIB, free / MIB);
        }
        let scratch = Scratch::new(&std::env::temp_dir(), "mikan-build")?;
        let iid = scratch.0.join("iid");
        let mut child = (self.program)()
            .args(["build", "--iidfile"])
            .arg(&iid)
            .arg("-")
            // The image is for this server, whatever the shell says of others; and without the attestation,
            // which has the time in it, one context makes one image.
            .env_remove("BUILDX_BUILDER")
            .env_remove("DOCKER_DEFAULT_PLATFORM")
            .env("BUILDX_NO_DEFAULT_ATTESTATIONS", "1")
            .stdin(Stdio::piped())
            .spawn()
            .context("docker build")?;
        let mut stdin = child.stdin.take().context("docker build takes no input")?;
        if let Err(e) = feed(&mut stdin) {
            // Docker must not take the part it has for the whole.
            let ended = e.downcast_ref::<io::Error>().is_some_and(|e| e.kind() == ErrorKind::BrokenPipe);
            if !ended {
                stop(&mut child);
            }
            drop(stdin);
            child.wait()?;
            return Err(if ended { e.context("docker build ended before it had the whole directory") } else { e });
        }
        drop(stdin);
        // Nothing is built before Docker has all of the context, which is smaller than what has to be free.
        let status = self.watched(&mut child)?;
        if !status.success() {
            bail!("docker build failed ({status})");
        }
        self.made(fs::read_to_string(&iid).context("docker build named no image")?.trim())
    }

    fn tag(&self, id: &str, name: &str) -> Result<()> {
        self.ask(&["image", "tag", id, name]).map(drop)
    }

    fn untag(&self, name: &str) -> Result<()> {
        self.ask(&["image", "rm", name]).map(drop)
    }
}

#[cfg(test)]
mod tests {
    use std::path::{Path, PathBuf};
    use std::time::Instant;

    use super::*;
    use crate::addon::v3::engine::fake::FakeEngine;
    use crate::testdir::{file, tmpdir};

    const ID: &str = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";

    /// A docker that is a script: build is what it does of docker build, after it has read the context, and
    /// the file image what it says of the image.
    fn docker(name: &str, build: &str) -> (PathBuf, Docker) {
        let dir = tmpdir(name);
        let script = format!(
            "dir=$(dirname \"$0\")\ncase $1 in\nbuild) cat >\"$dir/context\" && {build} ;;\n\
             image) case $2 in rm) echo \"$3\" >\"$dir/removed\" ;; *) [ \"$5\" = {ID} ] && cat \"$dir/image\" ;; esac ;;\nesac\n"
        );
        file(&dir, "image", &format!("{ID} 1000000 0\n"));
        file(&dir, "docker", &script);
        let script = dir.join("docker");
        let program = move || {
            let mut cmd = Command::new("sh");
            cmd.arg(&script);
            cmd
        };
        (dir, Docker { program: Box::new(program), disks: Box::new(FakeEngine::default()), tick: Duration::from_millis(20) })
    }

    fn feed(out: &mut dyn Write) -> Result<()> {
        Ok(out.write_all(b"context")?)
    }

    fn context(dir: &Path) -> String {
        fs::read_to_string(dir.join("context")).unwrap()
    }

    #[test]
    fn the_image_is_the_one_docker_names_and_has() {
        let (dir, engine) = docker("made", &format!("printf {ID} >\"$3\""));
        assert_eq!(engine.build(&mut feed).unwrap(), ID);
        assert_eq!(context(&dir), "context");
        for (name, build, why) in [
            ("failed", "exit 1", "docker build failed"),
            ("unnamed", "true", "named no image"),
            ("elsewhere", "echo sha256:b >\"$3\"", "left no image on this server"),
        ] {
            let (dir, engine) = docker(name, build);
            let e = engine.build(&mut feed).unwrap_err().to_string();
            assert!(e.contains(why), "{name}: {e}");
            fs::remove_dir_all(&dir).unwrap();
        }
        fs::remove_dir_all(&dir).unwrap();
    }

    /// Whether the process whose pid is in the file still runs.
    fn runs(pid: &Path) -> bool {
        let stat = fs::read_to_string(format!("/proc/{}/stat", fs::read_to_string(pid).unwrap().trim())).unwrap_or_default();
        !stat.is_empty() && !stat.contains(") Z ")
    }

    // The disk is PostgreSQL's too: it is asked before the build and during it, and what builds ends with
    // the docker command.
    #[test]
    fn a_build_leaves_the_disk_some_room() {
        let (dir, engine) = docker("room", &format!("printf {ID} >\"$3\""));
        let with_free = |engine: Docker, free: &[u64]| Docker { disks: Box::new(FakeEngine::default().with_disk(free)), ..engine };
        let e = with_free(engine, &[1023 * MIB]).build(&mut feed).unwrap_err().to_string();
        assert!(e.starts_with("a build needs 1024 MiB of free disk, and 1023 are free"), "{e}");
        assert!(!dir.join("context").exists(), "docker is not asked");
        fs::remove_dir_all(&dir).unwrap();

        let (dir, engine) = docker("fills", "{ sleep 60 & echo $! >\"$dir/pid\"; wait; }");
        let free = [&[1024 * MIB; 50][..], &[511 * MIB]].concat();
        let started = Instant::now();
        let e = with_free(engine, &free).build(&mut feed).unwrap_err().to_string();
        assert!(e.starts_with("docker build was stopped at 511 MiB of free disk"), "{e}");
        while runs(&dir.join("pid")) {
            assert!(started.elapsed() < Duration::from_secs(30), "what builds is left at work");
            thread::sleep(Duration::from_millis(20));
        }
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn an_image_that_is_too_large_does_not_stay() {
        // 6144 MiB, and a byte more; and one that was here under a name before
        for (size, names, fits, removed) in
            [(6_442_450_944_u64, 0, true, false), (6_442_450_945, 0, false, true), (6_442_450_945, 1, false, false)]
        {
            let (dir, engine) = docker("large", &format!("printf {ID} >\"$3\""));
            file(&dir, "image", &format!("{ID} {size} {names}\n"));
            let built = engine.build(&mut feed);
            assert_eq!(built.is_ok(), fits, "{size}");
            assert!(fits || built.unwrap_err().to_string() == "the image is 6145 MiB, over the limit of 6144");
            assert_eq!(dir.join("removed").exists(), removed, "{size} {names}");
            fs::remove_dir_all(&dir).unwrap();
        }
    }

    // A directory that stops reading half way must not be built by its first half.
    #[test]
    fn half_a_context_is_no_context() {
        let (dir, engine) = docker("half", "touch \"$dir/built\"");
        let e = engine.build(&mut |out| {
            out.write_all(b"half")?;
            bail!("a file is gone")
        });
        assert_eq!(e.unwrap_err().to_string(), "a file is gone");
        assert!(!dir.join("built").exists());
        fs::remove_dir_all(&dir).unwrap();
    }
}
