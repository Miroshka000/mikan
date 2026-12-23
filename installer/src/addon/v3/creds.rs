//! The credentials of an installation (§5.1): tokens this host makes anew for every epoch and puts
//! into files which only the user the addon runs as and root can read. The state has the hashes of
//! them, and nothing else on the server or in a backup has more: no environment, no compose file,
//! no message.
//!
//! A new epoch, of a container before it is started and of an external process that has no files:
//!
//!   let tokens = Tokens::draw(holder)?;
//!   entry.epoch = alloc::next_epoch(&mut host, iid);
//!   tokens.note(&mut entry);
//!   let staged = Files::here().stage(iid, &tokens, place.uid)?;
//!   host.v3.installs.insert(iid.to_owned(), entry);
//!   state::save(&mut host)?;
//!   staged.publish()?;
//!
//! The files come last: whoever reads a new one finds a panel that knows the token in it. A command
//! that is cut short in between leaves files the state has no hash of, and the next one makes an
//! epoch of its own (Files::current).

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::state::{self, HostState};
use super::want::Want;
use super::{Net, alloc, enabled};
use crate::DIR;
use crate::addon::r#gen::{BOOTSTRAP_FILE, BOT_TOKEN_FILE, EXTERNAL_ADDR, RuntimeType, StateInstall};
use crate::config::{ADDONS_V3, Config};
use crate::lock::{self, Wait};

mod files;
mod token;
pub mod user;

pub use files::Files;
pub use token::Tokens;

/// mikan addon credentials: gives owner, a UID or a user's name, the credentials of the external
/// installation iid, and says where they are.
pub fn credentials(iid: &str, owner: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    hand_out(iid, owner, false, say)
}

/// mikan addon rotate for an external installation: owner, who has its credentials, gets others in a
/// new epoch.
pub fn renew(iid: &str, owner: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    if owner.is_empty() {
        bail!("{iid} has no credentials yet: mikan addon credentials {iid} --owner <user>");
    }
    hand_out(iid, owner, true, say)
}

fn hand_out(iid: &str, owner: &str, anew: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    // Before the lock: a directory service may take its time to answer.
    let reader = user::uid(owner)?;
    let _lock = lock::acquire(Wait::Block, &mut crate::warn)?;
    let given = give(Path::new(DIR), &Files::here(), iid, owner, reader, anew)?;
    given.lines.iter().for_each(|line| say(line));
    if given.replaced {
        crate::warn(&format!("mikan: the tokens are new and the ones before are void: restart {iid}"));
    }
    Ok(())
}

/// What give has done.
struct Given {
    /// The files and the addresses of the panel, as own-bot.mdx has them.
    lines: Vec<String>,
    /// The installation had tokens before, and they are void now.
    replaced: bool,
}

/// Gives the external installation iid of the server at root its credentials, for the user reader,
/// whom the state remembers as owner. The tokens of this epoch stay as long as their files are
/// there and are what the grant asks for: then only the reader changes. Otherwise, and when they are
/// asked for anew, an epoch begins.
fn give(root: &Path, files: &Files, iid: &str, owner: &str, reader: u32, anew: bool) -> Result<Given> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\")");
    }
    let net = Net::from_config(&config)?;
    let mut host = state::load(root, &net)?;
    let mut entry = external(&host, iid)?.clone();
    if anew && entry.owner != owner {
        bail!("the credentials of {iid} have been given to another user in the meantime: run this once more");
    }
    let holder = holds_bot(root, iid)?;
    let had_tokens = !entry.bootstrap_sha256.is_empty();
    let kept = files.current(iid, &entry)?.filter(|tokens| !anew && tokens.of_holder() == holder);
    let replaced = had_tokens && kept.is_none();
    let tokens = match kept {
        Some(tokens) => tokens,
        None => {
            entry.epoch = alloc::next_epoch(&mut host, iid);
            Tokens::draw(holder)?
        }
    };
    tokens.note(&mut entry);
    owner.clone_into(&mut entry.owner);
    let staged = files.stage(iid, &tokens, reader)?;
    host.v3.installs.insert(iid.to_owned(), entry);
    state::save(&mut host)?;
    staged.publish()?;
    Ok(Given { lines: told(files, &net, iid, holder), replaced })
}

/// The entry of iid, an external process of the admin's.
fn external<'h>(host: &'h HostState, iid: &str) -> Result<&'h StateInstall> {
    let entry = host.v3.installs.get(iid).with_context(|| format!("this server has no addon {iid:?} of protocol 3"))?;
    match entry.runtime {
        Some(RuntimeType::External) => Ok(entry),
        Some(RuntimeType::Container | RuntimeType::Wasm) => {
            bail!("{iid} runs in a container, which gets its credentials from mikan: only an external addon has an owner")
        }
        None => {
            let why = entry.last.as_ref().map_or("", |last| if last.error.is_empty() { &last.code } else { &last.error });
            bail!("{iid} is not installed, this server has refused it: {why}")
        }
    }
}

/// Whether the panel has approved iid as the holder of the bot.
fn holds_bot(root: &Path, iid: &str) -> Result<bool> {
    let want = Want::load(root)?.context("the panel has not said yet what this server is to run")?;
    let install = want.install(iid)?.with_context(|| format!("the panel does not name {iid} among the addons of this server"))?;
    Ok(install.holder)
}

/// What the process needs to know: the files, and the environment of a container as far as it is of
/// use outside of one. The bot's part is the holder's alone.
fn told(files: &Files, net: &Net, iid: &str, holder: bool) -> Vec<String> {
    let api = format!("http://{EXTERNAL_ADDR}:{}", net.listen_port);
    let file = |name: &str| files.path(iid, name).display().to_string();
    let lines = [
        (true, file(BOOTSTRAP_FILE)),
        (holder, file(BOT_TOKEN_FILE)),
        (true, format!("MIKAN_API={api}")),
        (holder, format!("MIKAN_BOT_API={api}")),
        (true, format!("MIKAN_IID={iid}")),
    ];
    lines.into_iter().filter_map(|(its, line)| its.then_some(line)).collect()
}

#[cfg(test)]
mod tests {
    use std::cell::Cell;
    use std::fs;
    use std::io;
    use std::os::unix::fs::symlink;
    use std::path::PathBuf;

    use serde_json::{Value, json};

    use super::*;
    use crate::addon::r#gen::{CONTAINER_ENV, CONTAINER_HOLDER_ENV};
    use crate::addon::v3::fixture;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::release::sha256_hex;
    use crate::testdir::file;

    /// The state and the want.json of the shared examples. In them telegram is a container, exporter
    /// one this host has refused, yookassa an adapter of protocol 1 and own-bot an external process.
    const STATE: &str = include_str!("../../../../testdata/addons-v3/host/state.json");
    const WANT: &str = include_str!("../../../../testdata/addons-v3/host/want.json");

    const IID: &str = "own-bot";

    /// A server with the addons of the examples, where own-bot has no credentials yet.
    struct Server {
        root: PathBuf,
        /// Whom the last file was given to.
        reader: Cell<u32>,
    }

    impl Server {
        #[track_caller]
        fn new(name: &str) -> Self {
            let (root, _) = fixture::server(name, "172.30.0.0/24");
            let mut state: Value = serde_json::from_str(STATE).unwrap();
            for key in ["owner", "bootstrap_sha256"] {
                state["installs"][IID].as_object_mut().unwrap().remove(key).unwrap();
            }
            file(&root, ROOT_STATE, &state.to_string());
            let server = Self { root, reader: Cell::default() };
            server.want(|own_bot| own_bot["holder"] = json!(true));
            server
        }

        /// Writes the panel's want.json with another own-bot.
        fn want(&self, change: impl FnOnce(&mut Value)) {
            let mut want: Value = serde_json::from_str(WANT).unwrap();
            change(&mut want["installs"][IID]);
            file(&self.root, &format!("{PANEL_DIR}/v3/want.json"), &want.to_string());
        }

        fn files(&self) -> PathBuf {
            self.root.join("run/mikan-addons")
        }

        fn at(&self, name: &str) -> PathBuf {
            self.files().join(IID).join(name)
        }

        fn give(&self, iid: &str, owner: &str, reader: u32) -> Result<Given> {
            self.hand_out(iid, owner, reader, false)
        }

        fn hand_out(&self, iid: &str, owner: &str, reader: u32, anew: bool) -> Result<Given> {
            fs::create_dir_all(self.root.join("run")).unwrap();
            let take_note = |_: &fs::File, reader: u32| -> io::Result<()> {
                self.reader.set(reader);
                Ok(())
            };
            give(&self.root, &Files::of(&self.files(), &take_note), iid, owner, reader, anew)
        }

        fn state(&self) -> Value {
            serde_json::from_slice(&fs::read(self.root.join(ROOT_STATE)).unwrap()).unwrap()
        }

        /// The tokens in the files of own-bot, which are those of its entry.
        #[track_caller]
        fn tokens(&self) -> (String, Option<String>) {
            let read = |name: &str| fs::read_to_string(self.at(name)).ok();
            let (bootstrap, bot) = (read("bootstrap").unwrap(), read("bot_token"));
            let entry = &self.state()["installs"][IID];
            assert_eq!(entry["bootstrap_sha256"], sha256_hex(bootstrap.as_bytes()));
            assert_eq!(entry.get("bot_token_sha256"), bot.as_ref().map(|bot| json!(sha256_hex(bot.as_bytes()))).as_ref());
            (bootstrap, bot)
        }

        fn epoch(&self) -> Value {
            self.state()["installs"][IID]["epoch"].clone()
        }
    }

    impl Drop for Server {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    /// The text of every file below dir.
    fn texts(dir: &Path) -> Vec<(PathBuf, String)> {
        let entries = fs::read_dir(dir).unwrap().map(|entry| entry.unwrap().path());
        entries
            .flat_map(|path| if path.is_dir() { texts(&path) } else { vec![(path.clone(), fs::read_to_string(&path).unwrap())] })
            .collect()
    }

    #[test]
    fn a_process_gets_what_own_bot_mdx_says() {
        let server = Server::new("first");
        let given = server.give(IID, "bot", 1001).unwrap();
        let told = |line: &str| line.replace("{files}", server.files().to_str().unwrap());
        assert_eq!(
            given.lines,
            [
                told("{files}/own-bot/bootstrap"),
                told("{files}/own-bot/bot_token"),
                "MIKAN_API=http://127.0.0.1:41990".into(),
                "MIKAN_BOT_API=http://127.0.0.1:41990".into(),
                "MIKAN_IID=own-bot".into(),
            ]
        );
        assert!(!given.replaced, "there were no tokens before");
        assert_eq!(server.reader.get(), 1001);
        for name in given.lines.iter().filter_map(|line| line.split_once('=')).map(|(name, _)| name) {
            assert!(CONTAINER_ENV.contains(&name) || CONTAINER_HOLDER_ENV.contains(&name), "{name} is none of the contract's");
        }
    }

    // The files alone have the tokens. The state has their hashes, the epoch and the owner, and all
    // else in it is as it was; nothing on the server's disk has more.
    #[test]
    fn the_state_has_the_hashes_alone() {
        let server = Server::new("hashes");
        let mut want = server.state();
        let given = server.give(IID, "bot", 1001).unwrap();
        let (bootstrap, bot) = server.tokens();
        let bot = bot.unwrap();
        for (key, value) in [("epoch", json!(3)), ("owner", json!("bot"))] {
            want["installs"][IID][key] = value;
        }
        want["installs"][IID]["bootstrap_sha256"] = json!(sha256_hex(bootstrap.as_bytes()));
        want["installs"][IID]["bot_token_sha256"] = json!(sha256_hex(bot.as_bytes()));
        want["host_version"] = json!(crate::version());
        assert_eq!(server.state(), want);
        let secrets = [&bootstrap[4..], &bot[6..], "mab_", "mbt_"];
        let said = (PathBuf::from("what the command says"), given.lines.join("\n"));
        let mut looked = 0;
        for (path, text) in texts(&server.root).into_iter().chain([said]) {
            if !path.starts_with(server.files()) {
                looked += 1;
                assert!(!secrets.iter().any(|secret| text.contains(secret)), "a token is in {}", path.display());
            }
        }
        assert!(looked >= 5, "the settings, both copies of the state, the epochs, the want.json and the words: {looked}");
    }

    #[test]
    fn the_bots_token_is_its_holders() {
        let server = Server::new("holder");
        server.want(|own_bot| own_bot["holder"] = json!(false));
        let given = server.give(IID, "bot", 1001).unwrap();
        assert_eq!(given.lines.len(), 3);
        assert!(!given.lines.iter().any(|line| line.contains("bot_token") || line.contains("BOT_API")), "{:?}", given.lines);
        assert_eq!(server.tokens().1, None);
    }

    // Asked again, the command gives the same tokens, to the user it names now: a bot that runs goes
    // on running.
    #[test]
    fn tokens_stay_as_long_as_their_files() {
        let server = Server::new("again");
        server.give(IID, "bot", 1001).unwrap();
        let (tokens, epoch) = (server.tokens(), server.epoch());
        for (owner, reader) in [("bot", 1001), ("1002", 1002)] {
            let given = server.give(IID, owner, reader).unwrap();
            assert!(!given.replaced && given.lines.len() == 5);
            assert_eq!((server.tokens(), server.epoch()), (tokens.clone(), epoch.clone()));
            assert_eq!((server.state()["installs"][IID]["owner"].clone(), server.reader.get()), (json!(owner), reader));
        }
    }

    // Without its files, as after a reboot, with one of them gone or changed, and when the grant asks
    // for others, an epoch begins, and says that the last one's tokens are void.
    #[test]
    fn an_epoch_begins_when_the_files_are_not_its_own() {
        let server = Server::new("epoch");
        server.give(IID, "bot", 1001).unwrap();
        let rewrite = |name: &str| {
            fs::remove_file(server.at(name)).unwrap();
            fs::write(server.at(name), "0:mbt_other").unwrap();
        };
        let holder = |holder: bool| server.want(|own_bot| own_bot["holder"] = json!(holder));
        let changes: [(&str, &dyn Fn()); 7] = [
            ("a reboot", &|| fs::remove_dir_all(server.files()).unwrap()),
            ("no bootstrap", &|| fs::remove_file(server.at("bootstrap")).unwrap()),
            ("no bot token", &|| fs::remove_file(server.at("bot_token")).unwrap()),
            ("another bootstrap", &|| rewrite("bootstrap")),
            ("another bot token", &|| rewrite("bot_token")),
            ("it no longer holds the bot", &|| holder(false)),
            ("it holds the bot again", &|| holder(true)),
        ];
        for (n, (what, change)) in changes.into_iter().enumerate() {
            let before = server.tokens();
            change();
            let given = server.give(IID, "bot", 1001).unwrap();
            let after = server.tokens();
            assert!(given.replaced, "{what}");
            assert!(before.0 != after.0 && before.1 != after.1, "{what}");
            assert_eq!(server.epoch(), json!(4 + n), "{what}");
        }
    }

    // What the admin asks for when somebody else may have the tokens: they go, though their files are
    // there and in order.
    #[test]
    fn asked_for_anew_the_tokens_are_others() {
        let server = Server::new("anew");
        server.give(IID, "bot", 1001).unwrap();
        let before = server.tokens();
        let given = server.hand_out(IID, "bot", 1001, true).unwrap();
        let after = server.tokens();
        assert!(given.replaced && before.0 != after.0 && before.1 != after.1);
        assert_eq!((server.epoch(), server.reader.get(), given.lines.len()), (json!(4), 1001, 5));
        let e = server.hand_out(IID, "another", 1002, true).err().unwrap().to_string();
        assert!(e.contains("have been given to another user in the meantime") && server.tokens() == after, "{e}");
        let e = renew(IID, "", &mut |_| {}).unwrap_err().to_string();
        assert_eq!(e, "own-bot has no credentials yet: mikan addon credentials own-bot --owner <user>");
    }

    #[test]
    fn who_gets_no_credentials() {
        let server = Server::new("refused");
        let (state, want) = (server.state(), server.root.join(PANEL_DIR).join("v3/want.json"));
        let refused = |iid: &str, reason: &str| {
            let e = format!("{:#}", server.give(iid, "bot", 1001).err().unwrap_or_else(|| panic!("{iid} gets credentials: {reason}")));
            assert!(e.contains(reason), "{iid}: {e}");
            assert_eq!(server.state(), state, "{iid}: {e}");
            assert!(!server.files().exists() && !server.root.join("addons/v3").exists(), "{iid}: {e}");
        };
        refused("telegram", "runs in a container");
        refused("exporter", "has refused it: unknown field region");
        for none in ["yookassa", "nobody", "", "../own-bot", "OWN-BOT"] {
            refused(none, "has no addon");
        }
        server.want(|own_bot| own_bot["holder"] = json!("yes"));
        refused(IID, "is not in its form: at \"/holder\"");
        server.want(|own_bot| *own_bot = Value::Null);
        refused(IID, "is not in its form");
        fs::write(&want, r#"{"format":1,"gen":5,"installs":{}}"#).unwrap();
        refused(IID, "does not name own-bot");
        fs::write(&want, "{").unwrap();
        refused(IID, "does not read");
        fs::remove_file(&want).unwrap();
        refused(IID, "has not said yet");
        server.want(|_| {});
        for (settings, reason) in [
            ("{}", "addons v3 are off"),
            (r#"{"MIKAN_ADDONS_V3":"off","MIKAN_ADDONS_PORT":"41990","MIKAN_EGRESS_PORT":"41991"}"#, "addons v3 are off"),
            (r#"{"MIKAN_MODE":"node","MIKAN_ADDONS_V3":"on"}"#, "addons v3 are off"),
            (r#"{"MIKAN_ADDONS_V3":"on"}"#, "MIKAN_ADDONS_PORT is not set"),
        ] {
            file(&server.root, crate::config::FILE, settings);
            refused(IID, reason);
        }
    }

    // What fails before the state is written changes nothing, and what fails at it leaves the files
    // of the last epoch: a process never has a token the panel has not heard of.
    #[test]
    fn a_command_that_fails_leaves_the_tokens_there_are() {
        let server = Server::new("fails");
        server.give(IID, "bot", 1001).unwrap();
        let (tokens, state) = (server.tokens(), server.state());
        let shadow = server.root.join("shadow");
        fs::write(&shadow, "root:secret").unwrap();
        symlink(&shadow, server.at("bot_token.tmp")).unwrap();
        let e = server.give(IID, "bot", 1001).err().unwrap().to_string();
        assert!(e.contains("bot_token.tmp is a link"), "{e}");
        assert_eq!((server.tokens(), server.state(), fs::read(&shadow).unwrap()), (tokens.clone(), state, b"root:secret".to_vec()));
        fs::remove_file(server.at("bot_token.tmp")).unwrap();

        // the panel's copy of the state cannot be written, root's has the new epoch
        let copy = server.root.join(PANEL_DIR).join("state.json");
        fs::remove_file(&copy).unwrap();
        fs::create_dir_all(copy.join("in-the-way")).unwrap();
        server.want(|own_bot| own_bot["holder"] = json!(false));
        assert!(server.give(IID, "bot", 1001).is_err());
        let left = |name: &str| fs::read_to_string(server.at(name)).unwrap();
        assert_eq!((left("bootstrap"), Some(left("bot_token"))), tokens, "the files are those the panel knows");
        assert_eq!(fs::read_dir(server.at("")).unwrap().count(), 2, "and nothing is left beside them");
        fs::remove_dir_all(&copy).unwrap();
        assert!(server.give(IID, "bot", 1001).unwrap().replaced);
        assert_eq!((server.epoch(), server.tokens().1), (json!(5), None));
    }
}
