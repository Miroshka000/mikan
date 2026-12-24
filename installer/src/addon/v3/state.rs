//! The host's state of addons v3: the installations it keeps, what it found it can do, its bridge
//! and the want.json it has applied. They are four keys of state.json (gen::StateV3), next to
//! those of protocols 1 and 2, in root's copy and in the panel's.
//!
//! A change is a load, the change and a save, all under the shared lock (crate::lock), or a change
//! of another command in between is lost. To read the state takes no lock: the file is replaced
//! at once, never written over.

#![cfg_attr(not(test), expect(dead_code, reason = "installations are started by later parts of step 6 (§19)"))]

use std::collections::{BTreeMap, BTreeSet};
use std::fs;
use std::io::ErrorKind;
use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, anyhow, bail};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

use super::alloc::Floor;
use super::sound::{one_line, sound_local_build, sound_v3};
use super::{Net, Subnet, enabled};
use crate::addon::r#gen::{EXTERNAL_ADDR, LocalBuild, RuntimeType, StateInstall, StateV3, V3Off, V3OffCode};
use crate::addon::validate::valid_id;
use crate::addon::{ROOT_STATE, State, load_from, save_in};
use crate::config::{ADDONS_V3, Config};

/// The keys of v3 in state.json, each as the file has it: one that does not read, or an entry of a
/// newer mikan's, must cost neither the rest nor the addons of protocols 1 and 2.
#[derive(Serialize, Deserialize, Debug, Clone, Default, PartialEq)]
pub struct FileKeys {
    #[serde(default, skip_serializing_if = "Value::is_null")]
    installs: Value,
    #[serde(default, skip_serializing_if = "Value::is_null")]
    host_features: Value,
    #[serde(default, skip_serializing_if = "Value::is_null")]
    bridge: Value,
    #[serde(default, skip_serializing_if = "Value::is_null")]
    want_gen: Value,
    #[serde(default, skip_serializing_if = "Value::is_null")]
    builds: Value,
    #[serde(default, skip_serializing_if = "Value::is_null")]
    v3_off: Value,
}

impl FileKeys {
    /// What stays of the keys where addons v3 are off: why they are.
    pub(in crate::addon) fn while_off(&self) -> Self {
        Self { v3_off: self.v3_off.clone(), ..Self::default() }
    }

    /// The external processes that have an owner, each with that.
    pub(super) fn owners(&self) -> impl Iterator<Item = (String, String)> {
        let owner = |entry: &Value| entry.get("owner")?.as_str().filter(|owner| !owner.is_empty()).map(str::to_owned);
        let installs = self.installs.as_object().into_iter().flatten().filter(|(iid, _)| valid_id(iid));
        installs.filter(|(_, entry)| is_external(entry)).filter_map(move |(iid, entry)| Some((iid.clone(), owner(entry)?)))
    }

    /// The images made on this server.
    pub(super) fn builds(&self) -> Map<String, Value> {
        self.builds.as_object().cloned().unwrap_or_default()
    }
}

/// The state at hand: load gives it, alloc and its holder change it, save writes it.
#[derive(Debug)]
pub struct HostState {
    /// The keys of the contract. Every entry of installs is sound (sound::sound_v3) when it is
    /// loaded and must be when it is saved; bridge is the net's this state was loaded for.
    pub v3: StateV3,
    /// The entries of installs that are not sound for this bridge, by iid, as the file has them: a
    /// newer mikan's, or those of another subnet. Nothing runs by them. They stay in the file, and
    /// their addresses are nobody else's, until their installations are started anew or released.
    pub(super) unsound: Map<String, Value>,
    /// The addresses alloc::assign has given, by iid: an entry may not be written yet.
    pub(super) given: BTreeMap<String, Ipv4Addr>,
    pub(super) floor: Floor,
    pub(super) net: Net,
    /// The server's directory, DIR but for a test's.
    root: PathBuf,
}

/// The state of the server at root (DIR) for the bridge net. An entry that is not sound there is
/// said on stderr and kept out of installs: its addon has none until it is started anew.
pub fn load(root: &Path, net: &Net) -> Result<HostState> {
    let file = load_from(&root.join(ROOT_STATE))?.v3;
    let floor = Floor::load(root)?;
    let mut builds = floor.builds.clone();
    builds.extend(readable::<Map<String, Value>>("builds", file.builds));
    let mut host = HostState {
        v3: StateV3 {
            installs: BTreeMap::new(),
            host_features: readable("host_features", file.host_features),
            bridge: Some(net.in_state()),
            want_gen: readable("want_gen", file.want_gen),
            builds: builds_in(builds),
            // This is the state of a server that has them on.
            v3_off: None,
        },
        unsound: Map::new(),
        given: BTreeMap::new(),
        floor,
        net: *net,
        root: root.to_path_buf(),
    };
    let installs: Map<String, Value> = readable("installs", file.installs);
    let shared = shared_addresses(&installs);
    for (iid, value) in installs {
        host.take(iid, value, &shared);
    }
    Ok(host)
}

/// Whether the server at root has an installation of protocol 3, a sound one or not.
pub fn has_installs(root: &Path) -> Result<bool> {
    let file = load_from(&root.join(ROOT_STATE))?.v3;
    Ok(file.installs.as_object().is_some_and(|installs| !installs.is_empty()))
}

/// Writes the state in both copies, the epochs and the last address first (alloc::Floor): what the
/// panel or a container can see has been put on record. Refused, with nothing written, where
/// addons v3 are off, and for an entry that is not sound. The caller holds the shared lock.
pub fn save(host: &mut HostState) -> Result<()> {
    let mut file = in_file(host)?;
    save_in(&host.root, &mut file)
}

/// The state of the server at root with these features of the host in it, for a write that changes more of it
/// (addon::save_moved). As in save, the epochs and the last address are on record already.
pub(in crate::addon) fn with_features(root: &Path, features: Vec<String>) -> Result<State> {
    let mut host = load(root, &Net::from_config(&Config::load(root)?)?)?;
    host.v3.host_features = features;
    in_file(&mut host)
}

/// The whole state with the keys of host in it.
fn in_file(host: &mut HostState) -> Result<State> {
    if !enabled(&Config::load(&host.root)?) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\"): their state is not written");
    }
    host.settle()?;
    host.floor.save(&host.root)?;
    let mut file = load_from(&host.root.join(ROOT_STATE))?;
    file.v3 = host.file_keys()?;
    Ok(file)
}

/// Tells the panel why addons v3 are off on the server at root, None: nothing that it lacks. Written
/// only when it is not what the state says already. The caller holds the shared lock.
pub(super) fn tell_off(root: &Path, code: Option<V3OffCode>) -> Result<()> {
    let mut file = load_from(&root.join(ROOT_STATE))?;
    let v3_off = code.map_or(Ok(Value::Null), |code| serde_json::to_value(V3Off { code }))?;
    if file.v3.v3_off == v3_off {
        return Ok(());
    }
    file.v3.v3_off = v3_off;
    save_in(root, &mut file)
}

impl HostState {
    /// Takes one entry of the file: into installs when it is sound, aside when it is not. An id no
    /// installation can have is nobody's, and its entry goes.
    fn take(&mut self, iid: String, value: Value, shared: &BTreeSet<String>) {
        let epoch = value.get("epoch").and_then(Value::as_u64).unwrap_or_default();
        let fault = match self.read_entry(&iid, &value, shared) {
            Ok(entry) => {
                self.floor.raise(&iid, epoch);
                self.v3.installs.insert(iid, entry);
                return;
            }
            Err(fault) => one_line(&fault.to_string()),
        };
        crate::warn(&format!("mikan: the installation {iid:?} in the addons' state is not sound and is not used: {fault}"));
        if valid_id(&iid) {
            self.floor.raise(&iid, epoch);
            self.unsound.insert(iid, value);
        }
    }

    fn read_entry(&self, iid: &str, value: &Value, shared: &BTreeSet<String>) -> Result<StateInstall> {
        let entry = StateInstall::deserialize(value)?;
        sound_v3(&self.net, iid, &entry).map_err(anyhow::Error::msg)?;
        if shared.contains(&entry.addr) {
            bail!("another one has its address, {}", entry.addr);
        }
        Ok(entry)
    }

    /// Makes installs what the file takes: every error of an outcome one line, every entry sound,
    /// no address twice, and every epoch on record. An entry takes the place of the unsound one.
    fn settle(&mut self) -> Result<()> {
        let mut addresses = BTreeSet::new();
        for (iid, entry) in &mut self.v3.installs {
            if let Some(last) = &mut entry.last {
                last.error = one_line(&last.error);
            }
            sound_v3(&self.net, iid, entry).map_err(|fault| anyhow!("the state of the addon {iid:?} is not written: {fault}"))?;
            if entry.addr != EXTERNAL_ADDR && !entry.addr.is_empty() && !addresses.insert(&entry.addr) {
                bail!("the state of the addon {iid:?} is not written: another one has its address, {}", entry.addr);
            }
            self.floor.raise(iid, entry.epoch);
            if entry.runtime == Some(RuntimeType::Container) {
                self.floor.forget_owner(iid);
            }
            self.unsound.remove(iid);
        }
        self.floor.builds.retain(|id, _| self.v3.builds.contains_key(id));
        Ok(())
    }

    /// The keys as the file takes them, with the entries that are not sound as they were.
    fn file_keys(&self) -> Result<FileKeys> {
        let mut keys = FileKeys::deserialize(serde_json::to_value(&self.v3)?)?;
        if !self.unsound.is_empty() {
            let mut installs = self.unsound.clone();
            if let Value::Object(sound) = keys.installs {
                installs.extend(sound);
            }
            keys.installs = Value::Object(installs);
        }
        Ok(keys)
    }

    /// Whether an installation has the build with this digest: runs it, ran it last or was to run it.
    pub(super) fn has_build(&self, digest: &str) -> bool {
        let sound =
            self.v3.installs.values().any(|entry| entry.digest == digest || entry.last.as_ref().is_some_and(|last| last.digest == digest));
        sound || self.unsound.values().any(|entry| entry.get("digest").and_then(Value::as_str) == Some(digest))
    }

    /// The address given for iid, or the one in its entry; that of an unsound entry is not its.
    pub(super) fn address_of(&self, iid: &str) -> Option<Ipv4Addr> {
        let given = self.given.get(iid).copied();
        given.or_else(|| self.v3.installs.get(iid).and_then(|entry| entry.addr.parse().ok()))
    }

    /// The addresses that are of the others: in their entries, sound or not, and given.
    pub(super) fn addresses_but(&self, iid: &str) -> impl Iterator<Item = Ipv4Addr> {
        let sound = self.v3.installs.iter().map(|(other, entry)| (other, entry.addr.parse().ok()));
        let unsound = self.unsound.iter().map(|(other, value)| (other, address_in(value).and_then(|addr| addr.parse().ok())));
        let given = self.given.iter().map(|(other, addr)| (other, Some(*addr)));
        sound.chain(unsound).chain(given).filter_map(move |(other, addr)| addr.filter(|_| other != iid))
    }
}

/// The state in the file, null when there is none, for a stop: neither the settings nor the epochs
/// have to read for it, and of the state no more than what it looks at.
pub(super) fn raw(root: &Path) -> Result<Value> {
    let path = root.join(ROOT_STATE);
    let text = match fs::read(&path) {
        Ok(text) => text,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(Value::Null),
        Err(e) => return Err(e).with_context(|| format!("read {}", path.display())),
    };
    serde_json::from_slice(&text).with_context(|| format!("{} is malformed", path.display()))
}

/// The addresses the state in the file gives to containers, by iid, for a stop: it has to cut off
/// whatever may run there. So an entry counts that is not sound, and one of an address two have;
/// and the bridge is the one these addresses were given on, whatever the settings say since.
pub(super) fn addresses(root: &Path) -> Result<BTreeMap<String, Ipv4Addr>> {
    let file = raw(root)?;
    let Some(bridge) = file.pointer("/bridge/subnet").and_then(Value::as_str) else { return Ok(BTreeMap::new()) };
    let subnet = Subnet::parse(bridge).with_context(|| format!("the bridge in {}", root.join(ROOT_STATE).display()))?;
    let of_container = |entry: &Value| {
        let addr: Ipv4Addr = address_in(entry)?.parse().ok()?;
        subnet.number(addr).filter(|number| subnet.containers().contains(number)).map(|_| addr)
    };
    Ok(installs_in(&file).filter_map(|(iid, entry)| Some((iid.clone(), of_container(entry)?))).collect())
}

/// The installations that are processes of the admin's by the state in the file, for a stop: it has
/// no container of theirs to end.
pub(super) fn externals(root: &Path) -> Result<BTreeSet<String>> {
    Ok(installs_in(&raw(root)?).filter(|(_, entry)| is_external(entry)).map(|(iid, _)| iid.clone()).collect())
}

fn is_external(entry: &Value) -> bool {
    entry.get("runtime").and_then(|runtime| RuntimeType::deserialize(runtime).ok()) == Some(RuntimeType::External)
}

fn installs_in(file: &Value) -> impl Iterator<Item = (&String, &Value)> {
    file.get("installs").and_then(Value::as_object).into_iter().flatten()
}

fn address_in(entry: &Value) -> Option<&str> {
    entry.get("addr")?.as_str()
}

/// The addresses more than one entry has, but for that of external processes: whose such an address
/// is nobody can tell, so it is neither's.
fn shared_addresses(installs: &Map<String, Value>) -> BTreeSet<String> {
    let mut seen = BTreeSet::new();
    let addresses = installs.iter().filter(|(iid, _)| valid_id(iid)).filter_map(|(_, entry)| address_in(entry));
    let of_containers = addresses.filter(|addr| !addr.is_empty() && *addr != EXTERNAL_ADDR);
    of_containers.filter(|addr| !seen.insert(*addr)).map(str::to_owned).collect()
}

/// The local builds that are sound; the others are said on stderr, and nothing runs by them.
fn builds_in(entries: Map<String, Value>) -> BTreeMap<String, LocalBuild> {
    let read = |id: &str, value: Value| -> Result<LocalBuild> {
        let build = LocalBuild::deserialize(value)?;
        sound_local_build(id, &build).map_err(anyhow::Error::msg)?;
        Ok(build)
    };
    let mut builds = BTreeMap::new();
    for (id, value) in entries {
        match read(&id, value) {
            Ok(build) => {
                builds.insert(id, build);
            }
            Err(fault) => {
                let fault = one_line(&fault.to_string());
                crate::warn(&format!("mikan: the build {id:?} in the addons' state is not sound and is not used: {fault}"));
            }
        }
    }
    builds
}

/// The value of a key of v3, its zero value when the key is not there or does not read.
fn readable<T: DeserializeOwned + Default>(key: &str, value: Value) -> T {
    if value.is_null() {
        return T::default();
    }
    T::deserialize(value).unwrap_or_else(|fault| {
        crate::warn(&format!("mikan: {key} of the addons' state is malformed and is not used: {}", one_line(&fault.to_string())));
        T::default()
    })
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::super::alloc::{assign, next_epoch, release};
    use super::super::fixture::{container, net, server};
    use super::*;
    use crate::addon::PANEL_DIR;
    use crate::addon::r#gen::{Last, Outcome, Status};
    use crate::testdir::file;

    /// The state of the shared example: the panel's tests read the same file.
    const EXAMPLE: &str = include_str!("../../../../testdata/addons-v3/host/state.json");

    fn example() -> Value {
        serde_json::from_str(EXAMPLE).unwrap()
    }

    // The panel reads the reasons of the shared example. One is there only while the switch is off, and
    // until the server is found to lack something else or nothing.
    #[test]
    fn why_addons_v3_are_off_is_told_while_they_are() {
        let states: Vec<Value> = serde_json::from_str(include_str!("../../../../testdata/addons-v3/host/state-off.json")).unwrap();
        let (root, net) = server("off", "172.30.0.0/24");
        let on = fs::read_to_string(root.join(crate::config::FILE)).unwrap();
        file(&root, crate::config::FILE, r#"{"MIKAN_VERSION":"3.0.0"}"#);
        for state in &states {
            let V3Off { code } = V3Off::deserialize(&state["v3_off"]).unwrap();
            tell_off(&root, Some(code)).unwrap();
            assert_eq!(written(&root)["v3_off"], state["v3_off"]);
        }
        assert!(!states.is_empty());
        save_in(&root, &mut load_from(&root.join(ROOT_STATE)).unwrap()).unwrap();
        assert!(written(&root).get("v3_off").is_some(), "a change of another addon loses it not");
        file(&root, crate::config::FILE, &on);
        save(&mut load(&root, &net).unwrap()).unwrap();
        assert!(written(&root).get("v3_off").is_none(), "they are on");
        file(&root, crate::config::FILE, r#"{"MIKAN_VERSION":"3.0.0"}"#);
        tell_off(&root, Some(V3OffCode::NoNft)).unwrap();
        tell_off(&root, None).unwrap();
        assert!(written(&root).get("v3_off").is_none(), "nothing is lacking any more");
        fs::remove_dir_all(&root).unwrap();
    }

    // Their images stay on the server when the switch goes off: an addon that runs by one runs again
    // when it is on. What makes room for another later is gone for good.
    #[test]
    fn the_builds_outlive_the_switch() {
        let (root, net) = server("switch", "172.30.0.0/24");
        file(&root, ROOT_STATE, EXAMPLE);
        let builds = load(&root, &net).unwrap().v3.builds;
        assert!(!builds.is_empty());
        let settings = fs::read_to_string(root.join(crate::config::FILE)).unwrap();
        file(&root, crate::config::FILE, r#"{"MIKAN_ADDONS_V3":"off"}"#);
        save_in(&root, &mut load_from(&root.join(ROOT_STATE)).unwrap()).unwrap();
        assert!(written(&root).get("builds").is_none(), "the panel is not told of them meanwhile");
        file(&root, crate::config::FILE, &settings);
        let mut host = load(&root, &net).unwrap();
        assert_eq!(host.v3.builds, builds);
        save(&mut host).unwrap();
        host.v3.builds.clear();
        save(&mut host).unwrap();
        assert!(load(&root, &net).unwrap().v3.builds.is_empty());
        fs::remove_dir_all(&root).unwrap();
    }

    /// Both copies of the state, which are one text.
    fn written(root: &Path) -> Value {
        let text = fs::read(root.join(ROOT_STATE)).unwrap();
        assert_eq!(fs::read(root.join(PANEL_DIR).join("state.json")).unwrap(), text);
        serde_json::from_slice(&text).unwrap()
    }

    // The example goes through the host whole: every key of the contract, every entry, and beside
    // them the addons of protocol 1 and their last request, which a change of v3 leaves as they are.
    #[test]
    fn the_example_is_read_and_written_as_it_is() {
        let (root, net) = server("example", "172.30.0.0/24");
        file(&root, ROOT_STATE, EXAMPLE);
        let mut host = load(&root, &net).unwrap();
        assert_eq!(host.v3, serde_json::from_value(example()).unwrap());
        assert!(host.unsound.is_empty());
        save(&mut host).unwrap();
        let mut want = example();
        want["host_version"] = crate::version().into();
        assert_eq!(written(&root), want);
        // and a change shows where it was made alone
        host.v3.installs.get_mut("crm").unwrap().status = Status::Stopped;
        release(&mut host, "mailer");
        save(&mut host).unwrap();
        want["installs"]["crm"]["status"] = "stopped".into();
        assert!(want["installs"].as_object_mut().unwrap().remove("mailer").is_some());
        assert_eq!(written(&root), want);
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn the_file_has_every_key_of_the_contract() {
        let mut contract = serde_json::to_value(serde_json::from_value::<StateV3>(example()).unwrap()).unwrap();
        assert_eq!(contract.as_object().unwrap().len(), 5, "the example has them all");
        assert_eq!(serde_json::to_value(FileKeys::deserialize(&contract).unwrap()).unwrap(), contract.take());
    }

    // Off is off: nothing is written, not even the epochs, and what is there stays.
    #[test]
    fn nothing_is_written_where_addons_v3_are_off() {
        let (root, net) = server("off", "172.30.0.0/24");
        file(&root, ROOT_STATE, r#"{"adapters":{}}"#);
        let mut host = load(&root, &net).unwrap();
        let place = assign(&mut host, "a").unwrap();
        let epoch = next_epoch(&mut host, "a");
        host.v3.installs.insert("a".into(), container(place, epoch));
        for settings in ["{}", r#"{"MIKAN_ADDONS_V3":"off"}"#, r#"{"MIKAN_ADDONS_V3":"on","MIKAN_MODE":"node"}"#] {
            file(&root, crate::config::FILE, settings);
            let e = save(&mut host).unwrap_err().to_string();
            assert!(e.contains("addons v3 are off"), "{e}");
        }
        assert_eq!(fs::read_to_string(root.join(ROOT_STATE)).unwrap(), r#"{"adapters":{}}"#);
        assert!(!root.join("addons/v3").exists() && !root.join(PANEL_DIR).exists());
        fs::remove_dir_all(&root).unwrap();
    }

    // An entry this host could not have written runs nothing. It stays in the file until its addon
    // is started anew, as a newer mikan may come back to it, and its address is given to nobody else.
    #[test]
    fn an_unsound_entry_is_kept_aside() {
        let (root, net) = server("aside", "172.30.0.0/24");
        let future = json!({"status": "hibernating", "addr": "172.30.0.7", "epoch": 5, "nap": 1.5});
        let elsewhere = json!({"runtime": "container", "uid": 60902, "addr": "10.0.0.2", "epoch": 3, "status": "running",
            "digest": format!("sha256:{}", "a".repeat(64)), "manifest_sha256": "b".repeat(64)});
        let mut state = example();
        state["installs"]["future"] = future.clone();
        state["installs"]["elsewhere"] = elsewhere.clone();
        state["installs"]["../x"] = future.clone();
        state["installs"]["number"] = json!(5);
        file(&root, ROOT_STATE, &state.to_string());
        let mut host = load(&root, &net).unwrap();
        assert_eq!(host.v3, serde_json::from_value(example()).unwrap(), "the sound ones and they alone");
        assert_eq!(assign(&mut host, "new").unwrap().addr.to_string(), "172.30.0.6");
        assert_eq!(assign(&mut host, "newer").unwrap().addr.to_string(), "172.30.0.8", "0.7 is the unsound one's");
        save(&mut host).unwrap();
        let after = written(&root);
        assert_eq!(
            (&after["installs"]["future"], &after["installs"]["elsewhere"], &after["installs"]["number"]),
            (&future, &elsewhere, &json!(5))
        );
        assert!(after["installs"].get("../x").is_none(), "nobody can ask for it, so nobody keeps it");
        // started anew it is an installation like any other, its epochs go on
        let mut host = load(&root, &net).unwrap();
        let place = assign(&mut host, "future").unwrap();
        let epoch = next_epoch(&mut host, "future");
        assert_eq!((place.addr.to_string().as_str(), epoch), ("172.30.0.9", 6));
        host.v3.installs.insert("future".into(), container(place, epoch));
        release(&mut host, "elsewhere");
        save(&mut host).unwrap();
        let after = written(&root);
        assert_eq!(after["installs"]["future"], serde_json::to_value(container(place, epoch)).unwrap());
        assert!(after["installs"].get("elsewhere").is_none(), "removed");
        fs::remove_dir_all(&root).unwrap();
    }

    // What a build was made of is shown to the admin: an entry no mikan has written is none.
    #[test]
    fn an_unsound_build_is_dropped() {
        let (root, net) = server("builds", "172.30.0.0/24");
        let (id, build) = example()["builds"].as_object().unwrap().iter().next().map(|(id, build)| (id.clone(), build.clone())).unwrap();
        let mut state = example();
        let spoilt = |key: &str, value: Value| {
            let mut build = build.clone();
            build[key] = value;
            build
        };
        for (n, bad) in [
            spoilt("ref", "acme/crm".into()),
            spoilt("context_sha256", "x".into()),
            spoilt("from", json!([])),
            spoilt("from", json!(["FROM a\u{202e}b"])),
            spoilt("external", json!(vec!["ADD x"; 21])),
            spoilt("built_at", 0.into()),
            json!(5),
        ]
        .into_iter()
        .enumerate()
        {
            state["builds"][format!("sha256:{}", n.to_string().repeat(64))] = bad;
        }
        state["builds"]["latest"] = build;
        file(&root, ROOT_STATE, &state.to_string());
        let host = load(&root, &net).unwrap();
        assert_eq!(host.v3.builds.keys().collect::<Vec<_>>(), [&id]);
        fs::remove_dir_all(&root).unwrap();
    }

    // Two installations at one address: whose it is nobody can tell, so neither is taken, and each
    // gets an address anew. External processes are all at 127.0.0.1.
    #[test]
    fn an_address_two_have_is_neithers() {
        let (root, net) = server("shared", "172.30.0.0/24");
        let mut state = example();
        state["installs"]["telegram-2"] = state["installs"]["telegram"].clone();
        state["installs"]["own-bot-2"] = state["installs"]["own-bot"].clone();
        file(&root, ROOT_STATE, &state.to_string());
        let mut host = load(&root, &net).unwrap();
        let taken: Vec<&str> = host.v3.installs.keys().map(String::as_str).collect();
        assert_eq!(taken, ["crm", "exporter", "mailer", "own-bot", "own-bot-2", "referrals"]);
        let places = ["telegram", "telegram-2"].map(|iid| assign(&mut host, iid).unwrap().addr.to_string());
        assert_eq!(places, ["172.30.0.6", "172.30.0.7"]);
        // nor does the host write such a state
        let twice = host.v3.installs["crm"].clone();
        host.v3.installs.insert("crm-2".into(), twice);
        let e = save(&mut host).unwrap_err().to_string();
        assert!(e.contains("crm-2") && e.contains("another one has its address, 172.30.0.4"), "{e}");
        fs::remove_dir_all(&root).unwrap();
    }

    // What the host is about to write is held to the same as what it reads; the error of an outcome,
    // which may quote anything, is made one line instead.
    #[test]
    fn only_a_sound_state_is_written() {
        let (root, net) = server("sound", "172.30.0.0/24");
        let mut host = load(&root, &net).unwrap();
        let place = assign(&mut host, "a").unwrap();
        let mut entry = container(place, 0);
        entry.last = Some(Last {
            r#gen: 7,
            rev: 1,
            digest: entry.digest.clone(),
            manifest_sha256: entry.manifest_sha256.clone(),
            state: Outcome::Failed,
            code: "start_failed".into(),
            error: format!("docker said:\n{}", "x".repeat(5000)),
        });
        host.v3.installs.insert("a".into(), entry.clone());
        let e = save(&mut host).unwrap_err().to_string();
        assert_eq!(e, "the state of the addon \"a\" is not written: its epoch is out of range");
        assert!(!root.join(ROOT_STATE).exists() && !root.join("addons/v3").exists());
        host.v3.installs.get_mut("a").unwrap().epoch = next_epoch(&mut host, "a");
        save(&mut host).unwrap();
        let error = written(&root)["installs"]["a"]["last"]["error"].as_str().unwrap().to_owned();
        assert!(error.starts_with("docker said: xxx") && error.len() == 300, "{error}");
        fs::remove_dir_all(&root).unwrap();
    }

    // An epoch is on record before the state that shows it: when the state cannot be written, the
    // next start still gets a new one.
    #[test]
    fn epochs_are_on_record_before_the_state() {
        let (root, net) = server("order", "172.30.0.0/24");
        let mut host = load(&root, &net).unwrap();
        let place = assign(&mut host, "a").unwrap();
        let epoch = next_epoch(&mut host, "a");
        host.v3.installs.insert("a".into(), container(place, epoch));
        fs::remove_dir_all(root.join("data/panel")).unwrap();
        assert!(save(&mut host).is_err(), "the panel's copy has no directory");
        fs::remove_file(root.join(ROOT_STATE)).unwrap();
        let mut host = load(&root, &net).unwrap();
        assert_eq!(next_epoch(&mut host, "a"), 2);
        fs::remove_dir_all(&root).unwrap();
    }

    // A key of v3 that does not read is as good as absent, and costs the addons of protocols 1 and 2
    // nothing.
    #[test]
    fn a_malformed_key_costs_nothing_else() {
        let (root, net) = server("malformed", "172.30.0.0/24");
        let mut state = example();
        let unread = [
            ("installs", json!([1])),
            ("host_features", json!({"a": 1})),
            ("bridge", json!("x")),
            ("want_gen", json!(-1)),
            ("builds", json!([1])),
        ];
        for (key, value) in unread {
            state[key] = value;
        }
        file(&root, ROOT_STATE, &state.to_string());
        assert_eq!(load_from(&root.join(ROOT_STATE)).unwrap().adapters.len(), 1);
        let host = load(&root, &net).unwrap();
        assert_eq!(host.v3, StateV3 { bridge: Some(net.in_state()), ..StateV3::default() });
        fs::remove_dir_all(&root).unwrap();
    }

    // A stop goes by these: whoever may run at an address of the bridge has it, by an entry that is
    // not sound or that another one has the address of as well. What is no container's address is
    // none, whatever is written there: it goes into a rule of the firewall.
    #[test]
    fn addresses_are_of_every_container_there_may_be() {
        let (root, _) = server("addresses", "10.7.0.16/28");
        let all = || addresses(&root);
        assert!(all().unwrap().is_empty(), "no state is no container");
        let mut state = example();
        state["installs"]["future"] = json!({"status": "hibernating", "addr": "172.30.0.9"});
        state["installs"]["twin"] = json!({"addr": "172.30.0.9"});
        for (iid, addr) in [
            ("gateway", json!("172.30.0.1")),
            ("stub", json!("172.30.0.254")),
            ("broadcast", json!("172.30.0.255")),
            ("network", json!("172.30.0.0")),
            ("elsewhere", json!("10.0.0.2")),
            ("rule", json!("172.30.0.3 } drop")),
            ("number", json!(5)),
        ] {
            state["installs"][iid] = json!({"addr": addr});
        }
        state["installs"]["no-entry"] = json!([1]);
        state["adapters"] = json!("this part does not read");
        file(&root, ROOT_STATE, &state.to_string());
        let found: Vec<(String, String)> = all().unwrap().into_iter().map(|(iid, addr)| (iid, addr.to_string())).collect();
        let want = [("crm", 4), ("future", 9), ("mailer", 5), ("referrals", 3), ("telegram", 2), ("twin", 9)];
        assert_eq!(found, want.map(|(iid, last)| (iid.to_owned(), format!("172.30.0.{last}"))));
        for (text, installs) in [
            ("{", None),
            ("", None),
            ("[]", Some(0)),
            (r#"{"installs":{"crm":{"addr":"172.30.0.4"}}}"#, Some(0)),
            (r#"{"installs":[],"bridge":{"subnet":"172.30.0.0/24"}}"#, Some(0)),
            (r#"{"installs":{"crm":{"addr":"172.30.0.4"}},"bridge":{"subnet":"172.30.0.0/24"}}"#, Some(1)),
            (r#"{"installs":{"crm":{"addr":"8.8.8.4"}},"bridge":{"subnet":"8.8.8.0/24"}}"#, None),
        ] {
            file(&root, ROOT_STATE, text);
            assert_eq!(all().ok().map(|found| found.len()), installs, "{text:?}");
        }
        fs::remove_dir_all(&root).unwrap();
    }

    // A stop leaves alone the process of an admin's, and that only: whatever else there may be, or
    // cannot be told, is Docker's to stop.
    #[test]
    fn externals_are_those_the_state_calls_so() {
        let (root, _) = server("externals", "172.30.0.0/24");
        let all = || externals(&root);
        assert!(all().unwrap().is_empty(), "no state is no process either");
        let mut state = example();
        state["installs"]["second"] = json!({"runtime": "external", "nap": 1.5});
        state["installs"]["future"] = json!({"runtime": "unikernel"});
        state["installs"]["silent"] = json!({"addr": "127.0.0.1"});
        state["installs"]["no-entry"] = json!([1]);
        state["bridge"] = json!("this part does not read");
        file(&root, ROOT_STATE, &state.to_string());
        assert_eq!(all().unwrap(), ["own-bot", "second"].map(str::to_owned).into());
        file(&root, ROOT_STATE, "{");
        assert!(all().unwrap_err().to_string().ends_with("addons/state.json is malformed"));
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_server_without_a_state_has_no_addons() {
        let (root, _) = server("none", "172.30.0.0/24");
        let host = load(&root, &net("10.7.0.16/28")).unwrap();
        assert!(host.v3.installs.is_empty() && host.v3.want_gen == 0 && host.v3.host_features.is_empty());
        assert_eq!(host.v3.bridge.unwrap().subnet, "10.7.0.16/28");
        fs::remove_dir_all(&root).unwrap();
    }
}
