//! One lock for everything that changes the server: an update (the daily timer's, the
//! panel's button, the admin's), the payment adapters, a backup, a restore, an install.
//! Two of them at once would rewrite the settings and the containers under each other.
//!
//! The lock is an flock on a file in /run, so a crash or a kill frees it; a command that
//! needs the lock inside another that holds it (an update that backs up first) takes it
//! again for free. So does a command this one has started and waits for (HELD_ENV), which holds
//! the lock itself from the moment the one that started it is gone.
//!
//! What must not wait for all that has a lock of its own, a narrow one: acquire_narrow holds
//! one for the moment of a change, inside the shared lock or without it.

use std::cell::Cell;
use std::fs::{File, OpenOptions, TryLockError};
use std::io::ErrorKind;
use std::marker::PhantomData;
use std::os::unix::fs::OpenOptionsExt;
use std::path::Path;
use std::sync::Once;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result};

pub const FILE: &str = "/run/mikan.lock";

/// Set for the child of a process that holds the lock, which is only ever mikan itself
/// (the new installer after an update): it works under its parent's lock.
pub const HELD_ENV: &str = "MIKAN_LOCK_HELD";

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Wait {
    /// Give up at once: the daily check, which comes again tomorrow.
    Skip,
    /// Wait for the other operation to finish.
    Block,
}

static TAKES_OVER: Once = Once::new();

thread_local! {
    static DEPTH: Cell<usize> = const { Cell::new(0) };
}

/// Holds the lock until it is dropped. It belongs to the thread that took it.
pub struct Guard {
    _file: Option<File>,
    _thread: PhantomData<*const ()>,
}

impl Drop for Guard {
    fn drop(&mut self) {
        DEPTH.with(|d| d.set(d.get().saturating_sub(1)));
    }
}

/// Takes the lock. None only with Wait::Skip when another operation holds it.
pub fn acquire(wait: Wait, say: &mut dyn FnMut(&str)) -> Result<Option<Guard>> {
    acquire_at(Path::new(FILE), wait, say)
}

pub fn acquire_at(path: &Path, wait: Wait, say: &mut dyn FnMut(&str)) -> Result<Option<Guard>> {
    let lent = std::env::var_os(HELD_ENV).is_some();
    if lent {
        TAKES_OVER.call_once(|| take_over(path));
    }
    let file = if lent || DEPTH.with(|d| d.get()) > 0 {
        None
    } else {
        let file = open(path)?;
        let mut told = false;
        loop {
            match file.try_lock() {
                Ok(()) => break,
                Err(TryLockError::WouldBlock) if wait == Wait::Skip => return Ok(None),
                Err(TryLockError::WouldBlock) => {
                    if !told {
                        say("Another mikan operation is running: waiting for it to finish.");
                        told = true;
                    }
                    thread::sleep(Duration::from_secs(1));
                }
                Err(TryLockError::Error(e)) => return Err(e).with_context(|| format!("lock {}", path.display())),
            }
        }
        Some(file)
    };
    DEPTH.with(|d| d.set(d.get() + 1));
    Ok(Some(Guard { _file: file, _thread: PhantomData }))
}

/// Has this process hold the lock at path once whoever has lent it is gone, and to its own end. Ctrl+C, the end
/// of an ssh session or a kill ends that one alone, while an update it has handed over goes on (signals.rs): the
/// next command would take the server for its own in the middle of it.
fn take_over(path: &Path) {
    let Ok(file) = open(path) else { return };
    // Without the thread the lock is as good as the one that has lent it.
    let _ = thread::Builder::new().spawn(move || {
        while file.lock().is_err_and(|e| e.kind() == ErrorKind::Interrupted) {}
        loop {
            thread::park();
        }
    });
}

/// The file of a lock, made when it is not there and never through a link.
fn open(path: &Path) -> Result<File> {
    OpenOptions::new()
        .create(true)
        .write(true)
        .truncate(false)
        .mode(0o600)
        .custom_flags(libc::O_NOFOLLOW)
        .open(path)
        .with_context(|| format!("open {}", path.display()))
}

/// How long a wait for a narrow lock sleeps between two tries: it is held for milliseconds.
const NARROW_PAUSE: Duration = Duration::from_millis(20);

/// Holds a narrow lock until it is dropped.
pub struct Narrow {
    _file: File,
}

/// Takes the lock at path, or gives up after timeout: None. It is taken for real whatever its
/// caller holds already. Nothing is free here as it is with acquire, inside the shared lock or in
/// a child of who holds that, and a second one in the same thread waits for the first in vain.
pub fn acquire_narrow(path: &Path, timeout: Duration) -> Result<Option<Narrow>> {
    let file = open(path)?;
    let start = Instant::now();
    loop {
        match file.try_lock() {
            Ok(()) => return Ok(Some(Narrow { _file: file })),
            Err(TryLockError::WouldBlock) => {
                let left = timeout.saturating_sub(start.elapsed());
                if left.is_zero() {
                    return Ok(None);
                }
                thread::sleep(left.min(NARROW_PAUSE));
            }
            Err(TryLockError::Error(e)) => return Err(e).with_context(|| format!("lock {}", path.display())),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn path(name: &str) -> std::path::PathBuf {
        std::env::temp_dir().join(format!("lock-{name}-{}", std::process::id()))
    }

    #[test]
    fn one_at_a_time_and_nested_for_free() {
        let p = path("one");
        let quiet = &mut |_: &str| {};
        let first = acquire_at(&p, Wait::Skip, quiet).unwrap().expect("free");
        // the same thread again (an update that backs up first) passes
        let inner = acquire_at(&p, Wait::Skip, quiet).unwrap();
        assert!(inner.is_some());
        drop(inner);
        // another thread is another operation: it must wait, or skip
        let other = p.clone();
        let skipped = thread::spawn(move || acquire_at(&other, Wait::Skip, &mut |_| {}).unwrap().is_none()).join().unwrap();
        assert!(skipped, "a second operation took the lock");
        drop(first);
        // A process forked by a test running at the same moment holds a copy of the file
        // for the instant before its exec: freed means freed within moments.
        let other = p.clone();
        let taken = thread::spawn(move || {
            (0..30).any(|_| {
                let got = acquire_at(&other, Wait::Skip, &mut |_| {}).unwrap().is_some();
                if !got {
                    thread::sleep(Duration::from_millis(100));
                }
                got
            })
        })
        .join()
        .unwrap();
        assert!(taken, "the lock was not freed");
        let _ = std::fs::remove_file(&p);
    }

    // An update goes on when the command that has handed it over is killed: nobody else gets in meanwhile.
    #[test]
    fn a_lent_lock_is_taken_over_when_its_holder_is_gone() {
        let p = path("lent");
        let is_free = || {
            let other = p.clone();
            thread::spawn(move || acquire_at(&other, Wait::Skip, &mut |_| {}).unwrap().is_some()).join().unwrap()
        };
        let first = acquire_at(&p, Wait::Skip, &mut |_| {}).unwrap().expect("free");
        take_over(&p);
        drop(first);
        let start = Instant::now();
        while is_free() {
            assert!(start.elapsed() < Duration::from_secs(10), "nobody holds it");
            thread::sleep(Duration::from_millis(50));
        }
        thread::sleep(Duration::from_millis(200));
        assert!(!is_free(), "it is given back while its new holder is at work");
        let _ = std::fs::remove_file(&p);
    }

    #[test]
    fn a_waiting_operation_gets_it_when_the_holder_is_done() {
        let p = path("wait");
        let first = acquire_at(&p, Wait::Skip, &mut |_| {}).unwrap().unwrap();
        let other = p.clone();
        let waiter = thread::spawn(move || {
            let mut said = String::new();
            let g = acquire_at(&other, Wait::Block, &mut |l| said = l.to_owned()).unwrap();
            (g.is_some(), said)
        });
        thread::sleep(Duration::from_millis(1500));
        drop(first);
        let (got, said) = waiter.join().unwrap();
        assert!(got);
        assert!(said.contains("waiting"), "the waiter says why it waits: {said:?}");
        let _ = std::fs::remove_file(&p);
    }

    // The trap acquire_at is for a second lock: inside the shared one it takes nothing and says it
    // did. The narrow one is held for real there: another thread does not get it.
    #[test]
    fn a_narrow_lock_is_held_for_real_under_the_shared_one() {
        let (shared, narrow) = (path("shared"), path("narrow"));
        let _held = acquire_at(&shared, Wait::Skip, &mut |_| {}).unwrap().expect("free");
        let first = acquire_narrow(&narrow, Duration::ZERO).unwrap().expect("free");
        let taken_by_another = |timeout: Duration| {
            let narrow = narrow.clone();
            thread::spawn(move || acquire_narrow(&narrow, timeout).unwrap().is_some()).join().unwrap()
        };
        assert!(!taken_by_another(Duration::ZERO), "two hold the narrow lock");
        assert!(acquire_narrow(&narrow, Duration::ZERO).unwrap().is_none(), "nor does the thread that holds it get it twice");
        drop(first);
        // longer than a process forked by another test keeps its copy of the file
        assert!(taken_by_another(Duration::from_secs(10)), "the lock was not freed");
        for p in [shared, narrow] {
            let _ = std::fs::remove_file(p);
        }
    }

    #[test]
    fn a_narrow_lock_is_waited_for_no_longer_than_asked() {
        let p = path("narrow-wait");
        let first = acquire_narrow(&p, Duration::ZERO).unwrap().expect("free");
        let started = Instant::now();
        assert!(acquire_narrow(&p, Duration::from_millis(300)).unwrap().is_none());
        assert!((Duration::from_millis(300)..Duration::from_secs(10)).contains(&started.elapsed()), "{:?}", started.elapsed());
        let other = p.clone();
        let waiter = thread::spawn(move || acquire_narrow(&other, Duration::from_secs(30)).unwrap().is_some());
        thread::sleep(Duration::from_millis(200));
        drop(first);
        assert!(waiter.join().unwrap(), "who waits gets it once it is free");
        let _ = std::fs::remove_file(&p);
        assert!(acquire_narrow(Path::new("/nowhere/lock"), Duration::ZERO).is_err(), "no lock is not a lock taken");
    }
}
