//! What the rules of other programs do with the calls of addons to the gateway of their bridge. The
//! tables of addons v3 let these in, but the kernel asks every table, and one refusal is enough: a
//! server whose own rules close it to what they do not name is closed to its addons as well.
//!
//! A rule is read as far as it tells such a call from other packets. What is not read here (a mark,
//! a set, whose elements the ruleset is printed without) may fit the call or not: a refusal by such
//! a rule is not told, and one after a rule that may have let the call in is told as unsure.

use std::collections::BTreeMap;

use super::{Chain, Ruleset};
use crate::addon::v3::nft::TABLES;
use crate::addon::v3::{Addresses, Net};

/// How deep the kernel lets chains send a packet on.
const JUMPS_MAX: usize = 16;

/// Where ufw has the rules of the admin for what comes in.
const UFW_CHAIN: &str = "ufw-user-input";

/// A new connection of a container to a port of the gateway.
#[derive(Clone, Copy)]
struct Call<'n> {
    net: &'n Net,
    port: u16,
}

/// A chain of the kernel's hooks that refuses calls of addons.
#[derive(Debug, PartialEq, Eq)]
pub struct Refusal {
    /// The table and the name of the chain the kernel enters.
    pub table: String,
    pub chain: String,
    /// The chain the call ends in, and the rule that ends it there: ip filter INPUT: policy drop.
    pub by: String,
    /// The ports of the gateway it closes.
    pub ports: Vec<u16>,
    /// Whether no rule before it may have let the call in.
    pub sure: bool,
    /// Whether the call came by the rules the admin gives ufw: one more of them lets it in.
    pub by_ufw: bool,
}

/// Where a call goes from a chain.
#[derive(Clone)]
enum End {
    Accepted,
    Refused(String),
    /// On, to the rule after the one that sent it to the chain.
    Passed,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Fits {
    Yes,
    No,
    Unknown,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Verdict<'a> {
    Accept,
    Refuse,
    Return,
    Jump(&'a str),
    Goto(&'a str),
}

impl Ruleset<'_> {
    /// Who refuses the calls of addons to the two ports of the gateway, the tables of addons v3 left
    /// out.
    pub fn refusals(&self, net: &Net) -> Vec<Refusal> {
        let hooked = self.chains.iter().filter(|chain| chain.takes_calls() && !TABLES.contains(&chain.table));
        hooked.flat_map(|chain| self.refusals_of(chain, net)).collect()
    }

    /// Those of one chain: one for both ports when the same rule refuses them, and as surely.
    fn refusals_of(&self, chain: &Chain, net: &Net) -> Vec<Refusal> {
        let mut found: Vec<Refusal> = Vec::new();
        for port in [net.listen_port, net.egress_port] {
            let mut walk = Walk { ruleset: self, call: Call { net, port }, unsure: false, known: BTreeMap::new() };
            let by = match walk.through(chain, 0) {
                End::Refused(by) => by,
                End::Passed if chain.drops_the_rest => format!("{}: policy drop", chain.full_name()),
                End::Passed | End::Accepted => continue,
            };
            let (sure, by_ufw) = (!walk.unsure, walk.known.contains_key(UFW_CHAIN));
            match found.iter_mut().find(|there| (&there.by, there.sure, there.by_ufw) == (&by, sure, by_ufw)) {
                Some(there) => there.ports.push(port),
                None => {
                    let (table, chain) = (chain.table.to_owned(), chain.name.to_owned());
                    found.push(Refusal { table, chain, by, ports: vec![port], sure, by_ufw });
                }
            }
        }
        found
    }
}

impl Chain<'_> {
    /// Whether the kernel shows it a call to the server itself, which is a packet of IPv4.
    fn takes_calls(&self) -> bool {
        matches!(self.hook, Some("prerouting" | "input")) && (self.table.starts_with("ip ") || self.table.starts_with("inet "))
    }
}

/// The way of one call through the chains.
struct Walk<'r, 'n> {
    ruleset: &'r Ruleset<'r>,
    call: Call<'n>,
    /// Whether a rule it was taken to pass by may have let it in.
    unsure: bool,
    /// Where it goes from each chain it was sent to, and whether that is unsure.
    known: BTreeMap<&'r str, (End, bool)>,
}

impl<'r> Walk<'r, '_> {
    fn through(&mut self, chain: &Chain, depth: usize) -> End {
        for rule in &chain.rules {
            for (fits, verdict) in self.call.steps(rule) {
                if let Some(end) = self.step(chain, rule, fits, verdict, depth) {
                    return end;
                }
            }
        }
        End::Passed
    }

    /// Where a rule sends the call; None: to the next rule.
    fn step(&mut self, chain: &Chain, rule: &str, fits: Fits, verdict: Verdict, depth: usize) -> Option<End> {
        let end = match verdict {
            _ if fits == Fits::No => return None,
            Verdict::Accept => End::Accepted,
            Verdict::Refuse => End::Refused(chain.told(rule)),
            Verdict::Return => End::Passed,
            Verdict::Jump(name) | Verdict::Goto(name) => {
                let ruleset = self.ruleset;
                let next = ruleset.chains.iter().find(|next| next.table == chain.table && next.name == name)?;
                match self.end_of(next, depth + 1)? {
                    End::Passed if matches!(verdict, Verdict::Jump(_)) => return None,
                    end => end,
                }
            }
        };
        if fits == Fits::Yes {
            return Some(end);
        }
        self.unsure |= !matches!(end, End::Refused(_));
        None
    }

    /// Where the call goes from a chain a rule sends it to; None: deeper than the kernel lets it go. A
    /// chain is read once: any number of rules may send a call there, and that chain on to the next.
    fn end_of(&mut self, chain: &'r Chain<'r>, depth: usize) -> Option<End> {
        if depth > JUMPS_MAX {
            return None;
        }
        let (end, unsure) = match self.known.get(chain.name) {
            Some(known) => known.clone(),
            None => {
                let before = std::mem::take(&mut self.unsure);
                let end = self.through(chain, depth);
                let unsure = std::mem::replace(&mut self.unsure, before);
                self.known.insert(chain.name, (end.clone(), unsure));
                (end, unsure)
            }
        };
        self.unsure |= unsure;
        Some(end)
    }
}

impl Fits {
    fn when(yes: bool) -> Self {
        if yes { Self::Yes } else { Self::No }
    }

    fn and(self, other: Self) -> Self {
        match (self, other) {
            (Self::No, _) | (_, Self::No) => Self::No,
            (Self::Yes, Self::Yes) => Self::Yes,
            _ => Self::Unknown,
        }
    }

    fn not(self) -> Self {
        match self {
            Self::Yes => Self::No,
            Self::No => Self::Yes,
            Self::Unknown => Self::Unknown,
        }
    }

    /// Whether one of several fits; Unknown for none at all: nft leaves out what is in a set.
    fn any(all: impl Iterator<Item = Self>) -> Self {
        let mut any = None;
        for fits in all {
            match fits {
                Self::Yes => return Self::Yes,
                Self::Unknown => any = Some(Self::Unknown),
                Self::No => any = any.or(Some(Self::No)),
            }
        }
        any.unwrap_or(Self::Unknown)
    }
}

/// What a rule compares, as far as a call has a known value of it.
#[derive(Clone, Copy)]
enum Key {
    Iface,
    Source,
    Destination,
    Protocol,
    Port,
    State,
    /// What kind of address the call goes to: one of the server's own.
    Kind,
    Other,
}

impl Call<'_> {
    /// What a rule does with a call, and whether it fits one: a rule with a verdict for each value of
    /// something (vmap) does several things, of which one at most fits.
    fn steps<'a>(self, rule: &'a str) -> Vec<(Fits, Verdict<'a>)> {
        let mut words = Words(rule);
        let mut fits = Fits::Yes;
        while let Some(word) = words.next() {
            if let Some(verdict) = verdict(word, &mut words) {
                return vec![(fits, verdict)];
            }
            match word {
                "counter" | "meta" => continue,
                "comment" => {
                    words.next();
                    continue;
                }
                "log" => {
                    words.pass_log();
                    continue;
                }
                // A program decides, and it may let the call in.
                "queue" => return vec![(fits.and(Fits::Unknown), Verdict::Accept)],
                // Of another protocol than a call.
                "ip6" | "udp" | "udplite" | "icmp" | "icmpv6" | "sctp" | "dccp" => return Vec::new(),
                _ => {}
            }
            let Some(key) = words.key(word) else {
                fits = fits.and(Fits::Unknown);
                continue;
            };
            let negated = words.passes("!=");
            words.passes("==");
            if words.passes("vmap") {
                return self.steps_of_map(fits, key, words.next().unwrap_or_default());
            }
            let value = words.next().unwrap_or_default();
            let fit = Fits::any(elements(value).map(|element| self.fits(key, element)));
            fits = fits.and(if negated { fit.not() } else { fit });
        }
        Vec::new()
    }

    /// The steps of `{ "eth0" : jump lan, "lo" : accept }`; what is in @a_map is not told.
    fn steps_of_map<'a>(self, fits: Fits, key: Key, map: &'a str) -> Vec<(Fits, Verdict<'a>)> {
        if map.starts_with('@') {
            return vec![(fits.and(Fits::Unknown), Verdict::Accept)];
        }
        let step = |element: &'a str| {
            let (value, does) = element.rsplit_once(" : ")?;
            let mut words = Words(does);
            let word = words.next()?;
            Some((fits.and(self.fits(key, value)), verdict(word, &mut words)?))
        };
        elements(map).filter_map(step).collect()
    }

    fn fits(self, key: Key, value: &str) -> Fits {
        // A set of nft's, or something of several things at once: iifname . tcp dport { "eth0" . 22 }.
        if value.starts_with('@') || value == "." || value.contains(" . ") {
            return Fits::Unknown;
        }
        let addresses = |test: &dyn Fn(Addresses) -> Fits| Addresses::parse(value).map_or(Fits::Unknown, test);
        match key {
            Key::Iface => {
                let name = value.trim_matches('"');
                Fits::when(name == self.net.iface || name.strip_suffix('*').is_some_and(|start| self.net.iface.starts_with(start)))
            }
            Key::Source => addresses(&|of| {
                let own = self.net.subnet.addresses();
                if of.hold(own) {
                    Fits::Yes
                } else if of.meet(own) {
                    Fits::Unknown
                } else {
                    Fits::No
                }
            }),
            Key::Destination => addresses(&|of| Fits::when(of.hold(Addresses::of(self.net.gateway)))),
            Key::Protocol => Fits::when(matches!(value, "tcp" | "6" | "ip" | "ipv4")),
            Key::Port => {
                let (first, last) = value.split_once('-').unwrap_or((value, value));
                match (first.parse::<u16>(), last.parse::<u16>()) {
                    (Ok(first), Ok(last)) => Fits::when((first..=last).contains(&self.port)),
                    _ => Fits::Unknown,
                }
            }
            Key::State => Fits::when(value == "new"),
            Key::Kind => Fits::when(value == "local"),
            Key::Other => Fits::Unknown,
        }
    }
}

fn verdict<'a>(word: &str, rest: &mut Words<'a>) -> Option<Verdict<'a>> {
    Some(match word {
        "accept" => Verdict::Accept,
        "drop" | "reject" => Verdict::Refuse,
        "return" => Verdict::Return,
        "jump" => Verdict::Jump(rest.next()?),
        "goto" => Verdict::Goto(rest.next()?),
        _ => return None,
    })
}

/// The elements of `{ 22, 80-90 }`, or of a list without braces: established,related.
fn elements(value: &str) -> impl Iterator<Item = &str> {
    value.trim_matches(['{', '}']).split(',').map(str::trim).filter(|element| !element.is_empty())
}

/// The words of a rule, what is in quotes or in braces being one.
#[derive(Clone, Copy)]
struct Words<'a>(&'a str);

impl<'a> Iterator for Words<'a> {
    type Item = &'a str;

    fn next(&mut self) -> Option<&'a str> {
        let rest = self.0.trim_start();
        let first = rest.chars().next()?;
        let end = match first {
            '"' => rest[1..].find('"').map(|at| at + 2),
            '{' => rest.find('}').map(|at| at + 1),
            _ => rest.find(' '),
        };
        let (word, rest) = rest.split_at(end.unwrap_or(rest.len()));
        self.0 = rest;
        Some(word)
    }
}

impl Words<'_> {
    /// Whether word comes next; it is passed then.
    fn passes(&mut self, word: &str) -> bool {
        let mut after = *self;
        let is_next = after.next() == Some(word);
        if is_next {
            *self = after;
        }
        is_next
    }

    /// Passes the options of `log prefix "[UFW BLOCK] " flags all`.
    fn pass_log(&mut self) {
        while ["prefix", "level", "group", "snaplen", "queue-threshold", "flags"].iter().any(|option| self.passes(option)) {
            self.next();
        }
    }

    /// What a rule compares when word begins it, up to the value; None for a word that is not known.
    fn key(&mut self, word: &str) -> Option<Key> {
        let next_is = |words: &mut Self, name, key| if words.next() == Some(name) { key } else { Key::Other };
        Some(match word {
            "iifname" | "iif" => Key::Iface,
            "protocol" | "l4proto" | "nfproto" => Key::Protocol,
            "ip" => match self.next() {
                Some("saddr") => Key::Source,
                Some("daddr") => Key::Destination,
                Some("protocol") => Key::Protocol,
                _ => Key::Other,
            },
            "tcp" | "th" => next_is(self, "dport", Key::Port),
            "ct" => next_is(self, "state", Key::State),
            "fib" => self.fib(),
            _ => return None,
        })
    }

    /// The key of `fib daddr type local`, up to its value.
    fn fib(&mut self) -> Key {
        let of_destination = self.passes("daddr") && self.passes("type");
        if of_destination {
            return Key::Kind;
        }
        // saddr . iif oif missing
        self.find(|word| matches!(*word, "type" | "oif" | "oifname"));
        Key::Other
    }
}

#[cfg(test)]
mod tests {
    use super::super::super::fixture::RULESET;
    use super::*;
    use crate::addon::v3::fixture::net;

    fn refusals(ruleset: &str) -> Vec<Refusal> {
        Ruleset::parse(ruleset).refusals(&net("172.30.0.0/24"))
    }

    /// The table filter of a server without ufw, with these rules in INPUT.
    fn input(policy: &str, rules: &[&str]) -> String {
        format!(
            "table ip filter {{\n\tchain INPUT {{\n\t\ttype filter hook input priority filter; policy {policy};\n\t\t{}\n\t}}\n}}\n",
            rules.join("\n\t\t")
        )
    }

    /// Who refuses, and whether that is sure; None when nobody does. Both ports have the same fate.
    #[track_caller]
    fn refused(ruleset: &str) -> Option<(String, bool)> {
        let mut found = refusals(ruleset);
        assert!(found.len() < 2, "{found:?}");
        let one = found.pop()?;
        assert_eq!(one.ports, [41990, 41991]);
        Some((one.by, one.sure))
    }

    /// What the images of Ubuntu in Oracle Cloud have in INPUT.
    const ORACLE: [&str; 6] = [
        "ct state related,established counter accept",
        "ip protocol icmp counter accept",
        r#"iifname "lo" counter accept"#,
        "udp sport 123 counter accept",
        "ct state new tcp dport 22 counter accept",
        "counter reject with icmp host-prohibited",
    ];
    const DOOR: &str = r#"iifname "mikan-addons-v3" ip daddr 172.30.0.1 tcp dport { 41990, 41991 } counter accept"#;

    #[test]
    fn a_server_that_lets_the_calls_in_has_nobody_who_refuses() {
        assert_eq!(refusals(RULESET), [], "ufw with the doors, and policy drop below them");
        assert_eq!(refusals(""), []);
        assert_eq!(refused(&input("accept", &ORACLE[..5])), None);
        assert_eq!(refused(&input("drop", &[DOOR])), None);
        let opened: Vec<&str> = [DOOR].into_iter().chain(ORACLE).collect();
        assert_eq!(refused(&input("accept", &opened)), None);
    }

    #[test]
    fn a_firewall_of_the_servers_own_that_closes_the_bridge_is_found() {
        assert_eq!(refused(&input("accept", &ORACLE)), Some(("ip filter INPUT: counter reject with icmp host-prohibited".into(), true)));
        assert_eq!(refused(&input("drop", &ORACLE[..5])), Some(("ip filter INPUT: policy drop".into(), true)));
        // /etc/nftables.conf
        let own = "table inet filter {
	chain input {
		type filter hook input priority filter; policy drop;
		ct state vmap { invalid : drop, established : accept, related : accept }
		iifname vmap { \"lo\" : accept, \"eth0\" : jump lan }
		meta l4proto { icmp, ipv6-icmp } accept
		tcp dport { 22, 80-90 } accept comment \"accept, as 41990 is not here\"
		log prefix \"accept or drop: \" flags all
	}
	chain lan {
		accept
	}
}
";
        assert_eq!(refused(own), Some(("inet filter input: policy drop".into(), true)));
        assert_eq!(refused(&own.replace("\"eth0\" : jump", "\"mikan*\" : jump")), None);
        // a chain for IPv6 or for what goes through the server takes no call
        for (from, to) in [("table inet filter", "table ip6 filter"), ("hook input", "hook forward")] {
            assert_eq!(refused(&own.replace(from, to)), None, "{to}");
        }
    }

    // ufw takes the first rule that fits: a door below the admin's own DENY is shut.
    #[test]
    fn a_deny_of_ufw_above_the_doors_is_found() {
        let chain = "\tchain ufw-user-input {\n";
        let with = |rule: &str| RULESET.replace(chain, &format!("{chain}\t\t{rule}\n"));
        let deny = "ip saddr 172.16.0.0/12 counter drop";
        assert_eq!(refused(&with(deny)), Some((format!("ip filter ufw-user-input: {deny}"), true)));
        for other in ["ip saddr 10.0.0.0/8 counter drop", "tcp dport 25 counter drop", r#"iifname "eth0" counter drop"#] {
            assert_eq!(refused(&with(other)), None, "{other}");
        }
        // one door of the two is there
        let half = RULESET.replace("\t\tiifname \"mikan-addons-v3\" ip daddr 172.30.0.1 tcp dport 41991 counter accept\n", "");
        let found = refusals(&half);
        assert_eq!((found.len(), &found[0].ports[..], found[0].sure), (1, &[41991][..], true));
    }

    // What a rule asks that is not known of a call neither proves a refusal nor hides one.
    #[test]
    fn a_rule_that_is_not_understood_leaves_a_doubt() {
        // a list of bad addresses, a limit, a mark: refusals that are not for every call
        for rule in ["ip saddr @crowdsec-blacklists drop", "limit rate over 10/second drop", "meta mark 0x1 drop"] {
            assert_eq!(refused(&input("accept", &[rule])), None, "{rule}");
        }
        for rule in [
            "ip saddr @friends accept",
            "ip saddr 172.30.0.7 accept",
            "queue num 1",
            r#"iifname . tcp dport { "mikan-addons-v3" . 41990 } accept"#,
        ] {
            assert_eq!(refused(&input("drop", &[rule])), Some(("ip filter INPUT: policy drop".into(), false)), "{rule}");
        }
        for rule in [
            "tcp dport != 41990-41991 accept",
            r#"iifname != "mikan-addons-v3" accept"#,
            "ip daddr != 172.30.0.1 accept",
            "fib daddr type multicast accept",
            "ip saddr @friends udp dport 53 accept",
        ] {
            assert_eq!(refused(&input("drop", &[rule])), Some(("ip filter INPUT: policy drop".into(), true)), "{rule}");
        }
    }

    // What is sure of one port is not told with what is not of the other.
    #[test]
    fn each_port_has_its_own_fate() {
        let found = refusals(&input("drop", &["ip saddr @friends tcp dport 41991 accept"]));
        let fates: Vec<_> = found.iter().map(|one| (&one.ports[..], one.sure)).collect();
        assert_eq!(fates, [(&[41990][..], true), (&[41991][..], false)]);
    }

    // The commands of ufw change nothing of a chain that stands beside its own.
    #[test]
    fn a_refusal_is_ufws_when_the_call_comes_by_its_rules() {
        let deny = RULESET.replace("\tchain ufw-user-input {\n", "\tchain ufw-user-input {\n\t\tcounter drop\n");
        let guard = "table ip filter {\n\tchain guard {\n\t\ttype filter hook input priority 10; policy drop;\n\t}\n";
        for (ruleset, by_ufw) in [(deny, true), (RULESET.replacen("table ip filter {\n", guard, 1), false)] {
            let found = refusals(&ruleset);
            assert_eq!(found.iter().map(|one| one.by_ufw).collect::<Vec<_>>(), [by_ufw], "{found:?}");
        }
    }

    // Four rules of each chain that may fit send the call to the next one: a billion ways.
    #[test]
    fn a_chain_is_read_once_however_many_rules_send_a_call_there() {
        let jumps = |next: usize| format!("\t\tip saddr @friends jump c{next}\n").repeat(4);
        let chains: String = (1..JUMPS_MAX).map(|n| format!("\tchain c{n} {{\n{}\t}}\n", jumps(n + 1))).collect();
        let last = format!("\tchain c{JUMPS_MAX} {{\n\t\ttcp dport 22 accept\n\t}}\n");
        let ruleset = input("drop", &["ip saddr @friends jump c1"]).replacen('{', &format!("{{\n{chains}{last}"), 1);
        assert_eq!(refused(&ruleset), Some(("ip filter INPUT: policy drop".into(), true)));
    }

    #[test]
    fn a_call_goes_through_the_chains_as_the_kernel_sends_it() {
        let table = |rule: &str| {
            let chains = "\tchain local {\n\t\tfib daddr type local counter return\n\t\tcounter drop\n\t}\n\
                \tchain logging {\n\t\tlimit rate 3/minute burst 10 packets counter log prefix \"[UFW BLOCK] \"\n\t}\n\
                \tchain loop {\n\t\tjump loop\n\t}\n";
            input("accept", &[rule, "counter drop"]).replacen('{', &format!("{{\n{chains}"), 1)
        };
        let last = Some(("ip filter INPUT: counter drop".to_owned(), true));
        assert_eq!(refused(&table("counter jump local")), last, "it comes back, and goes on");
        assert_eq!(refused(&table("counter goto local")), None, "it does not come back: the policy is next");
        assert_eq!(refused(&table("limit rate 3/minute burst 10 packets jump logging")), last, "nothing is let in there");
        assert_eq!(refused(&table("jump loop")), last);
        assert_eq!(refused(&table("jump gone")), last);
    }
}
