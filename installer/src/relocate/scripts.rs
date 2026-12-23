//! The shell lines a move runs on the new server, and what the admin runs by hand when a step
//! fails: every value in them quoted for sh, each script parsed by sh in the tests.

use super::{ADDONS_COMPOSE, Plan, REMOTE_BACKUPS, Step, UPDATE_TIMER};
use crate::DIR;
use crate::release::REPO;

/// Whether name is one of the archives a backup makes: it goes into a shell line.
pub(super) fn valid_backup_name(name: &str) -> bool {
    name.ends_with(".tar.gz")
        && !name.starts_with(['.', '-'])
        && name.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_'))
}

/// s in single quotes, for sh.
fn quote(s: &str) -> String {
    format!("'{}'", s.replace('\'', r"'\''"))
}

/// A script for the new server's sh, as root: through sudo when the user is not.
pub(super) fn as_root(sudo: bool, script: &str) -> String {
    if sudo { format!("sudo -n sh -c {}", quote(script)) } else { format!("sh -c {}", quote(script)) }
}

/// The release of the panel installed on the new server, as `version=X` (config.json, or
/// the .env of an older one).
pub(super) const VERSION_PROBE: &str = "sed -n 's/^ *\"MIKAN_VERSION\": *\"\\([^\"]*\\)\".*/version=\\1/p' /opt/mikan/config.json 2>/dev/null; \
sed -n 's/^MIKAN_VERSION=\\(.*\\)/version=\\1/p' /opt/mikan/.env 2>/dev/null; true";

/// What the check reads on the new server: one word a line, and its panel's release.
pub(super) fn probe_script() -> String {
    format!(
        "if [ -e /opt/mikan/config.json ] || [ -e /opt/mikan/.env ]; then echo installed; fi; \
if grep -qs '\"MIKAN_MODE\": *\"node\"' /opt/mikan/config.json || grep -qs '^MIKAN_MODE=node' /opt/mikan/.env; then echo node; fi; \
command -v curl >/dev/null 2>&1 || echo no-curl; {VERSION_PROBE}"
    )
}

/// Takes the backup on stdin into the new server's backups, private: it is checked against
/// want (its sha256 here) before it takes its name, and removed when it differs.
pub(super) fn copy_script(name: &str, want: &str) -> String {
    copy_script_in(REMOTE_BACKUPS, name, want)
}

fn copy_script_in(dir: &str, name: &str, want: &str) -> String {
    let part = format!("{dir}/.{name}.part");
    format!(
        "umask 077 && mkdir -p {dir} && {{ cat > {part} || {{ rm -f {part}; exit 1; }}; }} && \
if [ \"$(sha256sum {part} | cut -d' ' -f1)\" = {want} ]; then mv -f {part} {dir}/{name} && echo copy-ok; else rm -f {part}; echo copy-damaged; fi"
    )
}

#[derive(Debug, Default, PartialEq)]
pub(super) struct Probe {
    pub(super) installed: bool,
    pub(super) node: bool,
    pub(super) curl: bool,
    /// The release of the mikan installed there.
    pub(super) version: Option<String>,
}

pub(super) fn parse_probe(out: &str) -> Probe {
    let has = |w: &str| out.lines().any(|l| l.trim() == w);
    Probe { installed: has("installed"), node: has("node"), curl: !has("no-curl"), version: parse_version(out) }
}

pub(super) fn parse_version(out: &str) -> Option<String> {
    out.lines().find_map(|l| l.trim().strip_prefix("version=")).map(str::to_owned).filter(|v| !v.is_empty())
}

impl Plan {
    pub(super) fn install_flags(&self) -> String {
        let mut f = format!("--yes --port {}", self.panel_port);
        if !self.firewall {
            f.push_str(" --no-firewall");
        }
        if self.alone {
            f.push_str(" --panel-only");
        }
        f
    }

    /// The one-line install with this panel's port, as root.
    pub(super) fn install_script(&self) -> String {
        format!(
            "f=$(mktemp) && curl -fsSL --proto '=https' https://github.com/{REPO}/releases/latest/download/install.sh -o \"$f\" && bash \"$f\" {}; s=$?; rm -f \"$f\"; exit $s",
            self.install_flags()
        )
    }

    /// What the new server's ufw opens: the panel's port always (an install over a mikan
    /// that was there keeps its old port, and the restore brings this one), then the rest.
    pub(super) fn ufw_rules(&self) -> Vec<String> {
        let panel = format!("{}/tcp", self.panel_port);
        let rest = self.rules.iter().filter(|x| **x != panel).cloned();
        std::iter::once(panel.clone()).chain(rest).collect()
    }

    pub(super) fn ufw_script(&self) -> String {
        let allow: Vec<String> = self.ufw_rules().iter().map(|r| format!("ufw allow {r} >/dev/null")).collect();
        format!("if ufw status 2>/dev/null | grep -q 'Status: active'; then {} && echo ufw-on; else echo ufw-off; fi", allow.join(" && "))
    }

    /// The step as commands to run by hand. sudo: the user there is not root; copied: the
    /// backup is on the new server already.
    pub(super) fn by_hand(&self, step: Step, name: Option<&str>, sudo: bool, copied: bool) -> Vec<String> {
        let file = name.unwrap_or("<the backup>");
        let su = if sudo { "sudo " } else { "" };
        let on_new = |c: &str| format!("on the new server ({}): {c}", self.ssh_hint());
        match step {
            Step::Check => vec![self.ssh_hint()],
            Step::Backup => vec!["mikan backup".into()],
            Step::Install => vec![on_new(&format!(
                "curl -fsSL https://github.com/{REPO}/releases/latest/download/install.sh | {su}bash -s -- {}",
                self.install_flags()
            ))],
            Step::Copy => {
                let port = self.ssh_port.map(|p| format!("-P {p} ")).unwrap_or_default();
                // scp reads the colon of an IPv6 address as the path's.
                let to = match self.target.rsplit_once('@') {
                    Some((u, h)) if h.contains(':') => format!("{u}@[{h}]"),
                    None if self.target.contains(':') => format!("[{}]", self.target),
                    _ => self.target.clone(),
                };
                vec![format!("scp {port}{DIR}/backups/{file} {to}:")]
            }
            Step::Restore if copied => vec![on_new(&format!("{su}mikan restore {REMOTE_BACKUPS}/{file}"))],
            Step::Restore => vec![on_new(&format!("{su}mikan restore ~/{file}"))],
            Step::Firewall => vec![on_new(&self.ufw_rules().iter().map(|r| format!("{su}ufw allow {r}")).collect::<Vec<_>>().join("; "))],
            Step::StopOld => {
                let v3_off = self.addons_v3.then(|| "mikan addon v3 off".to_owned());
                let rest = [
                    format!("[ -e {ADDONS_COMPOSE} ] && docker compose -p mikan-addons -f {ADDONS_COMPOSE} down"),
                    format!("docker compose --project-directory {DIR} stop"),
                    format!("systemctl disable --now {UPDATE_TIMER}"),
                ];
                v3_off.into_iter().chain(rest).collect()
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::release;
    use crate::testdir::tmpdir;
    use std::process::{Command, Stdio};

    #[test]
    fn quoting_for_sh() {
        assert_eq!(quote("a b"), "'a b'");
        assert_eq!(quote("it's"), r"'it'\''s'");
        assert_eq!(as_root(false, "id"), "sh -c 'id'");
        assert_eq!(as_root(true, "echo 'x'"), r"sudo -n sh -c 'echo '\''x'\'''");
        assert!(valid_backup_name("mikan-20261028-101500.tar.gz"));
        assert!(!valid_backup_name("x;reboot.tar.gz") && !valid_backup_name(".x.tar.gz") && !valid_backup_name("mikan.tar"));
    }

    /// The version probe reads what a server's settings say, in either form.
    #[test]
    fn the_version_probe_reads_the_settings() {
        let d = tmpdir("version");
        let script = VERSION_PROBE.replace("/opt/mikan", d.to_str().unwrap());
        let run = || String::from_utf8(Command::new("sh").args(["-c", &script]).output().unwrap().stdout).unwrap();
        assert_eq!(parse_version(&run()), None);
        std::fs::write(
            d.join("config.json"),
            "{\n  \"MIKAN_MODE\": \"panel\",\n  \"MIKAN_VERSION\": \"0.5.2.1-rc.2\",\n  \"PANEL_PORT\": \"1\"\n}\n",
        )
        .unwrap();
        assert_eq!(parse_version(&run()).as_deref(), Some("0.5.2.1-rc.2"));
        std::fs::remove_file(d.join("config.json")).unwrap();
        std::fs::write(d.join(".env"), "PANEL_PORT=1\nMIKAN_VERSION=0.4.9\n").unwrap();
        assert_eq!(parse_version(&run()).as_deref(), Some("0.4.9"));
        let _ = std::fs::remove_dir_all(&d);
    }

    /// The copy takes its name only when its sha256 is the one sent along, and a damaged one
    /// leaves nothing behind.
    #[test]
    fn the_copy_is_checked_before_it_takes_its_name() {
        let d = tmpdir("copy");
        let dir = d.join("backups");
        let data = b"the archive";
        let want = release::sha256_hex(data);
        let copy = |want: &str| {
            let mut c = Command::new("sh")
                .args(["-c", &copy_script_in(dir.to_str().unwrap(), "mikan-1.tar.gz", want)])
                .stdin(Stdio::piped())
                .stdout(Stdio::piped())
                .spawn()
                .unwrap();
            std::io::Write::write_all(&mut c.stdin.take().unwrap(), data).unwrap();
            String::from_utf8(c.wait_with_output().unwrap().stdout).unwrap()
        };
        let left = || std::fs::read_dir(&dir).unwrap().map(|e| e.unwrap().file_name().into_string().unwrap()).collect::<Vec<_>>();
        assert_eq!(copy(&"0".repeat(64)).trim(), "copy-damaged");
        assert!(left().is_empty(), "a damaged copy is removed: {:?}", left());
        assert_eq!(copy(&want).trim(), "copy-ok");
        assert_eq!(left(), ["mikan-1.tar.gz"]);
        assert_eq!(std::fs::read(dir.join("mikan-1.tar.gz")).unwrap(), data);
        let _ = std::fs::remove_dir_all(&d);
    }

    #[test]
    fn the_probe() {
        assert_eq!(parse_probe(""), Probe { installed: false, node: false, curl: true, version: None });
        assert_eq!(
            parse_probe("installed\nnode\nno-curl\nversion=0.5.2.0\n"),
            Probe { installed: true, node: true, curl: false, version: Some("0.5.2.0".into()) }
        );
        assert_eq!(parse_probe("version=\n").version, None);
    }
}
