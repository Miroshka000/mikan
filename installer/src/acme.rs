//! Let's Encrypt behind a web server. The panel answers the HTTP-01 challenge of its
//! domain on port 80; when nginx or Caddy holds that port, the panel answers on a local
//! port instead (MIKAN_ACME_LISTEN) and the web server passes the challenge there. With
//! the admin's consent the installer adds that rule itself: the config is backed up, the
//! web server tests it, and a reload follows only a passed test. Anything else puts the old
//! config back and leaves the rule for the admin to add, shown on the finish screen.

use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::MetadataExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{SystemTime, UNIX_EPOCH};

use anyhow::{Context, Result};

use crate::config;
use crate::signals;
use crate::system::{self, Proto};

mod caddy;
#[cfg(test)]
mod fake;
mod nginx;

use caddy::{caddy, caddy_site, caddyfile};
use nginx::{nginx, nginx_server};

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Front {
    Nginx,
    Caddy,
}

impl Front {
    pub fn name(self) -> &'static str {
        match self {
            Front::Nginx => "nginx",
            Front::Caddy => "Caddy",
        }
    }

    pub fn from_process(name: &str) -> Option<Self> {
        match name {
            "nginx" => Some(Front::Nginx),
            "caddy" => Some(Front::Caddy),
            _ => None,
        }
    }
}

/// The web server on port 80 the installer can pass the challenge through; None when the
/// port is free or something else holds it.
pub fn front() -> Option<Front> {
    system::port_owner(80, Proto::Tcp).and_then(|who| Front::from_process(&who))
}

/// The local port the panel answers the challenge on: the first free one from 18080.
pub fn free_port() -> u16 {
    system::free_tcp_port(18080..18180).unwrap_or(18080)
}

/// What MIKAN_ACME_LISTEN is set to for port.
pub fn listen(port: u16) -> String {
    format!("127.0.0.1:{port}")
}

/// The port of a MIKAN_ACME_LISTEN value the installer wrote.
pub fn listen_port(value: &str) -> Option<u16> {
    value.strip_prefix("127.0.0.1:")?.parse().ok()
}

/// What `mikan cert proxy` does about port 80 on an installed panel or node.
#[derive(Debug, PartialEq, Eq)]
pub enum Port80 {
    /// Port 80 is mikan's: free between challenges, or mikan's own. A MIKAN_ACME_LISTEN
    /// left from a web server that has gone goes too (drop).
    Own { drop: bool },
    /// nginx or Caddy holds it: the rule passes the challenge to mikan on port.
    Front(Front, u16),
    /// Something mikan cannot configure holds it.
    Other(String),
}

/// What to do about port 80, from who holds it (`ss`), MIKAN_ACME_LISTEN in config.json and a
/// free local port for a new rule. A port chosen before is kept: a rule may point there.
pub fn port80(owner: Option<&str>, listen: Option<&str>, free: impl FnOnce() -> u16) -> Port80 {
    let set = listen.map(str::trim).filter(|l| !l.is_empty() && *l != ":80");
    match owner {
        None | Some("mikan" | "mikan-node") => Port80::Own { drop: set.is_some() },
        Some(who) => match Front::from_process(who) {
            Some(front) => Port80::Front(front, set.and_then(listen_port).unwrap_or_else(free)),
            None => Port80::Other(who.to_owned()),
        },
    }
}

/// What to add by hand when the admin keeps the web server's config to themselves: the
/// block, where it goes, and the setting of config.json that makes mikan answer behind it.
pub fn manual_text(front: Front, domain: &str, port: u16) -> String {
    let (place, block) = match front {
        Front::Nginx => (
            "as a new file in nginx's config (conf.d or sites-enabled), then: nginx -t && nginx -s reload",
            nginx_server(domain, port, false),
        ),
        Front::Caddy => ("at the end of the Caddyfile, then: caddy reload", caddy_site(domain, port)),
    };
    format!(
        "Add this {place}

{block}
Then set \"MIKAN_ACME_LISTEN\": \"{}\" in {}/config.json and run: mikan restart",
        listen(port),
        crate::DIR
    )
}

/// What became of the rule.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Report {
    /// Who holds port 80: nginx, Caddy or the process ss names.
    pub front: String,
    /// The file the rule went into, live after a reload.
    pub added: Option<PathBuf>,
    /// What is left for the admin.
    pub manual: Option<Manual>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Manual {
    /// Why the installer did not add it.
    pub why: String,
    /// Where it goes, as the end of "Add this …".
    pub place: String,
    pub snippet: String,
}

impl Report {
    /// Port 80 held by something the installer does not know how to configure.
    pub fn other(who: &str) -> Self {
        Report {
            front: who.to_owned(),
            added: None,
            manual: Some(Manual {
                why: format!("port 80 is taken ({who}), and Let's Encrypt checks the domain there"),
                place: String::new(),
                snippet: String::new(),
            }),
        }
    }

    /// One line for the install's step.
    pub fn note(&self) -> String {
        match (&self.added, &self.manual) {
            (Some(file), _) => format!("{} passes Let's Encrypt to mikan ({})", self.front, file.display()),
            _ if self.front_known() => format!("{} holds port 80: add its rule for Let's Encrypt (shown at the end)", self.front),
            _ => format!("port 80 is taken ({}): no Let's Encrypt until it is free", self.front),
        }
    }

    fn front_known(&self) -> bool {
        matches!(self.front.as_str(), "nginx" | "Caddy")
    }

    /// What the admin reads in the terminal after the install; None when nothing is left.
    pub fn text(&self) -> Option<String> {
        let m = self.manual.as_ref()?;
        if !self.front_known() {
            return Some(format!(
                "Let's Encrypt: {}. Free port 80 and mikan gets its certificate by itself: it tries again on its own. Until then it works with a self-signed certificate.",
                m.why
            ));
        }
        Some(format!(
            "Let's Encrypt: {}. Add this {}, then reload {}:\n\n{}\nUntil then mikan works with a self-signed certificate; it tries again by itself.",
            m.why, m.place, self.front, m.snippet
        ))
    }
}

/// Runs a command: its stdout when it succeeds, its output and errors when it does not.
pub trait Run {
    fn run(&mut self, cmd: &str, args: &[&str]) -> Result<String, String>;
}

/// The commands of this server.
pub struct Host;

impl Run for Host {
    fn run(&mut self, cmd: &str, args: &[&str]) -> Result<String, String> {
        match Command::new(cmd).args(args).stdin(Stdio::null()).output() {
            Ok(o) if o.status.success() => Ok(String::from_utf8_lossy(&o.stdout).into_owned()),
            Ok(o) => {
                let text = format!("{}{}", String::from_utf8_lossy(&o.stderr), String::from_utf8_lossy(&o.stdout));
                Err(text.trim().to_owned())
            }
            Err(e) => Err(format!("{cmd}: {e}")),
        }
    }
}

/// Passes the challenge for domain to the local port through front; changes nothing
/// without consent.
pub fn setup(front: Front, domain: &str, port: u16, consent: bool) -> Report {
    // A change is written, tested, then reloaded or taken out: an untested rule must not
    // stay behind. Here and not around the write alone, so the tests of nginx() and caddy()
    // leave the process's signals be.
    let _critical = signals::critical();
    match front {
        Front::Nginx => nginx(&mut Host, domain, port, consent),
        Front::Caddy => caddy(&mut Host, domain, port, consent, caddyfile()),
    }
}

/// The last line of a command's complaint, short enough for a note.
fn short(e: &str) -> String {
    system::last_line(e).unwrap_or_default().chars().take(160).collect()
}

/// A file the admin's web server reads, replaced (or added where there was none); undo puts
/// back what was there (or takes the new file away). Each write replaces the whole file at
/// once (config::write_as): one cut short by a full disk leaves the old file as it was,
/// where a write in place would leave half a config for the next reload or reboot.
struct Change {
    path: PathBuf,
    backup: PathBuf,
    /// What was there, with its mode and owner (uid, gid).
    before: Option<(Vec<u8>, u32, (u32, u32))>,
}

impl Change {
    /// Writes text to path, with the mode and owner of what was there; that is copied to
    /// backup first, readable by no more people than the original (a Caddyfile may hold DNS
    /// tokens or password hashes). A link stays a link: the file it leads to is replaced.
    fn write(path: &Path, text: &str, backup: &Path) -> Result<Change> {
        let path = fs::canonicalize(path).unwrap_or_else(|_| path.to_owned());
        let before = match fs::metadata(&path) {
            Ok(m) => Some((fs::read(&path).with_context(|| format!("read {}", path.display()))?, m.mode() & 0o777, (m.uid(), m.gid()))),
            Err(e) if e.kind() == ErrorKind::NotFound => None,
            Err(e) => return Err(e).with_context(|| format!("read {}", path.display())),
        };
        let (mode, owner) = match &before {
            Some((data, mode, owner)) => {
                config::write_as(backup, data, *mode, None)?;
                (*mode, Some(*owner))
            }
            None => (0o644, None),
        };
        config::write_as(&path, text.as_bytes(), mode, owner)?;
        Ok(Change { path, backup: backup.to_owned(), before })
    }

    /// Puts back what was there, or removes the file that was not; the error says what the
    /// admin has to do then.
    fn undo(self) -> Result<()> {
        match &self.before {
            Some((data, mode, owner)) => config::write_as(&self.path, data, *mode, Some(*owner))
                .with_context(|| format!("the old file is in {}", self.backup.display())),
            None => fs::remove_file(&self.path).with_context(|| format!("remove {} by hand", self.path.display())),
        }
    }
}

/// why, and that change was taken out again (what names it), or that taking it out failed.
fn taken_out(change: Change, why: String, what: &str) -> String {
    match change.undo() {
        Ok(()) => format!("{why}, so {what} was taken out again"),
        Err(e) => format!("{why}, and taking {what} out again failed: {e:#}"),
    }
}

fn stamp() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_secs()).unwrap_or(0)
}

/// Reloads a web server: through systemd when it runs the unit, else by its own command.
fn reload(run: &mut dyn Run, unit: &str, own: &[&str]) -> Result<(), String> {
    if run.run("systemctl", &["is-active", "--quiet", unit]).is_ok() {
        return run.run("systemctl", &["reload", unit]).map(drop);
    }
    run.run(own[0], &own[1..]).map(drop)
}

// ---- nginx ----

/// Whether an nginx server_name covers domain: the name itself, `*.example.com` or
/// `.example.com`. Regular expressions are not read.
fn name_covers(name: &str, domain: &str) -> bool {
    if let Some(rest) = name.strip_prefix("*.") {
        return domain.strip_suffix(rest).is_some_and(|head| head.ends_with('.') && head.len() > 1);
    }
    if let Some(rest) = name.strip_prefix('.') {
        return domain == rest || domain.ends_with(&format!(".{rest}"));
    }
    name == domain
}

#[cfg(test)]
mod tests {
    use super::fake::Fake;
    use super::*;
    use crate::testdir::tmpdir;

    // `mikan cert proxy` on a node or a panel: who holds port 80 decides, and a port chosen
    // before stays (the web server's rule points there).
    #[test]
    fn port80_is_decided_by_its_holder() {
        assert_eq!(port80(None, None, || 18080), Port80::Own { drop: false });
        assert_eq!(port80(Some("mikan-node"), Some(":80"), || 18080), Port80::Own { drop: false });
        assert_eq!(port80(None, Some("127.0.0.1:18081"), || 18080), Port80::Own { drop: true }, "the web server has gone");
        assert_eq!(port80(Some("nginx"), None, || 18085), Port80::Front(Front::Nginx, 18085));
        assert_eq!(port80(Some("nginx"), Some("127.0.0.1:18081"), || 18085), Port80::Front(Front::Nginx, 18081));
        assert_eq!(port80(Some("caddy"), None, || 18080), Port80::Front(Front::Caddy, 18080));
        assert_eq!(port80(Some("apache2"), None, || 18080), Port80::Other("apache2".into()));
    }

    #[test]
    fn the_manual_rule_names_the_port_and_the_setting() {
        let text = manual_text(Front::Nginx, "node.example.com", 18080);
        assert!(text.contains("server_name node.example.com;") && text.contains("proxy_pass http://127.0.0.1:18080;"), "{text}");
        assert!(text.contains("\"MIKAN_ACME_LISTEN\": \"127.0.0.1:18080\" in /opt/mikan/config.json"), "{text}");
        let text = manual_text(Front::Caddy, "node.example.com", 18080);
        assert!(text.contains("http://node.example.com {") && text.contains("reverse_proxy 127.0.0.1:18080"), "{text}");
    }

    // The admin's file is replaced whole, never written over in place: a reader of the old
    // file still sees it whole (as the file would stay after a write cut short by a full
    // disk). Its mode stays, a link stays a link, and undo puts the old text back.
    #[test]
    fn a_change_replaces_the_file_whole() {
        use std::io::Read;
        use std::os::unix::fs::{PermissionsExt, symlink};
        let d = tmpdir("whole");
        let real = d.join("Caddyfile.real");
        fs::write(&real, "old site\n").unwrap();
        fs::set_permissions(&real, fs::Permissions::from_mode(0o640)).unwrap();
        let link = d.join("Caddyfile");
        symlink(&real, &link).unwrap();
        let mut held = fs::File::open(&real).unwrap();
        let change = Change::write(&link, "new site\n", &d.join("Caddyfile.bak")).unwrap();
        let mut seen = String::new();
        held.read_to_string(&mut seen).unwrap();
        assert_eq!(seen, "old site\n", "the old file was not written over");
        assert!(fs::symlink_metadata(&link).unwrap().file_type().is_symlink(), "the link stays a link");
        assert_eq!(fs::read_to_string(&link).unwrap(), "new site\n");
        assert_eq!(fs::metadata(&real).unwrap().permissions().mode() & 0o777, 0o640);
        assert_eq!(fs::read_to_string(d.join("Caddyfile.bak")).unwrap(), "old site\n");
        assert_eq!(fs::metadata(d.join("Caddyfile.bak")).unwrap().permissions().mode() & 0o777, 0o640);
        change.undo().unwrap();
        assert_eq!(fs::read_to_string(&link).unwrap(), "old site\n");
        assert_eq!(fs::metadata(&real).unwrap().permissions().mode() & 0o777, 0o640);
        assert!(fs::symlink_metadata(&link).unwrap().file_type().is_symlink());
        // A new file goes away again.
        let new = d.join("conf.d-mikan.conf");
        Change::write(&new, "server {}\n", &d.join("new.bak")).unwrap().undo().unwrap();
        assert!(!new.exists() && !d.join("new.bak").exists());
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn what_the_admin_reads() {
        let r = Report::other("apache2");
        assert!(r.note().contains("port 80 is taken (apache2)"));
        assert!(r.text().unwrap().contains("Free port 80"));
        let m = nginx(&mut Fake::default(), "vpn.example.com", 18081, false);
        let text = m.text().unwrap();
        assert!(text.contains("Add this as a new file in nginx's config") && text.contains("then reload nginx:"), "{text}");
        assert!(!text.contains('—'));
        assert_eq!(listen(18081), "127.0.0.1:18081");
        assert_eq!(listen_port("127.0.0.1:18081"), Some(18081));
        assert_eq!(listen_port(":80"), None);
    }
}
