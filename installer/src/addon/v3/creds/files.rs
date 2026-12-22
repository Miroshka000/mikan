//! The files of the tokens (§5.1): bootstrap and bot_token, in a directory of the installation's own
//! below CREDENTIALS_HOST_DIR. They are in memory, so a reboot takes them away, and they are
//! outside of what a backup takes and of what the panel's container sees.
//!
//! The directories are root's, 0711, and a file is its reader's, 0400: the user of the container, or
//! the one the admin named for a process of their own. A reader opens its files by their names and
//! changes nothing in the directory, so no process puts a link where root is about to write. Root
//! goes by the open directory all the same, and what it finds at one of these names has to be a
//! file that has no other name: anything else was not put there by mikan, and stays as it is.

use std::fs::{File, Permissions};
use std::io::{self, Read, Write};
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail};
use rustix::fs::{AtFlags, Mode, OFlags};
use rustix::io::Errno;

use super::token::{Token, Tokens};
use crate::addon::r#gen::{BOOTSTRAP_FILE, BOT_TOKEN_FILE, CREDENTIALS_HOST_DIR, StateInstall};
use crate::panelfs::{Dir, Owner};

const NAMES: [&str; 2] = [BOOTSTRAP_FILE, BOT_TOKEN_FILE];

/// Everybody may go through a directory to a name they know, and only root may do more.
const DIR_MODE: u32 = 0o711;

const FILE_MODE: u32 = 0o400;

/// More bytes than any token has: a longer file holds none.
const READ_MAX: u64 = 64;

/// Makes an open file the reader's, by UID.
type Give<'a> = &'a dyn Fn(&File, u32) -> io::Result<()>;

/// The files of every installation of a server.
pub struct Files<'a> {
    dir: &'a Path,
    give: Give<'a>,
}

impl<'a> Files<'a> {
    /// Those of this server.
    pub fn here() -> Self {
        Self::of(Path::new(CREDENTIALS_HOST_DIR), &|file, reader| std::os::unix::fs::fchown(file, Some(reader), None))
    }

    /// Those in dir, with another way to give them away: a test's, which need not be root.
    pub(super) fn of(dir: &'a Path, give: Give<'a>) -> Self {
        Self { dir, give }
    }

    /// Where the file name of iid is.
    pub fn path(&self, iid: &str, name: &str) -> PathBuf {
        self.dir.join(iid).join(name)
    }

    /// The tokens in the files of iid, when they are the ones whose hashes its entry has. None when
    /// they are not all there, as after a reboot, or when a file holds anything else: its reader may
    /// write into it.
    pub fn current(&self, iid: &str, entry: &StateInstall) -> Result<Option<Tokens>> {
        let Some(all) = self.all()? else { return Ok(None) };
        let Some(dir) = all.sub(iid)? else { return Ok(None) };
        let bootstrap = token(&dir, BOOTSTRAP_FILE, &entry.bootstrap_sha256)?;
        let bot = token(&dir, BOT_TOKEN_FILE, &entry.bot_token_sha256)?;
        let whole = bot.is_some() != entry.bot_token_sha256.is_empty();
        Ok(bootstrap.filter(|_| whole).map(|bootstrap| Tokens { bootstrap, bot }))
    }

    /// Writes tokens into new files for reader beside those iid has, which stay in place until
    /// publish. What can fail fails here, before the caller has changed the state.
    pub fn stage(&self, iid: &str, tokens: &Tokens, reader: u32) -> Result<Staged> {
        let (parent, name) = self.place()?;
        let parent = Dir::open(parent, "", false)?.with_context(|| format!("{} is not there", parent.display()))?;
        let dir = parent.make(name, DIR_MODE, Owner::Root)?.make(iid, DIR_MODE, Owner::Root)?;
        for name in NAMES {
            own_file(&dir, name)?;
            // One of a command that was cut short.
            if own_file(&dir, &beside(name))?.is_some() {
                unlink(&dir, &beside(name))?;
            }
        }
        let staged = Staged { dir, holder: tokens.of_holder() };
        self.write(&staged.dir, BOOTSTRAP_FILE, &tokens.bootstrap, reader)?;
        if let Some(bot) = &tokens.bot {
            self.write(&staged.dir, BOT_TOKEN_FILE, bot, reader)?;
        }
        Ok(staged)
    }

    /// Takes away the files of iid with their directory: its installation is removed, and its
    /// container gone.
    #[cfg_attr(not(test), expect(dead_code, reason = "installations are removed by a later part of step 6 (§19)"))]
    pub fn remove(&self, iid: &str) -> Result<()> {
        self.all()?.map_or(Ok(()), |all| all.discard(iid))
    }

    /// Writes token for reader into a new file beside name.
    fn write(&self, dir: &Dir, name: &str, token: &Token, reader: u32) -> Result<()> {
        let flags = OFlags::WRONLY | OFlags::CREATE | OFlags::EXCL | OFlags::NOFOLLOW | OFlags::CLOEXEC;
        let write = || -> io::Result<()> {
            let mut file = File::from(rustix::fs::openat(dir.fd(), beside(name), flags, Mode::from_raw_mode(FILE_MODE))?);
            file.write_all(token.as_bytes())?;
            // Set, not given at creation, where the umask would take bits off.
            file.set_permissions(Permissions::from_mode(FILE_MODE))?;
            (self.give)(&file, reader)
        };
        write().with_context(|| format!("write {} for the user {reader}", dir.path().join(name).display()))
    }

    /// The directory of all of them; None before the first.
    fn all(&self) -> Result<Option<Dir>> {
        let (parent, name) = self.place()?;
        Dir::open(parent, name, false)
    }

    fn place(&self) -> Result<(&'a Path, &'a str)> {
        let name = self.dir.file_name().and_then(|name| name.to_str());
        self.dir.parent().zip(name).with_context(|| format!("{} is no directory for credentials", self.dir.display()))
    }
}

/// New files beside those of an installation. Dropped without publish they go, and what was there
/// is there still.
#[must_use = "the files are not in place before publish"]
pub struct Staged {
    dir: Dir,
    holder: bool,
}

impl Staged {
    /// Puts the new files in the place of the ones before, each at once, and takes away a bot token
    /// that has no successor.
    pub fn publish(self) -> Result<()> {
        put(&self.dir, BOOTSTRAP_FILE)?;
        if self.holder { put(&self.dir, BOT_TOKEN_FILE) } else { unlink(&self.dir, BOT_TOKEN_FILE) }
    }
}

impl Drop for Staged {
    fn drop(&mut self) {
        for name in NAMES {
            // One that stays is taken away by the next stage.
            let _ = unlink(&self.dir, &beside(name));
        }
    }
}

/// The name of the new file that is to take the place of name.
fn beside(name: &str) -> String {
    format!("{name}.tmp")
}

fn put(dir: &Dir, name: &str) -> Result<()> {
    rustix::fs::renameat(dir.fd(), beside(name), dir.fd(), name)
        .map_err(io::Error::from)
        .with_context(|| format!("put {} in place", dir.path().join(name).display()))
}

fn unlink(dir: &Dir, name: &str) -> Result<()> {
    match rustix::fs::unlinkat(dir.fd(), name, AtFlags::empty()) {
        Ok(()) | Err(Errno::NOENT) => Ok(()),
        Err(e) => Err(io::Error::from(e)).with_context(|| format!("remove {}", dir.path().join(name).display())),
    }
}

/// The token in the file name, when it is the one with this hash.
fn token(dir: &Dir, name: &str, sha256: &str) -> Result<Option<Token>> {
    let Some(file) = own_file(dir, name)? else { return Ok(None) };
    let mut text = Vec::new();
    file.take(READ_MAX).read_to_end(&mut text).with_context(|| format!("read {}", dir.path().join(name).display()))?;
    Ok(Token::known(text, sha256))
}

/// The file at name, open to read; None when nothing is there. What is there and is not a file, or
/// has another name as well, is an error, and is left as it is.
fn own_file(dir: &Dir, name: &str) -> Result<Option<File>> {
    let path = dir.path().join(name);
    let flags = OFlags::RDONLY | OFlags::NOFOLLOW | OFlags::NONBLOCK | OFlags::CLOEXEC;
    let file = match rustix::fs::openat(dir.fd(), name, flags, Mode::empty()) {
        Ok(fd) => File::from(fd),
        Err(Errno::NOENT) => return Ok(None),
        Err(Errno::LOOP) => bail!("{} is a link, which mikan did not put there: remove it", path.display()),
        Err(e) => return Err(io::Error::from(e)).with_context(|| format!("open {}", path.display())),
    };
    let meta = file.metadata().with_context(|| format!("stat {}", path.display()))?;
    if !meta.is_file() {
        bail!("{} is not a file, and mikan did not put it there: remove it", path.display());
    }
    if meta.nlink() != 1 {
        bail!("{} has another name elsewhere (a hard link), which mikan did not give it: remove this one", path.display());
    }
    Ok(Some(file))
}

#[cfg(test)]
mod tests {
    use std::cell::RefCell;
    use std::fs;
    use std::os::fd::AsRawFd;
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::addon::v3::alloc::Place;
    use crate::addon::v3::fixture::container;
    use crate::testdir::tmpdir;

    const IID: &str = "own-bot";

    /// A directory for the files of a server, and what was given to whom: a test need not be root.
    struct Stand {
        root: PathBuf,
        given: RefCell<Vec<(String, u32)>>,
    }

    impl Stand {
        #[track_caller]
        fn new(name: &str) -> Self {
            Self { root: tmpdir(name), given: RefCell::default() }
        }

        fn all(&self) -> PathBuf {
            self.root.join("mikan-addons")
        }

        fn at(&self, name: &str) -> PathBuf {
            self.all().join(IID).join(name)
        }

        fn run<T>(&self, command: impl FnOnce(&Files) -> T) -> T {
            let give = |file: &File, reader: u32| {
                let path = fs::read_link(format!("/proc/self/fd/{}", file.as_raw_fd()))?;
                self.given.borrow_mut().push((path.file_name().unwrap().to_str().unwrap().to_owned(), reader));
                Ok(())
            };
            command(&Files::of(&self.all(), &give))
        }

        /// A new epoch of IID for the user reader; its tokens, and its entry in the state.
        fn issue(&self, holder: bool, reader: u32) -> (Tokens, StateInstall) {
            let (tokens, entry) = drawn(holder);
            self.run(|files| files.stage(IID, &tokens, reader)).unwrap().publish().unwrap();
            (tokens, entry)
        }

        fn current(&self, entry: &StateInstall) -> Result<Option<Tokens>> {
            self.run(|files| files.current(IID, entry))
        }

        /// The names in the directory of IID.
        fn names(&self) -> Vec<String> {
            let mut names: Vec<String> =
                fs::read_dir(self.at("")).unwrap().map(|entry| entry.unwrap().file_name().into_string().unwrap()).collect();
            names.sort();
            names
        }
    }

    impl Drop for Stand {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    fn drawn(holder: bool) -> (Tokens, StateInstall) {
        let tokens = Tokens::draw(holder).unwrap();
        let mut entry = container(Place { addr: "172.30.0.2".parse().unwrap(), uid: 70002 }, 1);
        tokens.note(&mut entry);
        (tokens, entry)
    }

    fn mode(path: &Path) -> u32 {
        fs::symlink_metadata(path).unwrap().permissions().mode() & 0o7777
    }

    fn me() -> u32 {
        rustix::process::geteuid().as_raw()
    }

    #[test]
    fn a_file_is_its_readers_and_the_directory_roots() {
        let stand = Stand::new("issue");
        let (tokens, _) = stand.issue(true, 70002);
        assert_eq!(stand.names(), ["bootstrap", "bot_token"], "and nothing beside them");
        assert_eq!(fs::read(stand.at("bootstrap")).unwrap(), tokens.bootstrap.as_bytes(), "the token and not a character more");
        assert_eq!(fs::read(stand.at("bot_token")).unwrap(), tokens.bot.unwrap().as_bytes());
        assert_eq!((mode(&stand.at("bootstrap")), mode(&stand.at("bot_token"))), (0o400, 0o400));
        for dir in [stand.all(), stand.at("")] {
            assert_eq!((mode(&dir), fs::metadata(&dir).unwrap().uid()), (0o711, me()), "{}", dir.display());
        }
        assert_eq!(*stand.given.borrow(), [("bootstrap.tmp".to_owned(), 70002), ("bot_token.tmp".to_owned(), 70002)]);
    }

    // What the kernel is asked for by a server's own files. Only root can ask.
    #[test]
    fn root_gives_a_file_away() {
        if me() != 0 {
            return;
        }
        let stand = Stand::new("root");
        let files = Files { dir: &stand.all(), give: Files::here().give };
        files.stage(IID, &drawn(true).0, 70002).unwrap().publish().unwrap();
        for name in NAMES {
            let meta = fs::metadata(stand.at(name)).unwrap();
            assert_eq!((meta.uid(), meta.gid(), mode(&stand.at(name))), (70002, 0, 0o400), "{name}");
        }
        assert_eq!(files.path(IID, "bootstrap"), stand.at("bootstrap"));
        assert_eq!(Files::here().path(IID, "bootstrap"), Path::new("/run/mikan-addons/own-bot/bootstrap"));
    }

    // The files of an epoch take the place of the ones before, whoever has those open; a bot token
    // of an installation that no longer holds the bot goes.
    #[test]
    fn a_new_epoch_leaves_nothing_of_the_last() {
        let stand = Stand::new("next");
        let (_, first) = stand.issue(true, 1001);
        let mut open = File::open(stand.at("bootstrap")).unwrap();
        let (tokens, second) = stand.issue(false, 1002);
        assert_eq!(stand.names(), ["bootstrap"]);
        assert_eq!(fs::read(stand.at("bootstrap")).unwrap(), tokens.bootstrap.as_bytes());
        let mut before = Vec::new();
        open.read_to_end(&mut before).unwrap();
        assert!(Token::known(before, &first.bootstrap_sha256).is_some(), "the file that was open is another one");
        assert!(stand.current(&first).unwrap().is_none());
        assert!(stand.current(&second).unwrap().is_some());
    }

    // Between stage and publish the caller writes the state: until then everything is as it was, and
    // when it cannot be written, it stays so.
    #[test]
    fn nothing_is_in_place_before_publish() {
        let stand = Stand::new("stage");
        let (_, first) = stand.issue(false, 1001);
        let staged = stand.run(|files| files.stage(IID, &drawn(true).0, 1001)).unwrap();
        assert_eq!(stand.names(), ["bootstrap", "bootstrap.tmp", "bot_token.tmp"]);
        assert_eq!((mode(&stand.at("bootstrap.tmp")), mode(&stand.at("bot_token.tmp"))), (0o400, 0o400));
        assert!(stand.current(&first).unwrap().is_some());
        drop(staged);
        assert_eq!(stand.names(), ["bootstrap"]);
        assert!(stand.current(&first).unwrap().is_some());
    }

    #[test]
    fn a_user_no_file_can_be_given_to_changes_nothing() {
        let stand = Stand::new("give");
        let (_, first) = stand.issue(true, 1001);
        let refuse = |_: &File, _: u32| Err(io::Error::from(Errno::INVAL));
        let e = format!("{:#}", Files::of(&stand.all(), &refuse).stage(IID, &drawn(true).0, 70002).err().unwrap());
        assert!(e.contains("/mikan-addons/own-bot/bootstrap for the user 70002: Invalid argument"), "{e}");
        assert_eq!(stand.names(), ["bootstrap", "bot_token"]);
        assert!(stand.current(&first).unwrap().is_some());
    }

    #[test]
    fn a_command_cut_short_is_in_nobodys_way() {
        let stand = Stand::new("cut");
        let _ = stand.issue(false, 1001);
        fs::write(stand.at("bootstrap.tmp"), "mab_half").unwrap();
        fs::write(stand.at("bot_token.tmp"), "0:mbt_half").unwrap();
        let (_, entry) = stand.issue(false, 1001);
        assert_eq!(stand.names(), ["bootstrap"]);
        assert!(stand.current(&entry).unwrap().is_some());
    }

    type Plant = fn(target: &Path, at: &Path);

    /// What may be at a name of a file and is none of mikan's.
    const PLANTS: [(&str, Plant); 5] = [
        ("a link", |target, at| symlink(target, at).unwrap()),
        ("a link that leads nowhere", |target, at| symlink(target.with_extension("none"), at).unwrap()),
        ("a hard link", |target, at| fs::hard_link(target, at).unwrap()),
        ("a directory", |_, at| {
            fs::create_dir(at).unwrap();
            fs::write(at.join("kept"), "x").unwrap();
        }),
        ("a FIFO", |_, at| {
            rustix::fs::mknodat(rustix::fs::CWD, at, rustix::fs::FileType::Fifo, Mode::from_raw_mode(0o600), 0).unwrap();
        }),
    ];

    /// All there is to see of a file: what is in it, whose it is, and when anybody last touched it.
    fn seen(path: &Path) -> (Vec<u8>, u32, u32, u64, i64, i64) {
        let meta = fs::metadata(path).unwrap();
        (fs::read(path).unwrap(), meta.mode(), meta.uid(), meta.nlink(), meta.ctime(), meta.ctime_nsec())
    }

    #[test]
    fn what_mikan_did_not_put_there_is_refused_and_left() {
        for (what, plant) in PLANTS {
            for name in ["bootstrap", "bootstrap.tmp", "bot_token", "bot_token.tmp"] {
                let stand = Stand::new("plant");
                let (_, entry) = stand.issue(true, 1001);
                stand.given.borrow_mut().clear();
                let target = stand.root.join("shadow");
                fs::write(&target, "root:secret").unwrap();
                let at = stand.at(name);
                let _ = fs::remove_file(&at);
                plant(&target, &at);
                let (before, names, inode) = (seen(&target), stand.names(), fs::symlink_metadata(&at).unwrap().ino());
                for holder in [true, false] {
                    let e = stand.run(|files| files.stage(IID, &drawn(holder).0, 1002)).err().unwrap_or_else(|| panic!("{what} at {name}"));
                    assert!(e.to_string().contains(at.to_str().unwrap()), "{what} at {name}: {e}");
                }
                if !name.ends_with(".tmp") {
                    assert!(stand.current(&entry).is_err(), "{what} at {name} is read");
                }
                assert_eq!((seen(&target), stand.names()), (before, names), "{what} at {name}");
                assert_eq!(fs::symlink_metadata(&at).unwrap().ino(), inode, "{what} at {name} is another one");
                assert!(stand.given.borrow().is_empty(), "{what} at {name}: {:?} is given away", stand.given.borrow());
                assert!(what != "a directory" || at.join("kept").exists(), "{name}");
            }
        }
    }

    #[test]
    fn the_directories_are_no_links_either() {
        for (what, plant) in PLANTS {
            if what == "a directory" {
                continue;
            }
            for of_iid in [true, false] {
                let stand = Stand::new("dirs");
                let elsewhere = stand.root.join("elsewhere");
                fs::create_dir(&elsewhere).unwrap();
                fs::set_permissions(&elsewhere, Permissions::from_mode(0o700)).unwrap();
                fs::write(stand.root.join("shadow"), "root:secret").unwrap();
                let target = if what == "a link" { elsewhere.clone() } else { stand.root.join("shadow") };
                if of_iid {
                    fs::create_dir(stand.all()).unwrap();
                }
                plant(&target, &if of_iid { stand.all().join(IID) } else { stand.all() });
                let before = seen(&stand.root.join("shadow"));
                assert!(stand.run(|files| files.stage(IID, &drawn(true).0, 1001)).is_err(), "{what}, {of_iid}");
                assert!(stand.current(&drawn(true).1).is_err(), "{what}, {of_iid}");
                assert_eq!(seen(&stand.root.join("shadow")), before);
                assert_eq!((mode(&elsewhere), fs::read_dir(&elsewhere).unwrap().count()), (0o700, 0), "{what}, {of_iid}");
                assert!(stand.given.borrow().is_empty());
            }
        }
    }

    // The files are of this epoch only when each has the token whose hash the state has. A reader
    // may write into its own file, and a bot token may be missing or one too many.
    #[test]
    fn files_that_are_not_of_this_epoch() {
        let stand = Stand::new("current");
        let (_, entry) = drawn(true);
        assert!(stand.current(&entry).unwrap().is_none(), "no directory at all");
        let (tokens, entry) = stand.issue(true, 1001);
        let same = stand.current(&entry).unwrap().unwrap();
        assert_eq!(same.bootstrap.as_bytes(), tokens.bootstrap.as_bytes());
        assert_eq!(same.bot.unwrap().as_bytes(), tokens.bot.unwrap().as_bytes());

        let without_bot = StateInstall { bot_token_sha256: String::new(), ..entry.clone() };
        assert!(!stand.current(&without_bot).unwrap().unwrap().of_holder(), "a file the state does not know is nobody's token");
        let none = StateInstall { bootstrap_sha256: String::new(), ..without_bot };
        assert!(stand.current(&none).unwrap().is_none(), "an installation without tokens has none");

        for name in NAMES {
            let text = fs::read(stand.at(name)).unwrap();
            for other in [Vec::new(), text[1..].to_vec(), [&text[..], b"\n"].concat(), vec![0xff; 49], vec![b'x'; 1 << 20]] {
                fs::set_permissions(stand.at(name), Permissions::from_mode(0o600)).unwrap();
                fs::write(stand.at(name), &other).unwrap();
                assert!(stand.current(&entry).unwrap().is_none(), "{name} of {} bytes", other.len());
            }
            fs::remove_file(stand.at(name)).unwrap();
            assert!(stand.current(&entry).unwrap().is_none(), "no {name}");
            fs::write(stand.at(name), &text).unwrap();
            assert!(stand.current(&entry).unwrap().is_some());
        }
    }

    #[test]
    fn a_removed_installation_leaves_no_file() {
        let stand = Stand::new("remove");
        stand.run(|files| files.remove(IID)).unwrap();
        let _ = stand.issue(true, 1001);
        let neighbour = stand.all().join("crm");
        fs::create_dir(&neighbour).unwrap();
        fs::write(neighbour.join("bootstrap"), "x").unwrap();
        for _ in 0..2 {
            stand.run(|files| files.remove(IID)).unwrap();
            assert!(!stand.at("").exists() && neighbour.join("bootstrap").exists());
        }
        symlink(&neighbour, stand.all().join(IID)).unwrap();
        stand.run(|files| files.remove(IID)).unwrap();
        assert!(
            fs::symlink_metadata(stand.all().join(IID)).is_err() && neighbour.join("bootstrap").exists(),
            "the link goes, not what it leads to"
        );
        for bad in ["", ".", "..", "a/b"] {
            assert!(stand.run(|files| files.remove(bad)).is_err(), "{bad:?}");
        }
        assert!(neighbour.join("bootstrap").exists());
    }
}
