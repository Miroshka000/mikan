//! What only the database of the panel from before v3 knows of its addons: who answers in the bot, and where
//! the addons came from that are not the catalog's. The host asks PostgreSQL itself (facts.sql): that panel
//! has no command for it, and the image of v3 may not touch the database before the admin has confirmed the
//! move, nor be there yet.
//!
//! A panel that was broken into writes that database, so the answer is held to a size and to its form, and
//! what of it is shown to a form of its own (survey).

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::Display;
use std::process::Command;
use std::time::Duration;

use anyhow::{Context, Result, anyhow, bail};
use serde::Deserialize;
use serde::de::DeserializeOwned;

use crate::addon::valid_id;
use crate::docker;
use crate::text::{head, plain};

/// The question, which changes nothing: its session is read-only and gives up after five seconds.
const QUESTION: &str = include_str!("facts.sql");

/// psql in the container of PostgreSQL, with the question on its stdin and the answer alone on its stdout. The
/// password is read where it lies, so no command line has it, and it is never asked for. An error is one line.
const PSQL: &str = r#"export PGPASSWORD="${POSTGRES_PASSWORD:-$(cat "$POSTGRES_PASSWORD_FILE")}" PGCONNECT_TIMEOUT=5
exec psql -X -w -q -A -t -v ON_ERROR_STOP=1 -v VERBOSITY=terse -h /run/postgresql -U mikan -d mikan"#;

/// More than the question may take, for the start of psql on a busy server.
const LIMIT: Duration = Duration::from_secs(10);

/// The largest answer; facts.sql cuts a longer one just past it.
const ANSWER_MAX: usize = 64 << 10;

/// The longest reason that is told, in bytes.
const REASON_MAX: usize = 300;

/// The keys of the settings facts.sql gives: tgate.KeyEnabled, and SlotKey and AutoBotKey of bot/holder.
const BOT_ON: &str = "tg_enabled";
const BOT_HOLDER: &str = "addons.bot";
const BOT_AUTO: &str = "addons.bot_auto";

#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Facts {
    /// The version of the schema.
    pub schema: u64,
    pub bot_on: bool,
    /// The addon that answers in the bot; it may be long gone.
    pub holder: Option<String>,
    /// Whether the official bot may take the bot by itself: until the admin has removed it.
    pub bot_auto: bool,
    /// The version of each addon, by the grant the admin gave it. A process of the admin's has a word there.
    pub versions: BTreeMap<String, String>,
    /// The repository of each addon of the registry of community addons.
    pub repos: BTreeMap<String, String>,
    /// The addons of the sources the admin added.
    pub sourced: BTreeSet<String>,
}

/// Asks the database of the server. PostgreSQL has to run: whoever may start it does that first.
pub fn read() -> Result<Facts> {
    ask(docker::compose(&["exec", "-T", "postgres", "sh", "-c", PSQL]), LIMIT)
}

fn ask(psql: Command, limit: Duration) -> Result<Facts> {
    // The error of docker.rs would tell the whole of PSQL.
    let out = docker::with_stdin(psql, Some(QUESTION), limit).map_err(|_| anyhow!("it did not answer in {} s", limit.as_secs()));
    // What psql says may quote the database.
    let out = out.and_then(docker::check).map_err(|e| anyhow!("ask PostgreSQL about the addons: {}", said(&e)))?;
    parse(&out.stdout).context("the answer of PostgreSQL about the addons")
}

/// An error that may quote the database, as root's terminal can take it.
fn said(e: &dyn Display) -> String {
    head(&plain(&e.to_string()), REASON_MAX).to_owned()
}

fn parse(answer: &[u8]) -> Result<Facts> {
    #[derive(Deserialize)]
    struct Answer {
        schema: u64,
        settings: BTreeMap<String, String>,
        versions: BTreeMap<String, String>,
        repos: BTreeMap<String, String>,
        sourced: BTreeSet<String>,
    }
    if answer.len() > ANSWER_MAX {
        bail!("it is over the limit of {ANSWER_MAX} bytes");
    }
    // The error of serde names a place and a type, and may quote a value.
    let answer: Answer = serde_json::from_slice(answer).map_err(|e| anyhow!("it is not in its form: {}", said(&e)))?;
    let holder = setting::<String>(&answer.settings, BOT_HOLDER)?.filter(|id| !id.is_empty());
    if holder.as_ref().is_some_and(|id| !valid_id(id)) {
        bail!("the setting {BOT_HOLDER} is no id of an addon");
    }
    Ok(Facts {
        schema: answer.schema,
        bot_on: setting(&answer.settings, BOT_ON)?.unwrap_or(false),
        holder,
        bot_auto: setting(&answer.settings, BOT_AUTO)?.unwrap_or(true),
        versions: answer.versions,
        repos: answer.repos,
        sourced: answer.sourced,
    })
}

/// A setting of the panel, which keeps each as JSON; None when it was never set.
fn setting<T: DeserializeOwned>(settings: &BTreeMap<String, String>, key: &str) -> Result<Option<T>> {
    let Some(value) = settings.get(key) else { return Ok(None) };
    serde_json::from_str(value).map(Some).map_err(|_| anyhow!("the setting {key} is not in its form"))
}

#[cfg(test)]
mod tests {
    use super::*;

    const ANSWER: &str = r#"{"schema":98,"settings":{"tg_enabled":"true","addons.bot":"\"shop-bot\"","addons.bot_auto":"false"},"versions":{"shop-bot":"1.2.0"},"repos":{"shop-bot":"github.com/acme/shop-bot"},"sourced":["odd"]}"#;

    fn sh(script: &str) -> Command {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        cmd
    }

    #[test]
    fn the_answer_is_read() {
        let map = |id: &str, value: &str| BTreeMap::from([(id.to_owned(), value.to_owned())]);
        let want = Facts {
            schema: 98,
            bot_on: true,
            holder: Some("shop-bot".into()),
            bot_auto: false,
            versions: map("shop-bot", "1.2.0"),
            repos: map("shop-bot", "github.com/acme/shop-bot"),
            sourced: BTreeSet::from(["odd".to_owned()]),
        };
        assert_eq!(parse(ANSWER.as_bytes()).unwrap(), want);
        let fresh = parse(br#"{"schema":31,"settings":{},"versions":{},"repos":{},"sourced":[]}"#).unwrap();
        assert_eq!(fresh, Facts { schema: 31, bot_auto: true, ..Facts::default() }, "nothing was ever set");
        let nobody = parse(ANSWER.replace("shop-bot\\\"", "\\\"").as_bytes()).unwrap();
        assert_eq!(nobody.holder, None);
    }

    #[test]
    fn an_answer_out_of_its_form_is_refused_and_not_shown() {
        let long = format!("{ANSWER}{}", " ".repeat(ANSWER_MAX));
        for (answer, why) in [
            ("", "not in its form"),
            ("psql: oops", "not in its form"),
            (r#"{"schema":98}"#, "not in its form"),
            (ANSWER.replace("98", "\"\\u001b[2J\"").as_str(), "not in its form"),
            (ANSWER.replace("\"true\"", "\"\\u001b[2J\"").as_str(), "tg_enabled is not in its form"),
            (ANSWER.replace("\\\"shop-bot\\\"", "\\\"\\\\u001b[2J\\\"").as_str(), "addons.bot is no id"),
            (long.as_str(), "over the limit"),
        ] {
            let e = parse(answer.as_bytes()).unwrap_err().to_string();
            assert!(e.contains(why) && !e.contains('\u{1b}'), "{why}: {e:?}");
        }
    }

    // The question goes in whole, and a database that does not answer is an error that says why.
    #[test]
    fn a_database_that_does_not_answer_is_an_error() {
        let limit = Duration::from_secs(10);
        let asked = format!("grep -q 'SET default_transaction_read_only = on;' && printf %s '{ANSWER}'");
        assert_eq!(ask(sh(&asked), limit).unwrap().schema, 98);
        let e = ask(sh(r"printf 'psql: error: \033[2Jno such file\n' >&2; exit 2"), limit).unwrap_err().to_string();
        assert!(e.contains("ask PostgreSQL") && e.contains("no such file") && !e.contains('\u{1b}'), "{e:?}");
        let e = ask(sh("sleep 30"), Duration::from_millis(300)).unwrap_err().to_string();
        assert!(e.contains("did not answer"), "{e}");
    }

    // The password is nowhere on a command line, and nothing is asked for.
    #[test]
    fn psql_reads_the_password_where_it_lies() {
        for part in ["$POSTGRES_PASSWORD_FILE", " -w ", "ON_ERROR_STOP=1", " -X "] {
            assert!(PSQL.contains(part), "{part}");
        }
    }
}
