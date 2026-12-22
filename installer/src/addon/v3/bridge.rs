//! The bridge of addons v3 in Docker (§10.1): the one network their containers are on. mikan makes
//! it once and holds it to what it made whenever it is used: a network of that name with other
//! options may let an addon out or somebody in, so nothing is started on it.
//!
//! The network is internal: its containers have no route out, and Docker drops what is not for the
//! bridge itself. The gateway stays the server's own address there, where the panel's listener
//! and the egress proxy are. The tables of nftables (§10.2) forbid the same and more. While they are
//! gone, after a flush of the ruleset or before they are in at a boot, this keeps an addon from the
//! network and from the others, and from nothing of the server itself: a socket bound to the
//! container's interface needs no route, and by it every address of the server is a neighbour's.

use std::collections::BTreeSet;
use std::net::IpAddr;
use std::time::Duration;

use anyhow::{Context, Result, bail};

use super::nft::resolvers;
use super::{Net, Subnet};
use crate::addon::r#gen::BRIDGE_NAME;
use crate::config::{self, ADDONS_SUBNET};

#[cfg(test)]
pub mod fixture;
mod network;
mod room;

pub use network::{Attached, Network};

use network::{DRIVER, OPTIONS, STUB};
use room::Taken;

/// How long one command may take. Docker answers at once; for a network it makes or takes away it
/// changes the firewall as well.
const LIMIT: Duration = Duration::from_secs(30);

/// Runs a command, its program first, and gives what it wrote to stdout; a test has its own.
type Run<'a> = &'a mut dyn FnMut(&[&str]) -> Result<String>;

fn on_this_server(command: &[&str]) -> Result<String> {
    crate::system::ask(command, LIMIT)
}

/// Makes sure that the bridge of net is there and is the one mikan makes, before a container is
/// started on it. Where there is none it is made, unless something else on this server has its
/// addresses (choose_subnet finds others). The caller holds the shared lock.
#[expect(dead_code, reason = "addons v3 are switched on by a later part of step 6 (§19)")]
pub fn ensure(net: &Net) -> Result<()> {
    ensure_by(net, &resolvers::outside(), &mut on_this_server)
}

/// The subnet for the bridge: wanted while the bridge is there with it, or while nothing else on
/// this server has an address of it; else the next free one, which is said. The caller writes it
/// into the settings, and everything of addons v3 is made by those.
#[expect(dead_code, reason = "addons v3 are switched on by a later part of step 6 (§19)")]
pub fn choose_subnet(wanted: Subnet, say: &mut dyn FnMut(&str)) -> Result<Subnet> {
    choose_by(wanted, &resolvers::outside(), &mut on_this_server, say)
}

/// Takes the bridge away once no container is on it; one that is not there is gone already.
#[expect(dead_code, reason = "addons v3 are switched on by a later part of step 6 (§19)")]
pub fn remove() -> Result<()> {
    remove_by(&mut on_this_server)
}

/// What this server has where the bridge is, or should be.
pub struct Found {
    /// The network of the bridge's name, whatever it is (Network::faults); None: there is none.
    pub bridge: Option<Network>,
    /// The addresses of the other networks, of the routes and of the name servers.
    taken: Vec<Taken>,
}

impl Found {
    /// Reads what `docker network inspect --format '{{json .}}'` prints of every network and
    /// `ip -4 route show table all` of the routes; name_servers are those this server asks.
    pub fn read(networks: &str, routes: &str, name_servers: &BTreeSet<IpAddr>) -> Result<Self> {
        let networks = network::parse(networks)?;
        let taken = room::taken(&networks, routes, name_servers);
        Ok(Self { bridge: networks.into_iter().find(|network| network.name == BRIDGE_NAME), taken })
    }

    /// What else on this server has an address of subnet, in words.
    pub fn in_the_way(&self, subnet: Subnet) -> Option<&str> {
        room::in_the_way(subnet, &self.taken).map(|other| other.by.as_str())
    }
}

/// Looks at the bridge and changes nothing: for mikan doctor, and for whoever tells the panel what
/// this host can do.
pub fn look() -> Result<Found> {
    look_by(&resolvers::outside(), &mut on_this_server)
}

fn ensure_by(net: &Net, name_servers: &BTreeSet<IpAddr>, run: Run) -> Result<()> {
    if let Some(bridge) = bridge(run)? {
        let faults = bridge.faults(net);
        if !faults.is_empty() {
            bail!("the network {BRIDGE_NAME} is not the one mikan makes ({}): docker network rm {BRIDGE_NAME}", faults.join("; "));
        }
        return Ok(());
    }
    if let Some(other) = look_by(name_servers, run)?.in_the_way(net.subnet) {
        bail!("{} of the addons' bridge is also in {other}: mikan addon v3 on takes another", net.subnet);
    }
    make(net, run)
}

/// Makes the network and holds it to what was asked: Docker adds what the admin has set for every
/// network. One that is not the bridge is taken away again, not left to be found the next time.
fn make(net: &Net, run: Run) -> Result<()> {
    let command = command_to_make(net);
    run(&command.iter().map(String::as_str).collect::<Vec<_>>())?;
    let made = bridge(run)?.with_context(|| format!("Docker made the network {BRIDGE_NAME} and does not have it"))?;
    let faults = made.faults(net);
    if faults.is_empty() {
        return Ok(());
    }
    let left = remove_by(run).err().map(|e| format!("; it could not be taken away: {e:#}")).unwrap_or_default();
    bail!(
        "Docker made the network {BRIDGE_NAME} otherwise than asked ({}): see default-network-opts in /etc/docker/daemon.json{left}",
        faults.join("; ")
    );
}

fn command_to_make(net: &Net) -> Vec<String> {
    let mut command = ["docker", "network", "create", "--driver", DRIVER, "--internal", "--ipv6=false"].map(str::to_owned).to_vec();
    let addresses =
        [("--subnet", net.subnet.to_string()), ("--gateway", net.gateway.to_string()), ("--aux-address", format!("{STUB}={}", net.stub))];
    command.extend(addresses.into_iter().flat_map(|(flag, value)| [flag.to_owned(), value]));
    command.extend(OPTIONS.iter().flat_map(|(key, value)| ["--opt".to_owned(), format!("{key}={value}")]));
    command.push(BRIDGE_NAME.to_owned());
    command
}

fn choose_by(wanted: Subnet, name_servers: &BTreeSet<IpAddr>, run: Run, say: &mut dyn FnMut(&str)) -> Result<Subnet> {
    let found = look_by(name_servers, run)?;
    let is_there = found.bridge.as_ref().is_some_and(|bridge| bridge.subnets().any(|subnet| subnet == wanted.to_string()));
    let Some(other) = found.in_the_way(wanted).filter(|_| !is_there) else { return Ok(wanted) };
    let free = room::free_subnet(&found.taken).with_context(|| {
        format!("{wanted} is also in {other}, and mikan finds no free /24: set {ADDONS_SUBNET} in {} to a free one", config::FILE)
    })?;
    say(&format!("{wanted} is also in {other}: the addons' bridge gets {free} instead"));
    Ok(free)
}

fn remove_by(run: Run) -> Result<()> {
    if bridge(run)?.is_some() {
        run(&["docker", "network", "rm", BRIDGE_NAME])?;
    }
    Ok(())
}

fn look_by(name_servers: &BTreeSet<IpAddr>, run: Run) -> Result<Found> {
    let ids: Vec<String> = list(run)?.into_iter().map(|(id, _)| id).collect();
    Found::read(&inspect(&ids, run)?, &run(&["ip", "-4", "route", "show", "table", "all"])?, name_servers)
}

/// The network of the bridge's name, found by the whole name: a filter of Docker's takes a part
/// of one, and its error for a missing network is that of a daemon that does not answer.
fn bridge(run: Run) -> Result<Option<Network>> {
    let Some((id, _)) = list(run)?.into_iter().find(|(_, name)| name == BRIDGE_NAME) else { return Ok(None) };
    Ok(network::parse(&inspect(&[id], run)?)?.pop())
}

/// Every network of Docker by its id and name.
fn list(run: Run) -> Result<Vec<(String, String)>> {
    let text = run(&["docker", "network", "ls", "--no-trunc", "--format", "{{.ID}} {{.Name}}"])?;
    Ok(text.lines().filter_map(|line| line.split_once(' ')).map(|(id, name)| (id.to_owned(), name.to_owned())).collect())
}

fn inspect(ids: &[String], run: Run) -> Result<String> {
    let command = ["docker", "network", "inspect", "--format", "{{json .}}"];
    run(&command.into_iter().chain(ids.iter().map(String::as_str)).collect::<Vec<_>>())
}

#[cfg(test)]
mod tests {
    use anyhow::bail;
    use serde_json::{Map, Value, json};

    use super::fixture::{INSPECTED, OTHERS};
    use super::*;
    use crate::addon::v3::fixture::net;

    /// Docker and the routes of a server. A network that is made is what Docker makes of the
    /// command, so the next look at it holds the command to what mikan expects of the bridge.
    struct Server {
        /// The networks, as inspect prints them.
        networks: Vec<Value>,
        routes: &'static str,
        name_servers: &'static str,
        /// Options the daemon gives every new network (default-network-opts of daemon.json).
        defaults: &'static [(&'static str, &'static str)],
        /// The commands that changed something.
        changes: Vec<String>,
        /// The daemon does not answer.
        down: bool,
    }

    impl Server {
        fn new(networks: &str) -> Self {
            let networks = networks.lines().map(|line| serde_json::from_str(line).unwrap()).collect();
            Self { networks, routes: "", name_servers: "", defaults: &[], changes: Vec::new(), down: false }
        }

        fn run(&mut self, command: &[&str]) -> Result<String> {
            if self.down && command[0] == "docker" {
                bail!("{}: Cannot connect to the Docker daemon", command.join(" "));
            }
            match command {
                ["docker", "network", "ls", "--no-trunc", "--format", "{{.ID}} {{.Name}}"] => {
                    Ok(self.networks.iter().map(|n| format!("{} {}\n", n["Id"].as_str().unwrap(), n["Name"].as_str().unwrap())).collect())
                }
                ["docker", "network", "inspect", "--format", "{{json .}}", ids @ ..] => {
                    Ok(ids.iter().map(|id| format!("{}\n", self.networks.iter().find(|n| n["Id"] == *id).expect("an id of ls"))).collect())
                }
                ["docker", "network", "create", args @ .., name] => {
                    self.changes.push(command.join(" "));
                    self.networks.push(self.made(args, name));
                    Ok(String::from("an id\n"))
                }
                ["docker", "network", "rm", name] => {
                    self.changes.push(command.join(" "));
                    self.networks.retain(|n| n["Name"] != *name);
                    Ok(format!("{name}\n"))
                }
                ["ip", "-4", "route", "show", "table", "all"] => Ok(self.routes.to_owned()),
                other => panic!("a command this server does not know: {other:?}"),
            }
        }

        fn made(&self, args: &[&str], name: &str) -> Value {
            let mut options: Map<String, Value> = Map::new();
            for (key, value) in self.defaults {
                options.insert((*key).to_owned(), (*value).into());
            }
            let mut network = json!({
                "Name": name, "Id": "made", "Driver": "bridge", "Internal": false, "EnableIPv6": false,
                "IPAM": {"Driver": "default", "Options": {}, "Config": [{}]}, "Containers": {}
            });
            let mut args = args.iter();
            while let Some(arg) = args.next() {
                let (flag, value) = arg.split_once('=').map_or((*arg, None), |(flag, value)| (flag, Some(value)));
                let mut value = || value.or_else(|| args.next().copied()).expect("a value of the flag");
                let config = &mut network["IPAM"]["Config"][0];
                match flag {
                    "--driver" => network["Driver"] = value().into(),
                    "--internal" => network["Internal"] = true.into(),
                    "--ipv6" => network["EnableIPv6"] = (value() == "true").into(),
                    "--subnet" => config["Subnet"] = value().into(),
                    "--gateway" => config["Gateway"] = value().into(),
                    "--aux-address" => {
                        let (stub, addr) = value().split_once('=').unwrap();
                        config["AuxiliaryAddresses"] = json!({stub: addr});
                    }
                    "--opt" => {
                        let (key, value) = value().split_once('=').unwrap();
                        options.insert(key.to_owned(), value.into());
                    }
                    other => panic!("a flag this server does not know: {other}"),
                }
            }
            network["Options"] = options.into();
            network
        }

        fn ensure(&mut self, subnet: &str) -> Result<()> {
            ensure_by(&net(subnet), &self.asked(), &mut |command| self.run(command))
        }

        fn asked(&self) -> BTreeSet<IpAddr> {
            self.name_servers.split_whitespace().map(|addr| addr.parse().unwrap()).collect()
        }

        /// The subnet chosen when wanted is asked for, and what was said of it.
        fn choose(&mut self, wanted: &str) -> (Result<String>, String) {
            let mut said = Vec::new();
            let chosen = choose_by(Subnet::parse(wanted).unwrap(), &self.asked(), &mut |command| self.run(command), &mut |line| {
                said.push(line.to_owned())
            });
            (chosen.map(|subnet| subnet.to_string()), said.join("\n"))
        }
    }

    fn error(result: Result<()>) -> String {
        format!("{:#}", result.unwrap_err())
    }

    #[test]
    fn the_bridge_is_made_once() {
        let mut server = Server::new(OTHERS);
        server.ensure("172.30.0.0/24").unwrap();
        let made = "docker network create --driver bridge --internal --ipv6=false --subnet 172.30.0.0/24 --gateway 172.30.0.1 \
                    --aux-address dns-stub=172.30.0.254 --opt com.docker.network.bridge.name=mikan-addons-v3 \
                    --opt com.docker.network.bridge.enable_icc=false --opt com.docker.network.bridge.enable_ip_masquerade=false \
                    mikan-addons-v3";
        assert_eq!(server.changes, [made]);
        server.ensure("172.30.0.0/24").unwrap();
        assert_eq!(server.changes.len(), 1, "it is there: nothing is done");
        // what is there is held to the settings, whoever made it
        assert!(error(server.ensure("172.29.0.0/24")).contains("its subnet is 172.30.0.0/24"));
        assert_eq!(server.changes.len(), 1);
    }

    #[test]
    fn a_network_of_that_name_made_otherwise_is_left_and_not_used() {
        let mut server = Server::new(&INSPECTED.replace(r#"enable_icc":"false""#, r#"enable_icc":"true""#).replace("internal", "x"));
        let e = error(server.ensure("172.30.0.0/24"));
        assert!(e.contains("mikan-addons-v3") && e.contains("com.docker.network.bridge.enable_icc is true, not false"), "{e}");
        assert!(e.contains("docker network rm mikan-addons-v3"), "it says what to do: {e}");
        assert!(server.changes.is_empty(), "{:?}", server.changes);
    }

    #[test]
    fn the_bridge_is_not_made_where_something_else_is() {
        let mut server = Server::new(&OTHERS.replace("172.19.0.0/16", "172.30.0.0/16"));
        let e = error(server.ensure("172.30.0.0/24"));
        assert!(e.contains("172.30.0.0/24") && e.contains("the Docker network shop_default (172.30.0.0/16)"), "{e}");
        let mut server = Server::new(OTHERS);
        server.routes = "172.16.0.0/12 via 10.20.0.1 dev enp7s0";
        let e = error(server.ensure("172.30.0.0/24"));
        assert!(e.contains("the route 172.16.0.0/12 dev enp7s0"), "{e}");
        assert!(server.changes.is_empty(), "{:?}", server.changes);
    }

    // A route that came later, a VPN's, does not stop the addons of a bridge that is there.
    #[test]
    fn a_bridge_that_is_there_is_used_whatever_the_routes() {
        let mut server = Server::new(INSPECTED);
        server.routes = "172.16.0.0/12 dev tun0";
        server.ensure("172.30.0.0/24").unwrap();
        assert!(server.changes.is_empty(), "{:?}", server.changes);
    }

    // Docker puts default-network-opts of daemon.json into the network it makes: with one that is
    // not harmless this is not the bridge, and it does not stay in the way of the next try.
    #[test]
    fn a_network_docker_made_otherwise_is_taken_away_again() {
        let mut server = Server::new(OTHERS);
        server.defaults = &[("com.docker.network.driver.mtu", "1450"), ("com.docker.network.bridge.gateway_mode_ipv4", "routed")];
        let e = error(server.ensure("172.30.0.0/24"));
        assert!(e.contains("com.docker.network.bridge.gateway_mode_ipv4=routed") && e.contains("default-network-opts"), "{e}");
        assert!(!e.contains("mtu"), "{e}");
        assert_eq!(server.changes.len(), 2);
        assert_eq!(server.changes[1], "docker network rm mikan-addons-v3");
        // with the harmless one alone it is the bridge
        server.defaults = &[("com.docker.network.driver.mtu", "1450")];
        server.ensure("172.30.0.0/24").unwrap();
    }

    #[test]
    fn a_docker_that_does_not_answer_is_an_error_and_not_an_absent_bridge() {
        let mut server = Server::new(INSPECTED);
        server.down = true;
        assert!(error(server.ensure("172.30.0.0/24")).contains("Cannot connect to the Docker daemon"));
        assert!(server.choose("172.30.0.0/24").0.is_err());
        assert!(remove_by(&mut |command| server.run(command)).is_err());
        assert!(server.changes.is_empty(), "{:?}", server.changes);
    }

    #[test]
    fn the_subnet_that_is_wanted_is_taken_where_it_is_free() {
        let mut server = Server::new(OTHERS);
        server.routes = "default via 203.0.113.1 dev eth0\n10.20.0.0/16 via 10.20.0.1 dev enp7s0";
        for wanted in ["172.30.0.0/24", "10.7.0.16/28"] {
            let (chosen, said) = server.choose(wanted);
            assert_eq!((chosen.unwrap().as_str(), said.as_str()), (wanted, ""));
        }
        assert!(server.changes.is_empty(), "choosing makes nothing");
    }

    #[test]
    fn another_subnet_is_taken_and_said_where_the_wanted_one_is_not_free() {
        let mut server = Server::new(&OTHERS.replace("172.19.0.0/16", "172.30.0.0/16"));
        let (chosen, said) = server.choose("172.30.0.0/24");
        assert_eq!(chosen.unwrap(), "172.29.0.0/24");
        assert_eq!(
            said,
            "172.30.0.0/24 is also in the Docker network shop_default (172.30.0.0/16): the addons' bridge gets 172.29.0.0/24 instead"
        );
        server.routes = "172.16.0.0/12 dev tun0";
        assert_eq!(server.choose("172.30.0.0/24").0.unwrap(), "10.255.0.0/24");
        server.routes = "172.16.0.0/12 dev tun0\n10.0.0.0/8 dev tun0";
        let (chosen, _) = server.choose("172.30.0.0/24");
        let e = format!("{:#}", chosen.unwrap_err());
        assert!(e.contains("MIKAN_ADDONS_SUBNET"), "it says what to set: {e}");
    }

    // A server whose resolver is behind the gateway of the default route, with no route of its own.
    #[test]
    fn the_bridge_keeps_off_the_servers_name_servers() {
        let mut server = Server::new(OTHERS);
        server.routes = "default via 172.30.1.1 dev eth0 proto static\n172.30.1.0/24 dev eth0 proto kernel scope link src 172.30.1.20\n\
                         local 172.30.1.20 dev eth0 table local proto kernel scope host src 172.30.1.20";
        assert_eq!(server.choose("172.30.0.0/24").0.unwrap(), "172.30.0.0/24");
        server.name_servers = "fd00::2 172.30.0.2";
        let (chosen, said) = server.choose("172.30.0.0/24");
        assert_eq!(chosen.unwrap(), "172.29.0.0/24");
        assert!(said.starts_with("172.30.0.0/24 is also in the network of the name server 172.30.0.2: "), "{said}");
        assert!(error(server.ensure("172.30.0.0/24")).contains("the name server 172.30.0.2"));
        assert!(server.changes.is_empty(), "{:?}", server.changes);
    }

    // To choose anew under a running bridge would leave its addons on the one and the panel on the
    // other.
    #[test]
    fn a_bridge_that_is_there_keeps_its_subnet() {
        let mut server = Server::new(&format!("{INSPECTED}\n{OTHERS}"));
        server.routes = "172.16.0.0/12 dev tun0";
        let (chosen, said) = server.choose("172.30.0.0/24");
        assert_eq!((chosen.unwrap().as_str(), said.as_str()), ("172.30.0.0/24", ""));
    }

    #[test]
    fn the_bridge_goes_and_need_not_be_there() {
        let mut server = Server::new(&format!("{INSPECTED}\n{OTHERS}"));
        remove_by(&mut |command| server.run(command)).unwrap();
        assert_eq!(server.changes, ["docker network rm mikan-addons-v3"]);
        remove_by(&mut |command| server.run(command)).unwrap();
        assert_eq!(server.changes.len(), 1);
        assert_eq!(server.networks.len(), 5, "the others stay");
    }
}
