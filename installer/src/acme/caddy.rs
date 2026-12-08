//! Caddy: its Caddyfile found from its command line, the site of the domain added as a block
//! mikan can find again, then validated and reloaded.

use std::fs;
use std::path::{Path, PathBuf};

use anyhow::Result;

use super::{Change, Manual, Report, Run, name_covers, reload, short, stamp, taken_out};

fn caddy_begin(domain: &str) -> String {
    format!("# mikan: Let's Encrypt checks {domain} here for the panel's certificate (written by the installer)")
}

fn caddy_end(domain: &str) -> String {
    format!("# mikan: end of {domain}")
}

/// A plain-HTTP site for domain: Caddy gets no certificate for it, so it does not compete
/// with the panel, and passes only the challenge on.
pub fn caddy_site(domain: &str, port: u16) -> String {
    format!(
        "http://{domain} {{\n\thandle /.well-known/acme-challenge/* {{\n\t\treverse_proxy 127.0.0.1:{port}\n\t}}\n\thandle {{\n\t\trespond 404\n\t}}\n}}\n"
    )
}

/// The site as the installer writes it: between lines that let a later run replace it.
fn caddy_block(domain: &str, port: u16) -> String {
    format!("{}\n{}{}\n", caddy_begin(domain), caddy_site(domain, port), caddy_end(domain))
}

/// The Caddyfile without the installer's earlier site for domain.
fn without_ours(text: &str, domain: &str) -> String {
    let (begin, end) = (caddy_begin(domain), caddy_end(domain));
    let mut out = String::new();
    let mut inside = false;
    for line in text.lines() {
        if line.trim() == begin {
            inside = true;
        } else if inside && line.trim() == end {
            inside = false;
        } else if !inside {
            out.push_str(line);
            out.push('\n');
        }
    }
    out
}

/// Whether a Caddyfile has a site for domain: an address of a top-level block, with or
/// without a scheme and a port, or a wildcard that covers it.
fn caddy_has_site(text: &str, domain: &str) -> bool {
    let mut depth = 0usize;
    for raw in text.lines() {
        let line = raw.split(" #").next().unwrap_or("").trim();
        if line.starts_with('#') || line.is_empty() {
            continue;
        }
        if depth == 0 && line.ends_with('{') && !line.starts_with('(') && !line.starts_with('&') {
            let addrs = line.trim_end_matches('{');
            for a in addrs.split([' ', ',', '\t']).filter(|a| !a.is_empty()) {
                let a = a.split("://").last().unwrap_or(a);
                let host = a.split('/').next().unwrap_or(a);
                let host = host.rsplit_once(':').map_or(host, |(h, p)| if p.bytes().all(|b| b.is_ascii_digit()) { h } else { host });
                if name_covers(&host.to_lowercase(), domain) {
                    return true;
                }
            }
        }
        depth = (depth + line.matches('{').count()).saturating_sub(line.matches('}').count());
    }
    false
}

/// Where Caddy's Caddyfile is, from the command line of the running caddy.
pub(super) fn caddyfile() -> Result<PathBuf, String> {
    let procs = fs::read_dir("/proc").map_err(|e| e.to_string())?;
    let found = procs.flatten().find_map(|e| {
        let pid: u32 = e.file_name().to_str()?.parse().ok()?;
        (fs::read_to_string(format!("/proc/{pid}/comm")).ok()?.trim() == "caddy").then_some(pid)
    });
    let Some(pid) = found else { return caddyfile_from(None, None, &|p| p.is_file()) };
    let cmdline = fs::read(format!("/proc/{pid}/cmdline")).unwrap_or_default();
    let args: Vec<String> = String::from_utf8_lossy(&cmdline).split('\0').filter(|a| !a.is_empty()).map(str::to_owned).collect();
    let cwd = fs::read_link(format!("/proc/{pid}/cwd")).ok();
    caddyfile_from(Some(&args), cwd.as_deref(), &|p| p.is_file())
}

const CADDYFILE: &str = "/etc/caddy/Caddyfile";

fn caddyfile_from(args: Option<&[String]>, cwd: Option<&Path>, exists: &dyn Fn(&Path) -> bool) -> Result<PathBuf, String> {
    let Some(args) = args else {
        return if exists(Path::new(CADDYFILE)) { Ok(CADDYFILE.into()) } else { Err(format!("no Caddyfile at {CADDYFILE}")) };
    };
    let flag = |name: &str| {
        args.iter().enumerate().find_map(|(i, a)| {
            let a = a.trim_start_matches('-');
            match a.strip_prefix(name) {
                Some("") if args[i].starts_with('-') => args.get(i + 1).cloned(),
                Some(v) if args[i].starts_with('-') && v.starts_with('=') => Some(v[1..].to_owned()),
                _ => None,
            }
        })
    };
    let adapter = flag("adapter");
    let path = match flag("config") {
        Some(c) => PathBuf::from(c),
        None if args.iter().any(|a| a.trim_start_matches('-') == "resume") => {
            return Err("Caddy runs from the config last given to its API (--resume)".into());
        }
        // Without --config Caddy reads the Caddyfile of its working directory.
        None => cwd.map(|d| d.join("Caddyfile")).ok_or("Caddy runs without a config file mikan can find")?,
    };
    let name = path.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    let caddyfile = match adapter.as_deref() {
        Some("caddyfile") => true,
        Some(_) => false,
        None => name.starts_with("Caddyfile") || name.ends_with(".caddyfile") || name.ends_with(".Caddyfile"),
    };
    if !caddyfile {
        return Err(format!("Caddy runs from {}, which is not a Caddyfile", path.display()));
    }
    if !path.is_absolute() {
        return Err(format!("Caddy runs from {}, a path relative to where it started", path.display()));
    }
    if !exists(&path) {
        return Err(format!("Caddy's {} is not there", path.display()));
    }
    Ok(path)
}

pub(super) fn caddy(run: &mut dyn Run, domain: &str, port: u16, consent: bool, file: Result<PathBuf, String>) -> Report {
    let report = |manual: Manual| Report { front: "Caddy".into(), added: None, manual: Some(manual) };
    let place = |file: &str| format!("at the end of {file}");
    let manual = |why: String, file: &str| Manual { why, place: place(file), snippet: caddy_site(domain, port) };
    if !consent {
        return report(manual("Caddy holds port 80 and was left alone".into(), "the Caddyfile"));
    }
    let path = match file {
        Ok(p) => p,
        Err(why) => return report(manual(why, "Caddy's Caddyfile")),
    };
    let shown = path.display().to_string();
    let text = match fs::read_to_string(&path) {
        Ok(t) => t,
        Err(e) => return report(manual(format!("{shown} cannot be read ({e})"), &shown)),
    };
    let rest = without_ours(&text, domain);
    if caddy_has_site(&rest, domain) {
        return report(Manual {
            why: format!("the Caddyfile has a site for {domain}, and Caddy wants that certificate for itself"),
            place: format!("in place of that site in {shown}"),
            snippet: caddy_site(domain, port),
        });
    }
    let mut new = rest.trim_end().to_owned();
    if !new.is_empty() {
        new.push_str("\n\n");
    }
    new.push_str(&caddy_block(domain, port));
    let name = path.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    let backup = path.with_file_name(format!("{name}.mikan-{}.bak", stamp()));
    let change = match Change::write(&path, &new, &backup) {
        Ok(c) => c,
        Err(e) => return report(manual(format!("{shown} cannot be written ({e:#})"), &shown)),
    };
    if let Err(e) = run.run("caddy", &["validate", "--config", &shown, "--adapter", "caddyfile"]) {
        return report(manual(taken_out(change, format!("caddy validate did not pass with the site ({})", short(&e)), "it"), &shown));
    }
    if let Err(e) = reload(run, "caddy", &["caddy", "reload", "--config", &shown, "--adapter", "caddyfile"]) {
        return report(manual(taken_out(change, format!("Caddy did not reload ({})", short(&e)), "the site"), &shown));
    }
    Report { front: "Caddy".into(), added: Some(path), manual: None }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::acme::fake::Fake;
    use crate::testdir::tmpdir;

    const CADDYFILE_TEXT: &str = "{\n\temail admin@example.com\n}\n\nshop.example.com {\n\treverse_proxy 127.0.0.1:3000\n}\n";

    #[test]
    fn caddy_gets_a_plain_http_site_validated_then_reloaded() {
        let d = tmpdir("caddy-ok");
        let file = d.join("Caddyfile");
        fs::write(&file, CADDYFILE_TEXT).unwrap();
        let f = file.display().to_string();
        let mut run = Fake::default().on("caddy validate", Ok("Valid configuration")).on("caddy reload", Ok(""));
        let r = caddy(&mut run, "vpn.example.com", 18081, true, Ok(file.clone()));
        assert_eq!(r.added.as_deref(), Some(file.as_path()), "{r:?}");
        let text = fs::read_to_string(&file).unwrap();
        assert!(text.starts_with(CADDYFILE_TEXT.trim_end()));
        assert!(text.ends_with(&caddy_block("vpn.example.com", 18081)));
        assert!(text.contains("http://vpn.example.com {") && text.contains("reverse_proxy 127.0.0.1:18081"));
        assert_eq!(
            run.calls,
            [
                format!("caddy validate --config {f} --adapter caddyfile"),
                "systemctl is-active --quiet caddy".into(),
                format!("caddy reload --config {f} --adapter caddyfile"),
            ]
        );
        let backups: Vec<_> = fs::read_dir(&d).unwrap().flatten().filter(|e| e.file_name().to_string_lossy().ends_with(".bak")).collect();
        assert_eq!(fs::read_to_string(backups[0].path()).unwrap(), CADDYFILE_TEXT);
        // again with another port: the site is replaced, not added twice
        let mut run = Fake::default().on("caddy validate", Ok("")).on("caddy reload", Ok(""));
        assert!(caddy(&mut run, "vpn.example.com", 18082, true, Ok(file.clone())).added.is_some());
        let text = fs::read_to_string(&file).unwrap();
        assert_eq!(text.matches("http://vpn.example.com").count(), 1);
        assert!(text.contains("127.0.0.1:18082") && !text.contains("127.0.0.1:18081"));
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn caddy_goes_back_when_its_check_fails() {
        let d = tmpdir("caddy-fail");
        let file = d.join("Caddyfile");
        fs::write(&file, CADDYFILE_TEXT).unwrap();
        let mut run = Fake::default().on("caddy validate", Err("Error: adapting config using caddyfile: ambiguous site definition"));
        let r = caddy(&mut run, "vpn.example.com", 18081, true, Ok(file.clone()));
        assert_eq!(fs::read_to_string(&file).unwrap(), CADDYFILE_TEXT);
        assert!(!run.calls.iter().any(|c| c.contains("reload")));
        let m = r.manual.unwrap();
        assert!(m.why.contains("caddy validate did not pass") && m.snippet.contains("http://vpn.example.com {"));
        let mut run = Fake::default().on("caddy validate", Ok("")).on("caddy reload", Err("connection refused: admin endpoint"));
        assert!(caddy(&mut run, "vpn.example.com", 18081, true, Ok(file.clone())).manual.unwrap().why.contains("did not reload"));
        assert_eq!(fs::read_to_string(&file).unwrap(), CADDYFILE_TEXT);
        // a site of the domain in Caddy already: not touched
        let with_site = format!("{CADDYFILE_TEXT}\nhttps://vpn.example.com:443 {{\n\trespond hi\n}}\n");
        fs::write(&file, &with_site).unwrap();
        let mut run = Fake::default();
        let r = caddy(&mut run, "vpn.example.com", 18081, true, Ok(file.clone()));
        assert!(run.calls.is_empty() && r.manual.unwrap().why.contains("has a site for vpn.example.com"));
        assert_eq!(fs::read_to_string(&file).unwrap(), with_site);
        // no consent, no Caddyfile: printed
        assert!(caddy(&mut Fake::default(), "vpn.example.com", 1, false, Ok(file.clone())).manual.is_some());
        let r = caddy(&mut Fake::default(), "vpn.example.com", 1, true, Err("Caddy runs from x.json".into()));
        assert_eq!(r.manual.unwrap().why, "Caddy runs from x.json");
        fs::remove_dir_all(&d).unwrap();
    }

    #[test]
    fn caddy_sites_are_found() {
        assert!(caddy_has_site("vpn.example.com {\n}\n", "vpn.example.com"));
        assert!(caddy_has_site("a.example.com, http://vpn.example.com:80 {\n}\n", "vpn.example.com"));
        assert!(caddy_has_site("*.example.com {\n}\n", "vpn.example.com"));
        assert!(!caddy_has_site("{\n\temail a@vpn.example.com\n}\n:80 {\n\trespond hi\n}\n", "vpn.example.com"));
        assert!(!caddy_has_site("(common) {\n}\nshop.example.com {\n\tvpn.example.com {\n\t}\n}\n", "vpn.example.com"));
        let ours = format!("shop.example.com {{\n}}\n\n{}", caddy_block("vpn.example.com", 1));
        assert!(!caddy_has_site(&without_ours(&ours, "vpn.example.com"), "vpn.example.com"));
        assert_eq!(without_ours(&ours, "vpn.example.com"), "shop.example.com {\n}\n\n");
    }

    #[test]
    fn the_caddyfile_is_found_from_caddys_command_line() {
        let args = |s: &str| s.split(' ').map(str::to_owned).collect::<Vec<_>>();
        let yes = |_: &Path| true;
        let got = |a: &str| caddyfile_from(Some(&args(a)), Some(Path::new("/srv")), &yes);
        assert_eq!(got("caddy run --environ --config /etc/caddy/Caddyfile"), Ok(PathBuf::from("/etc/caddy/Caddyfile")));
        assert_eq!(got("caddy run --config=/opt/site.conf --adapter caddyfile"), Ok(PathBuf::from("/opt/site.conf")));
        assert!(got("caddy run --config /etc/caddy/caddy.json").unwrap_err().contains("not a Caddyfile"));
        assert!(got("caddy run --resume").unwrap_err().contains("--resume"));
        assert!(got("caddy run --config Caddyfile").unwrap_err().contains("relative"));
        assert_eq!(got("caddy run"), Ok(PathBuf::from("/srv/Caddyfile")));
        assert!(caddyfile_from(Some(&args("caddy run --config /etc/caddy/Caddyfile")), None, &|_| false).is_err());
        assert_eq!(caddyfile_from(None, None, &yes), Ok(PathBuf::from(CADDYFILE)));
    }
}
