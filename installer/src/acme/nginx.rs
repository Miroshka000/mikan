//! nginx: its configuration read from `nginx -T`, the server block of the domain found or a
//! file of mikan's own added, then tested and reloaded.

use std::fs;
use std::path::{Path, PathBuf};

use super::{Change, Manual, Report, Run, name_covers, reload, short, stamp, taken_out};
use crate::config;

/// The location that passes the challenge; the panel's challenge server checks the Host.
fn nginx_location(port: u16, indent: &str) -> String {
    format!(
        "{indent}location /.well-known/acme-challenge/ {{\n{indent}    proxy_pass http://127.0.0.1:{port};\n{indent}    proxy_set_header Host $host;\n{indent}}}\n"
    )
}

/// A server block of its own for domain on port 80: the challenge, and nothing else. Short,
/// so that the finish screen of a narrow terminal shows it whole.
pub fn nginx_server(domain: &str, port: u16, ipv6: bool) -> String {
    let v6 = if ipv6 { "    listen [::]:80;\n" } else { "" };
    format!(
        "server {{\n    listen 80;\n{v6}    server_name {domain};\n{}    location / {{ return 404; }}\n}}\n",
        nginx_location(port, "    ")
    )
}

/// The file the installer writes: the server block, and who wrote it.
fn nginx_file(domain: &str, port: u16, ipv6: bool) -> String {
    format!(
        "# Written by the mikan installer: Let's Encrypt checks {domain} here for mikan's certificate.\n{}",
        nginx_server(domain, port, ipv6)
    )
}

/// The parts of nginx's config (the dump of `nginx -T`) the rule depends on.
#[derive(Debug, Default)]
struct NginxConf {
    /// nginx.conf, the first file of the dump.
    main: PathBuf,
    /// The include patterns of its http block, absolute.
    includes: Vec<String>,
    /// Every include pattern anywhere, absolute.
    all_includes: Vec<String>,
    servers: Vec<Server>,
    /// Some server listens on [::]:80: the new one does too.
    ipv6: bool,
}

#[derive(Debug)]
struct Server {
    file: PathBuf,
    names: Vec<String>,
    port80: bool,
    /// It has a listen directive: without one nginx puts it on port 80.
    listens: bool,
}

/// nginx's words: quoted strings whole, `;`, `{` and `}` apart, comments gone.
fn nginx_tokens(text: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut cur = String::new();
    let mut chars = text.chars().peekable();
    while let Some(c) = chars.next() {
        match c {
            '#' if cur.is_empty() => while chars.next_if(|&n| n != '\n').is_some() {},
            '"' | '\'' if cur.is_empty() => {
                while let Some(n) = chars.next() {
                    match n {
                        '\\' => cur.extend(chars.next()),
                        n if n == c => break,
                        n => cur.push(n),
                    }
                }
                out.push(std::mem::take(&mut cur));
            }
            ';' | '{' | '}' => {
                if !cur.is_empty() {
                    out.push(std::mem::take(&mut cur));
                }
                out.push(c.to_string());
            }
            '\\' => {
                cur.push(c);
                cur.extend(chars.next());
            }
            c if c.is_whitespace() => {
                if !cur.is_empty() {
                    out.push(std::mem::take(&mut cur));
                }
            }
            c => cur.push(c),
        }
    }
    if !cur.is_empty() {
        out.push(cur);
    }
    out
}

/// Whether a listen directive's address is port 80 (`80`, `*:80`, `[::]:80`, `1.2.3.4:80`).
fn listens_80(addr: &str) -> bool {
    if addr.starts_with("unix:") {
        return false;
    }
    let port = match addr.rsplit_once(':') {
        Some((_, p)) if !addr.starts_with('[') || addr.contains("]:") => p,
        _ => addr,
    };
    port == "80"
}

fn parse_nginx(dump: &str) -> NginxConf {
    let mut conf = NginxConf::default();
    let mut files: Vec<(PathBuf, String)> = Vec::new();
    for line in dump.lines() {
        if let Some(name) = line.strip_prefix("# configuration file ").and_then(|l| l.strip_suffix(':')) {
            files.push((PathBuf::from(name), String::new()));
        } else if let Some((_, text)) = files.last_mut() {
            text.push_str(line);
            text.push('\n');
        }
    }
    let Some((main, _)) = files.first() else { return conf };
    conf.main = main.clone();
    let dir = main.parent().map(Path::to_path_buf).unwrap_or_default();
    let absolute = |p: &str| if p.starts_with('/') { p.to_owned() } else { dir.join(p).to_string_lossy().into_owned() };
    for (i, (file, text)) in files.iter().enumerate() {
        // nginx.conf has its servers in http; an included file has them at its top.
        let server_depth = if i == 0 { 2 } else { 1 };
        let mut stack: Vec<String> = Vec::new();
        let mut words: Vec<String> = Vec::new();
        let mut server: Option<Server> = None;
        for t in nginx_tokens(text) {
            let in_server = server.is_some() && stack.len() == server_depth;
            match t.as_str() {
                "{" => {
                    let name = words.first().cloned().unwrap_or_default();
                    stack.push(name.clone());
                    let parent_ok = i != 0 || stack[0] == "http";
                    if name == "server" && stack.len() == server_depth && parent_ok {
                        server = Some(Server { file: file.clone(), names: Vec::new(), port80: true, listens: false });
                    }
                    words.clear();
                }
                "}" => {
                    if in_server {
                        conf.servers.extend(server.take());
                    }
                    stack.pop();
                    words.clear();
                }
                ";" => {
                    match (words.first().map(String::as_str), server.as_mut().filter(|_| in_server)) {
                        (Some("include"), _) if words.len() > 1 => {
                            let p = absolute(&words[1]);
                            if i == 0 && stack.len() == 1 && stack[0] == "http" {
                                conf.includes.push(p.clone());
                            }
                            conf.all_includes.push(p);
                        }
                        (Some("listen"), Some(s)) if words.len() > 1 => {
                            // the first listen takes the place of the default port 80
                            if !s.listens {
                                s.listens = true;
                                s.port80 = false;
                            }
                            if listens_80(&words[1]) {
                                s.port80 = true;
                                conf.ipv6 |= words[1].starts_with('[');
                            }
                        }
                        (Some("server_name"), Some(s)) => s.names.extend(words[1..].iter().map(|n| n.to_lowercase())),
                        _ => {}
                    }
                    words.clear();
                }
                _ => words.push(t),
            }
        }
    }
    conf
}

/// A shell-like match of one path against a pattern of nginx's include: `*` and `?` stop
/// at `/`, and a name starting with a dot is matched only by a dot.
fn glob(pattern: &str, path: &str) -> bool {
    let (p, s): (Vec<char>, Vec<char>) = (pattern.chars().collect(), path.chars().collect());
    fn go(p: &[char], s: &[char], start: bool) -> bool {
        match (p.first(), s.first()) {
            (None, None) => true,
            // at the start of a name a dot is not for `*` to take
            (Some('*'), Some('.')) if start => go(&p[1..], s, true),
            (Some('*'), _) => go(&p[1..], s, false) || (s.first().is_some_and(|&c| c != '/') && go(p, &s[1..], false)),
            (Some('?'), Some(&c)) => c != '/' && !(start && c == '.') && go(&p[1..], &s[1..], false),
            (Some(&a), Some(&b)) => a == b && go(&p[1..], &s[1..], b == '/'),
            _ => false,
        }
    }
    go(&p, &s, true)
}

/// The directory a new file of nginx's config goes in, from the http block's includes:
/// conf.d or http.d first, then sites-enabled, the file name matching the pattern.
fn nginx_dir(conf: &NginxConf, name: &str, exists: &dyn Fn(&Path) -> bool) -> Option<PathBuf> {
    let rank = |dir: &Path| match dir.file_name().and_then(|n| n.to_str()) {
        Some("conf.d" | "http.d") => 0,
        Some("sites-enabled") => 1,
        _ => 2,
    };
    let mut found: Vec<PathBuf> = conf
        .includes
        .iter()
        .filter_map(|pat| {
            let (dir, last) = pat.rsplit_once('/')?;
            let dir = PathBuf::from(dir);
            (last.contains('*')
                && !dir.to_string_lossy().contains(['*', '?'])
                && glob(pat, &format!("{}/{name}", dir.display()))
                && exists(&dir))
            .then_some(dir)
        })
        .collect();
    found.sort_by_key(|d| rank(d));
    found.into_iter().next()
}

pub(super) fn nginx(run: &mut dyn Run, domain: &str, port: u16, consent: bool) -> Report {
    let report = |manual: Manual| Report { front: "nginx".into(), added: None, manual: Some(manual) };
    // Reading the config changes nothing, and tells what to add even without consent.
    let conf = match run.run("nginx", &["-T"]) {
        Ok(d) => Ok(parse_nginx(&d)),
        Err(e) => Err(short(&e)),
    };
    let ipv6 = conf.as_ref().is_ok_and(|c| c.ipv6);
    let own = |why: String| Manual {
        why,
        place: "as a new file in nginx's config (in conf.d, or sites-enabled)".into(),
        snippet: nginx_server(domain, port, ipv6),
    };
    let name = format!("mikan-acme-{domain}.conf");
    let ours = |f: &Path| f.file_name().is_some_and(|n| n.to_string_lossy().starts_with("mikan-acme-"));
    // A server block for the domain is there already: a second one would take its requests
    // (or be ignored), so the rule goes into it, one line of the admin's.
    if let Ok(conf) = &conf
        && let Some(s) = conf.servers.iter().find(|s| s.port80 && !ours(&s.file) && s.names.iter().any(|n| name_covers(n, domain)))
    {
        // A return of the server itself answers before any location is picked.
        let place = format!(
            "inside the server block for {domain} in {} (a return right in that block goes into location / first)",
            s.file.display()
        );
        let why = format!("nginx has a server block for {domain} on port 80 already");
        let dir = conf.main.parent().map(Path::to_path_buf).unwrap_or_else(|| PathBuf::from("/etc/nginx"));
        let snippet = dir.join("snippets").join(&name);
        let path = snippet.to_string_lossy().into_owned();
        // nginx would read a file some include matches on its own, where a location is wrong.
        let written = consent
            && !conf.all_includes.iter().any(|p| glob(p, &path))
            && fs::create_dir_all(dir.join("snippets")).is_ok()
            && config::write_as(&snippet, nginx_location(port, "").as_bytes(), 0o644, None).is_ok();
        let text = if written { format!("include {path};\n") } else { nginx_location(port, "") };
        return report(Manual { why, place, snippet: text });
    }
    if !consent {
        return report(own("nginx holds port 80 and was left alone".into()));
    }
    let conf = match conf {
        Ok(c) => c,
        Err(e) => return report(own(format!("nginx -T fails ({e}), so its config was left alone"))),
    };
    let Some(dir) = nginx_dir(&conf, &name, &|d: &Path| d.is_dir()) else {
        return report(own("nginx's config includes no conf.d or sites-enabled directory to add a file to".into()));
    };
    let path = dir.join(&name);
    // A dot keeps the copy out of nginx's `*` and `*.conf`.
    let backup = dir.join(format!(".{name}.{}.bak", stamp()));
    let change = match Change::write(&path, &nginx_file(domain, port, conf.ipv6), &backup) {
        Ok(c) => c,
        Err(e) => return report(own(format!("{} cannot be written ({e:#})", path.display()))),
    };
    if let Err(e) = run.run("nginx", &["-t"]) {
        return report(own(taken_out(change, format!("nginx -t did not pass with the rule ({})", short(&e)), "it")));
    }
    if let Err(e) = reload(run, "nginx", &["nginx", "-s", "reload"]) {
        return report(own(taken_out(change, format!("nginx did not reload ({})", short(&e)), "the rule")));
    }
    Report { front: "nginx".into(), added: Some(path), manual: None }
}

// ---- Caddy ----

#[cfg(test)]
mod tests {
    use super::*;
    use crate::acme::fake::Fake;
    use crate::testdir::tmpdir;

    /// An nginx -T dump of a Debian-like layout under root.
    fn dump(root: &Path, site: &str) -> String {
        let r = root.display();
        format!(
            "# configuration file {r}/nginx.conf:\nuser www-data;\nevents {{ worker_connections 768; }}\nhttp {{\n    include mime.types;\n    include {r}/conf.d/*.conf;\n    include {r}/sites-enabled/*;\n}}\n\n# configuration file {r}/mime.types:\ntypes {{ text/html html; }}\n\n# configuration file {r}/sites-enabled/default:\n{site}\n"
        )
    }

    const DEFAULT_SITE: &str = "server {\n    listen 80 default_server;\n    listen [::]:80 default_server;\n    server_name _;\n    root /var/www/html; # the welcome page\n}\n";

    #[test]
    fn nginx_config_is_read_from_its_dump() {
        let root = Path::new("/etc/nginx");
        let site = "server {\n  listen 443 ssl;\n  server_name shop.example.com;\n}\nserver {\n  server_name \"vpn.example.com\" www.example.com;\n  location / { return 301 https://$host$request_uri; }\n}\n";
        let conf = parse_nginx(&format!("nginx: the configuration file syntax is ok\n{}", dump(root, site)));
        assert_eq!(conf.main, root.join("nginx.conf"));
        assert_eq!(conf.includes, ["/etc/nginx/mime.types", "/etc/nginx/conf.d/*.conf", "/etc/nginx/sites-enabled/*"]);
        assert_eq!(conf.servers.len(), 2);
        assert!(!conf.servers[0].port80, "443 only");
        assert!(conf.servers[1].port80, "no listen is port 80");
        assert_eq!(conf.servers[1].names, ["vpn.example.com", "www.example.com"]);
        assert_eq!(conf.servers[1].file, root.join("sites-enabled/default"));
        assert!(!conf.ipv6);
        assert!(parse_nginx(&dump(root, DEFAULT_SITE)).ipv6);
        for (addr, yes) in [("80", true), ("*:80", true), ("[::]:80", true), ("10.0.0.1:80", true), ("8080", false), ("[::]:8080", false)] {
            assert_eq!(listens_80(addr), yes, "{addr}");
        }
        assert!(!listens_80("unix:/run/nginx.sock"));
    }

    #[test]
    fn names_and_globs() {
        assert!(name_covers("vpn.example.com", "vpn.example.com"));
        assert!(name_covers("*.example.com", "vpn.example.com"));
        assert!(!name_covers("*.example.com", "example.com"));
        assert!(name_covers(".example.com", "example.com") && name_covers(".example.com", "a.example.com"));
        assert!(!name_covers("_", "vpn.example.com") && !name_covers("example.com", "vpn.example.com"));
        assert!(glob("/etc/nginx/conf.d/*.conf", "/etc/nginx/conf.d/mikan-acme-vpn.example.com.conf"));
        assert!(glob("/etc/nginx/sites-enabled/*", "/etc/nginx/sites-enabled/mikan-acme-x.conf"));
        assert!(!glob("/etc/nginx/conf.d/*.conf", "/etc/nginx/conf.d/x.conf.bak"));
        assert!(!glob("/etc/nginx/sites-enabled/*", "/etc/nginx/sites-enabled/.mikan-acme-x.conf.1.bak"), "a dot file is hidden");
        assert!(!glob("/etc/nginx/*.conf", "/etc/nginx/snippets/x.conf"), "* stops at /");
    }

    #[test]
    fn the_nginx_server_block() {
        let s = nginx_server("vpn.example.com", 18080, false);
        assert!(s.contains("server_name vpn.example.com;") && s.contains("listen 80;") && !s.contains("[::]"));
        assert!(s.contains("location /.well-known/acme-challenge/ {\n        proxy_pass http://127.0.0.1:18080;\n"));
        assert!(s.contains("proxy_set_header Host $host;"), "the challenge server checks the Host");
        assert!(s.contains("return 404;"));
        assert!(nginx_server("vpn.example.com", 18080, true).contains("listen [::]:80;"));
        // it reads back as one server for the domain on port 80
        let conf = parse_nginx(&format!("# configuration file /etc/nginx/conf.d/x.conf:\n{s}"));
        assert!(conf.servers.is_empty(), "only the main file's http block or an included file's top");
        let conf = parse_nginx(&format!(
            "# configuration file /etc/nginx/nginx.conf:\nhttp {{}}\n# configuration file /etc/nginx/conf.d/x.conf:\n{s}"
        ));
        assert_eq!((conf.servers.len(), conf.servers[0].port80), (1, true));
        assert_eq!(conf.servers[0].names, ["vpn.example.com"]);
    }

    fn layout(name: &str) -> PathBuf {
        let root = tmpdir(name);
        for d in ["conf.d", "sites-enabled"] {
            fs::create_dir_all(root.join(d)).unwrap();
        }
        root
    }

    #[test]
    fn nginx_gets_a_file_tested_then_reloaded() {
        let root = layout("nginx-ok");
        let mut run = Fake::default().on("nginx -T", Ok(&dump(&root, DEFAULT_SITE))).on("nginx -t", Ok("")).on("nginx -s reload", Ok(""));
        let r = nginx(&mut run, "vpn.example.com", 18081, true);
        let file = root.join("conf.d/mikan-acme-vpn.example.com.conf");
        assert_eq!(r.added.as_deref(), Some(file.as_path()), "{r:?}");
        assert!(r.manual.is_none() && r.text().is_none());
        assert_eq!(fs::read_to_string(&file).unwrap(), nginx_file("vpn.example.com", 18081, true), "IPv6 like the others");
        assert_eq!(run.calls, ["nginx -T", "nginx -t", "systemctl is-active --quiet nginx", "nginx -s reload"]);
        // again: the file is replaced, the old one kept apart
        let mut run = Fake::default().on("nginx -T", Ok(&dump(&root, DEFAULT_SITE))).on("nginx -t", Ok("")).on("nginx -s reload", Ok(""));
        assert!(nginx(&mut run, "vpn.example.com", 18082, true).added.is_some());
        assert!(fs::read_to_string(&file).unwrap().contains("127.0.0.1:18082"));
        let kept: Vec<_> = fs::read_dir(root.join("conf.d")).unwrap().flatten().map(|e| e.file_name().into_string().unwrap()).collect();
        assert_eq!(kept.len(), 2);
        assert!(kept.iter().any(|n| n.starts_with(".mikan-acme-vpn.example.com.conf.") && n.ends_with(".bak")));
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_failed_test_or_reload_puts_the_config_back() {
        let root = layout("nginx-fail");
        let file = root.join("conf.d/mikan-acme-vpn.example.com.conf");
        let mut run = Fake::default().on("nginx -T", Ok(&dump(&root, DEFAULT_SITE))).on("nginx -t", Err("nginx: [emerg] duplicate listen"));
        let r = nginx(&mut run, "vpn.example.com", 18081, true);
        assert!(r.added.is_none() && !file.exists(), "a new file is removed");
        assert!(!run.calls.iter().any(|c| c.contains("reload")), "no reload after a failed test");
        let m = r.manual.as_ref().unwrap();
        assert!(m.why.contains("nginx -t did not pass") && m.why.contains("duplicate listen"), "{}", m.why);
        assert!(m.snippet.contains("proxy_pass http://127.0.0.1:18081;"));
        assert!(r.text().unwrap().contains("self-signed"));
        // a file there from before is put back as it was
        fs::write(&file, "# before\n").unwrap();
        let mut run =
            Fake::default().on("nginx -T", Ok(&dump(&root, DEFAULT_SITE))).on("nginx -t", Ok("")).on("nginx -s reload", Err("no pid file"));
        let r = nginx(&mut run, "vpn.example.com", 18081, true);
        assert!(r.manual.unwrap().why.contains("did not reload"));
        assert_eq!(fs::read_to_string(&file).unwrap(), "# before\n");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn nginx_with_a_site_of_the_domain_gets_one_line_to_add() {
        let root = layout("nginx-site");
        let site = "server {\n    listen 80;\n    server_name vpn.example.com;\n    return 301 https://$host$request_uri;\n}\n";
        let mut run = Fake::default().on("nginx -T", Ok(&dump(&root, site)));
        let r = nginx(&mut run, "vpn.example.com", 18081, true);
        assert!(r.added.is_none());
        assert_eq!(run.calls, ["nginx -T"], "nothing tested or reloaded: nginx's own files are not touched");
        let m = r.manual.unwrap();
        let snippet = root.join("snippets/mikan-acme-vpn.example.com.conf");
        assert_eq!(m.snippet, format!("include {};\n", snippet.display()));
        assert!(m.place.contains("sites-enabled/default"), "{}", m.place);
        assert_eq!(fs::read_to_string(&snippet).unwrap(), nginx_location(18081, ""));
        assert!(fs::read_dir(root.join("conf.d")).unwrap().next().is_none());
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn nginx_is_left_alone_without_consent_or_a_place() {
        let mut run = Fake::default();
        let r = nginx(&mut run, "vpn.example.com", 18081, false);
        assert_eq!(run.calls, ["nginx -T"], "only read");
        assert!(r.manual.unwrap().snippet.contains("server_name vpn.example.com;"));
        // without consent a server of the domain gets its location to add, and no file
        let root = layout("nginx-no");
        let site = "server {\n    listen 80;\n    server_name vpn.example.com;\n}\n";
        let mut run = Fake::default().on("nginx -T", Ok(&dump(&root, site)));
        let m = nginx(&mut run, "vpn.example.com", 18081, false).manual.unwrap();
        assert_eq!((m.snippet, run.calls.len()), (nginx_location(18081, ""), 1));
        assert!(!root.join("snippets").exists());
        fs::remove_dir_all(&root).unwrap();
        // no include of a directory: nothing is written
        let root = tmpdir("nginx-flat");
        let flat = format!("# configuration file {}/nginx.conf:\nhttp {{\n  server {{ listen 80; }}\n}}\n", root.display());
        let mut run = Fake::default().on("nginx -T", Ok(&flat));
        let r = nginx(&mut run, "vpn.example.com", 18081, true);
        assert!(r.manual.unwrap().why.contains("no conf.d"));
        assert_eq!(fs::read_dir(&root).unwrap().count(), 0);
        let r = nginx(&mut Fake::default(), "vpn.example.com", 18081, true);
        assert!(r.manual.unwrap().why.contains("nginx -T fails"));
        fs::remove_dir_all(&root).unwrap();
    }
}
