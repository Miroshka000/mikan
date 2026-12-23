//! What the panel asks to stop at once: stop/<iid> of its directory, each a request (gen::StopRequest)
//! that is there whole from the start. A unit of this host's wakes up when anything lies in the
//! directory, and again after every run for as long as anything does (host/addon_units.rs). So
//! nothing may stay there: a request is put aside before it is read and goes once its stop is made
//! (done), and what is no request goes too. One that lies aside is of a run that was cut short in
//! between, and the next one takes it up.

use std::collections::BTreeSet;
use std::ffi::{CStr, CString};
use std::io;
use std::path::Path;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use anyhow::{Context, Result, bail};
use rustix::fs::{AtFlags, FileType, Stat, renameat, statat};
use rustix::io::Errno;
use rustix::path::Arg;

use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{FILE_FORMAT, STOP_DIR, STOP_MAX_BYTES, StopRequest};
use crate::addon::v3::sound::one_line;
use crate::addon::v3::stops::Request;
use crate::addon::validate::valid_id;
use crate::panelfs::Dir;

/// The most requests a look takes: their drops are one script of nft.
const REQUESTS_MAX: usize = 64;

/// The most names a look reads. The panel may put there any number of them.
const NAMES_MAX: usize = 1024;

/// How long a file whose name begins with a dot may be one that is still being written.
const IN_THE_MAKING: Duration = Duration::from_secs(60);

/// The end of the name of a request that is put aside, after a dot and the installation's id.
const ASIDE: &str = ".taken";

/// What a look at the directory found.
#[derive(Debug, Default)]
pub struct Found {
    /// The stops asked for.
    pub asked: Vec<Request>,
    /// Where their requests lie now, for done.
    pub aside: Vec<String>,
    /// What is to be told of the rest that was there.
    pub notes: Vec<String>,
    /// Something is there still, and is for the next look.
    pub more: bool,
    /// Why something could not be taken away: the first of what went wrong, in one line.
    pub fault: Option<String>,
}

/// Takes the requests that are there, REQUESTS_MAX at most. What is no request goes once there is
/// none: there may be a lot of it, and the stops do not wait for that.
pub fn take(root: &Path) -> Found {
    let mut found = Found::default();
    match open(root) {
        Ok(Some(dir)) => found.look(&dir),
        Ok(None) => {}
        Err(e) => found.clear_the_place(root, e),
    }
    found
}

/// Takes requests away that a look has put aside, once their stops are made.
pub fn done(root: &Path, aside: &[String]) -> Result<()> {
    if aside.is_empty() {
        return Ok(());
    }
    let Some(dir) = open(root)? else { return Ok(()) };
    aside.iter().try_for_each(|name| dir.discard(name))
}

impl Found {
    fn look(&mut self, dir: &Dir) {
        let Some(names) = self.check(dir.raw_names(NAMES_MAX)) else { return };
        self.more |= names.len() == NAMES_MAX;
        let (asked, others): (Vec<CString>, Vec<CString>) =
            names.into_iter().partition(|name| asked_of(name).is_some() && (!is_aside(name) || is_file(dir, name)));
        if asked.is_empty() {
            return self.sweep(dir, &others);
        }
        let iids: BTreeSet<&str> = asked.iter().filter_map(|name| asked_of(name)).collect();
        self.more |= !others.is_empty() || iids.len() > REQUESTS_MAX;
        for iid in iids.into_iter().take(REQUESTS_MAX) {
            self.take_one(dir, iid);
        }
    }

    /// Takes the request to stop iid. What is under its name and is no request stops nobody.
    fn take_one(&mut self, dir: &Dir, iid: &str) {
        let Some(Some(aside)) = self.check(set_aside(dir, iid)) else { return };
        match read(dir, iid, &aside) {
            Ok(request) => {
                self.asked.push(request);
                self.aside.push(aside);
            }
            Err(e) => {
                self.notes.push(format!("{PANEL_DIR}/{STOP_DIR}/{iid} is no request to stop an addon, removed: {}", told(&e)));
                self.check(dir.discard(&aside));
            }
        }
    }

    /// Takes away what is no request, but for a file that may be on its way to become one.
    fn sweep(&mut self, dir: &Dir, names: &[CString]) {
        let mut gone = 0;
        for name in names {
            if in_the_making(dir, name) {
                self.more = true;
            } else if self.check(dir.discard_raw(name)).is_some() {
                gone += 1;
            }
        }
        if gone > 0 {
            self.notes.push(format!("{PANEL_DIR}/{STOP_DIR}: {gone} that are no requests to stop an addon, removed"));
        }
    }

    /// The panel's directory for the requests did not open. What is in its place and is no directory
    /// goes, and the panel makes a new one.
    fn clear_the_place(&mut self, root: &Path, why: anyhow::Error) {
        let Some(Some(dir)) = self.check(Dir::open(root, PANEL_DIR, false)) else { return };
        if stat(&dir, STOP_DIR).is_some_and(|there| FileType::from_raw_mode(there.st_mode) == FileType::Directory) {
            // There may be requests in it.
            self.check::<()>(Err(why));
        } else if self.check(dir.discard(STOP_DIR)).is_some() {
            self.notes.push(format!("{PANEL_DIR}/{STOP_DIR} is not a directory, removed"));
        }
    }

    /// What a step gave. After one that failed something is there still, for all that is known.
    fn check<T>(&mut self, step: Result<T>) -> Option<T> {
        match step {
            Ok(done) => Some(done),
            Err(e) => {
                self.more = true;
                self.fault.get_or_insert_with(|| told(&e));
                None
            }
        }
    }
}

/// The directory with the requests; None while the panel has not made it.
fn open(root: &Path) -> Result<Option<Dir>> {
    Dir::open(root, &format!("{PANEL_DIR}/{STOP_DIR}"), false)
}

/// The installation a file of this name asks to stop, one that lies aside too.
fn asked_of(name: &CStr) -> Option<&str> {
    let name = name.to_str().ok()?;
    let iid = name.strip_prefix('.').and_then(|name| name.strip_suffix(ASIDE)).unwrap_or(name);
    valid_id(iid).then_some(iid)
}

fn is_aside(name: &CStr) -> bool {
    name.to_bytes().starts_with(b".")
}

/// Whether a file is under name: what a run has put aside and is none is no request, and may not go away.
fn is_file(dir: &Dir, name: &CStr) -> bool {
    stat(dir, name).is_some_and(|there| FileType::from_raw_mode(there.st_mode) == FileType::RegularFile)
}

/// An error as it is told: it may quote a name or a text of the panel's.
fn told(error: &anyhow::Error) -> String {
    one_line(&format!("{error:#}"))
}

/// Takes the request to stop iid out of its place by one step, and gives where it is now; None when it
/// is gone already. The panel may put another one over it at any moment: read in its place and then
/// removed, that one would be lost, and the panel would wait for it in vain. It goes over one that lies
/// aside still, which it covers: that one is of an earlier time.
fn set_aside(dir: &Dir, iid: &str) -> Result<Option<String>> {
    let aside = format!(".{iid}{ASIDE}");
    let mut moved = renameat(dir.fd(), iid, dir.fd(), &aside);
    if !matches!(moved, Ok(()) | Err(Errno::NOENT)) {
        // The panel may have anything there, a directory for one.
        dir.discard(&aside)?;
        moved = renameat(dir.fd(), iid, dir.fd(), &aside);
    }
    match moved {
        Ok(()) => Ok(Some(aside)),
        Err(Errno::NOENT) => Ok(stat(dir, aside.as_str()).map(|_| aside)),
        Err(e) => Err(io::Error::from(e)).with_context(|| format!("take {}", dir.path().join(iid).display())),
    }
}

/// The request to stop iid in the file aside.
fn read(dir: &Dir, iid: &str, aside: &str) -> Result<Request> {
    let text = dir.read(aside, STOP_MAX_BYTES)?.context("it is gone")?;
    let asked: StopRequest = serde_json::from_slice(&text)?;
    if asked.format != FILE_FORMAT {
        bail!("it has format {}, and this mikan reads {FILE_FORMAT}", asked.format);
    }
    Request::of_panel(iid, &asked)
}

/// Whether the file may still be written, to be renamed after that.
fn in_the_making(dir: &Dir, name: &CStr) -> bool {
    name.to_bytes().starts_with(b".") && age(dir, name).is_some_and(|age| age < IN_THE_MAKING)
}

/// How long ago the file was written last; None when it is not there, and for a time to come, which
/// only the panel can have given it.
fn age(dir: &Dir, name: &CStr) -> Option<Duration> {
    let there = stat(dir, name)?;
    let written = Duration::new(u64::try_from(there.st_mtime).ok()?, u32::try_from(there.st_mtime_nsec).ok()?);
    SystemTime::now().duration_since(UNIX_EPOCH.checked_add(written)?).ok()
}

/// What is under a name in dir, a link as itself; None when nothing is.
fn stat(dir: &Dir, name: impl Arg) -> Option<Stat> {
    statat(dir.fd(), name, AtFlags::SYMLINK_NOFOLLOW).ok()
}

#[cfg(test)]
mod tests {
    use std::ffi::{OsStr, OsString};
    use std::fs::{self, FileTimes};
    use std::os::unix::ffi::OsStrExt;
    use std::os::unix::fs::{PermissionsExt, symlink};
    use std::path::PathBuf;
    use std::time::{Duration, SystemTime};

    use rustix::fs::{CWD, Mode, mknodat};

    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::addon::r#gen::{STOP_DIR, STOP_MAX_BYTES, StopRequest};
    use crate::system;
    use crate::testdir::{file, tmpdir};

    /// The request of the shared example, which the panel's tests write.
    const EXAMPLE: &str = include_str!("../../../../../testdata/addons-v3/host/stop.json");

    /// The directory of a panel that asks for stops.
    struct Panel {
        root: PathBuf,
    }

    impl Panel {
        #[track_caller]
        fn new(name: &str) -> Self {
            let panel = Self { root: tmpdir(name) };
            fs::create_dir_all(panel.dir()).unwrap();
            panel
        }

        fn dir(&self) -> PathBuf {
            self.root.join(PANEL_DIR).join(STOP_DIR)
        }

        fn put(&self, name: impl AsRef<OsStr>, text: impl AsRef<[u8]>) -> PathBuf {
            let path = self.dir().join(name.as_ref());
            fs::write(&path, text).unwrap();
            path
        }

        fn ask(&self, iid: &str, id: &str) {
            self.put(iid, format!(r#"{{"format":1,"id":"{id}","at":1000}}"#));
        }

        /// A look whose stops are made.
        fn look(&self) -> Found {
            let found = take(&self.root);
            done(&self.root, &found.aside).unwrap();
            found
        }

        /// Looks until nothing is left to see to, and gives all that was asked for and told.
        #[track_caller]
        fn empty(&self) -> (Vec<Request>, Vec<String>) {
            let (mut asked, mut notes) = (Vec::new(), Vec::new());
            for _ in 0..10 {
                let found = self.look();
                assert!(found.fault.is_none(), "{found:?}");
                asked.extend(found.asked);
                notes.extend(found.notes);
                if !found.more {
                    assert_eq!(self.left(), Vec::<OsString>::new());
                    return (asked, notes);
                }
            }
            panic!("there is no end to it: {:?}", self.left());
        }

        fn left(&self) -> Vec<OsString> {
            let mut names: Vec<OsString> = fs::read_dir(self.dir()).unwrap().map(|entry| entry.unwrap().file_name()).collect();
            names.sort();
            names
        }
    }

    impl Drop for Panel {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    fn asked(iid: &str, id: &str, at: u64) -> Request {
        Request::of_panel(iid, &StopRequest { format: 1, id: id.into(), at }).unwrap()
    }

    #[test]
    fn requests_are_taken_with_their_files() {
        let panel = Panel::new("taken");
        assert!(panel.look().asked.is_empty(), "nobody asks");
        panel.put("mailer", EXAMPLE);
        panel.ask("crm", "r1");
        let found = panel.look();
        assert_eq!(found.asked, [asked("crm", "r1", 1000), asked("mailer", "91841ac0a51de6e87ce31a50b514aa15", 1797930960123)]);
        assert!(!found.more && found.fault.is_none() && found.notes.is_empty(), "{found:?}");
        assert!(panel.left().is_empty(), "the unit would start again and again");
        assert!(panel.look().asked.is_empty(), "each is taken once");
    }

    // The command ends between the look and the stop: the panel does not ask again, so the request is
    // there for the next one, unless a later one has come over it.
    #[test]
    fn a_request_stays_until_its_stop_is_made() {
        let panel = Panel::new("cut-short");
        panel.ask("crm", "r1");
        panel.ask("mailer", "r2");
        assert_eq!(take(&panel.root).asked.len(), 2);
        assert_eq!(panel.left(), [".crm.taken", ".mailer.taken"]);
        panel.ask("mailer", "r3");
        assert_eq!(panel.look().asked, [asked("crm", "r1", 1000), asked("mailer", "r3", 1000)]);
        assert!(panel.left().is_empty() && panel.look().asked.is_empty());
        // what lies there and is none goes as anything else does
        fs::create_dir_all(panel.dir().join(".crm.taken/deep")).unwrap();
        panel.ask("crm", "r4");
        panel.put(".shop.taken", "{");
        let (stops, notes) = panel.empty();
        assert_eq!((stops, notes.len()), (vec![asked("crm", "r4", 1000)], 1));
    }

    #[test]
    fn a_panel_that_never_asked_has_no_directory() {
        let root = tmpdir("never");
        for dir in ["", PANEL_DIR] {
            fs::create_dir_all(root.join(dir)).unwrap();
            let found = take(&root);
            assert!(found.asked.is_empty() && found.notes.is_empty() && !found.more && found.fault.is_none(), "{found:?}");
        }
        fs::remove_dir_all(&root).unwrap();
    }

    // Whatever the panel puts there goes, and stops nobody: neither what is under the name of an addon and
    // is no request, nor what is under another one. The stop beside them is made.
    #[test]
    fn what_is_no_request_goes_as_well() {
        let panel = Panel::new("junk");
        let secret = panel.root.join("secret");
        fs::write(&secret, EXAMPLE).unwrap();
        panel.ask("crm", "r1");
        for (n, text) in [
            "",
            "{",
            "junk",
            "[]",
            r#"{"id":"r2","at":1000}"#,
            r#"{"format":2,"id":"r2","at":1000}"#,
            r#"{"format":1,"id":"r2"}"#,
            r#"{"format":1,"id":"r2","at":-1}"#,
            r#"{"format":1,"id":"","at":1000}"#,
            r#"{"format":1,"id":"../r2","at":1000}"#,
            r#"{"format":1,"id":"r2","at":1000,"run":"rm -rf /"}"#,
        ]
        .iter()
        .enumerate()
        {
            panel.put(format!("bad-{n}"), text);
        }
        panel.put("too-big", format!("{EXAMPLE}{}", " ".repeat(usize::try_from(STOP_MAX_BYTES).unwrap())));
        fs::create_dir_all(panel.dir().join("directory/deep/er")).unwrap();
        symlink(&secret, panel.dir().join("link")).unwrap();
        mknodat(CWD, panel.dir().join("fifo"), FileType::Fifo, Mode::from_raw_mode(0o600), 0).unwrap();
        for name in ["CRM", "crm.json", "-crm", &"a".repeat(33), "a b"] {
            panel.put(name, EXAMPLE);
        }
        panel.put(OsStr::from_bytes(b"\xff\xfe"), EXAMPLE);
        fs::create_dir(panel.dir().join("Not An Id")).unwrap();
        symlink("/etc", panel.dir().join("to etc")).unwrap();

        let (stops, notes) = panel.empty();
        assert_eq!(stops, [asked("crm", "r1", 1000)]);
        for (name, why) in
            [("bad-5", "format 2"), ("bad-10", "run"), ("too-big", "larger"), ("directory", "not a regular"), ("link", "is a link")]
        {
            assert!(notes.iter().any(|note| note.contains(&format!("stop/{name} ")) && note.contains(why)), "{name}: {notes:?}");
        }
        assert_eq!(notes.len(), 11 + 4 + 1, "one of each that has an addon's name, one of the others together: {notes:?}");
        assert!(notes.iter().all(|note| !note.contains(['\n', '\u{1b}'])));
        assert_eq!(fs::read_to_string(&secret).unwrap(), EXAMPLE, "the link went, not what it leads to");
        assert!(fs::metadata("/etc").is_ok());
    }

    // What a request says is the panel's: an error that quotes it goes to the admin's terminal.
    #[test]
    fn a_note_is_one_line() {
        let panel = Panel::new("line");
        panel.put("crm", "{\"format\":1,\"\\u001b[2J\\n\":1}");
        let found = panel.look();
        assert_eq!(found.notes.len(), 1);
        assert!(!found.notes[0].contains(['\n', '\u{1b}']), "{:?}", found.notes);
    }

    // The drops of the requests come before the junk goes, which may be a lot of it.
    #[test]
    fn requests_do_not_wait_for_junk() {
        let panel = Panel::new("first");
        panel.ask("crm", "r1");
        panel.put("junk.txt", "x");
        let found = panel.look();
        assert!(found.asked.len() == 1 && found.more && found.notes.is_empty(), "{found:?}");
        assert_eq!(panel.left(), ["junk.txt"]);
        assert_eq!(panel.empty().1.len(), 1);
    }

    #[test]
    fn a_look_takes_64_and_leaves_the_rest() {
        let panel = Panel::new("many");
        for n in 0..65 {
            panel.ask(&format!("addon-{n:02}"), "r1");
        }
        let found = panel.look();
        assert_eq!((found.asked.len(), found.more), (64, true));
        assert_eq!(panel.left(), ["addon-64"]);
        let found = panel.look();
        assert_eq!((found.asked, found.more), (vec![asked("addon-64", "r1", 1000)], false));
        // any number of names, some at a time
        for n in 0..NAMES_MAX + 5 {
            panel.put(format!("junk {n}"), "");
        }
        assert!(panel.look().more);
        assert_eq!(panel.left().len(), 5);
        panel.empty();
    }

    // A file that begins with a dot may be on its way to another name. A minute is enough for that, and
    // the panel may say any time of a file of its own.
    #[test]
    fn a_file_in_the_making_has_a_minute() {
        let panel = Panel::new("making");
        let path = panel.put(".crm.1.tmp", "{");
        let found = panel.look();
        assert!(found.more && found.asked.is_empty() && found.notes.is_empty(), "{found:?}");
        assert_eq!(panel.left(), [".crm.1.tmp"]);
        let minute = Duration::from_secs(60);
        for time in [SystemTime::now() - minute, SystemTime::now() + minute, SystemTime::UNIX_EPOCH] {
            panel.put(".crm.1.tmp", "{");
            fs::File::options().write(true).open(&path).unwrap().set_times(FileTimes::new().set_modified(time)).unwrap();
            let (stops, notes) = panel.empty();
            assert_eq!((stops.len(), notes.len()), (0, 1), "{time:?}: {notes:?}");
        }
    }

    // The panel puts a later request over the one that is there, at any moment. It is not lost with that:
    // the panel waits for an answer to it.
    #[test]
    fn a_request_that_comes_meanwhile_is_for_the_next_look() {
        let panel = Panel::new("meanwhile");
        panel.ask("crm", "r1");
        let dir = open(&panel.root).unwrap().unwrap();
        let first = set_aside(&dir, "crm").unwrap().unwrap();
        panel.ask("crm", "r2");
        assert_eq!(read(&dir, "crm", &first).unwrap(), asked("crm", "r1", 1000));
        dir.discard(&first).unwrap();
        assert_eq!(panel.look().asked, [asked("crm", "r2", 1000)]);
        assert!(set_aside(&dir, "crm").unwrap().is_none(), "the panel may take one back");
        // what is where the request goes is the panel's doing too
        fs::create_dir_all(panel.dir().join(&first).join("deep")).unwrap();
        panel.ask("crm", "r3");
        assert_eq!(panel.empty().0, [asked("crm", "r3", 1000)]);
    }

    // The unit looks through a link, and at a file it wakes up for nothing: neither stays in the place of
    // the directory, and the panel makes a new one.
    #[test]
    fn what_is_no_directory_goes() {
        let panel = Panel::new("no-dir");
        let elsewhere = panel.root.join("elsewhere");
        fs::create_dir(&elsewhere).unwrap();
        fs::write(elsewhere.join("crm"), EXAMPLE).unwrap();
        fs::remove_dir(panel.dir()).unwrap();
        for in_place in
            [Box::new(|at: &Path| symlink(&elsewhere, at).unwrap()) as Box<dyn Fn(&Path)>, Box::new(|at| fs::write(at, "x").unwrap())]
        {
            in_place(&panel.dir());
            let found = panel.look();
            assert!(found.asked.is_empty() && found.notes.len() == 1 && found.fault.is_none(), "{found:?}");
            assert!(fs::symlink_metadata(panel.dir()).is_err());
        }
        assert!(elsewhere.join("crm").exists());
        // the panel's own directory a link: nothing of what is behind it is touched
        fs::remove_dir(panel.root.join(PANEL_DIR)).unwrap();
        file(&elsewhere, "stop/crm", EXAMPLE);
        symlink(&elsewhere, panel.root.join(PANEL_DIR)).unwrap();
        let found = panel.look();
        assert!(found.asked.is_empty() && found.more, "{found:?}");
        assert!(found.fault.unwrap().contains("is a link or not a directory"));
        assert!(elsewhere.join("stop/crm").exists());
    }

    // A directory that does not open keeps its requests for the next look. Root is refused none.
    #[test]
    fn a_directory_that_does_not_open_stays() {
        if system::is_root() {
            return;
        }
        let panel = Panel::new("shut");
        panel.ask("crm", "r1");
        let open_to_all = |mode| fs::set_permissions(panel.dir(), fs::Permissions::from_mode(mode)).unwrap();
        open_to_all(0o000);
        let found = panel.look();
        assert!(found.more && found.asked.is_empty() && found.notes.is_empty() && found.fault.is_some(), "{found:?}");
        open_to_all(0o500);
        let found = panel.look();
        assert!(found.asked.is_empty() && found.fault.is_some(), "a request that stays would stop crm again and again: {found:?}");
        open_to_all(0o700);
        assert_eq!(panel.look().asked, [asked("crm", "r1", 1000)]);
    }

    // What cannot be taken away is told, stops nobody, and keeps none of the others there.
    #[test]
    fn what_cannot_go_is_a_fault() {
        let panel = Panel::new("stuck");
        // deeper than root goes into a directory of the panel's
        let deep = ["d"; 40].join("/");
        for name in ["mailer", "\u{1b}[2J"] {
            fs::create_dir_all(panel.dir().join(name).join(&deep)).unwrap();
        }
        panel.put("junk.txt", "x");
        panel.ask("crm", "r1");
        for asked in [1, 0] {
            let found = panel.look();
            assert!(found.more && found.asked.len() == asked, "{found:?}");
            let fault = found.fault.unwrap();
            assert!(fault.contains("nested deeper") && !fault.contains('\u{1b}'), "{fault:?}");
        }
        assert_eq!(panel.left(), ["\u{1b}[2J", ".mailer.taken"]);
    }
}
