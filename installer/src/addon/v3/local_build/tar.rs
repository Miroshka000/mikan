//! The tar of a directory, as docker build takes it: ustar, with a pax record for a name that does not
//! fit one. Every file is root's, as in what the docker client sends.

use std::fmt::Write as _;
use std::io::{Read, Write};

use anyhow::{Context, Result, bail};

const BLOCK: usize = 512;

/// The longest name a header of ustar holds, and the largest number of its longest field.
const NAME_MAX: usize = 100;
const NUMBER_MAX: u64 = 0o777_7777_7777;

/// What is at a name of the archive.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Kind<'k> {
    Dir,
    File { size: u64 },
    Link { target: &'k str },
}

pub struct Tar<W: Write> {
    out: W,
}

impl<W: Write> Tar<W> {
    pub fn new(out: W) -> Self {
        Self { out }
    }

    /// Writes one name; what is in a file comes from content, which has to have all of its size.
    pub fn put(&mut self, name: &str, kind: Kind, mode: u32, mtime: u64, content: &mut dyn Read) -> Result<()> {
        let (flag, size, target) = match kind {
            Kind::Dir => (b'5', 0, ""),
            Kind::File { size } => (b'0', size, ""),
            Kind::Link { target } => (b'2', 0, target),
        };
        let long: String =
            [("path", name), ("linkpath", target)].iter().filter(|(_, text)| !fits(text)).map(|(key, text)| pax(key, text)).collect();
        if !long.is_empty() {
            self.out.write_all(&header("pax", b'x', long.len() as u64, "", 0o644, 0)?)?;
            self.out.write_all(long.as_bytes())?;
            self.pad(long.len() as u64)?;
        }
        self.out.write_all(&header(name, flag, size, target, mode, mtime)?)?;
        if std::io::copy(&mut content.take(size), &mut self.out)? != size {
            bail!("{name} got shorter while it was read");
        }
        self.pad(size)
    }

    fn pad(&mut self, size: u64) -> Result<()> {
        let rest = (size % BLOCK as u64) as usize;
        Ok(self.out.write_all(&[0; BLOCK][..(BLOCK - rest) % BLOCK])?)
    }

    pub fn finish(mut self) -> Result<()> {
        self.out.write_all(&[0; 2 * BLOCK])?;
        Ok(self.out.flush()?)
    }
}

fn fits(text: &str) -> bool {
    text.len() <= NAME_MAX && text.is_ascii()
}

/// A pax record, which begins with its own length.
fn pax(key: &str, text: &str) -> String {
    let rest = format!(" {key}={text}\n");
    let mut len = rest.len();
    while len != rest.len() + len.to_string().len() {
        len = rest.len() + len.to_string().len();
    }
    format!("{len}{rest}")
}

fn header(name: &str, flag: u8, size: u64, target: &str, mode: u32, mtime: u64) -> Result<[u8; BLOCK]> {
    let mut block = [0; BLOCK];
    let mut set = |at: usize, bytes: &[u8]| block[at..at + bytes.len()].copy_from_slice(bytes);
    // A name with a pax record is cut here, and nobody reads it.
    let cut = |text: &str| text.as_bytes()[..text.len().min(NAME_MAX)].to_vec();
    if size > NUMBER_MAX {
        bail!("{name} is too large");
    }
    set(0, &cut(name));
    set(100, format!("{:07o}\0{:07o}\0{:07o}\0", mode & 0o7777, 0, 0).as_bytes());
    set(124, format!("{size:011o}\0{:011o}\0        ", mtime.min(NUMBER_MAX)).as_bytes());
    set(156, &[flag]);
    set(157, &cut(target));
    set(257, b"ustar\x0000");
    let sum: u32 = block.iter().map(|b| u32::from(*b)).sum();
    let mut digits = String::new();
    write!(digits, "{sum:06o}\0 ").context("the sum of a header")?;
    block[148..156].copy_from_slice(digits.as_bytes());
    Ok(block)
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::process::Command;

    use super::*;
    use crate::testdir::tmpdir;

    // GNU tar reads what is written here: the names and targets that need a record as well.
    #[test]
    fn tar_reads_it() {
        let dir = tmpdir("read");
        let deep = format!("d/{}", "n".repeat(150));
        let target = "../".repeat(40);
        let mut tar = Tar::new(fs::File::create(dir.join("x.tar")).unwrap());
        tar.put("d", Kind::Dir, 0o755, 1, &mut std::io::empty()).unwrap();
        for (name, text) in [("d/a", "a".repeat(512)), (deep.as_str(), "deep".into()), ("файл", String::new())] {
            tar.put(name, Kind::File { size: text.len() as u64 }, 0o640, 1_700_000_000, &mut text.as_bytes()).unwrap();
        }
        tar.put("l", Kind::Link { target: &target }, 0o777, 1, &mut std::io::empty()).unwrap();
        tar.finish().unwrap();
        fs::create_dir(dir.join("out")).unwrap();
        let out = Command::new("tar").arg("-xf").arg(dir.join("x.tar")).arg("-C").arg(dir.join("out")).output().unwrap();
        assert!(out.status.success() && out.stderr.is_empty(), "{out:?}");
        let read = |name: &str| fs::read_to_string(dir.join("out").join(name)).unwrap();
        assert_eq!((read("d/a"), read(&deep), read("файл")), ("a".repeat(512), "deep".into(), String::new()));
        assert_eq!(fs::read_link(dir.join("out/l")).unwrap().to_str(), Some(target.as_str()));
        let short = Tar::new(Vec::new()).put("a", Kind::File { size: 5 }, 0o644, 1, &mut &b"1234"[..]);
        assert_eq!(short.unwrap_err().to_string(), "a got shorter while it was read");
        fs::remove_dir_all(&dir).unwrap();
    }
}
