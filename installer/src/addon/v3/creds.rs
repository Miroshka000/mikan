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
    // Before the lock: a directory service may take its time to answer.
    let reader = user::uid(owner)?;
    let _lock = lock::acquire(Wait::Block, &mut crate::warn)?;
    let given = give(Path::new(DIR), &Files::here(), iid, owner, reader)?;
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
/// there and are what the grant asks for: then only the reader changes. Otherwise a new epoch
/// begins.
fn give(root: &Path, files: &Files, iid: &str, owner: &str, reader: u32) -> Result<Given> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        bail!("addons v3 are off on this server ({ADDONS_V3} is not \"on\")");
    }
    let net = Net::from_config(&config)?;
    let mut host = state::load(root, &net)?;
    let mut entry = external(&host, iid)?.clone();
    let holder = holds_bot(root, iid)?;
    let had_tokens = !entry.bootstrap_sha256.is_empty();
    let kept = files.current(iid, &entry)?.filter(|tokens| tokens.of_holder() == holder);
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
        None => bail!("{iid} is not installed, this server has refused it: {}", entry.last.as_ref().map_or("", |last| &last.error)),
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
