//! The recordings: each session whole as asciicast v2, written as it goes, kept 30 days.

use std::fs::File;
use std::io::Write;
use std::os::fd::OwnedFd;
use std::path::Path;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};
use rustix::fs::{AtFlags, FileType, Gid, Mode, OFlags, Uid};
use rustix::io::Errno;

use super::shell::TERM;
use super::{RECORDINGS_DIR, SUPPORT_DIR, errno, now_unix};
use crate::panelfs::{Dir, PANEL_UID};

/// Recordings are kept this long.
const KEEP: Duration = Duration::from_secs(30 * 24 * 3600);
/// A recording stops the session here: the panel hands the file to the admin in one answer,
/// which is capped (nodeapi.MaxResponse, 8 MiB).
pub(super) const MAX_RECORDING: u64 = 7 << 20;

/// An asciicast v2 file: a header line, then `[seconds, "o"|"i"|"r", data]` lines.
pub(super) struct Recording {
    file: File,
    started: Instant,
    size: u64,
    max: u64,
    carry_in: Vec<u8>,
    carry_out: Vec<u8>,
}

impl Recording {
    /// Makes the file in recordings/ (never over another, never through a link) and writes
    /// the header. Returns it with its name.
    pub(super) fn create(rec_fd: &OwnedFd, grant: u64, target: &str, shell: &str, size: (u16, u16), max: u64) -> Result<(Self, String)> {
        let now = now_unix();
        let mut last = None;
        for step in 0..8 {
            let name = format!("{grant}-{}.cast", now + step);
            match rustix::fs::openat(
                rec_fd,
                name.as_str(),
                OFlags::WRONLY | OFlags::CREATE | OFlags::EXCL | OFlags::NOFOLLOW | OFlags::CLOEXEC,
                Mode::from_raw_mode(0o640),
            ) {
                Ok(fd) => {
                    let file = File::from(fd);
                    if rustix::process::geteuid().is_root() {
                        rustix::fs::fchown(&file, Some(Uid::from_raw(0)), Some(Gid::from_raw(PANEL_UID))).context("chown the recording")?;
                    }
                    rustix::fs::fchmod(&file, Mode::from_raw_mode(0o640)).context("chmod the recording")?;
                    let mut rec = Self { file, started: Instant::now(), size: 0, max, carry_in: Vec::new(), carry_out: Vec::new() };
                    let header = serde_json::json!({
                        "version": 2, "width": size.0, "height": size.1, "timestamp": now,
                        "title": format!("mikan support, grant {grant}, {target}"),
                        "env": {"TERM": TERM, "SHELL": shell},
                    });
                    rec.line(&format!("{header}\n"))?;
                    return Ok((rec, name));
                }
                Err(Errno::EXIST) => last = Some(Errno::EXIST),
                Err(e) => return Err(errno(e, || format!("create the recording {name}"))),
            }
        }
        bail!("the recording's name is taken: {:?}", last)
    }

    fn line(&mut self, text: &str) -> Result<()> {
        if self.size + text.len() as u64 > self.max {
            bail!("the recording is full");
        }
        self.file.write_all(text.as_bytes()).context("write the recording")?;
        self.size += text.len() as u64;
        Ok(())
    }

    pub(super) fn event(&mut self, kind: &str, text: &str) -> Result<()> {
        let t = (self.started.elapsed().as_secs_f64() * 1e6).round() / 1e6;
        let line = serde_json::to_string(&(t, kind, text))?;
        self.line(&format!("{line}\n"))
    }

    /// Bytes the operator typed ("i") or the shell printed ("o"): text as far as it is text.
    pub(super) fn data(&mut self, input: bool, bytes: &[u8]) -> Result<()> {
        let carry = if input { &mut self.carry_in } else { &mut self.carry_out };
        let text = utf8_chunk(carry, bytes);
        if text.is_empty() {
            return Ok(());
        }
        self.event(if input { "i" } else { "o" }, &text)
    }

    pub(super) fn finish(self) {
        let _ = self.file.sync_all();
    }
}

/// The text in a chunk of bytes: what is not UTF-8 becomes U+FFFD, and the start of a
/// character that continues in the next chunk waits in carry.
pub(super) fn utf8_chunk(carry: &mut Vec<u8>, data: &[u8]) -> String {
    carry.extend_from_slice(data);
    let mut out = String::new();
    let mut at = 0;
    loop {
        match std::str::from_utf8(&carry[at..]) {
            Ok(s) => {
                out.push_str(s);
                carry.clear();
                return out;
            }
            Err(e) => {
                let good = e.valid_up_to();
                out.push_str(std::str::from_utf8(&carry[at..at + good]).unwrap_or_default());
                at += good;
                match e.error_len() {
                    Some(n) => {
                        out.push('\u{FFFD}');
                        at += n;
                    }
                    None => {
                        // Cut in the middle of a character: it is finished by the next chunk.
                        carry.drain(..at);
                        return out;
                    }
                }
            }
        }
    }
}

/// Removes recordings older than KEEP: files of the recordings' own name only, never
/// through a link.
pub(super) fn prune(rec_fd: &OwnedFd, now: u64) {
    let Ok(dir) = rustix::fs::Dir::read_from(rec_fd) else { return };
    let cut = now as i64 - KEEP.as_secs() as i64;
    for entry in dir.flatten() {
        let name = entry.file_name().to_owned();
        let Ok(text) = name.to_str() else { continue };
        if !is_recording_name(text) {
            continue;
        }
        let Ok(st) = rustix::fs::statat(rec_fd, name.as_c_str(), AtFlags::SYMLINK_NOFOLLOW) else { continue };
        if FileType::from_raw_mode(st.st_mode) == FileType::RegularFile && st.st_mtime < cut {
            let _ = rustix::fs::unlinkat(rec_fd, name.as_c_str(), AtFlags::empty());
        }
    }
}

/// The daily sweep of old recordings, for a server that has had no terminal session since:
/// `mikan update` (its timer runs every day, whether or not an update is due) calls it for
/// the panel's and the node's data. Nothing is made here: no support/recordings, no sweep.
pub fn sweep(root: &Path) {
    for kind in ["panel", "node"] {
        if let Err(e) = sweep_kind(root, kind) {
            crate::out(&format!("support recordings of data/{kind} are not swept: {e:#}"));
        }
    }
}

fn sweep_kind(root: &Path, kind: &str) -> Result<()> {
    let Some(data) = Dir::open(root, &format!("data/{kind}"), false)? else { return Ok(()) };
    let Some(support) = data.sub(SUPPORT_DIR)? else { return Ok(()) };
    let Some(rec) = support.sub(RECORDINGS_DIR)? else { return Ok(()) };
    prune(rec.fd(), now_unix());
    Ok(())
}

/// `<grant>-<unix time>.cast`: what the agent names a recording, and the only names the panel
/// lists.
pub(super) fn is_recording_name(n: &str) -> bool {
    let Some(base) = n.strip_suffix(".cast") else { return false };
    let Some((a, b)) = base.split_once('-') else { return false };
    let digits = |s: &str| !s.is_empty() && s.len() <= 20 && s.bytes().all(|c| c.is_ascii_digit());
    digits(a) && digits(b)
}

// ---- the shell --------------------------------------------------------------------
