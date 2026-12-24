//! Addons of the marketplace (getmikan/marketplace): small services next to the panel, run
//! as their own compose project so panel updates never touch them. Payment adapters speak
//! protocol 1; bots, pages and the rest protocol 2, which also gives them a token to call the
//! panel's API for addons. The panel has no Docker socket: it asks through files in its data
//! directory (internal/panel/addons), and `mikan update --requested` hands the requests here.
//! Addons of protocol 3 it asks for by a snapshot instead of requests (addon/v3).
//!
//!   addons/requests/<seq>-<id>.json  the panel: {"action": "install" | "remove", "id", "at"},
//!                        for an addon of the admin's own also "source" (custom | external)
//!                        with "image" and "digest" or "url", "kind", "mode", "permissions",
//!                        "mem_mb"; taken oldest first
//!   addons/state.json    this: what runs where, with its tokens, the addresses of the panel's
//!                        API for addons, and how the last request went; with addons of
//!                        protocol 3 their keys as well (addon/v3/state.rs)
//!
//! An addon comes from the signed catalog (official: ghcr.io/getmikan/, the host's network,
//! loopback), is an image the admin named by its digest (custom: on the bridge network
//! mikan-addons, its port published on loopback, the panel's API at the bridge's gateway), or
//! is a process of the admin's own on a loopback port (external: no container, only tokens).

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::process::{Command, Output};
use std::time::Duration;

use anyhow::{Context, Result, anyhow, bail};
use serde::{Deserialize, Serialize};
use serde_json::Value;

use crate::config::Config;
use crate::lock::{self, Wait};
use crate::panelfs::Dir;
use crate::transition::stage::{self, ADDONS_WAIT, Stage};
use crate::transition::{adopt, requests};
use crate::{clock, docker, panelfs, setup};

mod archive;
mod catalog;
mod firewall;
pub mod r#gen;
mod project;
mod queue;
pub mod v3;
mod validate;

pub use archive::load;
pub use firewall::{Door, door, parse_doors, sync_doors};
pub use queue::{Request, take_all};
pub use validate::{loopback, port_ok, valid_digest, valid_id, valid_reference};

use catalog::catalog;
use firewall::sync_firewall;
use project::{fetch, up, wait_started};
use validate::{bridge_api, external_listen, known_kind, known_source, sound, version_ok};

/// The payment adapters' protocol (internal/panel/addons).
const PROTOCOL: u32 = 1;
/// That of every other kind.
const PROTOCOL_2: u32 = 2;
/// Sources besides the catalog ("" in the state): an image the admin named, a process of
/// theirs. Protocol 2 only: a payment adapter decides where the money goes.
pub const CUSTOM: &str = "custom";
pub const EXTERNAL: &str = "external";
/// What the state says of an addon: one that runs, and one the move to v3 has stopped for good, with why.
const RUNNING: &str = "running";
const STOPPED: &str = "stopped";
const PROTOCOL_REMOVED: &str = "protocol_removed";
/// Where the panel and this command meet, below DIR; the panel sees it as
/// /data/panel/addons. What lies there is the panel's to write: root reads only its
/// requests from there, through panelfs, and keeps its own copy of the state.
pub const PANEL_DIR: &str = "data/panel/addons";
const COMPOSE_DIR: &str = "/opt/mikan/addons";
/// The state root trusts, below DIR: the panel cannot see or change it.
pub const ROOT_STATE: &str = "addons/state.json";
const PROJECT: &str = "mikan-addons";
/// The bridge network of custom addons, also the name of its interface (≤ 15 characters).
const NETWORK: &str = "mikan-addons";

/// An addon this host runs, or ran before the move to v3 stopped it (stopped). `token` is what the panel
/// calls the addon with; `panel_token` (protocol 2) what the addon calls the panel with.
#[derive(Serialize, Deserialize, Debug, Clone, Default, PartialEq)]
pub struct Installed {
    pub version: String,
    /// Empty for an external addon, which has no image.
    pub image: String,
    pub digest: String,
    /// Neither of the two is there once it has stopped.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub listen: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub token: String,
    /// States written before protocol 2 hold none of the three (protocol 0, no kind, no mode):
    /// load_from reads them as a payment adapter.
    #[serde(default)]
    pub protocol: u32,
    /// "" is the catalog; custom | external.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub source: String,
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub mode: String,
    /// What the admin approved for an addon of their own (the catalog holds the official ones').
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub permissions: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub panel_token: String,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub mem_mb: u32,
    pub status: String,
    /// Why it has stopped.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason: String,
    #[serde(default)]
    pub at: String,
}

#[derive(Serialize, Deserialize, Debug, Clone)]
pub struct LastRequest {
    pub id: String,
    pub action: String,
    pub state: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error: String,
    pub at: String,
}

impl LastRequest {
    /// How req went, for the panel.
    pub fn of(req: &Request, result: &Result<()>) -> Self {
        Self {
            id: req.id.clone(),
            action: req.action.clone(),
            state: if result.is_ok() { "done" } else { "failed" }.into(),
            error: result.as_ref().err().map(|e| format!("{e:#}")).unwrap_or_default(),
            at: clock::rfc3339(),
        }
    }
}

fn is_zero(n: &u32) -> bool {
    *n == 0
}

impl Installed {
    fn v2(&self) -> bool {
        self.protocol == PROTOCOL_2
    }

    pub fn is_stopped(&self) -> bool {
        self.status == STOPPED
    }

    /// The entry once the move to v3 has stopped the addon: what it was, without an address and a token. What
    /// is not in its form is left empty.
    pub fn stopped(self) -> Self {
        let kept = |value: String, is_sound: fn(&str) -> bool| if is_sound(&value) { value } else { String::new() };
        Self {
            version: kept(self.version, version_ok),
            image: kept(self.image, valid_reference),
            digest: kept(self.digest, valid_digest),
            protocol: self.protocol.clamp(PROTOCOL, PROTOCOL_2),
            source: kept(self.source, known_source),
            kind: kept(self.kind, known_kind),
            status: STOPPED.to_owned(),
            reason: PROTOCOL_REMOVED.to_owned(),
            ..Self::default()
        }
    }

    /// Names what an entry from before protocol 2 does not: it is a payment adapter's.
    fn complete(&mut self) {
        if self.protocol != 0 {
            return;
        }
        self.protocol = PROTOCOL;
        for (field, own) in [(&mut self.kind, "payment"), (&mut self.mode, "http")] {
            if field.is_empty() {
                *field = own.into();
            }
        }
    }

    /// The entry of id as the file of the state has it, and whether load_state takes it. Of one that is no
    /// entry at all nothing is read.
    pub fn read(id: &str, entry: &Value) -> (Self, bool) {
        let Ok(mut read) = Self::deserialize(entry) else { return (Self::default(), false) };
        read.complete();
        let taken = sound(id, &read);
        (read, taken)
    }
}

#[derive(Serialize, Deserialize, Debug, Default)]
pub struct State {
    #[serde(default)]
    pub adapters: BTreeMap<String, Installed>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub request: Option<LastRequest>,
    /// The loopback address the panel serves its API for addons on: given out here once, with
    /// the first addon of protocol 2, and kept.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub panel_api: String,
    /// The same API on the gateway of the bridge custom addons run on (same port): set while
    /// one runs, for the panel to listen there too.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub panel_api_bridge: String,
    /// The version of mikan that wrote this state: the panel holds back what needs a newer host.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub host_version: String,
    /// The keys of addons v3 as the file has them: carried along, so that a change to an addon of
    /// protocol 1 or 2 loses none of them. addon::v3::state reads and changes them.
    #[serde(flatten)]
    v3: v3::state::FileKeys,
}

/// The adapters as root keeps them: only entries that pass sound() survive.
pub fn load_state() -> Result<State> {
    load_from(&Path::new(crate::DIR).join(ROOT_STATE))
}

fn load_from(root_state: &Path) -> Result<State> {
    let raw = match fs::read(root_state) {
        Ok(b) => b,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(State::default()),
        Err(e) => return Err(e.into()),
    };
    let mut s: State = serde_json::from_slice(&raw).context("the adapters' state is malformed")?;
    if !s.panel_api.is_empty() && !loopback(&s.panel_api) {
        crate::warn(&format!("mikan: the panel's API address {:?} in the state is not sound: ignored", s.panel_api));
        s.panel_api.clear();
    }
    if !s.panel_api_bridge.is_empty() && !bridge_api(&s.panel_api_bridge) {
        crate::warn(&format!("mikan: the panel's API address on the bridge {:?} in the state is not sound: ignored", s.panel_api_bridge));
        s.panel_api_bridge.clear();
    }
    s.adapters.values_mut().for_each(Installed::complete);
    s.adapters.retain(|id, a| {
        let ok = sound(id, a);
        if !ok {
            crate::warn(&format!("mikan: the adapter {id:?} in the state is not sound: ignored"));
        }
        ok
    });
    Ok(s)
}

/// Writes the state of this server (save_in).
fn save_state(s: &mut State) -> Result<()> {
    save_in(Path::new(crate::DIR), s)
}

fn save_in(root: &Path, s: &mut State) -> Result<()> {
    save_as(crate::version(), root, s)
}

/// The one place that writes the state, of every protocol, for a mikan of this version. It fails where the
/// state has to stay as a mikan from before v3 has left it.
fn save_as(version: &str, root: &Path, s: &mut State) -> Result<()> {
    if stage::keeps_state_by(version, root)? {
        bail!(ADDONS_WAIT);
    }
    save_past_guard(version, root, s)
}

/// Writes what the move to v3 leaves of the addons of protocols 1 and 2, once the panel has said that it has
/// carried the move out: with this write none of them runs any more, so the guard of save_as is not asked.
/// The panel's API of protocol 2 and its last request go with them. features are what this host was seen to
/// do of addons v3, which the panel learns at the same moment; None where they are off.
pub fn save_moved(root: &Path, adapters: BTreeMap<String, Installed>, features: Option<Vec<String>>) -> Result<()> {
    let before = match features {
        Some(features) => v3::state::with_features(root, features)?,
        None => load_from(&root.join(ROOT_STATE))?,
    };
    let mut state = State { adapters, v3: before.v3, ..State::default() };
    save_past_guard(crate::version(), root, &mut state)
}

/// Writes the state. The keys of addons v3 are written only where their switch is on: a server it was turned
/// off on, or one that restored the state of another, tells the panel of no addon and no feature it does not
/// have, at most of why it has none. Root alone keeps who had the credentials of the admin's own processes
/// and which images were made here, for when the switch is on again.
fn save_past_guard(version: &str, root: &Path, s: &mut State) -> Result<()> {
    if s.v3 != s.v3.while_off() && !v3::enabled(&Config::load(root)?) {
        if let Err(e) = v3::alloc::keep_while_off(root, &s.v3) {
            crate::warn(&format!(
                "mikan: once addons v3 are on again, the external addons need mikan addon credentials, and those of mikan addon build a new build: {e:#}"
            ));
        }
        s.v3 = s.v3.while_off();
    }
    version.clone_into(&mut s.host_version);
    write_state(root, &serde_json::to_string_pretty(s)?)
}

/// Puts text in place as the state: root's copy below root first, then the panel's, which holds the tokens
/// it calls adapters with. For save_as, and for requests::patch, which changes one key and reads no other.
pub fn write_state(root: &Path, text: &str) -> Result<()> {
    panelfs::write_root(&root.join(ROOT_STATE), text.as_bytes())?;
    let dir = Dir::open(root, PANEL_DIR, true)?.context("the panel's directory for the adapters is not there")?;
    dir.write("state.json", text.as_bytes(), 0o600)
}

/// `docker`, whatever it answers. Each command for the addons has a time limit: a restore
/// takes them down in its critical section, and an update brings them up after it.
fn docker_output(args: &[&str]) -> Result<Output> {
    let mut cmd = Command::new("docker");
    cmd.args(args);
    docker::output_within(cmd, docker::COMPOSE_LIMIT)
}

/// `docker`; fails naming the command and what it said on stderr.
fn docker(args: &[&str]) -> Result<Output> {
    docker::run(args, docker::COMPOSE_LIMIT)
}

/// `docker compose` for the addons' project; what it wrote to stdout.
fn compose(args: &[&str]) -> Result<String> {
    let file = format!("{COMPOSE_DIR}/compose.yml");
    let all: Vec<&str> = ["compose", "-p", PROJECT, "-f", &file].into_iter().chain(args.iter().copied()).collect();
    Ok(String::from_utf8_lossy(&docker(&all)?.stdout).into_owned())
}

fn new_token() -> Result<String> {
    setup::token(48, b"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
}

/// A loopback address no other addon and not the panel's API holds.
fn free_listen(state: &State) -> String {
    loop {
        let listen = format!("127.0.0.1:{}", setup::free_port());
        if !taken(state, &listen, "") {
            return listen;
        }
    }
}

fn taken(state: &State, listen: &str, except: &str) -> bool {
    state.panel_api == listen || state.adapters.iter().any(|(id, a)| id != except && a.listen == listen)
}

/// "telegram 1.0.0", or the id alone for an addon of the admin's, which has no version here.
fn shown(id: &str, a: &Installed) -> String {
    if a.version.is_empty() { id.to_owned() } else { format!("{id} {}", a.version) }
}

/// Whether what runs is what is asked for: the same program, the same shape.
fn same_build(b: &Installed, n: &Installed) -> bool {
    b.source == n.source
        && b.image == n.image
        && b.digest == n.digest
        && b.kind == n.kind
        && b.mode == n.mode
        && b.mem_mb == n.mem_mb
        && b.permissions == n.permissions
        && (n.source != EXTERNAL || b.listen == n.listen)
}

/// Installs an adapter from the catalog, or updates it to the catalog's build; a build that
/// does not start leaves the one before it running.
pub fn install(id: &str, panel: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    if !valid_id(id) {
        bail!("no adapter {id:?}");
    }
    let _lock = lock::acquire(Wait::Block, say)?;
    stage::refuse_old_addons(Path::new(crate::DIR))?;
    let entry = catalog(panel)?.into_iter().find(|e| e.id == id).with_context(|| format!("the marketplace has no adapter {id}"))?;
    let next = Installed {
        version: entry.version,
        image: entry.image,
        digest: entry.digest,
        protocol: entry.protocol,
        kind: entry.kind,
        mode: entry.mode,
        mem_mb: entry.resources.mem_mb,
        ..Default::default()
    };
    put(id, next, say)
}

/// Installs what the admin named in the panel instead of the catalog: an image pinned by its
/// digest (custom) or a process of their own on a loopback port (external). Nothing signed
/// vouches for it, so all of it passes sound() before anything runs.
fn install_own(req: &Request, say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    stage::refuse_old_addons(Path::new(crate::DIR))?;
    let mut next = Installed {
        source: req.source.clone(),
        protocol: PROTOCOL_2,
        kind: req.kind.clone(),
        mode: if req.mode.is_empty() { "http".into() } else { req.mode.clone() },
        mem_mb: req.mem_mb,
        permissions: req.permissions.clone(),
        ..Default::default()
    };
    match req.source.as_str() {
        CUSTOM => {
            next.image = req.image.clone();
            next.digest = req.digest.clone();
        }
        // A client of the panel serves nothing: it needs no address of its own.
        EXTERNAL if req.url.is_empty() && next.mode == "client" => {}
        EXTERNAL => {
            next.listen = external_listen(&req.url).with_context(|| format!("{:?} is not http://127.0.0.1:<port>", req.url))?;
        }
        other => bail!("unknown source {other:?}"),
    }
    put(&req.id, next, say)
}

/// Runs next as id. The port and the tokens stay across updates of the same program (the
/// panel reads them from the state); another source, or another image, gets its own.
fn put(id: &str, mut next: Installed, say: &mut dyn FnMut(&str)) -> Result<()> {
    let mut state = load_state()?;
    let before = state.adapters.get(id).cloned();
    if let Some(b) = &before
        && b.status == RUNNING
        && same_build(b, &next)
    {
        say(&format!("{} is installed already.", shown(id, b)));
        return Ok(());
    }
    let same = before.as_ref().filter(|b| b.source == next.source && (next.source != CUSTOM || b.image == next.image));
    if next.listen.is_empty() {
        next.listen = match same {
            Some(b) if b.source != EXTERNAL && !b.listen.is_empty() => b.listen.clone(),
            _ => free_listen(&state),
        };
    } else if taken(&state, &next.listen, id) {
        bail!("{} is taken by another addon or the panel's API", next.listen);
    }
    next.token = match same {
        Some(b) if !b.token.is_empty() => b.token.clone(),
        _ => new_token()?,
    };
    if next.v2() {
        next.panel_token = match same {
            Some(b) if !b.panel_token.is_empty() => b.panel_token.clone(),
            _ => new_token()?,
        };
        if state.panel_api.is_empty() {
            state.panel_api = free_listen(&state);
        }
    }
    next.status = RUNNING.into();
    next.at = clock::rfc3339();
    if !sound(id, &next) {
        bail!("the request for {id} is not sound");
    }
    fetch(&next, say)?;
    state.adapters.insert(id.to_owned(), next.clone());
    let started = up(&mut state, say).and_then(|()| wait_started(id, &next, Duration::from_secs(30)));
    if let Err(e) = started {
        match before {
            Some(b) => {
                let was = if b.version.is_empty() { "the one before" } else { b.version.as_str() };
                say(&format!("{} did not start: going back to {was}", shown(id, &next)));
                state.adapters.insert(id.to_owned(), b);
            }
            None => {
                state.adapters.remove(id);
            }
        }
        let back = up(&mut state, say);
        save_state(&mut state)?;
        back?;
        return Err(e.context(format!("{} did not start", shown(id, &next))));
    }
    save_state(&mut state)?;
    say(&format!("{} runs on {}.", shown(id, &next), next.listen));
    Ok(())
}

/// Stops an adapter and forgets it; the panel keeps its settings and payments.
pub fn remove(id: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    stage::refuse_addons(Path::new(crate::DIR))?;
    let mut state = load_state()?;
    if state.adapters.remove(id).is_none() {
        bail!("{id} is not installed");
    }
    let r = up(&mut state, say);
    save_state(&mut state)?;
    r?;
    say(&format!("{id} is removed."));
    Ok(())
}

/// The version of the panel installed here, whose catalog the addons come from; a node has
/// no addons.
pub fn panel_version() -> Result<String> {
    let install = crate::ops::Install::load()?;
    install.require_panel()?;
    Ok(install.version())
}

/// apply for the panel installed here.
pub fn apply_here(say: &mut dyn FnMut(&str)) -> Result<()> {
    apply(&panel_version()?, say)
}

/// Whether the panel asks for something that is not done yet.
pub fn pending() -> bool {
    queue::pending() || v3::apply::pending()
}

/// Does what the panel asks for: the requests of its queue first, then what it wants of the addons of
/// protocol 3. Neither waits for the other to succeed. In the move to v3 the panel may have just said that it
/// has done its part, and the host goes on with its own. Where the addons do not change before that, the
/// panel is told so of each request, and nothing else is done.
pub fn apply(panel: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    let _lock = lock::acquire(Wait::Block, say)?;
    let root = Path::new(crate::DIR);
    let (moved, applied) = go_on_with_the_move(say);
    if stage::keeps_state(root)? {
        return both(moved, both(requests::refuse_all(root, say), Err(anyhow!(ADDONS_WAIT))));
    }
    let requests = take_requests(panel, say);
    both(moved, both(requests, applied.unwrap_or_else(|| v3::apply::here(say))))
}

/// What the host's part of the move came to, and how want.json was applied with it, if it was.
fn go_on_with_the_move(say: &mut dyn FnMut(&str)) -> (Result<()>, Option<Result<()>>) {
    match adopt::advance(say, Duration::ZERO) {
        Ok(progress) => {
            progress.warnings.iter().for_each(|warning| say(warning));
            (Ok(()), progress.applied)
        }
        Err(e) => (Err(e), None),
    }
}

/// What two steps gave that were both made, with the errors of both.
pub fn both(one: Result<()>, other: Result<()>) -> Result<()> {
    match (one, other) {
        (Err(one), Err(other)) => bail!("{one:#}; {other:#}"),
        (one, other) => one.and(other),
    }
}

/// Does what the panel's queue asks for and tells it how each request went.
fn take_requests(panel: &str, say: &mut dyn FnMut(&str)) -> Result<()> {
    take_all(Path::new(crate::DIR), say, &mut |req: &Request, say: &mut dyn FnMut(&str)| -> Result<()> {
        let result = match (req.action.as_str(), req.source.as_str()) {
            ("install", "") => install(&req.id, panel, say),
            ("install", _) => install_own(req, say),
            ("remove", _) => remove(&req.id, say),
            _ => Err(anyhow!("unknown request {} {:?}", req.action, req.id)),
        };
        let mut state = load_state()?;
        state.request = Some(LastRequest::of(req, &result));
        save_state(&mut state)?;
        result
    })
}

/// `mikan addon list`: what runs here and what the marketplace offers.
pub fn list(panel: &str) -> Result<()> {
    let state = load_state()?;
    let of_v3 = v3::list::lines(Path::new(crate::DIR)).unwrap_or_else(|e| vec![format!("The addons of protocol 3 are not known: {e:#}")]);
    if state.adapters.is_empty() && of_v3.is_empty() {
        println!("No addons installed.");
    }
    for (id, a) in &state.adapters {
        let source = if a.source.is_empty() { "official" } else { &a.source };
        println!("{id:<16} {:<10} {:<8} {source:<9} {}", a.version, a.status, a.listen);
    }
    of_v3.iter().for_each(|line| println!("{line}"));
    match catalog(panel) {
        Ok(entries) => {
            println!("\nIn the marketplace:");
            for e in entries {
                let name = e.name.get("en").or_else(|| e.name.values().next()).cloned().unwrap_or_default();
                let mark = match state.adapters.get(&e.id) {
                    Some(a) if a.digest == e.digest => "installed",
                    Some(_) => "update",
                    None => "",
                };
                println!("{:<16} {:<10} {:<10} {name}", e.id, e.version, mark);
            }
        }
        Err(e) => println!("\nThe marketplace is out of reach: {e:#}"),
    }
    let root = Path::new(crate::DIR);
    if let Stage::Waiting | Stage::Moving = stage::here(root, &Config::load(root)?)? {
        println!("\nThe move to addons v3 is still ahead, and {ADDONS_WAIT}.");
    }
    Ok(())
}

/// Stops every addon (mikan uninstall, a restore); the state stays with the data.
pub fn down() {
    if Path::new(COMPOSE_DIR).join("compose.yml").exists() {
        let _ = compose(&["down", "--remove-orphans"]);
    }
    // No custom addon is left to call the panel there; a restore opens it again in resume.
    sync_firewall("", &mut crate::out);
    v3::resume::down(&mut crate::out);
}

/// The bridge goes with mikan (mikan uninstall), after the addons are down.
pub fn drop_network() {
    // A network that is not there, or still in use, stays: uninstall goes on either way.
    let _ = docker_output(&["network", "rm", NETWORK]);
}

/// Writes this command's version into the state the panel reads when it is not there yet:
/// the panel offers addons of protocol 2 only to a host that says it runs them, and a host
/// that never installed one would otherwise never say so. Where addons v3 are on it writes what
/// this host was seen to do of them as well, and where they are off nothing of theirs stays but why.
/// Before the move to v3 is over it says nothing: a panel from before it is to know no newer host.
pub fn touch(say: &mut dyn FnMut(&str)) {
    let run = |say: &mut dyn FnMut(&str)| -> Result<()> {
        let _lock = lock::acquire(Wait::Block, &mut |_| {})?;
        let root = Path::new(crate::DIR);
        if stage::keeps_state(root)? {
            return Ok(());
        }
        tell_version(root)?;
        v3::features::tell(root, say)
    };
    if let Err(e) = run(say) {
        say(&format!("Addons: the panel is not told what this host can do: {e:#}"));
    }
}

fn tell_version(root: &Path) -> Result<()> {
    let mut state = load_from(&root.join(ROOT_STATE))?;
    let off = state.v3 != state.v3.while_off() && !v3::enabled(&Config::load(root)?);
    if !off && state.host_version == crate::version() && Dir::open(root, PANEL_DIR, false)?.is_some_and(|d| d.exists("state.json")) {
        return Ok(());
    }
    save_in(root, &mut state)
}

/// Rebuild compose from validated state after restore; never run a compose file supplied
/// by a backup archive. Synchronize the panel's adapter tokens with root's state, and the
/// bridge's gateway, which a new server may have elsewhere. The addons of protocol 3 come after
/// those, whatever became of them. A backup from before v3 brings addons no panel of v3 can call: until
/// the move is made none is started.
pub fn resume(say: &mut dyn FnMut(&str)) -> Result<()> {
    if stage::keeps_state(Path::new(crate::DIR))? {
        say("The addons stay stopped until they have moved to v3: mikan update goes on with that.");
        return Ok(());
    }
    let mut state = load_state()?;
    let started = up(&mut state, say);
    save_state(&mut state)?;
    both(started, v3::resume::resume(say))
}

#[cfg(test)]
mod tests {
    use std::path::PathBuf;

    use super::catalog::CATALOG_URL;
    use super::*;
    use crate::testdir::tmpdir;

    // The panel (Go) reads the same state: the field names are the contract.
    #[test]
    fn state_matches_the_panel() {
        let mut s = State::default();
        s.adapters.insert(
            "yookassa".into(),
            Installed {
                version: "1.0.0".into(),
                image: "ghcr.io/getmikan/adapter-yookassa".into(),
                digest: "sha256:1".into(),
                listen: "127.0.0.1:41873".into(),
                token: "t".into(),
                protocol: PROTOCOL,
                kind: "payment".into(),
                mode: "http".into(),
                status: "running".into(),
                at: "2026-10-01T00:00:00Z".into(),
                ..Default::default()
            },
        );
        s.request = Some(LastRequest {
            id: "yookassa".into(),
            action: "install".into(),
            state: "done".into(),
            error: String::new(),
            at: "x".into(),
        });
        let v: serde_json::Value = serde_json::to_value(&s).unwrap();
        let a = &v["adapters"]["yookassa"];
        for k in ["version", "digest", "listen", "token", "protocol", "kind", "mode", "status", "at"] {
            assert!(a.get(k).is_some(), "{k}");
        }
        assert_eq!((a["protocol"].as_u64(), a["kind"].as_str(), a["mode"].as_str()), (Some(1), Some("payment"), Some("http")));
        assert_eq!(v["request"]["state"], "done");
        let go = fs::read_to_string("../internal/panel/addons/addons.go").unwrap();
        for tag in [
            "`json:\"listen\"`",
            "`json:\"token\"`",
            "`json:\"status\"`",
            "`json:\"adapters\"`",
            "`json:\"request,omitempty\"`",
            "`json:\"state\"`",
            "`json:\"protocol,omitempty\"`",
            "`json:\"kind,omitempty\"`",
            "`json:\"mode,omitempty\"`",
            "`json:\"panel_token,omitempty\"`",
            "`json:\"panel_api,omitempty\"`",
            "`json:\"host_version,omitempty\"`",
            "`json:\"panel_api_bridge,omitempty\"`",
            "`json:\"source,omitempty\"`",
            "`json:\"permissions,omitempty\"`",
        ] {
            assert!(go.contains(tag), "the panel has no {tag}");
        }
        assert!(go.contains(&format!("const CatalogURL = \"{CATALOG_URL}\"")), "the panel's catalog URL differs");
    }

    // A state written before protocol 2 has no protocol, kind or mode, and the fields since
    // dropped (image_id, error) are ignored. It is read as it was meant and written the new way.
    #[test]
    fn an_old_state_is_read_as_a_payment_adapter() {
        let d = tmpdir("old-state");
        let root_state = d.join("state.json");
        let digest = format!("sha256:{}", "c".repeat(64));
        let entry = |image: &str, status: &str, extra: &str| {
            format!(
                r#"{{"version":"1.0.0","image":"{image}","digest":"{digest}","listen":"127.0.0.1:45615","token":"{}","status":"{status}","at":"x"{extra}}}"#,
                "a".repeat(48)
            )
        };
        let state = format!(
            r#"{{"adapters":{{"yookassa":{},"loaded":{},"elsewhere":{},"failed":{}}}}}"#,
            entry("ghcr.io/getmikan/adapter-yookassa", "running", ""),
            entry("ghcr.io/getmikan/adapter-cryptobot", "running", &format!(r#","image_id":"sha256:{}","error":"x""#, "e".repeat(64))),
            entry("docker.io/library/alpine", "running", ""),
            entry("ghcr.io/getmikan/adapter-stars", "failed", "")
        );
        fs::write(&root_state, state).unwrap();
        let s = load_from(&root_state).unwrap();
        assert_eq!(s.adapters.keys().collect::<Vec<_>>(), ["loaded", "yookassa"]);
        for a in s.adapters.values() {
            assert_eq!((a.protocol, a.kind.as_str(), a.mode.as_str()), (PROTOCOL, "payment", "http"));
        }
        assert!(load_from(&d.join("none.json")).unwrap().adapters.is_empty(), "no state is no adapters");
        let written = serde_json::to_value(&s).unwrap();
        assert_eq!(written["adapters"]["yookassa"]["protocol"], 1);
        assert!(written["adapters"]["loaded"].get("image_id").is_none());
        fs::remove_dir_all(&d).unwrap();
    }

    /// A server's files below root: its settings, and the directory the panel has made.
    fn server(root: &Path, settings: &str) {
        crate::testdir::file(root, crate::config::FILE, settings);
        fs::create_dir_all(root.join("data/panel")).unwrap();
    }

    /// Both copies of the state, which are always one text.
    fn both_copies(root: &Path) -> String {
        let text = fs::read_to_string(root.join(ROOT_STATE)).unwrap();
        assert_eq!(fs::read_to_string(root.join(PANEL_DIR).join("state.json")).unwrap(), text);
        text
    }

    const STATE_WITH_V3: &str = include_str!("../../testdata/addons-v3/host/state.json");

    // Without the switch of addons v3 the state is, to the byte, the one mikan has always written:
    // the panel reads it, and an update may still go back to a mikan that knows no other.
    #[test]
    fn without_addons_v3_the_state_is_written_as_before() {
        let d = tmpdir("no-v3");
        server(&d, r#"{"PANEL_PORT":"2053"}"#);
        let mut s = State { panel_api: "127.0.0.1:41990".into(), panel_api_bridge: "172.18.0.1:41990".into(), ..Default::default() };
        s.adapters.insert(
            "crm".into(),
            Installed {
                listen: "127.0.0.1:41873".into(),
                token: "t".into(),
                protocol: PROTOCOL_2,
                status: "running".into(),
                ..Default::default()
            },
        );
        s.request =
            Some(LastRequest { id: "crm".into(), action: "install".into(), state: "done".into(), error: String::new(), at: "x".into() });
        save_in(&d, &mut s).unwrap();
        let version = crate::version();
        assert_eq!(
            both_copies(&d),
            format!(
                r#"{{
  "adapters": {{
    "crm": {{
      "version": "",
      "image": "",
      "digest": "",
      "listen": "127.0.0.1:41873",
      "token": "t",
      "protocol": 2,
      "kind": "",
      "mode": "",
      "status": "running",
      "at": ""
    }}
  }},
  "request": {{
    "id": "crm",
    "action": "install",
    "state": "done",
    "at": "x"
  }},
  "panel_api": "127.0.0.1:41990",
  "panel_api_bridge": "172.18.0.1:41990",
  "host_version": "{version}"
}}"#
            )
        );
        let mut empty = State::default();
        save_in(&d, &mut empty).unwrap();
        assert_eq!(both_copies(&d), format!("{{\n  \"adapters\": {{}},\n  \"host_version\": \"{version}\"\n}}"));
        assert!(!d.join("addons/v3").exists(), "nothing of v3 is made");
        fs::remove_dir_all(&d).unwrap();
    }

    // A change to an addon of protocol 1 or 2 carries the keys of v3 along as they were, with an
    // entry this host cannot read among them.
    #[test]
    fn the_keys_of_addons_v3_are_carried_along() {
        let d = tmpdir("v3-carried");
        server(&d, r#"{"MIKAN_ADDONS_V3":"on"}"#);
        let mut before: serde_json::Value = serde_json::from_str(STATE_WITH_V3).unwrap();
        before["installs"]["from-tomorrow"] = serde_json::json!({"status": "hibernating", "addr": "172.30.0.9", "nap": {"at": 1.5}});
        crate::testdir::file(&d, ROOT_STATE, &before.to_string());
        let mut s = load_from(&d.join(ROOT_STATE)).unwrap();
        assert!(s.adapters.remove("yookassa").is_some());
        save_in(&d, &mut s).unwrap();
        before["adapters"] = serde_json::json!({});
        before["host_version"] = crate::version().into();
        assert_eq!(serde_json::from_str::<serde_json::Value>(&both_copies(&d)).unwrap(), before);
        fs::remove_dir_all(&d).unwrap();
    }

    // The switch is off, on a server that had it on or that restored the state of one that has:
    // neither copy keeps a key of v3, the rest stays.
    #[test]
    fn without_the_switch_no_key_of_addons_v3_is_written() {
        let d = tmpdir("v3-off");
        for settings in ["{}", r#"{"MIKAN_ADDONS_V3":"off"}"#, r#"{"MIKAN_ADDONS_V3":"on","MIKAN_MODE":"node"}"#] {
            server(&d, settings);
            crate::testdir::file(&d, ROOT_STATE, STATE_WITH_V3);
            let mut s = load_from(&d.join(ROOT_STATE)).unwrap();
            save_in(&d, &mut s).unwrap();
            let mut want: serde_json::Value = serde_json::from_str(STATE_WITH_V3).unwrap();
            for key in ["installs", "host_features", "bridge", "want_gen", "builds"] {
                assert!(want.as_object_mut().unwrap().remove(key).is_some(), "{key} is in the example");
            }
            want["host_version"] = crate::version().into();
            assert_eq!(serde_json::from_str::<serde_json::Value>(&both_copies(&d)).unwrap(), want, "{settings}");
        }
        fs::remove_dir_all(&d).unwrap();
    }

    // The switch off, the host says its version, and nothing of v3 is left in what it wrote before.
    #[test]
    fn the_version_is_told_once_and_without_the_keys_of_v3() {
        let d = tmpdir("touch");
        server(&d, r#"{"MIKAN_ADDONS_V3":"on"}"#);
        crate::testdir::file(&d, ROOT_STATE, STATE_WITH_V3);
        tell_version(&d).unwrap();
        let with = both_copies(&d);
        assert!(with.contains("\"installs\"") && with.contains(crate::version()), "{with}");
        server(&d, "{}");
        tell_version(&d).unwrap();
        let without = both_copies(&d);
        assert!(!without.contains("\"installs\"") && !without.contains("host_features") && without.contains("yookassa"), "{without}");
        crate::testdir::file(&d, ROOT_STATE, &format!("{without}\n"));
        tell_version(&d).unwrap();
        assert!(fs::read_to_string(d.join(ROOT_STATE)).unwrap().ends_with("}\n"), "nothing new to tell: nothing is written");
        fs::remove_dir_all(&d).unwrap();
    }

    // An update to v3 that was refused, or whose panel has not carried the move out yet, must cost the
    // panel no addon: not by a write of this mikan either, which reads some of the entries as none.
    #[test]
    fn before_the_move_to_v3_the_state_is_not_written() {
        let d = tmpdir("before-v3");
        let before = include_str!("../../testdata/addons-v3/migrate/transition/state-v2.json");
        let copy = format!("{PANEL_DIR}/state.json");
        for panel in ["0.5.3.1", "3.0.0-rc.1"] {
            server(&d, &format!(r#"{{"MIKAN_VERSION":"{panel}"}}"#));
            [ROOT_STATE, copy.as_str()].iter().for_each(|path| crate::testdir::file(&d, path, before));
            let e = save_as("3.0.0-rc.1", &d, &mut State::default()).unwrap_err();
            assert_eq!((e.to_string().as_str(), both_copies(&d).as_str()), (ADDONS_WAIT, before), "{panel}");
        }
        save_as("0.5.4.0", &d, &mut State::default()).unwrap();
        assert!(both_copies(&d).contains(r#""host_version": "0.5.4.0""#));
        save_as("3.0.0-rc.1", &d, &mut State::default()).unwrap();
        fs::remove_dir_all(&d).unwrap();
    }

    // Both copies are the panel's addons and their tokens: whoever else wrote them would pass the guard of
    // save_as by.
    #[test]
    fn the_state_is_written_in_three_places() {
        fn sources(dir: &Path, found: &mut Vec<PathBuf>) {
            for entry in fs::read_dir(dir).unwrap() {
                let path = entry.unwrap().path();
                if path.is_dir() {
                    sources(&path, found);
                } else {
                    found.push(path);
                }
            }
        }
        let mut found = Vec::new();
        sources(Path::new("src"), &mut found);
        let mut writers = Vec::new();
        for path in found {
            let text = fs::read_to_string(&path).unwrap().replace("\r\n", "\n");
            let code = text.split("#[cfg(test)]\nmod tests {").next().unwrap();
            let writes = |line: &&str| {
                let whole = ["write_state(", "save_past_guard(", "save_moved("].iter().any(|write| line.contains(write));
                whole || (line.contains("write") && line.contains("ROOT_STATE"))
            };
            let lines = code.lines().filter(|line| !line.starts_with("use ")).filter(writes);
            writers.extend(lines.map(|line| format!("{}: {}", path.display(), line.trim())));
        }
        writers.sort();
        assert_eq!(
            writers,
            [
                "src/addon.rs: fn save_past_guard(version: &str, root: &Path, s: &mut State) -> Result<()> {",
                "src/addon.rs: panelfs::write_root(&root.join(ROOT_STATE), text.as_bytes())?;",
                "src/addon.rs: pub fn save_moved(root: &Path, adapters: BTreeMap<String, Installed>, features: Option<Vec<String>>) -> Result<()> {",
                "src/addon.rs: pub fn write_state(root: &Path, text: &str) -> Result<()> {",
                "src/addon.rs: save_past_guard(crate::version(), root, &mut state)",
                "src/addon.rs: save_past_guard(version, root, s)",
                "src/addon.rs: write_state(root, &serde_json::to_string_pretty(s)?)",
                "src/transition/adopt.rs: save_moved(root, legacy::stopped(entries, |iid| word.went_over(iid)), features)?;",
                "src/transition/requests.rs: write_state(root, &serde_json::to_string_pretty(&state)?)",
            ]
        );
    }

    // What the move leaves of an addon is a record of what it was. The next write of the state must not lose
    // it, and nothing runs by it.
    #[test]
    fn a_stopped_addon_stays_on_record() {
        let d = tmpdir("moved");
        server(&d, r#"{"MIKAN_ADDONS_V3":"on"}"#);
        let moved = include_str!("../../testdata/addons-v3/migrate/transition/state-moved.json");
        crate::testdir::file(&d, ROOT_STATE, moved);
        let mut s = load_from(&d.join(ROOT_STATE)).unwrap();
        assert_eq!(s.adapters.keys().collect::<Vec<_>>(), ["crm", "cryptobot", "shop-bot"]);
        save_in(&d, &mut s).unwrap();
        let text = both_copies(&d);
        assert!(!text.contains("token\"") && !text.contains("listen\"") && text.contains(PROTOCOL_REMOVED), "{text}");
        assert_eq!(load_from(&d.join(ROOT_STATE)).unwrap().adapters, s.adapters);
        fs::remove_dir_all(&d).unwrap();
    }

    // The panel's API address comes from root's state only when it is a loopback address.
    #[test]
    fn panel_api_address() {
        let d = tmpdir("panel-api");
        let root_state = d.join("state.json");
        fs::write(&root_state, r#"{"adapters":{},"panel_api":"0.0.0.0:41990"}"#).unwrap();
        assert_eq!(load_from(&root_state).unwrap().panel_api, "");
        fs::write(&root_state, r#"{"adapters":{},"panel_api":"127.0.0.1:41990"}"#).unwrap();
        assert_eq!(load_from(&root_state).unwrap().panel_api, "127.0.0.1:41990");
        fs::remove_dir_all(&d).unwrap();
    }
}
