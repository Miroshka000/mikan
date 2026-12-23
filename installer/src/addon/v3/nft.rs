//! The nftables tables of addons v3 (§10.2). What they drop or reject stays out whatever Docker,
//! ufw or the admin's own rules let through, so the isolation of the bridge depends on nobody
//! else's. What they accept another table may still drop: ufw has doors of its own for the two
//! ports of the gateway (addon/firewall).
//!
//!   inet mikan_addons        a container reaches two ports of the gateway, the panel's listener
//!                            and the egress proxy, and nothing else of this server or beyond it.
//!                            Nothing reaches a container, and nobody but containers those ports
//!   bridge mikan_addons      no frame goes from one container to another
//!   inet mikan_egress        where the egress proxy never connects, whatever it was asked
//!   inet mikan_addons_stop   nothing goes from or to an installation that is held stopped (stops)
//!
//! The first three are made of the settings and of this server's name servers. The last is made of
//! the marks, and is a table of its own so that putting the others in anew never loses the drop of a
//! stop made at the same moment. A table is changed by one script, which the kernel takes whole: no
//! packet meets half of it. Every change is made under the narrow lock (stops::LOCK), as those of
//! the marks are.

use std::collections::BTreeSet;
use std::fmt::Display;
use std::net::{IpAddr, Ipv4Addr};
use std::path::Path;

use anyhow::{Context, Result};

use super::Net;
use super::faults::Faults;
use super::stops::Marks;
use crate::addon::r#gen::{EXTERNAL_ADDR, GATEWAY_CONNS_PER_ADDRESS, LISTENER_NEW_BURST, LISTENER_NEW_PER_SEC};
use crate::nft::Firewall;

mod closed;
pub(super) mod resolvers;

pub const ADDONS: &str = "inet mikan_addons";
pub const BRIDGE: &str = "bridge mikan_addons";
pub const STOP: &str = "inet mikan_addons_stop";
pub const EGRESS: &str = "inet mikan_egress";

/// Every table. They are put in and taken away in this order: the isolation of what runs is there
/// first, the drops of what was stopped go last.
pub const TABLES: [&str; 4] = [ADDONS, BRIDGE, EGRESS, STOP];

/// The tables of a server: of its bridge, and of the name servers its egress proxy asks. When this
/// is another value than the one that was put in, it is time for ensure: after a change of the
/// settings or of /etc/resolv.conf, and after a start of the proxy, which takes up the name servers
/// there are by then (resolvers). nft tells of none of these.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Tables {
    net: Net,
    resolvers: BTreeSet<IpAddr>,
}

impl Tables {
    /// The tables for the bridge net on this server.
    pub fn here(net: &Net) -> Self {
        Self::of(Path::new("/"), net)
    }

    /// Those of the server whose files are below root: a test's.
    fn of(root: &Path, net: &Net) -> Self {
        Self { net: *net, resolvers: resolvers::of(root, net.egress_uid) }
    }

    /// Puts every table in as it is to be now, whatever is there, with the drops of the marks. One
    /// the kernel does not take keeps none of the others out, but after an error no container may
    /// run: something of the isolation is missing.
    pub fn ensure(&self, marks: &mut Marks) -> Result<()> {
        let _held = marks.hold()?;
        self.put(&TABLES, marks)
    }

    /// Puts back the tables that are gone (a flush of the ruleset takes them all) or empty and says which
    /// they were. One that is there is left alone: put in anew it would count the connections of
    /// every address from nothing.
    pub fn reconcile(&self, marks: &mut Marks) -> Result<Vec<&'static str>> {
        if missing(marks.firewall())?.is_empty() {
            return Ok(Vec::new());
        }
        let _held = marks.hold()?;
        // Whoever held the lock may have put them back.
        let gone = missing(marks.firewall())?;
        self.put(&gone, marks)?;
        Ok(gone)
    }

    fn put(&self, tables: &[&'static str], marks: &mut Marks) -> Result<()> {
        let mut faults = Faults::default();
        for &table in tables {
            let put = match table {
                STOP => marks.reassert_held(),
                ADDONS => marks.firewall().apply(&self.addons()),
                BRIDGE => marks.firewall().apply(&self.bridge()),
                _ => marks.firewall().apply(&self.egress()),
            };
            faults.take(put.with_context(|| format!("the table {table}")));
        }
        faults.settle()
    }

    /// Every address has its limits on each of the two ports. New connections have one on the
    /// proxy's port too, though the proxy counts them itself: each stays in the kernel's table of
    /// connections for two minutes after its end, and once that is full nobody connects to this
    /// server, the clients of the VPN included.
    fn addons(&self) -> String {
        let Net { iface, subnet, gateway, listen_port, egress_port, .. } = self.net;
        // As many as there are pairs of an address and a port: a rule whose set is full lets the
        // packet by.
        let counts = format!("type ipv4_addr . inet_service\n\t\tsize {}\n\t\tflags dynamic", 2 * subnet.size());
        // Of a connection that is there already, too: one a container made to anything else while the
        // tables were gone ends with their return.
        let to_ports = format!("ip saddr {subnet} ip daddr {gateway} tcp dport {{ {listen_port}, {egress_port} }}");
        replace(
            ADDONS,
            &format!(
                r#"	set rates {{
		{counts}
	}}
	set conns {{
		{counts}
	}}
	chain prerouting {{
		type filter hook prerouting priority -300; policy accept;
		ip saddr {subnet} iifname != "{iface}" drop
	}}
	chain input {{
		type filter hook input priority -10; policy accept;
		ip daddr {gateway} tcp dport {{ {listen_port}, {egress_port} }} iifname != "{iface}" drop
		ip daddr {EXTERNAL_ADDR} tcp dport {listen_port} iifname != "lo" drop
		iifname != "{iface}" accept
		ct state invalid drop
		{to_ports} ct state established accept
		{to_ports} ct state new add @rates {{ ip saddr . tcp dport limit rate over {LISTENER_NEW_PER_SEC}/second burst {LISTENER_NEW_BURST} packets }} reject with tcp reset
		{to_ports} ct state new add @conns {{ ip saddr . tcp dport ct count over {GATEWAY_CONNS_PER_ADDRESS} }} reject with tcp reset
		{to_ports} ct state new accept
		meta l4proto tcp reject with tcp reset
		reject
	}}
	chain forward {{
		type filter hook forward priority -10; policy accept;
		iifname "{iface}" meta l4proto tcp reject with tcp reset
		iifname "{iface}" reject
		oifname "{iface}" drop
	}}
	chain output {{
		type filter hook output priority -10; policy accept;
		oifname "{iface}" ct state new drop
	}}
"#
            ),
        )
    }

    /// The frames between the bridge's ports, which reach the other tables only where br_netfilter
    /// is loaded.
    fn bridge(&self) -> String {
        replace(
            BRIDGE,
            &format!(
                r#"	chain forward {{
		type filter hook forward priority -200; policy accept;
		meta ibrname "{}" drop
	}}
"#,
                self.net.iface
            ),
        )
    }

    /// The connections the proxy makes, by its user, and only those: what it answers a container is
    /// of one that is established. Its name servers come first, as they may be in a closed network.
    fn egress(&self) -> String {
        let (v4, v6): (BTreeSet<IpAddr>, _) = self.resolvers.iter().partition(|addr| addr.is_ipv4());
        let dns: String = [("ip", v4), ("ip6", v6)]
            .iter()
            .filter(|(_, servers)| !servers.is_empty())
            .flat_map(|(family, servers)| {
                ["udp", "tcp"].map(|proto| format!("\t\t{family} daddr {} {proto} dport 53 accept\n", set(servers)))
            })
            .collect();
        replace(
            EGRESS,
            &format!(
                r#"	chain closed {{
		meta l4proto tcp reject with tcp reset
		reject
	}}
	chain proxy {{
{dns}		fib daddr type local goto closed
		ip daddr {} goto closed
		ip6 daddr != {} goto closed
		ip6 daddr {} goto closed
	}}
	chain output {{
		type filter hook output priority -10; policy accept;
		meta skuid {} ct state new goto proxy
	}}
"#,
                set(closed::closed_v4()),
                set(closed::OPEN_V6),
                set(closed::closed_v6()),
                self.net.egress_uid
            ),
        )
    }
}

/// Takes the tables away. No container may be left by then, nor a watch that would put them back.
/// The drops of the stops go last, and stay when another table does.
pub fn remove(marks: &mut Marks) -> Result<()> {
    let _held = marks.hold()?;
    let there = marks.firewall().list_tables()?;
    for table in TABLES.iter().filter(|table| there.contains(**table)) {
        // Made first: one that a flush has taken in the meantime is no error.
        marks.firewall().apply(&format!("table {table} {{}}\ndelete table {table}\n")).with_context(|| format!("the table {table}"))?;
    }
    Ok(())
}

/// Whose drops a script leaves in the table of stops.
pub(super) enum Drops<'a> {
    /// Those of these addresses, and those that are there: it takes no other stop's away.
    More(&'a BTreeSet<Ipv4Addr>),
    /// Those of these addresses alone.
    Only(&'a BTreeSet<Ipv4Addr>),
}

/// The script of the table of stops. It makes the table, or its rules anew around the set that is
/// there. Its chains come before those of mikan_addons: a stopped container gets no answer, where
/// that one would tell it that it is refused.
pub(super) fn stop_table(drops: &Drops) -> String {
    let (cleared, addresses) = match drops {
        Drops::More(addresses) => (String::new(), addresses),
        Drops::Only(addresses) => (format!("flush set {STOP} stopped\n"), addresses),
    };
    let added = if addresses.is_empty() { String::new() } else { format!("add element {STOP} stopped {}\n", set(*addresses)) };
    format!(
        r#"table {STOP} {{}}
flush table {STOP}
table {STOP} {{
	set stopped {{
		type ipv4_addr
	}}
	chain input {{
		type filter hook input priority -20; policy accept;
		ip saddr @stopped drop
	}}
	chain forward {{
		type filter hook forward priority -20; policy accept;
		ip saddr @stopped drop
		ip daddr @stopped drop
	}}
	chain output {{
		type filter hook output priority -20; policy accept;
		ip daddr @stopped drop
	}}
}}
{cleared}{added}"#
    )
}

/// The script that puts a table in whole, over the one there is.
fn replace(table: &str, body: &str) -> String {
    format!("table {table} {{}}\ndelete table {table}\ntable {table} {{\n{body}}}\n")
}

/// Several values where a rule takes one.
fn set(values: impl IntoIterator<Item: Display>) -> String {
    let values: Vec<String> = values.into_iter().map(|value| value.to_string()).collect();
    format!("{{ {} }}", values.join(", "))
}

/// The tables that are not there, or have no rule left. One that goes while it is looked at is gone.
pub fn missing(fw: &mut dyn Firewall) -> Result<Vec<&'static str>> {
    let there = fw.list_tables()?;
    Ok(TABLES.into_iter().filter(|table| !there.contains(*table) || !fw.has_rules(table).unwrap_or(false)).collect())
}

#[cfg(test)]
mod tests {
    use std::path::PathBuf;
    use std::time::Duration;
    use std::{fs, thread};

    use super::super::stops::Request;
    use super::*;
    use crate::addon::ROOT_STATE;
    use crate::addon::v3::fixture;
    use crate::lock::acquire_narrow;
    use crate::nft::fake::Kernel;
    use crate::testdir::file;

    fn tables(subnet: &str, resolvers: &[&str]) -> Tables {
        Tables { net: fixture::net(subnet), resolvers: resolvers.iter().map(|addr| addr.parse().unwrap()).collect() }
    }

    #[test]
    fn a_container_reaches_two_ports_of_the_gateway() {
        assert_eq!(
            tables("172.30.0.0/24", &[]).addons(),
            r#"table inet mikan_addons {}
delete table inet mikan_addons
table inet mikan_addons {
	set rates {
		type ipv4_addr . inet_service
		size 512
		flags dynamic
	}
	set conns {
		type ipv4_addr . inet_service
		size 512
		flags dynamic
	}
	chain prerouting {
		type filter hook prerouting priority -300; policy accept;
		ip saddr 172.30.0.0/24 iifname != "mikan-addons-v3" drop
	}
	chain input {
		type filter hook input priority -10; policy accept;
		ip daddr 172.30.0.1 tcp dport { 41990, 41991 } iifname != "mikan-addons-v3" drop
		ip daddr 127.0.0.1 tcp dport 41990 iifname != "lo" drop
		iifname != "mikan-addons-v3" accept
		ct state invalid drop
		ip saddr 172.30.0.0/24 ip daddr 172.30.0.1 tcp dport { 41990, 41991 } ct state established accept
		ip saddr 172.30.0.0/24 ip daddr 172.30.0.1 tcp dport { 41990, 41991 } ct state new add @rates { ip saddr . tcp dport limit rate over 50/second burst 100 packets } reject with tcp reset
		ip saddr 172.30.0.0/24 ip daddr 172.30.0.1 tcp dport { 41990, 41991 } ct state new add @conns { ip saddr . tcp dport ct count over 128 } reject with tcp reset
		ip saddr 172.30.0.0/24 ip daddr 172.30.0.1 tcp dport { 41990, 41991 } ct state new accept
		meta l4proto tcp reject with tcp reset
		reject
	}
	chain forward {
		type filter hook forward priority -10; policy accept;
		iifname "mikan-addons-v3" meta l4proto tcp reject with tcp reset
		iifname "mikan-addons-v3" reject
		oifname "mikan-addons-v3" drop
	}
	chain output {
		type filter hook output priority -10; policy accept;
		oifname "mikan-addons-v3" ct state new drop
	}
}
"#
        );
    }

    // Another subnet, other ports and another user are in every rule that has them, and change
    // nothing else: the scripts are made of these values, and no text from anywhere gets into them.
    #[test]
    fn the_rules_are_of_the_bridge_in_the_settings() {
        let usual = tables("172.30.0.0/24", &[]);
        let own =
            Tables { net: Net { listen_port: 2000, egress_port: 2001, egress_uid: 99, ..fixture::net("10.7.0.16/28") }, ..usual.clone() };
        let moved = |script: String| {
            [
                ("172.30.0.0/24", "10.7.0.16/28"),
                ("172.30.0.1", "10.7.0.17"),
                ("41990", "2000"),
                ("41991", "2001"),
                ("size 512", "size 32"),
                ("65533", "99"),
            ]
            .iter()
            .fold(script, |script, (from, to)| script.replace(from, to))
        };
        assert_eq!(own.addons(), moved(usual.addons()));
        assert_eq!(own.bridge(), usual.bridge());
        assert_eq!(own.egress(), moved(usual.egress()));
        assert!(!own.addons().contains("172.30") && !own.egress().contains("skuid 65533"));
    }

    #[test]
    fn no_frame_goes_between_containers() {
        assert_eq!(
            tables("172.30.0.0/24", &[]).bridge(),
            r#"table bridge mikan_addons {}
delete table bridge mikan_addons
table bridge mikan_addons {
	chain forward {
		type filter hook forward priority -200; policy accept;
		meta ibrname "mikan-addons-v3" drop
	}
}
"#
        );
    }

    // The rules are made anew around the set, so none comes twice, and the set is emptied only by a
    // script that says what is in it from then on.
    #[test]
    fn stopped_addresses_go_nowhere() {
        let table = r#"table inet mikan_addons_stop {}
flush table inet mikan_addons_stop
table inet mikan_addons_stop {
	set stopped {
		type ipv4_addr
	}
	chain input {
		type filter hook input priority -20; policy accept;
		ip saddr @stopped drop
	}
	chain forward {
		type filter hook forward priority -20; policy accept;
		ip saddr @stopped drop
		ip daddr @stopped drop
	}
	chain output {
		type filter hook output priority -20; policy accept;
		ip daddr @stopped drop
	}
}
"#;
        let (none, two) = (BTreeSet::new(), [Ipv4Addr::new(172, 30, 0, 14), Ipv4Addr::new(172, 30, 0, 2)].into());
        let added = "add element inet mikan_addons_stop stopped { 172.30.0.2, 172.30.0.14 }\n";
        let cleared = "flush set inet mikan_addons_stop stopped\n";
        assert_eq!(stop_table(&Drops::More(&two)), format!("{table}{added}"));
        assert_eq!(stop_table(&Drops::Only(&two)), format!("{table}{cleared}{added}"));
        assert_eq!(stop_table(&Drops::Only(&none)), format!("{table}{cleared}"));
        assert_eq!(stop_table(&Drops::More(&none)), table);
    }

    #[test]
    fn the_proxy_connects_to_the_internet_and_asks_its_name_servers() {
        let closed_v4 = "0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 168.63.129.16/32, 169.254.0.0/16, 172.16.0.0/12, \
            192.0.0.0/24, 192.0.2.0/24, 192.168.0.0/16, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/4, 240.0.0.0/4";
        let closed_v6 = "2001:db8::/32, \
            2002::/24, 2002:a00::/24, 2002:6440::/26, 2002:7f00::/24, 2002:a83f:8110::/48, 2002:a9fe::/32, 2002:ac10::/28, 2002:c000::/40, \
            2002:c000:200::/40, 2002:c0a8::/32, 2002:c612::/31, 2002:c633:6400::/40, 2002:cb00:7100::/40, 2002:e000::/20, 2002:f000::/20, \
            64:ff9b::/104, 64:ff9b::a00:0/104, 64:ff9b::6440:0/106, 64:ff9b::7f00:0/104, 64:ff9b::a83f:8110/128, 64:ff9b::a9fe:0/112, \
            64:ff9b::ac10:0/108, 64:ff9b::c000:0/120, 64:ff9b::c000:200/120, 64:ff9b::c0a8:0/112, 64:ff9b::c612:0/111, \
            64:ff9b::c633:6400/120, 64:ff9b::cb00:7100/120, 64:ff9b::e000:0/100, 64:ff9b::f000:0/100";
        assert_eq!(
            tables("172.30.0.0/24", &["127.0.0.53", "fd00::53", "10.0.0.2"]).egress(),
            format!(
                r#"table inet mikan_egress {{}}
delete table inet mikan_egress
table inet mikan_egress {{
	chain closed {{
		meta l4proto tcp reject with tcp reset
		reject
	}}
	chain proxy {{
		ip daddr {{ 10.0.0.2, 127.0.0.53 }} udp dport 53 accept
		ip daddr {{ 10.0.0.2, 127.0.0.53 }} tcp dport 53 accept
		ip6 daddr {{ fd00::53 }} udp dport 53 accept
		ip6 daddr {{ fd00::53 }} tcp dport 53 accept
		fib daddr type local goto closed
		ip daddr {{ {closed_v4} }} goto closed
		ip6 daddr != {{ 2000::/3, 64:ff9b::/96 }} goto closed
		ip6 daddr {{ {closed_v6} }} goto closed
	}}
	chain output {{
		type filter hook output priority -10; policy accept;
		meta skuid 65533 ct state new goto proxy
	}}
}}
"#
            )
        );
        assert!(!tables("172.30.0.0/24", &["127.0.0.53"]).egress().contains("ip6 daddr { ::"), "no rule for servers there are none of");
    }

    /// A server with an addon at .4 that is stopped, and its firewall without a table.
    struct Server {
        root: PathBuf,
        lock: PathBuf,
        kernel: Kernel,
        tables: Tables,
    }

    impl Server {
        #[track_caller]
        fn new(name: &str) -> Self {
            let (root, _) = fixture::server(name, "172.30.0.0/24");
            file(&root, ROOT_STATE, r#"{"bridge":{"subnet":"172.30.0.0/24"},"installs":{"crm":{"addr":"172.30.0.4"}}}"#);
            let server =
                Self { lock: root.join("net.lock"), root, kernel: Kernel::default(), tables: tables("172.30.0.0/24", &["127.0.0.53"]) };
            server.with(|_, marks| marks.mark_all(&[Request::of_admin("crm").unwrap()])).unwrap();
            server.kernel.flush();
            server.kernel.taken();
            server
        }

        fn with<T>(&self, command: impl FnOnce(&Tables, &mut Marks) -> T) -> T {
            command(&self.tables, &mut Marks::of(&self.root, &self.lock, &mut self.kernel.clone()))
        }

        /// Every table is there as it is to be, with the drop of the one that is stopped.
        #[track_caller]
        fn is_guarded(&self) {
            let mut fresh = Kernel::default();
            for script in [self.tables.addons(), self.tables.bridge(), self.tables.egress()] {
                fresh.apply(&script).unwrap();
            }
            fresh.apply(&stop_table(&Drops::Only(&[Ipv4Addr::new(172, 30, 0, 4)].into()))).unwrap();
            assert_eq!(self.kernel.names(), ["bridge mikan_addons", "inet mikan_addons", "inet mikan_addons_stop", "inet mikan_egress"]);
            for table in TABLES {
                assert_eq!(self.kernel.table(table), fresh.table(table), "{table}");
            }
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    // One script for each table. Putting them in again changes nothing.
    #[test]
    fn the_tables_are_put_in() {
        let server = Server::new("ensure");
        for _ in 0..2 {
            server.with(|tables, marks| tables.ensure(marks)).unwrap();
            server.is_guarded();
            let first: Vec<String> = server.kernel.taken().iter().map(|script| script.lines().next().unwrap().to_owned()).collect();
            assert_eq!(first, TABLES.map(|table| format!("table {table} {{}}")));
        }
    }

    #[test]
    fn a_table_that_is_gone_comes_back() {
        let server = Server::new("reconcile");
        assert_eq!(server.with(|tables, marks| tables.reconcile(marks)).unwrap(), TABLES);
        server.is_guarded();
        server.kernel.taken();
        assert!(server.with(|tables, marks| tables.reconcile(marks)).unwrap().is_empty());
        assert!(server.kernel.taken().is_empty(), "with all of them there the kernel is left alone");
        for table in TABLES {
            server.kernel.clone().apply(&format!("delete table {table}\n")).unwrap();
            server.kernel.taken();
            assert_eq!(server.with(|tables, marks| tables.reconcile(marks)).unwrap(), [table]);
            server.is_guarded();
            assert_eq!(server.kernel.taken().len(), 1);
        }
        server.kernel.flush();
        assert_eq!(server.with(|tables, marks| tables.reconcile(marks)).unwrap(), TABLES);
        server.is_guarded();
    }

    // A kernel without the module of one table still gets the others, and the error says that not
    // all of them are there: no container may run then.
    #[test]
    fn one_table_that_is_refused_keeps_no_other_out() {
        let server = Server::new("refused");
        for (text, table) in [("ibrname", BRIDGE), ("fib daddr", EGRESS), ("ct count", ADDONS), ("@stopped", STOP)] {
            server.kernel.flush();
            server.kernel.refuse(Some(text));
            for put in [Tables::ensure as fn(&Tables, &mut Marks) -> Result<()>, |tables, marks| tables.reconcile(marks).map(drop)] {
                let e = server.with(put).unwrap_err().to_string();
                assert_eq!(e, format!("the table {table}: nft: the kernel does not take it"));
                assert_eq!(server.kernel.names().len(), 3, "{table}");
                assert!(!server.kernel.names().contains(&table.to_owned()));
            }
        }
        assert!(server.with(|_, marks| marks.is_stopped("crm")), "a mark is no matter of nft");
        server.kernel.refuse(None);
        server.with(|tables, marks| tables.reconcile(marks)).unwrap();
        server.is_guarded();
    }

    #[test]
    fn the_drops_of_stops_go_last() {
        let server = Server::new("remove");
        server.with(|_, marks| remove(marks)).unwrap();
        assert!(server.kernel.taken().is_empty(), "none is there");
        server.with(|tables, marks| tables.ensure(marks)).unwrap();
        server.kernel.clone().apply("table inet somebodys {}\n").unwrap();
        server.kernel.refuse(Some(BRIDGE));
        server.kernel.taken();
        assert!(server.with(|_, marks| remove(marks)).is_err());
        assert_eq!(
            server.kernel.names(),
            [BRIDGE, "inet mikan_addons_stop", "inet mikan_egress", "inet somebodys"],
            "not while another one is there"
        );
        server.kernel.refuse(None);
        server.with(|_, marks| remove(marks)).unwrap();
        assert_eq!(server.kernel.names(), ["inet somebodys"]);
        assert!(server.kernel.taken().last().unwrap().contains(STOP));
        assert!(server.with(|_, marks| marks.is_stopped("crm")), "the marks are not the tables'");
    }

    /// Runs command while another one of the server has the lock: it does nothing until that one,
    /// which does meanwhile, is done.
    #[track_caller]
    fn waits(server: &Server, command: impl FnOnce(&Tables, &mut Marks) + Send, meanwhile: impl FnOnce()) {
        let held = acquire_narrow(&server.lock, Duration::from_secs(10)).unwrap().unwrap();
        server.kernel.taken();
        thread::scope(|scope| {
            let waiting = scope.spawn(|| server.with(command));
            thread::sleep(Duration::from_millis(300));
            assert!(server.kernel.taken().is_empty() && !waiting.is_finished(), "it does not wait");
            meanwhile();
            drop(held);
        });
    }

    #[test]
    fn the_tables_are_changed_under_the_narrow_lock() {
        let server = Server::new("lock");
        waits(&server, |tables, marks| tables.ensure(marks).unwrap(), || {});
        server.is_guarded();
        waits(&server, |_, marks| remove(marks).unwrap(), || {});
        assert!(server.kernel.names().is_empty());
        // what the other one has put back in the meantime is not put in again
        waits(
            &server,
            |tables, marks| assert_eq!(tables.reconcile(marks).unwrap(), [ADDONS, EGRESS, STOP]),
            || server.kernel.clone().apply(&server.tables.bridge()).unwrap(),
        );
        server.is_guarded();
    }
}
