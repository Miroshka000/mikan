//! What this host gives an installation of addons v3 (§10.1): to a container an address of the
//! bridge with a user of its own, for as long as the installation lives, and to any of them an
//! epoch for every run. The panel tells an installation by them, so none may pass to another: an
//! address that came free is the last to be given again, and an epoch is given once, whatever
//! state a restore puts in place.

#![cfg_attr(not(test), expect(dead_code, reason = "installations are started by later parts of step 6 (§19)"))]

use std::collections::{BTreeMap, BTreeSet};
use std::fmt;
use std::fs;
use std::io::ErrorKind;
use std::net::Ipv4Addr;
use std::path::Path;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

use super::Subnet;
use super::sound::{NUMBER, is_user};
use super::state::{FileKeys, HostState};
use crate::addon::r#gen::CONTAINER_UID_BASE;
use crate::panelfs;

/// Where a container is on the bridge and whom it runs as, UID and GID alike: no other
/// installation has either.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Place {
    pub addr: Ipv4Addr,
    pub uid: u32,
}

impl Place {
    fn new(subnet: Subnet, number: u32) -> Self {
        Self { addr: subnet.address(number), uid: CONTAINER_UID_BASE + number }
    }
}

/// The bridge has no address for one more container: the outcome subnet_full of host.yaml.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct SubnetFull(Subnet);

impl fmt::Display for SubnetFull {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "the subnet of the addons' bridge, {}, has no address left: all {} are taken", self.0, self.0.containers().len())
    }
}

impl std::error::Error for SubnetFull {}

/// The place of the container iid: the one it has, or the first free address past the last one
/// given, round the subnet. It is iid's from here on, while it is stopped as well, until release.
/// The caller writes it into the entry of iid (HostState::v3) and saves the state.
pub fn assign(host: &mut HostState, iid: &str) -> Result<Place, SubnetFull> {
    let subnet = host.net.subnet;
    let containers = subnet.containers();
    let own = host.address_of(iid).and_then(|addr| subnet.number(addr)).filter(|number| containers.contains(number));
    if let Some(number) = own {
        return Ok(Place::new(subnet, number));
    }
    let taken: BTreeSet<u32> = host.addresses_but(iid).filter_map(|addr| subnet.number(addr)).collect();
    let last = host.floor.last_addr.and_then(|addr| subnet.number(addr)).filter(|number| containers.contains(number));
    let next = last.map_or(containers.start, |number| number + 1);
    let free = (next..containers.end).chain(containers.start..next).find(|number| !taken.contains(number));
    let place = Place::new(subnet, free.ok_or(SubnetFull(subnet))?);
    host.floor.last_addr = Some(place.addr);
    host.given.insert(iid.to_owned(), place.addr);
    Ok(place)
}

/// Forgets iid and frees its address. Only for an installation want.json names in removed, once
/// its container is gone: one that want.json merely does not name keeps its place. Its epochs stay on
/// record, so an installation that takes the id later begins above them.
pub fn release(host: &mut HostState, iid: &str) {
    host.v3.installs.remove(iid);
    host.unsound.remove(iid);
    host.given.remove(iid);
    host.floor.forget_owner(iid);
}

/// The next epoch of iid, above every one it has had here or in the state at hand. Each call
/// gives a new one, and state::save puts it on record before the state that shows it.
pub fn next_epoch(host: &mut HostState, iid: &str) -> u64 {
    let last = host.floor.epochs.entry(iid.to_owned()).or_default();
    *last = last.saturating_add(1);
    *last
}

/// Where the floor is below DIR: root's own, and in no backup.
const FLOOR: &str = "addons/v3/epochs.json";

/// What the host has given so far, apart from the state: a restore brings an older state back, and
/// nothing given since may be given again.
#[derive(Serialize, Deserialize, Debug, Clone, Default, PartialEq, Eq)]
pub(super) struct Floor {
    /// The last epoch of every installation there has been, the removed ones too.
    epochs: BTreeMap<String, u64>,
    /// The last address given.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    last_addr: Option<Ipv4Addr>,
    /// The users who had the credentials of external processes when addons v3 were switched off: the
    /// state loses them then (keep_while_off).
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    owners: BTreeMap<String, String>,
    /// The images mikan addon build had made by then, as the state had them. They stay on the server, and
    /// each stays here until the state gives it up (state::save).
    #[serde(default, skip_serializing_if = "Map::is_empty")]
    pub(super) builds: Map<String, Value>,
}

/// Puts on record what want.json knows nothing of, before the state loses its keys of v3: whom it gives
/// the credentials of external processes to, as the admin chose these users, and the images made on this
/// server, which no addon runs by without their record.
pub fn keep_while_off(root: &Path, state: &FileKeys) -> Result<()> {
    let owners: BTreeMap<String, String> = state.owners().filter(|(_, owner)| is_user(owner)).collect();
    let builds = state.builds();
    if owners.is_empty() && builds.is_empty() {
        return Ok(());
    }
    let mut floor = Floor::load(root)?;
    floor.owners.extend(owners);
    floor.builds.extend(builds);
    floor.save(root)
}

impl Floor {
    /// The floor of the server at root. No file is a server that has given nothing yet; one that
    /// does not read is an error, as epochs would start over without it.
    pub(super) fn load(root: &Path) -> Result<Self> {
        let path = root.join(FLOOR);
        match fs::read(&path) {
            Ok(text) => serde_json::from_slice(&text).with_context(|| format!("{} is malformed", path.display())),
            Err(e) if e.kind() == ErrorKind::NotFound => Ok(Self::default()),
            Err(e) => Err(e).with_context(|| format!("read {}", path.display())),
        }
    }

    pub(super) fn save(&self, root: &Path) -> Result<()> {
        panelfs::write_root(&root.join(FLOOR), serde_json::to_string_pretty(self)?.as_bytes())
    }

    /// Who had the credentials of iid when addons v3 were switched off; "" for nobody.
    pub(super) fn owner(&self, iid: &str) -> &str {
        self.owners.get(iid).map_or("", String::as_str)
    }

    pub(super) fn forget_owner(&mut self, iid: &str) {
        self.owners.remove(iid);
    }

    /// Takes note of an epoch iid has had; 0 is none, as in an entry without an address.
    pub(super) fn raise(&mut self, iid: &str, epoch: u64) {
        if NUMBER.contains(&epoch) {
            let last = self.epochs.entry(iid.to_owned()).or_default();
            *last = epoch.max(*last);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::fixture::{container, server};
    use crate::addon::v3::{Net, state};

    /// Gives iid a place and writes its entry, as a start does.
    fn put(host: &mut HostState, iid: &str) -> Ipv4Addr {
        let place = assign(host, iid).unwrap();
        let epoch = next_epoch(host, iid);
        host.v3.installs.insert(iid.to_owned(), container(place, epoch));
        place.addr
    }

    fn ip(text: &str) -> Ipv4Addr {
        text.parse().unwrap()
    }

    // The gateway, the DNS server nobody answers at and the broadcast address are given to nobody; an
    // address that came free waits until every other has had its turn.
    #[test]
    fn addresses_go_round_the_subnet() {
        let (root, net) = server("round", "10.7.0.16/28");
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!(assign(&mut host, "a").unwrap(), Place { addr: ip("10.7.0.18"), uid: 60902 });
        assert_eq!(assign(&mut host, "b").unwrap(), Place { addr: ip("10.7.0.19"), uid: 60903 }, "a's is a's before it has an entry");
        assert_eq!(put(&mut host, "b"), ip("10.7.0.19"), "asked twice, the same");
        release(&mut host, "b");
        let rest: Vec<Ipv4Addr> = (4..14).map(|n| put(&mut host, &format!("x{n}"))).collect();
        assert_eq!(rest, (20..30).map(|last| Ipv4Addr::new(10, 7, 0, last)).collect::<Vec<_>>());
        assert_eq!(put(&mut host, "c"), ip("10.7.0.19"), "the one that came free, once the others had their turn");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_full_subnet_says_so() {
        let (root, net) = server("full", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        for n in 0..252 {
            put(&mut host, &format!("addon-{n}"));
        }
        let full = assign(&mut host, "one-more").unwrap_err();
        assert_eq!(full.to_string(), "the subnet of the addons' bridge, 172.30.0.0/24, has no address left: all 252 are taken");
        assert_eq!(put(&mut host, "addon-7"), ip("172.30.0.9"), "who has one keeps it");
        release(&mut host, "addon-100");
        assert_eq!(assign(&mut host, "one-more").unwrap(), Place { addr: ip("172.30.0.102"), uid: 61002 });
        fs::remove_dir_all(&root).unwrap();
    }

    // The place outlives a stop, a restart of the command and the removal of others; what was
    // given last is remembered with it.
    #[test]
    fn a_place_is_kept_until_it_is_released() {
        let (root, net) = server("kept", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        for iid in ["a", "b", "c"] {
            put(&mut host, iid);
        }
        state::save(&mut host).unwrap();
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!(assign(&mut host, "b").unwrap().addr, ip("172.30.0.3"));
        for iid in ["b", "c"] {
            release(&mut host, iid);
        }
        state::save(&mut host).unwrap();
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!(host.v3.installs.keys().collect::<Vec<_>>(), ["a"]);
        assert_eq!(assign(&mut host, "d").unwrap().addr, ip("172.30.0.5"), "not c's, which has just come free");
        assert_eq!(assign(&mut host, "b").unwrap().addr, ip("172.30.0.6"), "a new installation under an old id is a new one");
        fs::remove_dir_all(&root).unwrap();
    }

    // Another subnet has addresses of its own: every container gets one there, from the first on.
    #[test]
    fn a_new_subnet_gives_new_addresses() {
        let (root, net) = server("moved", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        for iid in ["a", "b", "c"] {
            put(&mut host, iid);
        }
        state::save(&mut host).unwrap();
        let moved = Net { subnet: Subnet::parse("172.29.0.0/24").unwrap(), ..net };
        let mut host = state::load(&root, &moved).unwrap();
        assert!(host.v3.installs.is_empty(), "no address of the old subnet is one of the new bridge");
        assert_eq!(put(&mut host, "c"), ip("172.29.0.2"));
        assert_eq!(host.v3.installs["c"].epoch, 2, "the epoch goes on");
        fs::remove_dir_all(&root).unwrap();
    }

    // An epoch is above every one before it: of this state, of a state a restore put aside for an
    // older one, and of an installation removed under the same id.
    #[test]
    fn epochs_never_go_back() {
        let (root, net) = server("epochs", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!((next_epoch(&mut host, "a"), next_epoch(&mut host, "a"), next_epoch(&mut host, "b")), (1, 2, 1), "from 1 on, each once");
        put(&mut host, "a");
        state::save(&mut host).unwrap();
        let older = fs::read(root.join("addons/state.json")).unwrap();
        for _ in 0..4 {
            put(&mut host, "a");
        }
        state::save(&mut host).unwrap();
        // a restore: the state is of epoch 3, the server has given 7
        fs::write(root.join("addons/state.json"), &older).unwrap();
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!(host.v3.installs["a"].epoch, 3);
        assert_eq!(next_epoch(&mut host, "a"), 8);
        // a restore on a new server: the state is all there is
        fs::remove_file(root.join(FLOOR)).unwrap();
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!((next_epoch(&mut host, "a"), next_epoch(&mut host, "b")), (4, 1));
        release(&mut host, "a");
        state::save(&mut host).unwrap();
        let mut host = state::load(&root, &net).unwrap();
        assert_eq!(next_epoch(&mut host, "a"), 5, "a removed installation's are not given again");
        fs::remove_dir_all(&root).unwrap();
    }

    // Past the last epoch the panel can hold there is an error, not the first one again; and a
    // number no epoch can be, in an entry of a state, does not count as one.
    #[test]
    fn epochs_end_and_do_not_begin_again() {
        let (root, net) = server("last-epoch", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        for none in [0, u64::MAX] {
            host.floor.raise("a", none);
            assert!(host.floor.epochs.is_empty(), "{none}");
        }
        host.floor.raise("a", i64::MAX.unsigned_abs());
        put(&mut host, "a");
        let e = state::save(&mut host).unwrap_err().to_string();
        assert!(e.contains("its epoch is out of range"), "{e}");
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_floor_that_does_not_read_is_an_error() {
        use std::os::unix::fs::PermissionsExt;
        let (root, net) = server("floor", "172.30.0.0/24");
        let mut host = state::load(&root, &net).unwrap();
        put(&mut host, "a");
        state::save(&mut host).unwrap();
        let path = root.join(FLOOR);
        assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        assert_eq!(fs::metadata(path.parent().unwrap()).unwrap().permissions().mode() & 0o777, 0o700);
        assert_eq!(fs::read_to_string(&path).unwrap(), "{\n  \"epochs\": {\n    \"a\": 1\n  },\n  \"last_addr\": \"172.30.0.2\"\n}");
        for bad in ["", "{", "[]", r#"{"epochs":{"a":-1}}"#, r#"{"epochs":{},"last_addr":"x"}"#] {
            fs::write(&path, bad).unwrap();
            let e = format!("{:#}", state::load(&root, &net).unwrap_err());
            assert!(e.contains("addons/v3/epochs.json is malformed"), "{bad:?}: {e}");
        }
        fs::remove_dir_all(&root).unwrap();
    }
}
