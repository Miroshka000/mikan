//! The directory an image is built of. Root reads it, and it is somebody's work: nothing outside of it is
//! read, whatever its links say, and it has a size. Docker gets one tar of it, and the hash is of those
//! very bytes, so nobody can change a file between the hash and the build.

use std::ffi::CStr;
use std::fs::File;
use std::io::{self, Write};
use std::os::fd::OwnedFd;
use std::os::unix::fs::MetadataExt;

use anyhow::{Context as _, Result, bail};
use rustix::fs::{AtFlags, FileType, Mode, OFlags};
use sha2::{Digest, Sha256};

use super::tar::{Kind, Tar};
use crate::addon::r#gen::{BUILD_CONTEXT_MAX_FILES, BUILD_CONTEXT_MAX_MIB};
use crate::panelfs::Dir;

pub const DOCKERFILE: &str = "Dockerfile";

/// How the tar has it, whatever the directory does: the image does not go by who may read the file.
const DOCKERFILE_MODE: u32 = 0o644;

/// The history of the source is not of the image, and may hold what was taken out of the files.
const GIT: &str = ".git";

const MAX_BYTES: u64 = (BUILD_CONTEXT_MAX_MIB as u64) << 20;
const MAX_FILES: usize = BUILD_CONTEXT_MAX_FILES as usize;
const MAX_DEPTH: usize = 64;

/// A directory as it was looked through.
pub struct Context {
    root: Dir,
    dockerfile: Vec<u8>,
    /// All but the Dockerfile: those of a directory together, and it before them.
    entries: Vec<Entry>,
}

struct Entry {
    /// The directory it is in, below the root: "" for the root itself.
    parent: String,
    name: String,
    mode: u32,
    mtime: u64,
    what: What,
}

enum What {
    Dir,
    File,
    Link(String),
}

impl Entry {
    fn path(&self) -> String {
        below(&self.parent, &self.name)
    }
}

fn below(parent: &str, name: &str) -> String {
    if parent.is_empty() { name.to_owned() } else { format!("{parent}/{name}") }
}

impl Context {
    /// Opens a directory whose Dockerfile was read already: that one is built, whatever has its name by
    /// now.
    pub fn open(root: Dir, dockerfile: Vec<u8>) -> Result<Self> {
        let mut bytes = dockerfile.len() as u64;
        let mut context = Self { root, dockerfile, entries: Vec::new() };
        // Not one inside another: a directory may be deep, and each keeps a descriptor open.
        let mut left = vec![String::new()];
        while let Some(path) = left.pop() {
            let from = context.entries.len();
            context.look(&path, &mut bytes)?;
            let dirs = context.entries[from..].iter().filter(|entry| matches!(entry.what, What::Dir));
            left.extend(dirs.map(Entry::path));
        }
        Ok(context)
    }

    pub fn has(&self, name: &str) -> bool {
        self.entries.iter().any(|entry| entry.parent.is_empty() && entry.name == name)
    }

    /// Notes what is in the directory at path.
    fn look(&mut self, path: &str, bytes: &mut u64) -> Result<()> {
        if path.split('/').count() > MAX_DEPTH {
            bail!("{path} is more than {MAX_DEPTH} directories deep");
        }
        let dir = open_dir(&self.root, path)?;
        // One too many, and the two that are left out.
        let mut names = dir.raw_names(MAX_FILES + 2)?;
        names.sort();
        for name in names {
            let text = name.to_str().ok().with_context(|| format!("the name {name:?} in {} is not UTF-8", dir.path().display()))?;
            if text == GIT || path.is_empty() && text == DOCKERFILE {
                continue;
            }
            // The Dockerfile is one of them.
            if self.entries.len() + 1 == MAX_FILES {
                bail!("the directory has over {MAX_FILES} files: leave out what the image does not need");
            }
            let entry = look_at(dir.fd(), &name, path, text, bytes)?;
            self.entries.push(entry);
        }
        if *bytes > MAX_BYTES {
            bail!("the files of the directory are over {BUILD_CONTEXT_MAX_MIB} MiB: leave out what the image does not need");
        }
        Ok(())
    }

    /// Writes the tar of the directory to out, and gives the sha256 of what was written. The Dockerfile
    /// comes first: docker build tells a tar from a Dockerfile by its first bytes, and those of a name that
    /// needs a pax record are no tar to it.
    pub fn send(&self, out: &mut dyn Write) -> Result<String> {
        let mut hashed = Hashed { out, sha256: Sha256::new() };
        let mut tar = Tar::new(&mut hashed);
        let size = self.dockerfile.len() as u64;
        tar.put(DOCKERFILE, Kind::File { size }, DOCKERFILE_MODE, 0, &mut self.dockerfile.as_slice())?;
        let mut left = MAX_BYTES.saturating_sub(size);
        let mut open: Option<(&str, Dir)> = None;
        for entry in &self.entries {
            let (path, mode, mtime) = (entry.path(), entry.mode, entry.mtime);
            match &entry.what {
                What::Dir => tar.put(&path, Kind::Dir, mode, mtime, &mut io::empty())?,
                What::Link(target) => tar.put(&path, Kind::Link { target }, mode, mtime, &mut io::empty())?,
                What::File => {
                    let dir = match open.take().filter(|(parent, _)| *parent == entry.parent) {
                        Some((_, dir)) => dir,
                        None => open_dir(&self.root, &entry.parent)?,
                    };
                    let mut file = open_file(&dir, &entry.name)?;
                    let size = file.metadata()?.len();
                    left = left.checked_sub(size).with_context(|| format!("the files are over {BUILD_CONTEXT_MAX_MIB} MiB by now"))?;
                    tar.put(&path, Kind::File { size }, mode, mtime, &mut file)?;
                    open = Some((entry.parent.as_str(), dir));
                }
            }
        }
        tar.finish()?;
        Ok(hashed.sha256.finalize().iter().map(|byte| format!("{byte:02x}")).collect())
    }
}

fn look_at(dir: &OwnedFd, name: &CStr, parent: &str, text: &str, bytes: &mut u64) -> Result<Entry> {
    let path = below(parent, text);
    let st = rustix::fs::statat(dir, name, AtFlags::SYMLINK_NOFOLLOW).with_context(|| format!("look at {path}"))?;
    let what = match FileType::from_raw_mode(st.st_mode) {
        FileType::Directory => What::Dir,
        FileType::RegularFile => {
            *bytes = bytes.saturating_add(u64::try_from(st.st_size).unwrap_or_default());
            What::File
        }
        FileType::Symlink => {
            let target = rustix::fs::readlinkat(dir, name, Vec::new()).with_context(|| format!("read the link {path}"))?;
            let target = target.into_string().ok().with_context(|| format!("the target of the link {path} is not UTF-8"))?;
            if leads_out(parent, &target) {
                bail!("{path} is a link to {target:?}, out of the directory");
            }
            What::Link(target)
        }
        _ => bail!("{path} is neither a file, a directory nor a link"),
    };
    Ok(Entry {
        parent: parent.to_owned(),
        name: text.to_owned(),
        mode: st.st_mode & 0o7777,
        mtime: u64::try_from(st.st_mtime).unwrap_or_default(),
        what,
    })
}

/// Whether the target of a link in the directory parent is not below the root. No link is followed here,
/// so this is for the author: such a link has nothing to lead to in the image.
fn leads_out(parent: &str, target: &str) -> bool {
    let mut depth = parent.split('/').filter(|part| !part.is_empty()).count();
    for part in target.split('/') {
        match part {
            "" | "." => {}
            ".." if depth == 0 => return true,
            ".." => depth -= 1,
            _ => depth += 1,
        }
    }
    target.starts_with('/')
}

/// The directory at path below root, with no link on the way to it.
fn open_dir(root: &Dir, path: &str) -> Result<Dir> {
    let mut dir: Option<Dir> = None;
    for part in path.split('/').filter(|part| !part.is_empty()) {
        dir = Some(dir.as_ref().unwrap_or(root).sub(part)?.with_context(|| format!("{path} is gone"))?);
    }
    match dir {
        Some(dir) => Ok(dir),
        None => root.again(),
    }
}

fn open_file(dir: &Dir, name: &str) -> Result<File> {
    let shown = || dir.path().join(name).display().to_string();
    let flags = OFlags::RDONLY | OFlags::NOFOLLOW | OFlags::NONBLOCK | OFlags::CLOEXEC;
    let file = File::from(rustix::fs::openat(dir.fd(), name, flags, Mode::empty()).with_context(|| format!("open {}", shown()))?);
    if !FileType::from_raw_mode(file.metadata()?.mode()).is_file() {
        bail!("{} is no file any more", shown());
    }
    Ok(file)
}

/// Hashes what goes through it.
struct Hashed<'o> {
    out: &'o mut dyn Write,
    sha256: Sha256,
}

impl Write for Hashed<'_> {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        let written = self.out.write(bytes)?;
        self.sha256.update(&bytes[..written]);
        Ok(written)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.out.flush()
    }
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;
    use std::path::{Path, PathBuf};
    use std::process::Command;

    use super::*;
    use crate::release::sha256_hex;
    use crate::testdir::{file, tmpdir};

    fn open(dir: &Path) -> Result<Context> {
        Context::open(Dir::open(dir, "", false)?.unwrap(), b"FROM read\n".to_vec())
    }

    fn sent(context: &Context) -> (Vec<u8>, String) {
        let mut tar = Vec::new();
        let sha256 = context.send(&mut tar).unwrap();
        (tar, sha256)
    }

    fn work(name: &str) -> PathBuf {
        let dir = tmpdir(name);
        file(&dir, DOCKERFILE, "FROM disk\n");
        file(&dir, "src/a/main.go", "package main\n");
        file(&dir, ".git/config", "secret");
        file(&dir, "src/.git", "gitdir: x");
        symlink("../src/a", dir.join("src/b")).unwrap();
        dir
    }

    #[test]
    fn the_tar_has_the_files_and_the_hash_is_of_it() {
        let dir = work("tar");
        let (tar, sha256) = sent(&open(&dir).unwrap());
        assert_eq!(sha256, sha256_hex(&tar));
        fs::write(dir.join("x.tar"), &tar).unwrap();
        let tar = |args: &[&str]| {
            let out = Command::new("tar").args(args).current_dir(&dir).output().unwrap();
            assert!(out.status.success(), "{out:?}");
            String::from_utf8(out.stdout).unwrap()
        };
        assert_eq!(tar(&["-tf", "x.tar"]).lines().collect::<Vec<_>>(), ["Dockerfile", "src", "src/a", "src/b", "src/a/main.go"]);
        assert_eq!(tar(&["-xOf", "x.tar", "src/a/main.go"]), "package main\n");
        assert_eq!(tar(&["-xOf", "x.tar", "Dockerfile"]), "FROM read\n", "the one whose lines the admin sees");
        fs::remove_dir_all(&dir).unwrap();
    }

    // Whoever changes a file while it is built changes what is hashed too, and one made a link since is
    // not followed.
    #[test]
    fn a_change_after_the_look_is_in_the_hash() {
        let dir = work("change");
        let context = open(&dir).unwrap();
        let (_, before) = sent(&context);
        file(&dir, "src/a/main.go", "package other\n// longer\n");
        let (tar, after) = sent(&context);
        assert_ne!(before, after);
        assert_eq!(after, sha256_hex(&tar));
        assert!(tar.windows(13).any(|part| part == b"package other"));
        fs::remove_file(dir.join("src/a/main.go")).unwrap();
        symlink("/etc/passwd", dir.join("src/a/main.go")).unwrap();
        assert!(context.send(&mut Vec::new()).is_err());
        fs::remove_dir_all(&dir).unwrap();
    }

    // Whoever has the directory may put a link to another in its place: what was opened is what is sent.
    #[test]
    fn a_directory_that_was_replaced_is_not_followed() {
        let dir = work("replaced");
        file(&dir, "crm/shadow", "");
        file(&dir, "etc/shadow", "of root");
        let context = open(&dir.join("crm")).unwrap();
        fs::rename(dir.join("crm"), dir.join("moved")).unwrap();
        symlink("etc", dir.join("crm")).unwrap();
        let (tar, _) = sent(&context);
        assert!(!tar.windows(7).any(|part| part == b"of root"));
        fs::remove_dir_all(&dir).unwrap();
    }

    // The lines the admin sees are of the file that was read, whatever has its name by now; and docker
    // takes a tar that begins with a pax record for a Dockerfile.
    #[test]
    fn the_dockerfile_that_was_read_comes_first() {
        let plain: &dyn Fn(&Path) = &|_| {};
        let gone: &dyn Fn(&Path) = &|dir| fs::remove_file(dir.join(DOCKERFILE)).unwrap();
        let linked: &dyn Fn(&Path) = &|dir| {
            gone(dir);
            symlink("src/a/main.go", dir.join(DOCKERFILE)).unwrap();
        };
        let nested: &dyn Fn(&Path) = &|dir| {
            gone(dir);
            file(dir, "Dockerfile/x", "");
        };
        for (name, change) in [("plain", plain), ("gone", gone), ("linked", linked), ("nested", nested)] {
            let dir = work(name);
            file(&dir, "1 отчёт.txt", "");
            change(&dir);
            let (tar, _) = sent(&open(&dir).unwrap());
            assert_eq!((&tar[..11], tar[156], &tar[512..522]), (&b"Dockerfile\0"[..], b'0', &b"FROM read\n"[..]), "{name}");
            assert_eq!(tar.windows(10).filter(|part| *part == b"Dockerfile").count(), 1, "{name}");
            fs::remove_dir_all(&dir).unwrap();
        }
    }

    #[test]
    fn what_root_does_not_read() {
        let refused = |name: &str, spoil: &dyn Fn(&Path)| {
            let dir = work(name);
            spoil(&dir);
            let e = open(&dir).err().unwrap_or_else(|| panic!("{name} is taken")).to_string();
            fs::remove_dir_all(&dir).unwrap();
            e
        };
        let link = |target: &'static str| move |dir: &Path| symlink(target, dir.join("src/out")).unwrap();
        for (name, target) in [("absolute", "/etc/passwd"), ("up", "../../x"), ("later", "a/../../../x")] {
            let e = refused(name, &link(target));
            assert_eq!(e, format!("src/out is a link to {target:?}, out of the directory"));
        }
        let fifo = |dir: &Path| assert!(Command::new("mkfifo").arg(dir.join("pipe")).status().unwrap().success());
        assert_eq!(refused("fifo", &fifo), "pipe is neither a file, a directory nor a link");
        let large = |dir: &Path| File::create(dir.join("large")).unwrap().set_len(MAX_BYTES).unwrap();
        assert!(refused("large", &large).contains("over 200 MiB"));
        let many = |dir: &Path| (0..=MAX_FILES).for_each(|n| fs::write(dir.join(n.to_string()), "").unwrap());
        assert!(refused("many", &many).contains("over 20000 files"));
    }
}
