//! nftables through the nft command: whole scripts, each of which the kernel takes at once or
//! not at all, and the names of the tables that are there. What the tables hold is the callers'
//! (apilock, addon/v3/nft).

use std::collections::BTreeSet;
use std::fmt;
use std::io::ErrorKind;
use std::process::{Command, Output};
use std::time::Duration;

use anyhow::{Result, bail};

use crate::docker::with_stdin;

#[cfg(test)]
pub mod fake;

/// The server's firewall as its rules see it; tests put a fake here.
pub trait Firewall {
    /// Runs an nft script: all of it, or on an error none.
    fn apply(&mut self, script: &str) -> Result<()>;
    /// The tables that are there, each by its family and its name: "inet mikan_api".
    fn list_tables(&mut self) -> Result<BTreeSet<String>>;
    /// Whether a table that is there, by such a name, has a rule: one that was flushed forbids nothing.
    fn has_rules(&mut self, table: &str) -> Result<bool>;
}

/// Why nft did not do what it was told. Any other error, such as its time limit, says nothing of what
/// this server can do.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum NftFault {
    Absent,
    /// nft or the kernel does not take it: the first line it said.
    Refused(String),
}

impl fmt::Display for NftFault {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Absent => f.write_str("nft is not installed"),
            Self::Refused(why) => write!(f, "nft: {why}"),
        }
    }
}

impl std::error::Error for NftFault {}

/// The nft of this server.
pub struct Nft;

/// nft answers within milliseconds. One that hangs is stopped: whoever waits for it may hold a lock.
const LIMIT: Duration = Duration::from_secs(10);

impl Firewall for Nft {
    fn apply(&mut self, script: &str) -> Result<()> {
        run(nft(&["-f", "-"]), Some(script), LIMIT).map(drop)
    }

    fn list_tables(&mut self) -> Result<BTreeSet<String>> {
        let out = run(nft(&["list", "tables"]), None, LIMIT)?;
        Ok(parse_tables(&String::from_utf8_lossy(&out.stdout)))
    }

    fn has_rules(&mut self, table: &str) -> Result<bool> {
        let mut args = vec!["-s", "-t", "list", "table"];
        args.extend(table.split_whitespace());
        let out = run(nft(&args), None, LIMIT)?;
        Ok(a_rule_in(&String::from_utf8_lossy(&out.stdout)))
    }
}

fn nft(args: &[&str]) -> Command {
    let mut cmd = Command::new("nft");
    cmd.args(args);
    cmd
}

/// Runs an nft command, with the script on its stdin when there is one. The error of one that
/// failed is the first thing it said, where nft names the line of the script and what is wrong.
fn run(cmd: Command, script: Option<&str>, limit: Duration) -> Result<Output> {
    let out = with_stdin(cmd, script, limit).map_err(|e| {
        let absent = e.root_cause().downcast_ref::<std::io::Error>().is_some_and(|io| io.kind() == ErrorKind::NotFound);
        if absent { NftFault::Absent.into() } else { e }
    })?;
    if out.status.success() {
        return Ok(out);
    }
    let said = String::from_utf8_lossy(&out.stderr);
    match said.lines().map(str::trim).find(|line| !line.is_empty()) {
        Some(why) => Err(NftFault::Refused(why.to_owned()).into()),
        None => bail!("nft failed ({})", out.status),
    }
}

/// The tables of `nft list tables`, a line each: "table inet mikan_api".
fn parse_tables(text: &str) -> BTreeSet<String> {
    let name = |line: &str| {
        let mut words = line.strip_prefix("table ")?.split_whitespace();
        Some(format!("{} {}", words.next()?, words.next()?))
    };
    text.lines().filter_map(name).collect()
}

/// Whether a chain of `nft list table` has a line besides that of its hook. A set has lines too.
fn a_rule_in(text: &str) -> bool {
    let mut in_chain = false;
    text.lines().map(str::trim).any(|line| {
        if line.starts_with("chain ") || line == "}" {
            in_chain = line != "}";
            return false;
        }
        in_chain && !line.is_empty() && !line.starts_with("type ")
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sh(script: &str) -> Command {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        cmd
    }

    #[test]
    fn a_script_goes_to_stdin_and_an_error_says_what_nft_said_first() {
        let limit = Duration::from_secs(10);
        let out = run(sh("cat"), Some("table inet x {}\n"), limit).unwrap();
        assert_eq!(out.stdout, b"table inet x {}\n");
        let said = "echo >&2; echo '/dev/stdin:1:7-10: Error: syntax error, unexpected junk' >&2; echo '      ^^^^' >&2; exit 1";
        let e = run(sh(said), Some("junk"), limit).unwrap_err();
        assert_eq!(e.to_string(), "nft: /dev/stdin:1:7-10: Error: syntax error, unexpected junk");
        assert!(matches!(e.downcast_ref(), Some(NftFault::Refused(_))));
        let e = run(sh("exit 3"), None, limit).unwrap_err();
        assert_eq!(e.to_string(), "nft failed (exit status: 3)");
        assert!(e.downcast_ref::<NftFault>().is_none(), "an nft that was killed says nothing of the kernel");
    }

    // The doctor tells the admin what to install by these words (apilock::describe).
    #[test]
    fn a_server_without_nft_is_told_so() {
        let e = run(Command::new("mikan-no-such-command"), Some("x"), Duration::from_secs(10)).unwrap_err();
        assert_eq!(e.to_string(), "nft is not installed");
        assert_eq!(e.downcast_ref(), Some(&NftFault::Absent));
    }

    #[test]
    fn a_nft_that_hangs_is_stopped() {
        let started = std::time::Instant::now();
        let e = format!("{:#}", run(sh("sleep 30"), Some("x"), Duration::from_millis(300)).unwrap_err());
        assert!(e.contains("did not finish"), "{e}");
        assert!(started.elapsed() < Duration::from_secs(10));
    }

    #[test]
    fn tables_by_family_and_name() {
        let text = "table ip nat\ntable inet mikan_api\n# Warning: table ip filter is managed by iptables-nft, do not touch!\n\
            table bridge mikan_addons\ntable\ntable ip6\n";
        assert_eq!(parse_tables(text), ["bridge mikan_addons", "inet mikan_api", "ip nat"].map(str::to_owned).into());
        assert!(parse_tables("").is_empty());
    }

    #[test]
    fn a_table_that_was_flushed_has_no_rule() {
        let table = |rule: &str| {
            format!(
                "table inet mikan_addons_stop {{\n\tset stopped {{\n\t\ttype ipv4_addr\n\t}}\n\n\tchain input {{\n\t\ttype filter hook input \
                priority filter - 20; policy accept;\n{rule}\t}}\n}}\n"
            )
        };
        assert!(a_rule_in(&table("\t\tip saddr @stopped drop\n")));
        assert!(!a_rule_in(&table("")) && !a_rule_in("table inet x {\n}\n") && !a_rule_in(""));
    }
}
