//! docker build, for an image made on this server.

use std::io::{self, ErrorKind, Write};
use std::process::{Command, Stdio};

use anyhow::{Context, Result, bail};

use crate::addon::validate::valid_digest;
use crate::docker::{self, ASK_LIMIT};
use crate::scratch::Scratch;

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
}

impl Default for Docker {
    fn default() -> Self {
        Self { program: Box::new(|| Command::new("docker")) }
    }
}

impl Docker {
    fn ask(&self, args: &[&str]) -> Result<String> {
        let mut cmd = (self.program)();
        cmd.args(args);
        let out = docker::check(docker::output_within(cmd, ASK_LIMIT)?).with_context(|| format!("docker {}", args.join(" ")))?;
        Ok(String::from_utf8_lossy(&out.stdout).trim().to_owned())
    }
}

impl Builder for Docker {
    /// The output goes to the admin's terminal, and it is for them to say that it takes too long.
    fn build(&self, feed: Feed) -> Result<String> {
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
                let _ = child.kill();
            }
            drop(stdin);
            child.wait()?;
            return Err(if ended { e.context("docker build ended before it had the whole directory") } else { e });
        }
        drop(stdin);
        let status = child.wait()?;
        if !status.success() {
            bail!("docker build failed ({status})");
        }
        let id = std::fs::read_to_string(&iid).context("docker build named no image")?;
        let here = self.ask(&["image", "inspect", "--format", "{{.Id}}", id.trim()]);
        let id = here.context("docker build left no image on this server: docker buildx ls shows where it builds")?;
        if !valid_digest(&id) {
            bail!("docker build made an image without an ID: {id:?}");
        }
        Ok(id)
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
    use std::fs;
    use std::path::{Path, PathBuf};

    use super::*;
    use crate::testdir::{file, tmpdir};

    const ID: &str = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";

    /// A docker that is a script: build is what it does of docker build, after it has read the context.
    fn docker(name: &str, build: &str) -> (PathBuf, Docker) {
        let dir = tmpdir(name);
        let script = format!(
            "dir=$(dirname \"$0\")\ncase $1 in\nbuild) cat >\"$dir/context\" && {build} ;;\nimage) [ \"$5\" = {ID} ] && echo {ID} ;;\nesac\n"
        );
        file(&dir, "docker", &script);
        let script = dir.join("docker");
        let program = move || {
            let mut cmd = Command::new("sh");
            cmd.arg(&script);
            cmd
        };
        (dir, Docker { program: Box::new(program) })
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
