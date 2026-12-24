//! A kernel for tests: it takes the scripts mikan writes and says which tables, rules and
//! elements a server has after them. A line of a script it does not know fails the test.

use std::collections::{BTreeMap, BTreeSet};
use std::net::Ipv4Addr;
use std::sync::{Arc, Mutex, MutexGuard};

use anyhow::{Context, Result};

use super::{Firewall, NftFault};

/// A table: the rules of its chains in their order, the hook's line first, and the elements of
/// its sets.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Table {
    pub chains: BTreeMap<String, Vec<String>>,
    pub sets: BTreeMap<String, BTreeSet<Ipv4Addr>>,
}

type Tables = BTreeMap<String, Table>;

/// What another command of the server does while the one of the test runs.
type Other = Box<dyn FnOnce() + Send>;

#[derive(Default)]
struct State {
    tables: Tables,
    scripts: Vec<String>,
    refused: Option<&'static str>,
    before: Option<Other>,
    after: Option<Other>,
}

/// The firewall of a server that is not there. A clone is the same one: a test looks at what its
/// subject changes, and two commands of the server have one kernel.
#[derive(Clone, Default)]
pub struct Kernel(Arc<Mutex<State>>);

impl Kernel {
    fn state(&self) -> MutexGuard<'_, State> {
        self.0.lock().unwrap()
    }

    /// The table as it is now; None when it is not there.
    pub fn table(&self, name: &str) -> Option<Table> {
        self.state().tables.get(name).cloned()
    }

    /// The names of the tables that are there.
    pub fn names(&self) -> Vec<String> {
        self.state().tables.keys().cloned().collect()
    }

    /// The scripts the kernel took since the last time it was asked, in their order.
    pub fn taken(&self) -> Vec<String> {
        std::mem::take(&mut self.state().scripts)
    }

    /// nft flush ruleset: every table goes.
    pub fn flush(&self) {
        self.state().tables.clear();
    }

    /// From now on the kernel takes no script with this text in it; None: it takes them all.
    pub fn refuse(&self, text: Option<&'static str>) {
        self.state().refused = text;
    }

    /// Has another command come right before the next script, once.
    pub fn before(&self, other: impl FnOnce() + Send + 'static) {
        self.state().before = Some(Box::new(other));
    }

    /// Has another command come right after the next script, once.
    pub fn after(&self, other: impl FnOnce() + Send + 'static) {
        self.state().after = Some(Box::new(other));
    }

    /// Runs a script whole or not at all.
    fn take(&self, script: &str) -> Result<()> {
        let mut state = self.state();
        if state.refused.is_some_and(|text| script.contains(text)) {
            return Err(NftFault::Refused("the kernel does not take it".into()).into());
        }
        let mut tables = state.tables.clone();
        run(&mut tables, script)?;
        state.tables = tables;
        state.scripts.push(script.to_owned());
        Ok(())
    }
}

impl Firewall for Kernel {
    fn apply(&mut self, script: &str) -> Result<()> {
        // Both are taken out first: the other command has scripts of its own.
        let (before, after) = {
            let mut state = self.state();
            (state.before.take(), state.after.take())
        };
        if let Some(other) = before {
            other();
        }
        self.take(script)?;
        if let Some(other) = after {
            other();
        }
        Ok(())
    }

    fn list_tables(&mut self) -> Result<BTreeSet<String>> {
        Ok(self.state().tables.keys().cloned().collect())
    }

    fn has_rules(&mut self, table: &str) -> Result<bool> {
        let table = self.table(table).context(GONE)?;
        Ok(table.chains.values().flatten().any(|rule| !rule.starts_with("type ")))
    }
}

/// Runs a script on tables, as nft does: an error leaves the caller's as they were.
fn run(tables: &mut Tables, script: &str) -> Result<()> {
    let mut lines = script.lines();
    while let Some(line) = lines.next() {
        let words: Vec<&str> = line.split_whitespace().collect();
        match words[..] {
            ["table", family, name, "{}"] => drop(tables.entry(format!("{family} {name}")).or_default()),
            ["table", family, name, "{"] => declare(tables.entry(format!("{family} {name}")).or_default(), &mut lines),
            ["delete", "table", family, name] => drop(tables.remove(&format!("{family} {name}")).context(GONE)?),
            ["flush", "table", family, name] => existing(tables, family, name)?.chains.values_mut().for_each(Vec::clear),
            ["flush", "set", family, name, set] => existing(tables, family, name)?.sets.get_mut(set).context(GONE)?.clear(),
            ["add", "element", family, name, set, "{", ref elements @ .., "}"] => {
                let set = existing(tables, family, name)?.sets.get_mut(set).context(GONE)?;
                set.extend(elements.iter().map(|word| word.trim_end_matches(',').parse::<Ipv4Addr>().unwrap()));
            }
            _ => panic!("the fake kernel does not know {line:?}"),
        }
    }
    tables.values().for_each(check_names);
    Ok(())
}

/// Fails the test when a rule goes to a chain or names a set that its table does not have.
fn check_names(table: &Table) {
    for rule in table.chains.values().flatten() {
        let words: Vec<&str> = rule.split_whitespace().collect();
        for pair in words.windows(2).filter(|pair| pair[0] == "goto") {
            assert!(table.chains.contains_key(pair[1]), "no chain for {rule:?}");
        }
        for set in words.iter().filter_map(|word| word.strip_prefix('@')) {
            assert!(table.sets.contains_key(set), "no set for {rule:?}");
        }
    }
}

const GONE: &str = "nft: Error: Could not process rule: No such file or directory";

fn existing<'a>(tables: &'a mut Tables, family: &str, name: &str) -> Result<&'a mut Table> {
    tables.get_mut(&format!("{family} {name}")).context(GONE)
}

/// Adds what the lines of a table's block declare to a table: a set or a chain that is there
/// already stays with what it holds, and a rule comes after those of before.
fn declare<'a>(table: &mut Table, lines: &mut impl Iterator<Item = &'a str>) {
    let mut chain = None;
    for line in lines {
        let words: Vec<&str> = line.split_whitespace().collect();
        match words[..] {
            ["}"] if line == "}" => return,
            ["}"] => chain = None,
            ["chain", name, "{"] => chain = Some(table.chains.entry(name.to_owned()).or_default()),
            ["set", name, "{"] => drop(table.sets.entry(name.to_owned()).or_default()),
            _ => match &mut chain {
                Some(rules) => rules.push(line.trim().to_owned()),
                // the type, the size and the flags of a set
                None => assert!(["type", "size", "flags"].contains(&words[0]), "{line:?} is no line of a set"),
            },
        }
    }
    panic!("a table without an end");
}
