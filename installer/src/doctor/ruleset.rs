//! What `nft -s -t list ruleset` prints, as far as the checks of addons v3 go: which tables there
//! are, which rules of other programs are for the traffic of their bridge, and which refuse the calls
//! of addons to its gateway (call).

use std::collections::{BTreeMap, BTreeSet};

use crate::addon::v3::nft::TABLES;
use crate::addon::v3::{Addresses, Net};
use crate::text;

mod call;

pub use call::Refusal;

/// The most of a rule that is shown, in bytes.
const RULE_MAX: usize = 120;

pub struct Ruleset<'a> {
    chains: Vec<Chain<'a>>,
}

struct Chain<'a> {
    table: &'a str,
    name: &'a str,
    /// Where the kernel enters it; None for a chain that only other chains send packets to.
    hook: Option<&'a str>,
    /// Whether what no rule of it decides on is dropped (policy drop).
    drops_the_rest: bool,
    rules: Vec<&'a str>,
}

impl<'a> Ruleset<'a> {
    pub fn parse(text: &'a str) -> Self {
        // A comment may follow: table inet firewalld { # progname firewalld
        let opens = |line: &'a str, what: &str| line.strip_prefix(what).and_then(|rest| rest.split_once(" {")).map(|(name, _)| name);
        let mut chains: Vec<Chain> = Vec::new();
        let mut table = "";
        // A set or a map of a table has lines too, which are no rules.
        let mut in_chain = false;
        for line in text.lines().map(str::trim).filter(|line| !line.is_empty()) {
            if let Some(name) = opens(line, "table ") {
                table = name;
            } else if let Some(name) = opens(line, "chain ") {
                chains.push(Chain { table, name, hook: None, drops_the_rest: false, rules: Vec::new() });
                in_chain = true;
            } else if line == "}" {
                in_chain = false;
            } else if let (true, Some(chain)) = (in_chain, chains.last_mut()) {
                match line.strip_prefix("type ") {
                    Some(kind) => {
                        chain.hook = after(kind, &["hook"]).next();
                        chain.drops_the_rest = after(kind, &["policy"]).next() == Some("drop;");
                    }
                    None => chain.rules.push(line),
                }
            }
        }
        Self { chains }
    }

    /// The tables of addons v3 that are not there, or that were flushed: one without a rule forbids
    /// nothing.
    pub fn missing(&self) -> Vec<&'static str> {
        let holds = |table: &str| self.chains.iter().any(|chain| chain.table == table && !chain.rules.is_empty());
        TABLES.into_iter().filter(|table| !holds(table)).collect()
    }

    /// The rules other programs have for the bridge, where a packet passes before the routing and
    /// on its way through the server: they turn what addons send to the gateway elsewhere, or let
    /// through what the tables of addons v3 alone then hold. One that only refuses takes nothing
    /// from the isolation, and those of Docker follow from the options of the network.
    pub fn foreign(&self, net: &Net) -> Vec<String> {
        let chains =
            self.passed_at(&["prerouting", "forward"]).into_iter().filter(|chain| !TABLES.contains(&chain.table) && !chain.of_docker());
        chains.flat_map(|chain| chain.for_bridge(net)).collect()
    }

    /// The chains a packet may pass at these hooks: those the kernel enters there, and those they
    /// send it to.
    fn passed_at(&self, hooks: &[&str]) -> Vec<&Chain<'a>> {
        let index: BTreeMap<_, _> = self.chains.iter().enumerate().map(|(at, chain)| ((chain.table, chain.name), at)).collect();
        let entered = |chain: &Chain| chain.hook.is_some_and(|hook| hooks.contains(&hook));
        let mut passed: Vec<usize> = (0..self.chains.len()).filter(|at| entered(&self.chains[*at])).collect();
        let mut seen: BTreeSet<usize> = passed.iter().copied().collect();
        let mut next = 0;
        while let Some(chain) = passed.get(next).map(|at| &self.chains[*at]) {
            let sent_to = chain.rules.iter().flat_map(|rule| after(rule, &["jump", "goto"]));
            passed.extend(sent_to.filter_map(|name| index.get(&(chain.table, name))).filter(|at| seen.insert(**at)));
            next += 1;
        }
        passed.into_iter().map(|at| &self.chains[at]).collect()
    }
}

impl Chain<'_> {
    /// Whether Docker keeps it: DOCKER-USER is the admin's, and docker-bridges is the table of a
    /// Docker that writes nftables itself.
    fn of_docker(&self) -> bool {
        (self.name.starts_with("DOCKER") && self.name != "DOCKER-USER") || self.table.ends_with(" docker-bridges")
    }

    fn for_bridge(&self, net: &Net) -> Vec<String> {
        let refuses = |rule: &str| words(rule).any(|word| matches!(word, "drop" | "reject" | "return"));
        let rules = self.rules.iter().filter(|rule| names(rule, net) && !refuses(rule));
        rules.map(|rule| self.told(rule)).collect()
    }

    fn full_name(&self) -> String {
        format!("{} {}", self.table, self.name)
    }

    /// A rule of it, for the report.
    fn told(&self, rule: &str) -> String {
        format!("{}: {}", self.full_name(), text::head(rule, RULE_MAX))
    }
}

/// The words of a rule; the elements of a set in it are words too.
fn words(rule: &str) -> impl Iterator<Item = &str> {
    rule.split([' ', ',', '{', '}']).filter(|word| !word.is_empty())
}

/// The words of a rule that come right after one of these.
fn after<'a>(rule: &'a str, these: &[&str]) -> impl Iterator<Item = &'a str> {
    words(rule).zip(words(rule).skip(1)).filter(|(word, _)| these.contains(word)).map(|(_, next)| next)
}

/// Whether a rule is for the bridge by its interface or by an address: "mikan-addons-v3" or
/// "mikan*", 172.30.0.0/24, 172.30.0.9:80.
fn names(rule: &str, net: &Net) -> bool {
    words(rule).any(|word| {
        let iface = word.trim_matches('"');
        let address = Addresses::parse(word.split_once(':').map_or(word, |(address, _)| address));
        iface == net.iface
            || iface.strip_suffix('*').is_some_and(|start| !start.is_empty() && net.iface.starts_with(start))
            || address.is_some_and(|address| address.meet(net.subnet.addresses()) && !address.are_everywhere())
    })
}

#[cfg(test)]
mod tests {
    use super::super::fixture::RULESET;
    use super::*;
    use crate::addon::v3::fixture::net;

    fn foreign(ruleset: &str) -> Vec<String> {
        Ruleset::parse(ruleset).foreign(&net("172.30.0.0/24"))
    }

    /// RULESET with a rule more, at the beginning of a chain of a table.
    fn with(table: &str, chain: &str, rule: &str) -> String {
        let at = RULESET.find(&format!("table {table} {{\n")).unwrap();
        let head = format!("\tchain {chain} {{\n");
        let chain = at + RULESET[at..].find(&head).unwrap() + head.len();
        // The line that makes it a chain of a hook comes first.
        let rules = if RULESET[chain..].starts_with("\t\ttype ") { chain + RULESET[chain..].find('\n').unwrap() + 1 } else { chain };
        format!("{}\t\t{rule}\n{}", &RULESET[..rules], &RULESET[rules..])
    }

    #[test]
    fn every_table_of_addons_v3_has_to_be_there() {
        assert_eq!(Ruleset::parse(RULESET).missing(), Vec::<&str>::new());
        assert_eq!(Ruleset::parse("").missing(), TABLES);
        for table in TABLES {
            // one with the same name in another family, or a name that goes on, is another table
            let (family, name) = table.split_once(' ').unwrap();
            for other in [format!("ip {name}"), format!("{family} {name}_old")] {
                let text = RULESET.replace(&format!("table {table} {{"), &format!("table {other} {{"));
                assert_eq!(Ruleset::parse(&text).missing(), [table], "{other}");
            }
        }
        // a table somebody owns is another table too, after one of these as well
        let owned = "table inet firewalld { # progname firewalld\n\tchain x {\n\t\taccept\n\t}\n}\n";
        let text =
            RULESET.replace("table bridge mikan_addons {", &format!("table bridge mikan_addons {{\n}}\n{owned}table bridge other {{"));
        assert_eq!(Ruleset::parse(&text).missing(), ["bridge mikan_addons"]);
        // nft flush table bridge mikan_addons
        let flushed = RULESET.replace("\t\tmeta ibrname \"mikan-addons-v3\" drop\n", "");
        assert_eq!(Ruleset::parse(&flushed).missing(), ["bridge mikan_addons"]);
    }

    #[test]
    fn a_sound_server_has_no_foreign_rules_for_the_bridge() {
        assert_eq!(foreign(RULESET), Vec::<String>::new());
        assert_eq!(foreign(""), Vec::<String>::new());
    }

    #[test]
    fn rules_that_let_the_bridge_through_or_turn_it_are_told() {
        for (table, chain, rule) in [
            // ufw route allow in on mikan-addons-v3
            ("ip filter", "ufw-user-forward", r#"iifname "mikan-addons-v3" oifname "eth0" counter accept"#),
            ("ip filter", "DOCKER-USER", "ip saddr 172.16.0.0/12 counter accept"),
            ("ip filter", "FORWARD", "ip daddr { 10.8.0.0/24, 172.30.0.0/24 } accept"),
            ("ip filter", "FORWARD", r#"iifname "mikan*" accept"#),
            ("ip nat", "PREROUTING", r#"iifname "mikan-addons-v3" meta l4proto tcp counter redirect to :12345"#),
            ("ip nat", "PREROUTING", "tcp dport 8081 counter dnat to 172.30.0.9:80"),
            ("ip nat", "PREROUTING", "ip saddr 172.30.0.2-172.30.0.9 counter dnat to 127.0.0.1"),
        ] {
            assert_eq!(foreign(&with(table, chain, rule)), [format!("{table} {chain}: {rule}")]);
        }
        // a table of its own, and a chain that is reached through two others
        let table = "table inet proxy {
	chain pre {
		type filter hook prerouting priority mangle; policy accept;
		meta l4proto { tcp, udp } goto lan
	}
	chain lan {
		ip saddr vmap { 10.8.0.0/24 : accept, 172.16.0.0/12 : jump divert }
	}
	chain divert {
		iifname \"mikan-addons-v3\" meta mark set 0x1 tproxy ip to 127.0.0.1:7893
	}
}
";
        assert_eq!(
            foreign(&format!("{RULESET}{table}")),
            [
                "inet proxy lan: ip saddr vmap { 10.8.0.0/24 : accept, 172.16.0.0/12 : jump divert }",
                "inet proxy divert: iifname \"mikan-addons-v3\" meta mark set 0x1 tproxy ip to 127.0.0.1:7893",
            ]
        );
    }

    #[test]
    fn rules_that_only_refuse_or_are_for_others_are_not_told() {
        for (table, chain, rule) in [
            ("ip filter", "FORWARD", r#"iifname "eth0" ip saddr { 10.0.0.0/8, 172.16.0.0/12 } counter drop"#),
            ("ip filter", "FORWARD", r#"iifname "mikan-addons-v3" counter reject with icmp port-unreachable"#),
            ("ip nat", "PREROUTING", "ip saddr 172.30.0.0/24 counter return"),
            ("ip filter", "FORWARD", "ip saddr 10.8.0.0/24 counter accept"),
            ("ip filter", "FORWARD", r#"iifname "mikan-addons" counter accept"#),
            ("ip filter", "FORWARD", r#"iifname "docker*" counter accept"#),
            // names every address, and none in particular
            ("ip filter", "FORWARD", "ip daddr 0.0.0.0/1 counter accept"),
            // no packet of the bridge passes these before the routing or on its way through
            ("ip filter", "INPUT", r#"iifname "mikan-addons-v3" counter accept"#),
            ("ip nat", "POSTROUTING", "ip saddr 172.30.0.0/24 counter masquerade"),
            // Docker's own, which follow from the options of the network
            ("ip filter", "DOCKER-FORWARD", r#"oifname "mikan-addons-v3" ct state related,established counter accept"#),
        ] {
            assert_eq!(foreign(&with(table, chain, rule)), Vec::<String>::new(), "{rule}");
        }
        let docker = RULESET.replace("table inet mikan_addons {", "table ip docker-bridges {");
        assert_eq!(foreign(&docker), Vec::<String>::new(), "Docker with nftables of its own");
    }

    // A jump stays in its table: a chain of the same name elsewhere is another one, and no packet
    // gets there by it.
    #[test]
    fn a_chain_of_another_table_is_not_the_one_that_is_jumped_to() {
        let other = "table ip aside {\n\tchain ufw-user-forward {\n\t\tip saddr 172.30.0.0/24 counter accept\n\t}\n}\n";
        assert_eq!(foreign(&format!("{other}{RULESET}")), Vec::<String>::new());
        assert_eq!(foreign(&format!("{RULESET}{other}")), Vec::<String>::new());
    }

    #[test]
    fn the_elements_of_a_set_are_no_rules() {
        let table = "table ip lists {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ip saddr @private counter accept
	}

	set private {
		typeof ip saddr
		flags interval
		elements = { 10.0.0.0/8, 172.16.0.0/12 }
	}
}
";
        assert_eq!(foreign(&format!("{RULESET}{table}")), Vec::<String>::new());
    }

    #[test]
    fn a_long_rule_is_cut() {
        let long = format!("ip saddr {{ 172.30.0.7, {} }} accept", vec!["203.0.113.7"; 50].join(", "));
        let told = foreign(&with("ip filter", "FORWARD", &long));
        assert!(told[0].starts_with("ip filter FORWARD: ip saddr { 172.30.0.7, 203.0.113.7") && told[0].len() < 160, "{told:?}");
    }
}
