//! The checks of the engine, the containers, the ports, the clock, the outside and the
//! resources: each turns what was found into the item it prints.

use std::time::Duration;

use super::{Item, MIB, Reached, SKEW_LIMIT, capture};
use crate::docker::{self, Service};
use crate::ops::Install;
use crate::system::{self, Proto};
use crate::{DIR, acme, clock, hello};

/// The server waits for the move to addons v3, which it does for as long as its admin likes, or for the end of
/// one that was cut short.
pub(super) fn waiting_item(waiting: String) -> Item {
    Item::warn("Addons v3", waiting, "mikan update")
}

pub(super) fn docker_item(version: Option<&str>) -> Item {
    match version {
        Some(v) => Item::ok("Docker", format!("engine {v}")),
        None => Item::error("Docker", "the daemon does not answer", "systemctl start docker; journalctl -u docker -n 50"),
    }
}

pub(super) fn containers(services: Result<Vec<Service>, String>) -> Vec<Item> {
    match services {
        Err(e) => vec![Item::error("Containers", e, "mikan restart")],
        Ok(list) if list.is_empty() => vec![Item::error("Containers", "none exist", "mikan restart")],
        Ok(list) => list.iter().map(container).collect(),
    }
}

pub(super) fn container(s: &Service) -> Item {
    let label = format!("Container {}", s.name);
    let fix = format!("mikan restart; mikan logs {}", s.name);
    let status = if s.status.is_empty() { s.state.clone() } else { s.status.clone() };
    if s.state != "running" || s.status.contains("unhealthy") {
        Item::error(label, status, fix)
    } else if s.status.contains("starting") {
        Item::warn(label, status, "wait a minute and run mikan doctor again; mikan logs ".to_owned() + &s.name)
    } else {
        Item::ok(label, status)
    }
}

/// The port the server answers on: a node's API port, the panel's own.
pub(super) fn ports(install: &Install, engine: bool) -> Vec<Item> {
    if install.node {
        return vec![match install.node_port() {
            Some(p) => match system::port_owner(p, Proto::Tcp) {
                Some(who) => Item::ok("API port", format!("{p}/tcp is listening ({who})")),
                None => Item::error(
                    "API port",
                    format!("nothing listens on {p}/tcp, where the panel connects"),
                    "mikan logs node; mikan restart",
                ),
            },
            None => Item::error(
                "API port",
                "NODE_API_PORT is not set in /opt/mikan/config.json",
                "mikan join (paste the new key from the panel's Servers page when it asks)",
            ),
        }];
    }
    let port = install.panel_port();
    if !engine {
        return Vec::new();
    }
    let at = port.map_or_else(String::new, |p| format!(" on port {p}"));
    vec![if docker::panel_healthy() {
        Item::ok("Panel", format!("answers{at}"))
    } else {
        let listening = port.and_then(|p| system::port_owner(p, Proto::Tcp));
        let detail = match (port, listening) {
            (Some(p), None) => format!("does not answer, nothing listens on {p}/tcp"),
            (Some(p), Some(who)) => format!("does not answer on {p}/tcp ({who} listens there)"),
            (None, _) => "does not answer".to_owned(),
        };
        Item::error("Panel", detail, "mikan logs panel; mikan restart")
    }]
}

/// Port 80, where Let's Encrypt checks the server before it gives a certificate: free for
/// mikan, or a web server that passes the check on.
pub(super) fn port80_item(owner: Option<&str>, listen: Option<&str>) -> Item {
    const LABEL: &str = "Port 80";
    const FIX: &str = "mikan cert proxy <the server's domain, as the panel shows it>";
    let behind = listen.map(str::trim).filter(|l| !l.is_empty() && *l != ":80").unwrap_or_default();
    match acme::port80(owner, listen, || 0) {
        acme::Port80::Own { drop: false } => Item::ok(LABEL, "free: mikan answers Let's Encrypt there when it gets a certificate"),
        acme::Port80::Own { drop: true } => Item::warn(
            LABEL,
            format!("free, yet mikan waits for Let's Encrypt on {behind} behind a web server that is gone: no public certificate"),
            FIX,
        ),
        acme::Port80::Front(front, _) if !behind.is_empty() => {
            Item::ok(LABEL, format!("{} holds it and passes Let's Encrypt to mikan on {behind}", front.name()))
        }
        acme::Port80::Front(front, _) => {
            Item::warn(LABEL, format!("{} holds it, and Let's Encrypt checks the server there: no public certificate", front.name()), FIX)
        }
        acme::Port80::Other(who) => Item::warn(
            LABEL,
            format!("held by {who}, and Let's Encrypt checks the server there: no public certificate"),
            "free port 80, or pass /.well-known/acme-challenge/ to mikan (MIKAN_ACME_LISTEN)",
        ),
    }
}

/// Seconds this server's clock is ahead of the other side's, from its Date header.
pub(super) fn skew_secs(date: &str, now: i64) -> Option<i64> {
    Some(now - clock::parse_http_date(date)?)
}

pub(super) fn clock_item(synced: Option<bool>, skew: Option<i64>) -> Item {
    const FIX: &str = "timedatectl set-ntp true";
    let by = |s: i64| format!("{} s {} GitHub's clock", s.abs(), if s > 0 { "ahead of" } else { "behind" });
    match (synced, skew) {
        (_, Some(s)) if s.abs() >= SKEW_LIMIT => Item::error("Clock", format!("{}: TLS and REALITY need the right time", by(s)), FIX),
        (Some(false), s) => {
            let near = s.map(|s| format!(", {}", by(s))).unwrap_or_default();
            Item::warn("Clock", format!("not synchronized with a time server{near}"), FIX)
        }
        (Some(true), Some(s)) => Item::ok("Clock", format!("synchronized, within {} s of GitHub's clock", s.abs())),
        (Some(true), None) => Item::ok("Clock", "synchronized"),
        (None, Some(s)) => Item::ok("Clock", format!("within {} s of GitHub's clock", s.abs())),
        (None, None) => Item::warn("Clock", "cannot tell whether it is right", FIX),
    }
}

/// None: the lookup did not finish in time.
pub(super) fn dns_item(result: Option<Result<usize, String>>) -> Item {
    const FIX: &str = "check the nameserver in /etc/resolv.conf (resolvectl status); test it: getent hosts github.com";
    match result {
        Some(Ok(n)) => Item::ok("DNS", format!("github.com resolves ({n} address{})", if n == 1 { "" } else { "es" })),
        Some(Err(e)) => Item::error("DNS", format!("cannot resolve github.com: {e}"), FIX),
        None => Item::error("DNS", "github.com did not resolve in time", FIX),
    }
}

/// Any answer shows the way is open (ghcr.io/v2/ says 401 to everyone); consequence is what
/// breaks without it.
pub(super) fn outbound_item(label: &str, host: &str, consequence: &str, result: Option<Reached>) -> Item {
    let fix = format!("check the hoster's outbound firewall, DNS and any proxy; test it: curl -sSI https://{host}");
    match result {
        Some(Ok(p)) => Item::ok(label, format!("{host} answers (HTTP {})", p.status)),
        Some(Err(e)) => Item::error(label, format!("cannot connect to {host}: {e}; {consequence}"), fix),
        None => Item::error(label, format!("no answer from {host} in time; {consequence}"), fix),
    }
}

pub(super) fn disk_item(free: Option<u64>) -> Item {
    let Some(bytes) = free else { return Item::warn("Disk", "cannot tell the free space", "df -h /opt/mikan") };
    let detail = format!("{:.1} GB free in {DIR}", bytes as f64 / (1024.0 * MIB as f64));
    if bytes < 500 * MIB {
        Item::error("Disk", detail, "free space: docker image prune -a removes unused images; old files in /opt/mikan/backups")
    } else if bytes < 2048 * MIB {
        Item::warn("Disk", detail, "free space before the next update: docker image prune -a; old files in /opt/mikan/backups")
    } else {
        Item::ok("Disk", detail)
    }
}

pub(super) fn memory_item(available_mb: Option<u64>) -> Item {
    match available_mb {
        Some(mb) if mb < 100 => Item::warn("Memory", format!("{mb} MB available"), "add swap or memory; docker stats shows what uses it"),
        Some(mb) => Item::ok("Memory", format!("{mb} MB available")),
        None => Item::warn("Memory", "cannot tell", "free -m"),
    }
}

/// The hello of a node to its panel, tried once more now; the file's last result when that
/// cannot be done.
pub(super) fn contact(port: Option<u16>, engine: bool) -> Vec<Item> {
    const LABEL: &str = "Panel contact";
    if !hello::path().exists() {
        return vec![Item::ok(LABEL, "this node version does not report it; mikan update")];
    }
    let fresh = engine
        .then(|| capture(docker::compose(&["exec", "-T", "node", "/usr/local/bin/mikan-node", "hello"]), Duration::from_secs(30)))
        .flatten()
        .and_then(|text| hello::parse(text.trim()).or_else(|| text.lines().rev().find_map(|l| hello::parse(l.trim()))));
    let (h, earlier) = match fresh {
        Some(h) => (h, None),
        None => match hello::last() {
            Some(h) => {
                let at = h.at.clone();
                (h, Some(at))
            }
            None => return vec![Item::warn(LABEL, "the node's report cannot be read", "mikan logs node")],
        },
    };
    let mut items = Vec::new();
    if let Some(at) = earlier {
        items.push(Item::warn(LABEL, format!("cannot ask the node now; its last result, from {at}:"), "mikan logs node"));
    }
    items.extend(hello::lines(&h, port).into_iter().map(|(level, text)| Item { level, label: LABEL.into(), detail: text, fix: None }));
    items
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::net;
    use crate::system::Level;

    #[test]
    fn a_server_that_waits_for_the_move_is_told_the_command() {
        let item = waiting_item("this server waits".into());
        assert_eq!((item.level, item.fix.as_deref()), (Level::Warn, Some("mikan update")));
    }

    #[test]
    fn port80_tells_whether_the_certificate_can_come() {
        assert_eq!(port80_item(None, None).level, Level::Ok);
        let gone = port80_item(None, Some("127.0.0.1:18080"));
        assert_eq!(gone.level, Level::Warn);
        assert!(gone.detail.contains("127.0.0.1:18080"), "{}", gone.detail);
        let bare = port80_item(Some("nginx"), None);
        assert_eq!(bare.level, Level::Warn);
        assert!(bare.fix.as_deref().is_some_and(|f| f.starts_with("mikan cert proxy")), "{bare:?}");
        let passed = port80_item(Some("nginx"), Some("127.0.0.1:18080"));
        assert_eq!(passed.level, Level::Ok);
        assert!(passed.detail.contains("nginx holds it and passes"), "{}", passed.detail);
        assert_eq!(port80_item(Some("apache2"), None).level, Level::Warn);
    }

    #[test]
    fn the_clock() {
        // Date headers are read in UTC; the same moment 5 s later is 5 s ahead.
        let now = 784_111_782;
        assert_eq!(skew_secs("Sun, 06 Nov 1994 08:49:37 GMT", now), Some(5));
        assert_eq!(skew_secs("Sun, 06 Nov 1994 08:49:37 GMT", now - 100), Some(-95));
        assert_eq!(skew_secs("yesterday", now), None);

        assert_eq!(clock_item(Some(true), Some(2)).level, Level::Ok);
        assert_eq!(clock_item(Some(true), None).level, Level::Ok);
        assert_eq!(clock_item(None, Some(-3)).level, Level::Ok);
        let late = clock_item(Some(true), Some(-47));
        assert_eq!(late.level, Level::Error);
        assert!(late.detail.contains("47 s behind GitHub's clock"), "{}", late.detail);
        assert_eq!(late.fix.as_deref(), Some("timedatectl set-ntp true"));
        let ahead = clock_item(Some(false), Some(31));
        assert!(ahead.level == Level::Error && ahead.detail.contains("ahead of"));
        assert_eq!(clock_item(Some(false), Some(4)).level, Level::Warn);
        assert_eq!(clock_item(Some(false), None).level, Level::Warn);
        assert_eq!(clock_item(None, None).level, Level::Warn);
        assert_eq!(clock_item(None, Some(29)).level, Level::Ok);
    }

    #[test]
    fn the_outside() {
        let answered = |status| Some(Ok(net::Probe { status, date: None }));
        assert_eq!(outbound_item("GHCR", "ghcr.io", "x", answered(401)).level, Level::Ok, "401 is an answer");
        let down = outbound_item("GitHub", "github.com", "updates cannot be downloaded", Some(Err("connection refused".into())));
        assert_eq!(down.level, Level::Error);
        assert!(down.detail.contains("updates cannot be downloaded") && down.detail.contains("connection refused"));
        assert_eq!(outbound_item("GitHub", "github.com", "x", None).level, Level::Error);
        assert_eq!(dns_item(Some(Ok(2))).level, Level::Ok);
        assert!(dns_item(Some(Ok(1))).detail.contains("1 address)"));
        assert!(dns_item(Some(Err("failed to lookup".into()))).fix.unwrap().contains("resolv.conf"));
        assert_eq!(dns_item(None).level, Level::Error);
    }

    #[test]
    fn disk_and_memory() {
        assert_eq!(disk_item(Some(100 * MIB)).level, Level::Error);
        assert_eq!(disk_item(Some(499 * MIB)).level, Level::Error);
        assert_eq!(disk_item(Some(500 * MIB)).level, Level::Warn);
        assert_eq!(disk_item(Some(2047 * MIB)).level, Level::Warn);
        assert_eq!(disk_item(Some(2048 * MIB)).level, Level::Ok);
        assert_eq!(disk_item(Some(10 * 1024 * MIB)).detail, "10.0 GB free in /opt/mikan");
        assert_eq!(disk_item(None).level, Level::Warn);
        assert_eq!(memory_item(Some(99)).level, Level::Warn);
        assert_eq!(memory_item(Some(100)).level, Level::Ok);
        assert_eq!(memory_item(None).level, Level::Warn);
        assert_eq!(docker_item(Some("28.0.1")).level, Level::Ok);
        assert_eq!(docker_item(None).level, Level::Error);
    }

    #[test]
    fn containers_by_state() {
        let service =
            |state: &str, status: &str| Service { name: "node".into(), state: state.into(), status: status.into(), ..Default::default() };
        assert_eq!(container(&service("running", "Up 3 hours")).level, Level::Ok);
        assert_eq!(container(&service("running", "Up 3 hours (healthy)")).level, Level::Ok);
        assert_eq!(container(&service("running", "Up 5 seconds (health: starting)")).level, Level::Warn);
        let sick = container(&service("running", "Up 2 minutes (unhealthy)"));
        assert_eq!(sick.level, Level::Error);
        assert_eq!(sick.fix.as_deref(), Some("mikan restart; mikan logs node"));
        assert_eq!(container(&service("exited", "Exited (1) 2 minutes ago")).level, Level::Error);
        assert_eq!(container(&service("restarting", "Restarting (1) 5 seconds ago")).level, Level::Error);
        assert_eq!(containers(Ok(Vec::new()))[0].level, Level::Error);
        assert_eq!(containers(Err("no docker".into()))[0].level, Level::Error);
        assert_eq!(containers(Ok(vec![service("running", "Up")])).len(), 1);
    }
}
