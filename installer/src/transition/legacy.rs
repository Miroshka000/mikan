//! What the move has to do with addons of protocols 1 and 2: their entries in the state, the containers they
//! ran in, the network of the admin's own images and ufw's door to it. Nothing here runs one of them, so this
//! stays as it is when the code that does goes (§19, step 12).

use std::collections::BTreeMap;
use std::fs;
use std::io::ErrorKind;
use std::path::Path;
use std::time::Duration;

use anyhow::{Context, Result};
use serde::Deserialize;
use serde_json::Value;

use super::form;
use crate::addon::v3::bridge;
use crate::addon::{Installed, ROOT_STATE, sync_doors, valid_id};
use crate::docker;
use crate::text::plain;

/// Their compose project.
const PROJECT: &str = "mikan-addons";
/// The file of it below DIR. It has their tokens.
const COMPOSE: &str = "addons/compose.yml";
/// The bridge network of the admin's own images, also the name of its interface.
const NETWORK: &str = "mikan-addons";

/// How long Docker may take to end their containers, which it does with all at once.
const DOWN_LIMIT: Duration = Duration::from_secs(5 * 60);

/// The entries in root's state by their ids, as the file has them: one that addon::load_state would leave out
/// may run all the same.
pub fn entries(root: &Path) -> Result<BTreeMap<String, Value>> {
    #[derive(Deserialize)]
    struct Entries {
        #[serde(default)]
        adapters: BTreeMap<String, Value>,
    }
    let text = match fs::read(root.join(ROOT_STATE)) {
        Ok(text) => text,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(BTreeMap::new()),
        Err(e) => return Err(e).with_context(|| format!("read {ROOT_STATE}")),
    };
    let state: Entries = serde_json::from_slice(&text).with_context(|| format!("{ROOT_STATE} is malformed"))?;
    Ok(state.adapters)
}

/// What the state keeps of entries: the addons that did not go over, each as stopped. An entry nobody can
/// read stays as well, for the panel shows what has stopped. One whose key is no id goes, as neither the
/// panel nor the admin could ever name it.
pub fn stopped(entries: BTreeMap<String, Value>, went_over: impl Fn(&str) -> bool) -> BTreeMap<String, Installed> {
    let stay = entries.into_iter().filter(|(iid, _)| valid_id(iid) && !went_over(iid));
    stay.map(|(iid, entry)| {
        let (read, _) = Installed::read(&iid, &entry);
        (iid, read.stopped())
    })
    .collect()
}

/// Takes their containers away, and then the file they were made by. Without the file they are gone, and
/// Docker is not asked.
pub fn take_down(root: &Path) -> Result<()> {
    let file = root.join(COMPOSE);
    if !file.try_exists().with_context(|| format!("look for {}", file.display()))? {
        return Ok(());
    }
    let path = file.to_str().context("the path of the compose file")?;
    docker::run(&["compose", "-p", PROJECT, "-f", path, "down", "--remove-orphans"], DOWN_LIMIT)?;
    fs::remove_file(&file).with_context(|| format!("remove {}", file.display()))
}

/// The IPv4 subnet of their network, None where there is no such network: the plan names it, for the panel to
/// turn off the webhooks that go there.
pub fn subnet() -> Result<Option<String>> {
    let network = bridge::named(NETWORK)?;
    Ok(network.and_then(|network| network.subnets().find(|subnet| form::is_bridge(subnet)).map(str::to_owned)))
}

/// Takes their network away, unless somebody else's containers are on it: then it stays, and these are their
/// names.
pub fn drop_network() -> Result<Vec<String>> {
    let Some(network) = bridge::named(NETWORK)? else { return Ok(Vec::new()) };
    let others: Vec<String> = network.containers().map(|container| plain(&container.name)).collect();
    if others.is_empty() {
        docker::run(&["network", "rm", NETWORK], docker::ASK_LIMIT)?;
    }
    Ok(others)
}

/// Closes ufw's door from their network: nothing of mikan's listens behind it any more.
pub fn close_door(say: &mut dyn FnMut(&str)) {
    sync_doors(NETWORK, &[], say);
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::addon::State;
    use crate::testdir::{file, tmpdir};

    const BEFORE: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-v2.json");
    const AFTER: &str = include_str!("../../../testdata/addons-v3/migrate/transition/state-moved.json");

    #[test]
    fn what_did_not_go_over_stays_as_stopped() {
        let root = tmpdir("stopped");
        assert!(entries(&root).unwrap().is_empty(), "a server that never had an addon has no state");
        file(&root, ROOT_STATE, BEFORE);
        let stopped = stopped(entries(&root).unwrap(), |iid| ["yookassa", "telegram"].contains(&iid));
        let after: State = serde_json::from_str(AFTER).unwrap();
        assert_eq!(stopped, after.adapters);
        fs::remove_dir_all(&root).unwrap();
    }

    // What the state had may be anything: it is kept as far as it is in its form, and passes for an entry of
    // the state then.
    #[test]
    fn an_entry_nobody_takes_is_stopped_too() {
        let mut odd = serde_json::from_str::<Value>(BEFORE).unwrap()["adapters"]["shop-bot"].clone();
        odd["image"] = json!("ghcr.io/acme/shop-bot:latest");
        odd["kind"] = json!("\u{1b}[2J");
        let entries = [("odd", odd), ("none", json!({"status": "running", "version": 7})), ("../x", json!({}))];
        let stopped = stopped(entries.map(|(iid, entry)| (iid.to_owned(), entry)).into(), |_| false);
        assert_eq!(stopped.keys().collect::<Vec<_>>(), ["none", "odd"]);
        assert_eq!((stopped["odd"].image.as_str(), stopped["odd"].kind.as_str(), stopped["odd"].source.as_str()), ("", "", "custom"));
        for (iid, entry) in &stopped {
            assert!(Installed::read(iid, &serde_json::to_value(entry).unwrap()).1, "{iid}: {entry:?}");
        }
    }

    #[test]
    fn docker_is_not_asked_without_the_compose_file() {
        let root = tmpdir("no-compose");
        take_down(&root).unwrap();
        fs::remove_dir_all(&root).unwrap();
    }
}
