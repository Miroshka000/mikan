//! The shell on a pseudo-terminal, in a session of its own so that its process group can be
//! killed whole.

use std::fs::File;
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};
use std::os::unix::process::CommandExt;
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use super::GRANT_ENV;

pub(super) const TERM: &str = "xterm-256color";

/// The shell on a pty, in its own session and so its own process group.
pub(super) struct Shell {
    pub(super) master: File,
    pub(super) child: Child,
    pub(super) pgid: libc::pid_t,
}

fn set_flag(fd: RawFd, flag: libc::c_int) -> std::io::Result<()> {
    // SAFETY: fcntl on a descriptor this process owns.
    unsafe {
        let cur = libc::fcntl(fd, libc::F_GETFL);
        if cur < 0 || libc::fcntl(fd, libc::F_SETFL, cur | flag) < 0 {
            return Err(std::io::Error::last_os_error());
        }
    }
    Ok(())
}

fn winsize(cols: u16, rows: u16) -> libc::winsize {
    libc::winsize { ws_row: rows, ws_col: cols, ws_xpixel: 0, ws_ypixel: 0 }
}

impl Shell {
    pub(super) fn spawn(argv: &[String], grant: u64) -> Result<Self> {
        let Some((prog, args)) = argv.split_first() else { bail!("no shell") };
        let (mut m, mut s): (libc::c_int, libc::c_int) = (-1, -1);
        let ws = winsize(80, 24);
        // SAFETY: openpty fills two descriptors; the window size is a valid struct.
        if unsafe { libc::openpty(&mut m, &mut s, std::ptr::null_mut(), std::ptr::null_mut(), &ws) } != 0 {
            return Err(std::io::Error::last_os_error()).context("open a pty");
        }
        // SAFETY: both are fresh descriptors nobody else owns.
        let (master, slave) = unsafe { (OwnedFd::from_raw_fd(m), OwnedFd::from_raw_fd(s)) };
        for fd in [master.as_raw_fd(), slave.as_raw_fd()] {
            // SAFETY: fcntl on descriptors owned here.
            unsafe { libc::fcntl(fd, libc::F_SETFD, libc::FD_CLOEXEC) };
        }
        let mut cmd = Command::new(prog);
        cmd.args(args)
            .env_clear()
            .env("TERM", TERM)
            .env("HOME", "/root")
            .env("USER", "root")
            .env("LOGNAME", "root")
            .env("SHELL", prog)
            .env("LANG", "C.UTF-8")
            .env("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
            .env(GRANT_ENV, grant.to_string())
            .current_dir(if Path::new("/root").read_dir().is_ok() { "/root" } else { "/" })
            .stdin(Stdio::from(slave.try_clone()?))
            .stdout(Stdio::from(slave.try_clone()?))
            .stderr(Stdio::from(slave));
        // SAFETY: only async-signal-safe calls (setsid, ioctl) between fork and exec. The
        // shell becomes the leader of a session of its own, with the pty as its terminal.
        unsafe {
            cmd.pre_exec(|| {
                if libc::setsid() < 0 {
                    return Err(std::io::Error::last_os_error());
                }
                if libc::ioctl(0, libc::TIOCSCTTY as _, 0) < 0 {
                    return Err(std::io::Error::last_os_error());
                }
                Ok(())
            });
        }
        let child = cmd.spawn().with_context(|| format!("start {prog}"))?;
        // Our copies of the slave end go: the master reads end-of-file when the shell's do.
        drop(cmd);
        let pgid = child.id() as libc::pid_t;
        set_flag(master.as_raw_fd(), libc::O_NONBLOCK)?;
        Ok(Self { master: File::from(master), child, pgid })
    }

    pub(super) fn resize(&self, cols: u16, rows: u16) {
        let ws = winsize(cols, rows);
        // SAFETY: the master is a pty and ws is a valid winsize.
        unsafe { libc::ioctl(self.master.as_raw_fd(), libc::TIOCSWINSZ as _, &ws) };
    }

    /// Whether the shell has ended, without reaping it: its pid, and so its process group's
    /// number, stays ours until the last kill has been sent.
    pub(super) fn ended(&self) -> bool {
        // SAFETY: waitid with WNOWAIT only looks; info is plain data.
        unsafe {
            let mut info: libc::siginfo_t = std::mem::zeroed();
            let r = libc::waitid(libc::P_PID, self.pgid as libc::id_t, &mut info, libc::WEXITED | libc::WNOHANG | libc::WNOWAIT);
            r == 0 && info.si_pid() != 0
        }
    }

    fn killpg(&self, sig: libc::c_int) {
        // SAFETY: kill of the process group the shell leads.
        unsafe { libc::kill(-self.pgid, sig) };
    }

    /// Ends the whole group: a hangup and a moment to leave, then a kill for whatever is
    /// left. Returns the shell's exit code (None: killed by a signal).
    pub(super) fn kill(&mut self) -> Option<i32> {
        self.killpg(libc::SIGHUP);
        self.killpg(libc::SIGCONT);
        let until = Instant::now() + Duration::from_secs(1);
        while Instant::now() < until && !self.ended() {
            std::thread::sleep(Duration::from_millis(20));
        }
        self.killpg(libc::SIGKILL);
        self.child.wait().ok().and_then(|s| s.code())
    }
}
