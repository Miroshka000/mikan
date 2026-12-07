//! Docker Engine from Docker's apt repository, the way docs.docker.com installs it on Ubuntu
//! and Debian. The repository's key is taken only when it is the one key in its file and has
//! the fingerprint Docker publishes, and apt checks every package against that key alone
//! (signed-by). Nothing is downloaded and run as a script: on any other system the admin
//! installs Docker Engine with compose v2 and runs the installer again.

use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail};

use crate::scratch::Scratch;
use crate::system::Os;

/// Docker's release key (docs.docker.com/engine/install/ubuntu).
const FINGERPRINT: &str = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88";

/// Where Docker's docs and get.docker.com put the key and the repository: an entry either
/// made before names the same key file, and apt refuses one source with two keys.
const KEYRING: &str = "/etc/apt/keyrings/docker.asc";
const SOURCES: &str = "/etc/apt/sources.list.d/docker.list";

/// The key is about 4 KB.
const KEY_LIMIT: u64 = 64 << 10;

/// What docs.docker.com installs; the engine, its command and compose v2 are what mikan runs.
const PACKAGES: [&str; 5] = ["docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"];

/// apt that prints nothing for this long has lost its connection.
const APT_IDLE: Duration = Duration::from_secs(15 * 60);

/// What the admin does where the installer does not set Docker up.
pub const BY_HAND: &str = "install Docker Engine with compose v2 (docs.docker.com/engine/install) and run the installer again";

/// Docker's repository for a system: its directory below download.docker.com/linux and the
/// release's code name.
#[derive(Debug, PartialEq, Eq)]
pub struct Repo {
    distro: &'static str,
    suite: String,
}

impl Repo {
    /// The repository of Ubuntu's or Debian's release; None for any other system, or a
    /// release without a code name (Debian's sid).
    pub fn of(os: &Os) -> Option<Repo> {
        let distro = match os.id.as_str() {
            "ubuntu" => "ubuntu",
            "debian" => "debian",
            _ => return None,
        };
        let name = &os.codename;
        let plain = !name.is_empty() && name.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit());
        plain.then(|| Repo { distro, suite: name.clone() })
    }

    /// The repository of this server, when the installer sets Docker up on it.
    pub fn here() -> Option<Repo> {
        crate::system::os().as_ref().and_then(Repo::of)
    }

    fn url(&self) -> String {
        format!("https://download.docker.com/linux/{}", self.distro)
    }

    /// The repository's line in apt's sources, for dpkg's name of the architecture.
    fn sources(&self, arch: &str) -> String {
        format!("deb [arch={arch} signed-by={KEYRING}] {} {} stable\n", self.url(), self.suite)
    }
}

/// dpkg's name of this server's architecture, the two mikan runs on.
fn arch() -> Result<&'static str> {
    match std::env::consts::ARCH {
        "x86_64" => Ok("amd64"),
        "aarch64" => Ok("arm64"),
        other => bail!("Docker's repository is set up here for x86_64 and aarch64, not {other}: {BY_HAND}"),
    }
}

/// Installs Docker CE with compose v2 from repo; line gets apt's output. A repository apt
/// cannot use (a release Docker has no packages for yet) is taken out again.
pub fn install(repo: &Repo, mut line: impl FnMut(&str)) -> Result<()> {
    let arch = arch()?;
    apt(&["update"], &mut line)
        .context("apt-get update fails before Docker's repository is added: look at this system's apt sources and network")?;
    apt(&["install", "-y", "--no-install-recommends", "ca-certificates", "gpg"], &mut line)?;
    let key = crate::net::get(&format!("{}/gpg", repo.url()), KEY_LIMIT).context("download the key of Docker's repository")?;
    check_key(&key)?;
    let sources = repo.sources(arch);
    let files = [(Path::new(KEYRING), key.as_slice()), (Path::new(SOURCES), sources.as_bytes())];
    try_files(&files, || apt(&["update"], &mut line)).with_context(|| {
        format!("apt cannot use Docker's repository for {} {}, so it was taken out again; {BY_HAND}", repo.distro, repo.suite)
    })?;
    let mut args = vec!["install", "-y"];
    args.extend(PACKAGES);
    apt(&args, &mut line)
}

fn apt(args: &[&str], line: &mut dyn FnMut(&str)) -> Result<()> {
    let mut cmd = Command::new("apt-get");
    cmd.args(args).env("DEBIAN_FRONTEND", "noninteractive");
    crate::docker::stream_with(cmd, None, Some(APT_IDLE), line)
}

/// Refuses a key file that is not Docker's release key alone, as gpg reads it. gpg gets a
/// home of its own, as it makes a keyring there.
fn check_key(key: &[u8]) -> Result<()> {
    let home = Scratch::new(&std::env::temp_dir(), "mikan-gpg")?;
    let file = home.0.join("docker.asc");
    fs::write(&file, key).with_context(|| format!("write {}", file.display()))?;
    let out = Command::new("gpg")
        .arg("--batch")
        .arg("--homedir")
        .arg(&home.0)
        .args(["--with-colons", "--show-keys"])
        .arg(&file)
        .stdin(Stdio::null())
        .output()
        .context("run gpg")?;
    if !out.status.success() {
        let err = String::from_utf8_lossy(&out.stderr);
        bail!("gpg cannot read the key of Docker's repository: {}", err.lines().rev().find(|l| !l.trim().is_empty()).unwrap_or_default());
    }
    match only_fingerprint(&String::from_utf8_lossy(&out.stdout)) {
        Some(f) if f == FINGERPRINT => Ok(()),
        Some(f) => bail!("the key of Docker's repository is {f}, not Docker's {FINGERPRINT}: nothing was installed"),
        None => bail!("the key file of Docker's repository holds more than one key, or none: nothing was installed"),
    }
}

/// The fingerprint of the one key `gpg --with-colons --show-keys` lists; None when it lists
/// more than one (a key of somebody else's next to Docker's would be trusted as much) or none.
fn only_fingerprint(colons: &str) -> Option<&str> {
    let mut keys = 0;
    let mut first = None;
    for record in colons.lines().map(|l| l.split(':').collect::<Vec<_>>()) {
        match record[0] {
            "pub" => keys += 1,
            // the line after "pub" is its key's; the ones after "sub" are the subkeys'
            "fpr" if keys == 1 && first.is_none() => first = record.get(9).copied(),
            _ => {}
        }
    }
    if keys == 1 { first.filter(|f| !f.is_empty()) } else { None }
}

/// Writes the files for apt to read (0644), then runs check: when anything fails, each file
/// is put back as it was, or removed, so that what apt cannot use does not stay behind to
/// break the admin's next apt-get update.
fn try_files(files: &[(&Path, &[u8])], check: impl FnOnce() -> Result<()>) -> Result<()> {
    let before = files.iter().map(|(path, _)| was(path)).collect::<Result<Vec<_>>>()?;
    let result = files.iter().try_for_each(|(path, data)| write_public(path, data)).and_then(|()| check());
    let Err(mut failed) = result else { return Ok(()) };
    for ((path, _), old) in files.iter().zip(before) {
        if let Err(e) = put_back(path, old) {
            failed = failed.context(format!("{} could not be put back as it was: {e:#}", path.display()));
        }
    }
    Err(failed)
}

/// What is at path now, None when nothing is.
fn was(path: &Path) -> Result<Option<Vec<u8>>> {
    match fs::read(path) {
        Ok(data) => Ok(Some(data)),
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(None),
        Err(e) => Err(e).with_context(|| format!("read {}", path.display())),
    }
}

/// Puts back what was at path (was), or takes away what is there now.
fn put_back(path: &Path, old: Option<Vec<u8>>) -> Result<()> {
    match old {
        Some(data) => write_public(path, &data),
        None => match fs::remove_file(path) {
            Err(e) if e.kind() != ErrorKind::NotFound => Err(e).with_context(|| format!("remove {}", path.display())),
            _ => Ok(()),
        },
    }
}

/// A file root writes and apt reads: replaced at once, never through a link.
fn write_public(path: &Path, data: &[u8]) -> Result<()> {
    if let Some(dir) = path.parent() {
        fs::DirBuilder::new().recursive(true).mode(0o755).create(dir).with_context(|| format!("create {}", dir.display()))?;
    }
    crate::config::write_private(path, data)?;
    fs::set_permissions(path, fs::Permissions::from_mode(0o644)).with_context(|| format!("chmod {}", path.display()))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::system::parse_os_release;

    fn repo(os_release: &str) -> Option<Repo> {
        Repo::of(&parse_os_release(os_release).unwrap())
    }

    // Ubuntu and Debian get Docker's repository of their release; another system, one built
    // on them included, gets none and the admin installs Docker by hand.
    #[test]
    fn the_repository_follows_os_release() {
        let noble = repo(
            "PRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\nID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\nUBUNTU_CODENAME=noble\n",
        );
        assert_eq!(noble, Some(Repo { distro: "ubuntu", suite: "noble".into() }));
        assert_eq!(
            noble.unwrap().sources("amd64"),
            "deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu noble stable\n"
        );
        let jammy = repo("ID=ubuntu\nVERSION_ID=\"22.04\"\nVERSION_CODENAME=jammy\nUBUNTU_CODENAME=jammy\n").unwrap();
        assert_eq!((jammy.distro, jammy.suite.as_str()), ("ubuntu", "jammy"));
        let bookworm =
            repo("PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nID=debian\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\n").unwrap();
        assert_eq!(
            bookworm.sources("arm64"),
            format!("deb [arch=arm64 signed-by={KEYRING}] https://download.docker.com/linux/debian bookworm stable\n")
        );
        assert_eq!(repo("ID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n").unwrap().suite, "trixie");
        for other in [
            "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n",
            "ID=raspbian\nID_LIKE=debian\nVERSION_CODENAME=bookworm\n",
            "ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=\"9.4\"\n",
            "ID=fedora\nVERSION_ID=41\n",
            "ID=debian\nPRETTY_NAME=\"Debian GNU/Linux trixie/sid\"\n",
            "ID=ubuntu\nVERSION_CODENAME=\"noble main\"\n",
            "ID=ubuntu\nVERSION_CODENAME=no]ble\n",
        ] {
            assert_eq!(repo(other), None, "{other:?}");
        }
    }

    // gpg's listing of a key file: one key and its fingerprint, the subkeys' after it.
    #[test]
    fn one_key_and_its_fingerprint() {
        let docker = "pub:-:4096:1:8D81803C0EBFCD88:1487788586:::-:::escaESCA::::::23::0:\n\
                      fpr:::::::::9DC858229FC7DD38854AE2D88D81803C0EBFCD88:\n\
                      uid:-::::1487792064::B50C6A3598EE2C27B34302761B93B277BF674C93::Docker Release (CE deb) <docker@docker.com>::::::::::0:\n\
                      sub:-:4096:1:7EA0A9C3F273FCD8:1487788586::::::s::::::23:\n\
                      fpr:::::::::D3306A018370199E527AE7997EA0A9C3F273FCD8:\n";
        assert_eq!(only_fingerprint(docker), Some(FINGERPRINT));
        let two = format!(
            "{docker}pub:-:255:22:AAAAAAAAAAAAAAAA:1:::-:::scESC::::::23::0:\nfpr:::::::::0123456789ABCDEF0123456789ABCDEF01234567:\n"
        );
        assert_eq!(only_fingerprint(&two), None, "a second key");
        assert_eq!(only_fingerprint(""), None);
        assert_eq!(only_fingerprint("pub:-:4096:1:8D81803C0EBFCD88:1487788586:::-:::escaESCA::::::23::0:\n"), None, "no fingerprint");
    }

    // The real key as download.docker.com serves it passes, through gpg; the same key twice
    // in the file, or something that is no key, does not.
    #[test]
    fn dockers_key_is_checked_with_gpg() {
        let key = include_bytes!("../testdata/docker.asc");
        check_key(key).unwrap();
        let twice = [key.as_slice(), key.as_slice()].concat();
        assert!(check_key(&twice).unwrap_err().to_string().contains("more than one key"));
        assert!(check_key(b"<html>Not Found</html>").is_err());
    }

    // A repository apt cannot use goes again, and what was there before comes back as it was.
    #[test]
    fn what_apt_cannot_use_is_taken_out_again() {
        use std::os::unix::fs::MetadataExt;
        let d = std::env::temp_dir().join(format!("dockerrepo-files-{}", std::process::id()));
        let _ = fs::remove_dir_all(&d);
        let (key, list) = (d.join("keyrings/docker.asc"), d.join("sources.list.d/docker.list"));
        fs::create_dir_all(key.parent().unwrap()).unwrap();
        fs::write(&key, "the key that was there").unwrap();
        let files = [(key.as_path(), b"new key".as_slice()), (list.as_path(), b"deb new\n".as_slice())];
        let e = try_files(&files, || bail!("E: The repository does not have a Release file")).unwrap_err();
        assert!(e.to_string().contains("Release file"), "{e}");
        assert_eq!(fs::read_to_string(&key).unwrap(), "the key that was there");
        assert!(!list.exists(), "an entry that was not there before goes");
        try_files(&files, || Ok(())).unwrap();
        assert_eq!(fs::read(&list).unwrap(), b"deb new\n");
        for f in [&key, &list] {
            assert_eq!(fs::metadata(f).unwrap().mode() & 0o777, 0o644, "apt reads it");
        }
        fs::remove_dir_all(&d).unwrap();
    }
}
