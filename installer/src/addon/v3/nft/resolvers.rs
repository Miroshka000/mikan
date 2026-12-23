//! The name servers the egress proxy asks, for the one way its kernel's rule leaves open into the
//! closed networks: a server's resolver is often on the server itself (127.0.0.53) or in its
//! private network. The proxy is on the server's own network, where Docker gives a container a
//! resolv.conf when it starts, a copy of the server's or one of the engine's dns setting when there
//! is that, and leaves it as it is for as long as the container runs. So these are both the name
//! servers of the proxy that runs, by its own file, and those the next one is to get.

use std::collections::BTreeSet;
use std::fs;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};
use std::path::Path;

use crate::system;

const RESOLV_CONF: &str = "etc/resolv.conf";
const DAEMON_JSON: &str = "etc/docker/daemon.json";

/// How many name servers of a resolv.conf a resolver asks, the first ones.
const ASKED: usize = 3;

/// The name servers of the proxy on the server at root, whose user is uid. A file that is not there
/// says nothing.
pub(super) fn of(root: &Path, uid: u32) -> BTreeSet<IpAddr> {
    let text = |path| read(&root.join(path)).unwrap_or_default();
    let next = &of_resolv_conf(&text(RESOLV_CONF)) | &of_engine(&text(DAEMON_JSON));
    &next | &of_running(&root.join("proc"), uid)
}

/// The name servers of the processes the kernel's rule is about: those of uid on the server's own
/// network, as a container on a bridge may have such a user too. proc is asked for them and not
/// Docker: tables that are gone come back while Docker does not answer.
fn of_running(proc: &Path, uid: u32) -> BTreeSet<IpAddr> {
    let network = |process: &Path| fs::read_link(process.join("ns/net")).ok();
    let own = network(&proc.join("self"));
    let processes = fs::read_dir(proc).into_iter().flatten().flatten().map(|entry| entry.path());
    processes
        .filter(|process| system::process_uid(process) == Some(uid) && network(process) == own)
        .filter_map(|process| read(&process.join("root").join(RESOLV_CONF)))
        .flat_map(|text| of_resolv_conf(&text))
        .collect()
}

/// The text of a file, whatever a comment in it is written in: the proxy does not mind that either.
fn read(path: &Path) -> Option<String> {
    Some(String::from_utf8_lossy(&fs::read(path).ok()?).into_owned())
}

/// The name servers of a resolv.conf, as the resolver of a Go program takes them: the first of
/// them that are addresses, and this server when it names none.
fn of_resolv_conf(text: &str) -> BTreeSet<IpAddr> {
    let named = text.lines().filter_map(|line| {
        let mut words = line.split_whitespace();
        words.next().filter(|word| *word == "nameserver")?;
        address(words.next()?)
    });
    let named: BTreeSet<IpAddr> = named.take(ASKED).collect();
    if named.is_empty() { [Ipv4Addr::LOCALHOST.into(), Ipv6Addr::LOCALHOST.into()].into() } else { named }
}

/// The name servers the engine gives every container instead of the server's (dns of daemon.json).
fn of_engine(text: &str) -> BTreeSet<IpAddr> {
    let settings: serde_json::Value = serde_json::from_str(text).unwrap_or_default();
    let named = settings["dns"].as_array().map(Vec::as_slice).unwrap_or_default();
    named.iter().filter_map(|name| address(name.as_str()?)).take(ASKED).collect()
}

/// An address as a packet to it has it: without the interface of a link-local one, and an IPv4 one
/// written as IPv6 as itself.
fn address(text: &str) -> Option<IpAddr> {
    let bare = text.split('%').next()?;
    bare.parse::<IpAddr>().ok().map(|addr| addr.to_canonical())
}

/// Where a server has the name servers it asks: resolv.conf may name systemd's own resolver alone,
/// which asks those of the other file.
const FILES_OF_SERVER: [&str; 2] = [RESOLV_CONF, "run/systemd/resolve/resolv.conf"];

/// The name servers this server and its containers ask on other machines: the bridge must not have
/// their addresses (bridge::room).
pub fn outside() -> BTreeSet<IpAddr> {
    let text = |path| read(&Path::new("/").join(path)).unwrap_or_default();
    let of_server = FILES_OF_SERVER.into_iter().flat_map(|path| of_resolv_conf(&text(path)));
    of_server.chain(of_engine(&text(DAEMON_JSON))).filter(|addr| !addr.is_loopback()).collect()
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::symlink;
    use std::path::PathBuf;

    use super::super::Tables;
    use super::*;
    use crate::addon::r#gen::EGRESS_UID;
    use crate::addon::v3::fixture;
    use crate::testdir::{file, tmpdir};

    fn ips(list: &[&str]) -> BTreeSet<IpAddr> {
        list.iter().map(|ip| ip.parse().unwrap()).collect()
    }

    /// The network of a server, and that of a container on a bridge, as /proc names them.
    const SERVERS: &str = "net:[4026531840]";
    const CONTAINERS: &str = "net:[4026533210]";

    /// The files of a server whose resolver is nameserver.
    struct Server(PathBuf);

    impl Server {
        #[track_caller]
        fn new(name: &str, nameserver: &str) -> Self {
            let server = Self(tmpdir(name));
            server.has(nameserver);
            server.links("self", SERVERS);
            server
        }

        fn has(&self, nameserver: &str) {
            // a comment in windows-1251
            let text = [&b"# \xed\xe0\xf8\nnameserver "[..], nameserver.as_bytes(), b"\n"].concat();
            file(&self.0, RESOLV_CONF, "");
            fs::write(self.0.join(RESOLV_CONF), text).unwrap();
        }

        fn links(&self, process: &str, network: &str) {
            let ns = self.0.join("proc").join(process).join("ns");
            fs::create_dir_all(&ns).unwrap();
            let _ = fs::remove_file(ns.join("net"));
            symlink(network, ns.join("net")).unwrap();
        }

        /// A process of uid runs, with a resolv.conf of its own.
        fn runs(&self, pid: u32, uid: u32, network: &str, nameserver: &str) {
            let of = |name: &str| format!("proc/{pid}/{name}");
            file(
                &self.0,
                &of("status"),
                &format!("Name:\tmikan-egress\nPid:\t{pid}\nUid:\t{uid}\t{uid}\t{uid}\t{uid}\nGid:\t0\t0\t0\t0\n"),
            );
            file(&self.0, &of("root/etc/resolv.conf"), &format!("# Generated by Docker Engine.\nnameserver {nameserver}\n"));
            self.links(&pid.to_string(), network);
        }

        fn asked(&self) -> BTreeSet<IpAddr> {
            of(&self.0, EGRESS_UID)
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    // Docker gives a container the resolv.conf of the moment it starts, and leaves it at that. So the
    // proxy goes on asking the resolver the server had then, when the admin has another one since, and
    // the one of dockerd --dns, which no file of the server's names.
    #[test]
    fn the_proxy_that_runs_asks_by_the_file_it_started_with() {
        let server = Server::new("copy", "10.0.0.2");
        server.runs(950, EGRESS_UID, SERVERS, "10.0.0.2");
        assert_eq!(server.asked(), ips(&["10.0.0.2"]));
        server.has("1.1.1.1");
        assert_eq!(server.asked(), ips(&["10.0.0.2", "1.1.1.1"]), "of the proxy that runs, and of the one that starts next");
        let script = Tables::of(&server.0, &fixture::net("172.30.0.0/24")).egress();
        assert!(script.contains("ip daddr { 1.1.1.1, 10.0.0.2 } udp dport 53 accept"), "{script}");
        server.runs(951, EGRESS_UID, SERVERS, "1.1.1.1");
        fs::remove_dir_all(server.0.join("proc/950")).unwrap();
        assert_eq!(server.asked(), ips(&["1.1.1.1"]), "once it has started anew nobody asks the old one");
    }

    // The way is open to the proxy's name servers alone: neither another user's process nor one of
    // the same user on a bridge, which the kernel's rule does not see, adds its own.
    #[test]
    fn nobody_elses_file_opens_a_way() {
        let server = Server::new("others", "127.0.0.53");
        server.runs(1, 0, SERVERS, "10.0.0.3");
        server.runs(70, EGRESS_UID, CONTAINERS, "127.0.0.11");
        server.runs(71, EGRESS_UID + 1, SERVERS, "10.0.0.4");
        // gone between two looks at it
        server.links("72", SERVERS);
        file(&server.0, "proc/version", "Linux version 6.8.0");
        assert_eq!(server.asked(), ips(&["127.0.0.53"]));
    }

    // The /proc of this machine reads as the ones above are written: a process has the file it sees.
    #[test]
    fn a_process_is_found_by_its_user() {
        let uid = rustix::process::geteuid().as_raw();
        let own = of_resolv_conf(&fs::read_to_string("/etc/resolv.conf").unwrap());
        assert!(of_running(Path::new("/proc"), uid).is_superset(&own), "{own:?}");
    }

    #[test]
    fn name_servers_of_a_resolv_conf() {
        let stub = "# This is /run/systemd/resolve/stub-resolv.conf\nnameserver 127.0.0.53\noptions edns0 trust-ad\nsearch .\n";
        assert_eq!(of_resolv_conf(stub), ips(&["127.0.0.53"]));
        let many = "search x\n  nameserver\t10.0.0.2 # ours\nnameserver fe80::1%eth0\nnameserver example.com\nnameserver ::ffff:10.0.0.3\n\
            nameserver 10.0.0.4\n;nameserver 10.0.0.5\nnameservers 10.0.0.6\nnameserver\n";
        assert_eq!(of_resolv_conf(many), ips(&["10.0.0.2", "fe80::1", "10.0.0.3"]), "the first three");
        for none in ["", "nameserver\n", "#nameserver 10.0.0.2\n", "options rotate\n", "nameserver 10.0.0.2; drop\n"] {
            assert_eq!(of_resolv_conf(none), ips(&["127.0.0.1", "::1"]), "{none:?}");
        }
    }

    #[test]
    fn name_servers_of_the_engine() {
        assert_eq!(of_engine(r#"{"log-driver": "local", "dns": ["172.17.0.1", "fd00::53", 5, "x"]}"#), ips(&["172.17.0.1", "fd00::53"]));
        for none in ["", "junk", "{}", "[]", r#"{"dns": "1.1.1.1"}"#, r#"{"dns": []}"#] {
            assert_eq!(of_engine(none), ips(&[]), "{none:?}");
        }
    }
}
