//! Sections that must not be cut short: from the moment an update changes .env until the
//! new version is up or the old one is back, and a restore from `compose down` to the
//! start. Ctrl+C, a dropped ssh session (SIGHUP) and `kill` do nothing to this process in
//! them; the operation ends first and the signal's work waits for the next one.
//!
//! The commands a section runs are not shielded alike. An ignored signal stays ignored
//! across exec, so a docker or tar started in a section could not be stopped by Ctrl+C or
//! `systemctl stop`, nor anything it starts in turn, all its life. SIGINT and SIGTERM go to
//! a handler that does nothing instead: a handled signal is back to its default in a
//! program this one runs, so they end a command that hangs (its step fails, and the
//! operation goes back the way a failed step does). SIGHUP stays ignored by them too: a
//! dropped ssh session ends no step.

use std::io;
use std::os::fd::{FromRawFd, OwnedFd};
use std::sync::{Mutex, PoisonError};

use anyhow::{Context, Result};

const SIGNALS: [libc::c_int; 3] = [libc::SIGINT, libc::SIGHUP, libc::SIGTERM];

struct State {
    depth: usize,
    /// What each of SIGNALS did before the outermost section; None when it could not be read.
    before: [Option<libc::sigaction>; 3],
}

static STATE: Mutex<State> = Mutex::new(State { depth: 0, before: [None; 3] });

/// Signals do nothing to this process while it lives; they come back when the last one is
/// dropped.
pub struct Critical(());

pub fn critical() -> Critical {
    let mut s = STATE.lock().unwrap_or_else(PoisonError::into_inner);
    if s.depth == 0 {
        for (i, sig) in SIGNALS.iter().enumerate() {
            s.before[i] = shield(*sig);
        }
    }
    s.depth += 1;
    Critical(())
}

impl Drop for Critical {
    fn drop(&mut self) {
        let mut s = STATE.lock().unwrap_or_else(PoisonError::into_inner);
        s.depth = s.depth.saturating_sub(1);
        if s.depth == 0 {
            for (i, sig) in SIGNALS.iter().enumerate() {
                if let Some(before) = s.before[i].take() {
                    // SAFETY: puts back the action sigaction() returned for this signal.
                    unsafe { libc::sigaction(*sig, &before, std::ptr::null_mut()) };
                }
            }
        }
    }
}

/// The handler of a section's SIGINT and SIGTERM.
extern "C" fn nothing(_: libc::c_int) {}

/// Makes sig do nothing to this process (see the module's comment) and returns what it did
/// before; None, with nothing changed, when that cannot be read. A signal ignored before
/// stays ignored, by the commands run too, as it would have been.
fn shield(sig: libc::c_int) -> Option<libc::sigaction> {
    // SAFETY: sigaction() reads and sets the action through valid pointers; the handler
    // touches no memory and calls nothing, so running it in signal context is sound.
    unsafe {
        let mut before: libc::sigaction = std::mem::zeroed();
        if libc::sigaction(sig, std::ptr::null(), &mut before) != 0 {
            return None;
        }
        let mut now: libc::sigaction = std::mem::zeroed();
        now.sa_sigaction = if sig == libc::SIGHUP || before.sa_sigaction == libc::SIG_IGN {
            libc::SIG_IGN
        } else {
            nothing as extern "C" fn(libc::c_int) as libc::sighandler_t
        };
        // A blocking call that the signal interrupts goes on.
        now.sa_flags = libc::SA_RESTART;
        libc::sigemptyset(&mut now.sa_mask);
        if libc::sigaction(sig, &now, std::ptr::null_mut()) != 0 {
            return None;
        }
        Some(before)
    }
}

pub fn cancellation_set() -> libc::sigset_t {
    // SAFETY: libc initializes the set before the known signals are added to it.
    unsafe {
        let mut mask: libc::sigset_t = std::mem::zeroed();
        libc::sigemptyset(&mut mask);
        for signal in SIGNALS {
            libc::sigaddset(&mut mask, signal);
        }
        mask
    }
}

/// Let the single-threaded CLI wait for input and cancellation together. The
/// callback can restore its terminal settings before the signal mask is restored.
pub fn with_cancellation<T>(work: impl FnOnce(&OwnedFd) -> Result<T>) -> Result<T> {
    let mask = cancellation_set();
    // SAFETY: the signal sets are valid, and a successful signalfd returns a new
    // descriptor owned by this function.
    let (fd, _restore) = unsafe {
        let fd = libc::signalfd(-1, &mask, libc::SFD_CLOEXEC);
        if fd == -1 {
            return Err(io::Error::last_os_error()).context("watch for cancellation");
        }
        let fd = OwnedFd::from_raw_fd(fd);
        let mut previous = std::mem::zeroed();
        let result = libc::pthread_sigmask(libc::SIG_BLOCK, &mask, &mut previous);
        if result != 0 {
            return Err(io::Error::from_raw_os_error(result)).context("block cancellation signals while reading the terminal");
        }
        (fd, RestoreMask(previous))
    };
    work(&fd)
}

struct RestoreMask(libc::sigset_t);

impl Drop for RestoreMask {
    fn drop(&mut self) {
        // SAFETY: the saved mask came from pthread_sigmask on this thread.
        unsafe { libc::pthread_sigmask(libc::SIG_SETMASK, &self.0, std::ptr::null_mut()) };
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // Without the guard a SIGHUP ends the test process, so passing is the proof. A command
    // run inside gets SIGINT and SIGTERM back (they end it) and still ignores SIGHUP.
    #[test]
    fn signals_do_nothing_inside() {
        // SAFETY: reads SIGHUP's disposition by setting it to ignore, then sets it back.
        let orig = unsafe {
            let o = libc::signal(libc::SIGHUP, libc::SIG_IGN);
            libc::signal(libc::SIGHUP, o);
            o
        };
        let outer = critical();
        let inner = critical();
        for sig in SIGNALS {
            // SAFETY: raises a signal at this process, which ignores it.
            assert_eq!(unsafe { libc::raise(sig) }, 0);
        }
        for (sig, ends_it) in [("INT", true), ("TERM", true), ("HUP", false)] {
            let out = std::process::Command::new("sh").args(["-c", &format!("kill -{sig} $$; echo alive")]).output().unwrap();
            assert_eq!(out.status.success(), !ends_it, "SIG{sig} in a command run inside: {out:?}");
        }
        drop(inner);
        // still ignored while the outer one lives
        // SAFETY: as above.
        assert_eq!(unsafe { libc::raise(libc::SIGHUP) }, 0);
        drop(outer);
        // The default is back: asking for it again returns what is set now.
        // SAFETY: signal() with SIG_IGN reads the previous disposition and sets the same one.
        let now = unsafe { libc::signal(libc::SIGHUP, libc::SIG_IGN) };
        // SAFETY: puts back what it returned.
        unsafe { libc::signal(libc::SIGHUP, now) };
        assert_eq!(now, orig, "the disposition before the guard is back");
    }
}
