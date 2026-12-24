//! The checks of every value that goes into the compose file or root's state: an id, an image
//! and its digest, an address, a token, the shape of protocol 2. Each passes only what its
//! grammar allows, so no value can carry YAML.

use std::net::Ipv4Addr;

use super::{CUSTOM, EXTERNAL, Installed, PROTOCOL, PROTOCOL_2, PROTOCOL_REMOVED, RUNNING, STOPPED};
use crate::release;

const KINDS_2: [&str; 3] = ["bot", "ui", "generic"];
const MODES: [&str; 2] = ["http", "client"];
const PERMISSIONS: [&str; 12] = [
    "bot",
    "users:read",
    "users:write",
    "users:all",
    "users:grant",
    "nodes:read",
    "inbounds:read",
    "inbounds:write",
    "billing:invoice",
    "events",
    "kv",
    "ui",
];
/// What an addon may ask for, in MiB; 0 is DEFAULT_MEM_MB.
const MEM_MB: std::ops::RangeInclusive<u32> = 64..=256;

/// A payment adapter (protocol 1) carries nothing of protocol 2: an empty or its own kind and
/// mode, no permissions, no memory of its own.
pub(super) fn plain_payment(kind: &str, mode: &str, permissions: &[String], mem_mb: u32) -> bool {
    (kind.is_empty() || kind == "payment") && (mode.is_empty() || mode == "http") && permissions.is_empty() && mem_mb == 0
}

/// What protocol 2 allows, whoever names it (the catalog, the state): a known kind and mode,
/// known permissions each once, sane memory.
pub(super) fn shape_2_ok(kind: &str, mode: &str, permissions: &[String], mem_mb: u32) -> bool {
    let mut seen = std::collections::BTreeSet::new();
    KINDS_2.contains(&kind)
        && MODES.contains(&mode)
        && permissions.iter().all(|p| PERMISSIONS.contains(&p.as_str()) && seen.insert(p.as_str()))
        && (mem_mb == 0 || MEM_MB.contains(&mem_mb))
}

/// Adapter ids are path, YAML and provider-name safe (internal/panel/addons.ValidID).
pub fn valid_id(id: &str) -> bool {
    let b = id.as_bytes();
    !b.is_empty() && b.len() <= 32 && b[0] != b'-' && b.iter().all(|&c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-')
}

pub fn valid_digest(d: &str) -> bool {
    d.strip_prefix("sha256:").is_some_and(release::is_sha256_hex)
}

/// Where the marketplace's adapters live. A signed catalog could name another registry, but
/// what root runs from a state the panel once wrote must come from this organization.
pub(super) const IMAGE_PREFIX: &str = "ghcr.io/getmikan/";

pub(super) fn valid_image(i: &str) -> bool {
    i.strip_prefix(IMAGE_PREFIX).is_some_and(|r| {
        !r.is_empty()
            && !r.contains("..")
            && !r.contains("//")
            && r.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"._/-".contains(&b))
    })
}

/// An image the admin named: any registry, but docker's own grammar and nothing more,
/// lowercase and without a tag (the digest goes apart): [host[:port]/]path/name, so no value
/// can carry YAML. The panel checks the same (ValidImage in internal/panel/addons).
pub fn valid_reference(r: &str) -> bool {
    if r.is_empty() || r.len() > 255 {
        return false;
    }
    let parts: Vec<&str> = r.split('/').collect();
    // The first part is a registry when it looks like a host, as docker reads it.
    let path = match parts.split_first() {
        Some((host, rest)) if !rest.is_empty() && (host.contains(['.', ':']) || *host == "localhost") => {
            if !valid_host(host) {
                return false;
            }
            rest
        }
        _ => &parts[..],
    };
    path.iter().all(|p| valid_component(p))
}

fn valid_host(h: &str) -> bool {
    let (name, port) = match h.split_once(':') {
        Some((n, p)) => (n, Some(p)),
        None => (h, None),
    };
    port.is_none_or(|p| !p.is_empty() && p.len() <= 5 && p.bytes().all(|b| b.is_ascii_digit()))
        && !name.is_empty()
        && name.split('.').all(|l| {
            !l.is_empty()
                && !l.starts_with('-')
                && !l.ends_with('-')
                && l.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-')
        })
}

/// A path component: runs of a-z0-9 joined by ".", "_", "__" or any number of "-".
fn valid_component(c: &str) -> bool {
    let alnum = |b: u8| b.is_ascii_lowercase() || b.is_ascii_digit();
    let b = c.as_bytes();
    if b.is_empty() || !alnum(b[0]) || !alnum(b[b.len() - 1]) {
        return false;
    }
    let mut sep = String::new();
    for &x in b {
        if alnum(x) {
            if !(sep.is_empty() || sep == "." || sep == "_" || sep == "__" || sep.bytes().all(|s| s == b'-')) {
                return false;
            }
            sep.clear();
        } else if b"._-".contains(&x) {
            sep.push(x as char);
        } else {
            return false;
        }
    }
    true
}

/// An unprivileged port, written as a number is (no sign, no leading zero).
pub fn port_ok(p: &str) -> bool {
    p.parse::<u16>().is_ok_and(|n| n >= 1024 && n.to_string() == p)
}

pub(super) fn port_of(addr: &str) -> &str {
    addr.rsplit_once(':').map(|(_, p)| p).unwrap_or_default()
}

/// A loopback address on an unprivileged port.
pub fn loopback(addr: &str) -> bool {
    addr.strip_prefix("127.0.0.1:").is_some_and(port_ok)
}

/// A gateway the panel can listen on for the bridge: a plain IPv4 address of a network.
pub(super) fn gateway_ok(ip: Ipv4Addr) -> bool {
    !(ip.is_unspecified() || ip.is_loopback() || ip.is_multicast() || ip.is_broadcast())
}

/// The panel's API on the bridge's gateway: <IPv4>:<port>.
pub(super) fn bridge_api(addr: &str) -> bool {
    addr.rsplit_once(':').is_some_and(|(ip, p)| port_ok(p) && ip.parse::<Ipv4Addr>().is_ok_and(gateway_ok))
}

/// An external addon's address: http://127.0.0.1:<port> and nothing more, as a listen address.
pub(super) fn external_listen(url: &str) -> Option<String> {
    let addr = url.strip_prefix("http://")?;
    let addr = addr.strip_suffix('/').unwrap_or(addr);
    loopback(addr).then(|| addr.to_owned())
}

fn plain_token(t: &str) -> bool {
    (16..=128).contains(&t.len()) && t.bytes().all(|b| b.is_ascii_alphanumeric())
}

pub(super) fn version_ok(version: &str) -> bool {
    version.len() <= 32 && version.bytes().all(|b| b.is_ascii_alphanumeric() || b".-+".contains(&b))
}

pub(super) fn known_source(source: &str) -> bool {
    ["", CUSTOM, EXTERNAL].contains(&source)
}

/// Whether kind is one of protocols 1 and 2, or none.
pub(super) fn known_kind(kind: &str) -> bool {
    ["", "payment"].contains(&kind) || KINDS_2.contains(&kind)
}

/// Whether the state may have this entry: of an addon that runs, or of one the move to v3 has stopped.
pub(super) fn sound(id: &str, a: &Installed) -> bool {
    let entry_ok = match a.status.as_str() {
        RUNNING => running_ok(a),
        STOPPED => stopped_ok(a),
        _ => false,
    };
    valid_id(id) && version_ok(&a.version) && known_source(&a.source) && entry_ok
}

/// Nothing runs by the entry of a stopped addon, so it has nothing to be reached by. The record it was made of
/// may have lacked anything.
fn stopped_ok(a: &Installed) -> bool {
    let or_none = |value: &str, is_sound: fn(&str) -> bool| value.is_empty() || is_sound(value);
    a.reason == PROTOCOL_REMOVED
        && [&a.listen, &a.token, &a.panel_token].iter().all(|field| field.is_empty())
        && matches!(a.protocol, PROTOCOL | PROTOCOL_2)
        && known_kind(&a.kind)
        && or_none(&a.image, valid_reference)
        && or_none(&a.digest, valid_digest)
}

/// Everything that goes into the compose file is checked here: an id, an image by digest (on
/// ghcr.io for the catalog's, docker's plain grammar for the admin's), a loopback listen
/// address, plain tokens and known words, so no value can carry YAML. A payment adapter
/// (protocol 1) carries nothing of protocol 2 and comes from the catalog only.
fn running_ok(a: &Installed) -> bool {
    let protocol_ok = match a.protocol {
        PROTOCOL => plain_payment(&a.kind, &a.mode, &a.permissions, a.mem_mb) && a.panel_token.is_empty() && a.source.is_empty(),
        PROTOCOL_2 => shape_2_ok(&a.kind, &a.mode, &a.permissions, a.mem_mb) && plain_token(&a.panel_token),
        _ => false,
    };
    let source_ok = match a.source.as_str() {
        "" => valid_image(&a.image) && valid_digest(&a.digest),
        CUSTOM => valid_reference(&a.image) && valid_digest(&a.digest),
        EXTERNAL => a.image.is_empty() && a.digest.is_empty(),
        _ => false,
    };
    source_ok && loopback(&a.listen) && plain_token(&a.token) && protocol_ok && a.reason.is_empty()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ids() {
        for ok in ["yookassa", "a", "pay-2"] {
            assert!(valid_id(ok), "{ok}");
        }
        for bad in ["", "-x", "Yoo", "a/b", "a b", "../x", &"x".repeat(33)] {
            assert!(!valid_id(bad), "{bad}");
        }
    }

    // An image the admin names is any registry's, but in docker's plain grammar only: no tag,
    // no uppercase, nothing YAML could read as syntax.
    #[test]
    fn references_of_custom_images() {
        for ok in [
            "alpine",
            "someone/bot",
            "docker.io/library/alpine",
            "ghcr.io/someone/my-bot",
            "localhost:5000/bot",
            "registry.example.com:443/a/b_c/d__e/f.g",
            "a--b",
        ] {
            assert!(valid_reference(ok), "{ok}");
        }
        for bad in [
            "",
            "Alpine",
            "alpine:latest",
            "ghcr.io/someone/bot:1.0",
            "x/../y",
            "a//b",
            "/a",
            "a/",
            "-a",
            "a-",
            "a..b",
            "a___b",
            "a._b",
            "host:abc/x",
            "Host.io/x",
            "a b",
            "x\"\n    privileged: true",
            "x@sha256:aa",
            &"a".repeat(256),
        ] {
            assert!(!valid_reference(bad), "{bad:?}");
        }
    }

    #[test]
    fn a_stopped_addon_has_nothing_to_be_reached_by() {
        let entries: crate::addon::State =
            serde_json::from_str(include_str!("../../../testdata/addons-v3/migrate/transition/state-moved.json")).unwrap();
        assert!(!entries.adapters.is_empty() && entries.adapters.iter().all(|(id, entry)| sound(id, entry)));
        let stopped = &entries.adapters["shop-bot"];
        let of = |change: fn(&mut Installed)| {
            let mut entry = stopped.clone();
            change(&mut entry);
            entry
        };
        for (what, entry) in [
            ("a token", of(|a| a.token = "a".repeat(48))),
            ("a token of the panel's", of(|a| a.panel_token = "a".repeat(48))),
            ("an address", of(|a| a.listen = "127.0.0.1:41931".into())),
            ("no reason", of(|a| a.reason.clear())),
            ("another reason", of(|a| a.reason = "admin".into())),
            ("protocol 3", of(|a| a.protocol = 3)),
            ("an image that is none", of(|a| a.image = "x\"\n    privileged: true".into())),
            ("it runs", of(|a| a.status = "running".into())),
        ] {
            assert!(!sound("shop-bot", &entry), "{what}");
        }
        assert!(!sound("Shop bot", stopped));
    }

    #[test]
    fn addresses() {
        assert_eq!(external_listen("http://127.0.0.1:45618").as_deref(), Some("127.0.0.1:45618"));
        assert_eq!(external_listen("http://127.0.0.1:45618/").as_deref(), Some("127.0.0.1:45618"));
        for bad in [
            "",
            "127.0.0.1:45618",
            "https://127.0.0.1:45618",
            "http://localhost:45618",
            "http://0.0.0.0:45618",
            "http://127.0.0.1:22",
            "http://127.0.0.1:45618/path",
            "http://127.0.0.1:+45618",
            "http://127.0.0.1:045618",
            "http://127.0.0.1:45618\"\n    privileged: true",
        ] {
            assert_eq!(external_listen(bad), None, "{bad:?}");
        }
        assert!(bridge_api("172.18.0.1:41990"));
        for bad in ["", "172.18.0.1", "0.0.0.0:41990", "127.0.0.1:41990", "224.0.0.1:41990", "172.18.0.1:80", "[fd00::1]:41990", "x:41990"]
        {
            assert!(!bridge_api(bad), "{bad:?}");
        }
        assert!(!loopback("127.0.0.1:+8080") && !loopback("127.0.0.1:08080") && loopback("127.0.0.1:8080"));
    }
}
