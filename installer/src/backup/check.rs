//! An archive a restore is given may be somebody else's file: its listing is judged before it
//! is unpacked, it is unpacked into a directory of its own, and what came out is checked again
//! on the disk.

use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::process::{Command, Stdio};

use anyhow::{Context, Result, bail};

use super::{ADDONS_MOMENT, TOP};
use crate::config;
use crate::scratch::Scratch;

/// Whether f, a name in secrets/, is what a secret's write cut short left there.
pub(super) fn secret_leftover(f: &str) -> bool {
    config::SECRET_KEYS.iter().any(|s| config::leftover_of(f, s.file))
}

/// Whether an archive path is one a restore takes: relative, without "..", and one of the
/// settings files, a secret's file in secrets/ (or the leftover of its write, which the
/// archives made before it was left out hold), or inside the panel's or the node's data.
fn allowed_name(name: &str) -> bool {
    let n = name.strip_prefix("./").unwrap_or(name).trim_end_matches('/');
    if n.is_empty() || n.split('/').any(|c| c.is_empty() || c == ".." || c == ".") {
        return false;
    }
    TOP.contains(&n)
        || ["data", "data/panel", "data/node", "addons", "addons/state.json"].contains(&n)
        || n.starts_with("data/panel/")
        || n.starts_with("data/node/")
        || n.strip_prefix(config::SECRETS)
            .and_then(|f| f.strip_prefix('/'))
            .is_some_and(|f| config::SECRET_KEYS.iter().any(|s| s.file == f) || secret_leftover(f))
}

/// Judges the two listings of an archive (`tar -tzf`, names; `tar -tvzf`, with types).
/// Only plain files and directories pass: a link could lead the unpacking out of the
/// directory it is meant for, a device or a FIFO has no place in a backup.
fn check_listing(names: &str, verbose: &str) -> Result<()> {
    let names: Vec<&str> = names.lines().collect();
    if names.is_empty() {
        bail!("the archive is empty");
    }
    // A name with a line break would make the two listings disagree.
    if names.len() != verbose.lines().count() {
        bail!("the archive has file names with line breaks");
    }
    if let Some(l) = verbose.lines().find(|l| !matches!(l.chars().next(), Some('-' | 'd'))) {
        bail!("the archive has an entry that is not a plain file or directory: {}", l.trim());
    }
    if let Some(n) = names.iter().find(|n| !allowed_name(n)) {
        bail!("the archive has a path a mikan backup does not: {n}");
    }
    Ok(())
}

pub(super) fn check_archive(file: &Path) -> Result<()> {
    let list = |flags: &str| -> Result<String> {
        let out = Command::new("tar").arg(flags).arg(file).stdin(Stdio::null()).output().context("run tar")?;
        if !out.status.success() {
            bail!("{} is not a readable tar.gz archive: {}", file.display(), String::from_utf8_lossy(&out.stderr).trim());
        }
        Ok(String::from_utf8_lossy(&out.stdout).into_owned())
    };
    check_listing(&list("-tzf")?, &list("-tvzf")?)
}

/// Where an archive is unpacked: a directory of its own below /opt/mikan, removed when done.
pub(super) fn new_stage(root: &Path) -> Result<Scratch> {
    Scratch::new(root, ".restore")
}

pub(super) fn extract(file: &Path, into: &Path) -> Result<()> {
    let out = Command::new("tar")
        .args(["-xzf"])
        .arg(file)
        .arg("-C")
        .arg(into)
        .args(["--no-same-owner", "--no-same-permissions"])
        .stdin(Stdio::null())
        .output()
        .context("run tar")?;
    if !out.status.success() {
        bail!("tar could not unpack {}: {}", file.display(), String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(())
}

/// What was unpacked is plain files and directories, none with a setuid bit: checked
/// again on the disk, whatever the listing said.
pub(super) fn verify_tree(dir: &Path, depth: usize) -> Result<()> {
    if depth > 32 {
        bail!("the archive is nested too deep");
    }
    for entry in fs::read_dir(dir)? {
        let entry = entry?;
        let meta = fs::symlink_metadata(entry.path())?;
        if meta.permissions().mode() & 0o7000 != 0 {
            bail!("{} has a setuid, setgid or sticky bit", entry.path().display());
        }
        if meta.is_dir() {
            verify_tree(&entry.path(), depth + 1)?;
        } else if !meta.is_file() {
            bail!("{} is not a plain file", entry.path().display());
        }
    }
    Ok(())
}

/// What an archive has and mikan leaves out of its own does not go back: the leftovers of secrets'
/// writes, and what was of the moment (ADDONS_MOMENT). An emergency stop, or a handshake that never
/// was, may come from somebody else's archive.
pub(super) fn drop_leftovers(stage: &Path) -> Result<()> {
    for rel in ADDONS_MOMENT {
        let path = stage.join(rel);
        let gone = if path.is_dir() { fs::remove_dir_all(&path) } else { fs::remove_file(&path) };
        if let Err(e) = gone
            && !matches!(e.kind(), ErrorKind::NotFound | ErrorKind::NotADirectory)
        {
            return Err(e).with_context(|| format!("remove {}", path.display()));
        }
    }
    let Ok(dir) = fs::read_dir(stage.join(config::SECRETS)) else { return Ok(()) };
    for entry in dir.flatten() {
        if entry.file_name().to_str().is_some_and(secret_leftover) {
            fs::remove_file(entry.path()).with_context(|| format!("remove {}", entry.path().display()))?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::{file, tmpdir};
    use std::os::unix::fs::symlink;

    #[test]
    fn only_mikan_backups_pass_the_listing() {
        let names = ".env\ncompose.yaml\ndata/\ndata/panel/\ndata/panel/backup.db\ndata/panel/tls/\ndata/panel/tls/panel.key\ndata/node/\ndata/node/state.json\n";
        let verbose: String = names
            .lines()
            .map(|n| format!("{} root/root 1 2026-10-01 00:00 {n}\n", if n.ends_with('/') { "drwx------" } else { "-rw-------" }))
            .collect();
        check_listing(names, &verbose).unwrap();
        let with = |n: &str, kind: &str| {
            let names = format!("{names}{n}\n");
            let verbose = format!("{verbose}{kind}rwxrwxrwx root/root 0 2026-10-01 00:00 {n}\n");
            check_listing(&names, &verbose)
        };
        assert!(with("data/panel/ok", "-").is_ok());
        for n in [
            "secrets/",
            "secrets/postgres_password",
            "secrets/database_url",
            "secrets/node_join",
            "secrets/addon_master_key",
            "secrets/.node_join.4242.1761523200123456789.tmp",
        ] {
            assert!(with(n, if n.ends_with('/') { "d" } else { "-" }).is_ok(), "{n}");
        }
        for (n, why) in [
            ("/etc/passwd", "absolute"),
            ("../etc/passwd", "outside"),
            ("data/../../etc/cron.d/x", "a way out inside"),
            ("etc/passwd", "somewhere else"),
            ("data/unknown/state.json", "unknown data"),
            ("addons/v3/epochs.json", "what this server has given its addons, which is root's alone"),
            ("data/panel/../../x", "nested dots"),
            ("evil", "a stranger"),
            ("secrets/evil", "a file no secret is kept in"),
            ("secrets/.evil.1.2.tmp", "the leftover of no secret"),
            ("secrets/postgres_password/x", "below a secret"),
            ("secrets/../etc/passwd", "a way out of secrets"),
            ("secretsx/postgres_password", "a lookalike of secrets"),
        ] {
            assert!(with(n, "-").is_err(), "{why}: {n}");
        }
        for kind in ["l", "h", "c", "b", "p"] {
            assert!(with("data/panel/link", kind).is_err(), "type {kind} passed");
        }
        assert!(check_listing("", "").is_err(), "an empty archive");
        // a name with a line break makes the listings disagree: refused
        assert!(check_listing(".env\ndata/panel/a\n../../etc/x\n", "-rw 1 .env\n-rw 1 data/panel/a\n../../etc/x\n").is_err());
    }

    #[test]
    fn a_hostile_archive_is_refused_before_it_is_unpacked() {
        let d = tmpdir("hostile");
        let src = d.join("src");
        file(&src, ".env", "MIKAN_MODE=panel\n");
        fs::create_dir_all(src.join("data/panel")).unwrap();
        symlink("/etc", src.join("data/panel/tls")).unwrap();
        let tgz = d.join("evil.tar.gz");
        let ok = Command::new("tar").args(["-czf"]).arg(&tgz).arg("-C").arg(&src).args([".env", "data"]).status().unwrap().success();
        assert!(ok);
        let err = check_archive(&tgz).unwrap_err();
        assert!(format!("{err:#}").contains("not a plain file"), "{err:#}");
        // not an archive at all
        file(&d, "plain.tar.gz", "this is not gzip");
        assert!(check_archive(&d.join("plain.tar.gz")).is_err());
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn an_unpacked_tree_is_plain_files_only() {
        let d = tmpdir("tree");
        file(&d, "a/b/c", "x");
        verify_tree(&d, 0).unwrap();
        symlink("/etc/passwd", d.join("a/link")).unwrap();
        assert!(verify_tree(&d, 0).is_err());
        fs::remove_file(d.join("a/link")).unwrap();
        fs::set_permissions(d.join("a/b/c"), fs::Permissions::from_mode(0o4755)).unwrap();
        assert!(verify_tree(&d, 0).is_err(), "setuid");
        fs::remove_dir_all(&d).unwrap();
    }
}
