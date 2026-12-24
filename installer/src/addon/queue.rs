//! The panel's queue of requests (addons/requests/<seq>-<id>.json): taken oldest first, each
//! removed before it is handled, so a request that fails is never tried again and again.

use std::path::Path;

use anyhow::{Context, Result, bail};
use serde::Deserialize;

use super::PANEL_DIR;
use super::validate::valid_id;
use crate::panelfs::Dir;

/// The queue below PANEL_DIR.
const REQUESTS: &str = "requests";
/// The largest request: one with an image, a URL and every permission is a few hundred bytes.
const REQUEST_LIMIT: u64 = 4096;
/// Requests taken in one run; the rest wait for the panel's next wake-up.
const REQUESTS_PER_RUN: usize = 64;

/// The panel's queue of requests; None while it has queued nothing.
fn queue_dir() -> Result<Option<Dir>> {
    Dir::open(Path::new(crate::DIR), &format!("{PANEL_DIR}/{REQUESTS}"), false)
}

/// What the panel asks for. The fields after id come only with an addon of the admin's own.
#[derive(Deserialize, Debug, Default)]
pub struct Request {
    pub action: String,
    pub id: String,
    #[serde(default)]
    pub(super) source: String,
    #[serde(default)]
    pub(super) image: String,
    #[serde(default)]
    pub(super) digest: String,
    #[serde(default)]
    pub(super) url: String,
    #[serde(default)]
    pub(super) kind: String,
    #[serde(default)]
    pub(super) mode: String,
    #[serde(default)]
    pub(super) permissions: Vec<String>,
    #[serde(default)]
    pub(super) mem_mb: u32,
}

/// Whether the panel asked for something. A queue that cannot be opened counts: apply
/// clears it.
pub fn pending() -> bool {
    match queue_dir() {
        Ok(Some(q)) => q.names().is_ok_and(|n| n.iter().any(|n| !n.starts_with('.'))),
        Ok(None) => false,
        Err(_) => true,
    }
}

/// The queue's requests oldest first, by the panel's number, and what is no request. A name
/// with a dot first is the panel's file in the making and is neither.
fn sort_queue(names: Vec<String>) -> (Vec<(String, String)>, Vec<String>) {
    let mut requests = Vec::new();
    let mut junk = Vec::new();
    for name in names {
        if name.starts_with('.') {
            continue;
        }
        match request_name(&name) {
            Some((seq, id)) => {
                let id = id.to_owned();
                requests.push((seq, name, id));
            }
            None => junk.push(name),
        }
    }
    requests.sort();
    (requests.into_iter().map(|(_, name, id)| (name, id)).collect(), junk)
}

/// <seq>-<id>.json: seq the panel's number (zero-padded), id the addon's.
fn request_name(name: &str) -> Option<(u64, &str)> {
    let (seq, id) = name.strip_suffix(".json")?.split_once('-')?;
    if seq.is_empty() || seq.len() > 19 || !seq.bytes().all(|b| b.is_ascii_digit()) || !valid_id(id) {
        return None;
    }
    Some((seq.parse().ok()?, id))
}

pub type Handler<'a> = &'a mut dyn FnMut(&Request, &mut dyn FnMut(&str)) -> Result<()>;

/// Hands what the panel at root has queued to handle, as drain does. The id of a request is its name's,
/// which request_name checked. Whatever lies there in place of the queue goes.
pub fn take_all(root: &Path, say: &mut dyn FnMut(&str), handle: Handler) -> Result<()> {
    let Some(dir) = Dir::open(root, PANEL_DIR, false)? else { return Ok(()) };
    match dir.sub(REQUESTS) {
        Ok(Some(queue)) => drain(&queue, say, handle),
        Ok(None) => Ok(()),
        Err(e) => {
            say(&format!("addons/{REQUESTS} is not a directory, removed: {e:#}"));
            dir.discard(REQUESTS)
        }
    }
}

/// Hands the queue's requests to handle, oldest first, at most REQUESTS_PER_RUN. Each is
/// removed before it is handled, so one that fails is not tried again and again. Fails with
/// the first request that failed, after the rest were handled.
fn drain(queue: &Dir, say: &mut dyn FnMut(&str), handle: Handler) -> Result<()> {
    let mut results = Vec::new();
    for _ in 0..REQUESTS_PER_RUN {
        let (requests, junk) = sort_queue(queue.names()?);
        for name in junk {
            say(&format!("addons/{REQUESTS}/{name} is not a request, removed"));
            queue.discard(&name)?;
        }
        let Some((name, id)) = requests.into_iter().next() else { break };
        results.push(take(queue, &name, &id, say, &mut *handle));
    }
    results.into_iter().find(Result::is_err).unwrap_or(Ok(()))
}

/// Takes one request: removed first, whatever it is. It must be for the addon its name says.
fn take(queue: &Dir, name: &str, id: &str, say: &mut dyn FnMut(&str), handle: Handler) -> Result<()> {
    let data = queue.read(name, REQUEST_LIMIT);
    queue.discard(name)?;
    let data = match data {
        Ok(Some(d)) => d,
        Ok(None) => return Ok(()),
        Err(e) => {
            say(&format!("addons/{REQUESTS}/{name} is not a request, removed: {e:#}"));
            return Err(e);
        }
    };
    let req: Request = serde_json::from_slice(&data).with_context(|| format!("addons/{REQUESTS}/{name} is malformed"))?;
    if id != req.id {
        bail!("addons/{REQUESTS}/{name} asks for {:?}", req.id);
    }
    handle(&req, say)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;
    use std::fs;

    #[test]
    fn queue_names() {
        assert_eq!(request_name("0000000001-telegram.json"), Some((1, "telegram")));
        assert_eq!(request_name("12-pay-2.json"), Some((12, "pay-2")));
        for bad in
            ["x-a.json", "1-A.json", "1-a.yaml", "-a.json", "1-.json", "1-a", "+1-a.json", "12345678901234567890-a.json", "1-../a.json"]
        {
            assert_eq!(request_name(bad), None, "{bad}");
        }
        let names = ["0000000010-c.json", "0000000002-b.json", "9-a.json", ".0000000011-d.json.123.tmp", "junk", "x-y.json"];
        let (requests, junk) = sort_queue(names.iter().map(|s| s.to_string()).collect());
        assert_eq!(
            requests,
            [("0000000002-b.json".to_owned(), "b".to_owned()), ("9-a.json".into(), "a".into()), ("0000000010-c.json".into(), "c".into())]
        );
        assert_eq!(junk, ["junk", "x-y.json"], "the panel's file in the making is not junk");
    }

    // The requests go oldest first; each is gone before it is handled, one that fails does not
    // hold the others, a request must be for the addon its name says, and what is no request
    // is removed.
    #[test]
    fn the_queue_is_taken_in_order() {
        let d = tmpdir("queue");
        fs::create_dir_all(d.join("addons/requests")).unwrap();
        let req = |id: &str| format!(r#"{{"action":"install","id":"{id}","at":"2026-10-11T00:00:00Z"}}"#);
        fs::write(d.join("addons/requests/0000000002-b.json"), req("b")).unwrap();
        fs::write(d.join("addons/requests/0000000001-a.json"), req("a")).unwrap();
        fs::write(d.join("addons/requests/0000000003-c.json"), req("other")).unwrap();
        fs::write(
            d.join("addons/requests/0000000004-mine.json"),
            r#"{"action":"install","id":"mine","source":"custom","image":"someone/bot","digest":"sha256:1","kind":"bot","mode":"client","permissions":["kv"],"mem_mb":64}"#,
        )
        .unwrap();
        fs::write(d.join("addons/requests/junk"), "x").unwrap();
        fs::create_dir(d.join("addons/requests/0000000005-dir.json")).unwrap();
        fs::write(d.join("addons/requests/.0000000006-e.json.1.tmp"), req("e")).unwrap();
        let queue = Dir::open(&d, "addons/requests", false).unwrap().unwrap();
        let mut seen = Vec::new();
        let mut said = Vec::new();
        let r = drain(&queue, &mut |l: &str| said.push(l.to_owned()), &mut |req: &Request, _: &mut dyn FnMut(&str)| {
            let queued = fs::read_dir(d.join("addons/requests"))
                .unwrap()
                .any(|e| e.unwrap().file_name().to_string_lossy().ends_with(&format!("-{}.json", req.id)));
            assert!(!queued, "{} is removed before it is handled", req.id);
            seen.push(format!("{} {} {}", req.action, req.id, req.source));
            if req.id == "a" { Err(anyhow::anyhow!("a failed")) } else { Ok(()) }
        });
        assert_eq!(seen, ["install a ", "install b ", "install mine custom"]);
        assert_eq!(format!("{:#}", r.unwrap_err()), "a failed", "the first failure, after the rest ran");
        let mut left = queue.names().unwrap();
        left.sort();
        assert_eq!(left, [".0000000006-e.json.1.tmp"], "everything else is taken or removed");
        assert!(said.iter().any(|l| l.contains("junk")), "{said:?}");
        fs::remove_dir_all(&d).unwrap();
    }
}
