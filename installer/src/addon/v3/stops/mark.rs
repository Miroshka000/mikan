//! The files of the marks, one an installation: root's own, in the form the panel sees them in
//! (gen::Stop).

use std::collections::BTreeMap;
use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::DirBuilderExt;
use std::path::Path;

use anyhow::{Context, Result};

use crate::addon::r#gen::{Stop, StoppedBy};
use crate::addon::validate::valid_id;
use crate::{clock, config, hostreq};

/// The id of a mark whose file does not read: the panel names it to take the mark off, as any
/// other's.
const UNREADABLE: &str = "unreadable";

/// The marks in dir, by installation. Files under any other name are none.
pub(super) fn read_all(dir: &Path) -> Result<BTreeMap<String, Stop>> {
    let entries = match fs::read_dir(dir) {
        Ok(entries) => entries,
        Err(e) if e.kind() == ErrorKind::NotFound => return Ok(BTreeMap::new()),
        Err(e) => return Err(e).with_context(|| format!("read {}", dir.display())),
    };
    let mut marks = BTreeMap::new();
    for entry in entries {
        let name = entry.with_context(|| format!("read {}", dir.display()))?.file_name();
        let Some(iid) = name.to_str().and_then(|name| name.strip_suffix(".json")).filter(|iid| valid_id(iid)) else { continue };
        if let Some(mark) = read(&dir.join(&name)) {
            marks.insert(iid.to_owned(), mark);
        }
    }
    Ok(marks)
}

/// The mark at path; None when it is not there. A file that is there holds its installation
/// whatever is in it: one that does not read stands for a mark all the same.
pub(super) fn read(path: &Path) -> Option<Stop> {
    let read = match fs::read(path) {
        Ok(text) => serde_json::from_slice::<Stop>(&text).map_err(anyhow::Error::from),
        Err(e) if e.kind() == ErrorKind::NotFound => return None,
        Err(e) => Err(e.into()),
    };
    match read {
        Ok(mark) if hostreq::valid_id(&mark.id) => return Some(mark),
        Ok(_) => crate::warn(&format!("mikan: the stop in {} has no sound id", path.display())),
        Err(e) => crate::warn(&format!("mikan: the stop in {} does not read: {e:#}", path.display())),
    }
    Some(Stop {
        id: UNREADABLE.to_owned(),
        by: StoppedBy::Panel,
        // Of the file, not of the clock: the same one each time it is read.
        at: fs::metadata(path).and_then(|meta| meta.modified()).map_or(1, clock::unix_ms),
        nft: false,
        container: false,
        req: String::new(),
        req_at: 0,
    })
}

/// Puts mark at path, where every command sees it from now on. It is on the disk once the caller
/// has waited for that (config::sync_file): a stop drops the network of its addons first.
pub(super) fn write(path: &Path, mark: &Stop) -> Result<()> {
    if let Some(dir) = path.parent() {
        fs::DirBuilder::new().recursive(true).mode(0o700).create(dir).with_context(|| format!("create {}", dir.display()))?;
    }
    config::write_unsynced(path, &serde_json::to_vec_pretty(mark)?)
}

/// Removes the mark at path, whatever it says.
pub(super) fn remove(path: &Path) -> Result<()> {
    match fs::remove_file(path) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(e).with_context(|| format!("remove {}", path.display())),
        _ => Ok(()),
    }
}

/// Removes the mark at path if it is still the one that was seen: false, and it stays, when a stop
/// has written another over it. A stop may write at any moment, so the file is first moved aside,
/// where nobody writes, and looked at there.
pub(super) fn take(path: &Path, seen: &Stop) -> Result<bool> {
    let aside = path.with_extension("lifted");
    let step = |what: &str| format!("{what} {}", path.display());
    fs::rename(path, &aside).with_context(|| step("take off"))?;
    let same = read(&aside).as_ref() == Some(seen);
    if !same {
        // Not over a mark that has come in its place since: that one is newer still.
        match fs::hard_link(&aside, path) {
            Err(e) if e.kind() != ErrorKind::AlreadyExists => return Err(e).with_context(|| step("put back")),
            _ => {}
        }
    }
    fs::remove_file(&aside).with_context(|| step("take off"))?;
    Ok(same)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::testdir::tmpdir;

    fn stop(id: &str, req: &str) -> Stop {
        Stop { id: id.into(), by: StoppedBy::Panel, at: 5, nft: true, container: false, req: req.into(), req_at: 4 }
    }

    fn names(dir: &Path) -> Vec<String> {
        let mut names: Vec<String> = fs::read_dir(dir).unwrap().map(|e| e.unwrap().file_name().into_string().unwrap()).collect();
        names.sort();
        names
    }

    #[test]
    fn a_mark_reads_back_and_is_roots_alone() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tmpdir("back").join("stops");
        let path = dir.join("crm.json");
        assert_eq!((read(&path), read_all(&dir).unwrap()), (None, BTreeMap::new()), "no directory is no mark");
        write(&path, &stop("a1", "b2")).unwrap();
        assert_eq!(read(&path), Some(stop("a1", "b2")));
        let mode = |path: &Path| fs::metadata(path).unwrap().permissions().mode() & 0o777;
        assert_eq!((mode(&path), mode(&dir)), (0o600, 0o700));
        fs::write(dir.join(".crm.json.1.2.tmp"), "{").unwrap();
        fs::write(dir.join("README"), "x").unwrap();
        fs::write(dir.join("NOT-AN-ID.json"), "x").unwrap();
        assert_eq!(read_all(&dir).unwrap(), [("crm".to_owned(), stop("a1", "b2"))].into());
        remove(&path).unwrap();
        remove(&path).unwrap();
        assert_eq!(read(&path), None);
        fs::remove_dir_all(dir.parent().unwrap()).unwrap();
    }

    // What is in the file may be lost, that there was a stop is not: a file cut short by a full disk,
    // the mark of a newer mikan's, an id that would go to the panel's page.
    #[test]
    fn a_mark_that_does_not_read_is_still_one() {
        let dir = tmpdir("unreadable");
        let path = dir.join("crm.json");
        for text in [
            "",
            "{\"id\":\"a1\",",
            "[]",
            r#"{"id":"a1","by":"the-moon","at":5,"nft":true,"container":true}"#,
            r#"{"id":"<b>","by":"panel","at":5,"nft":true,"container":true}"#,
            r#"{"id":"","by":"panel","at":5,"nft":true,"container":true}"#,
        ] {
            fs::write(&path, text).unwrap();
            let mark = read(&path).unwrap();
            assert_eq!((mark.id.as_str(), mark.by, mark.nft, mark.container), ("unreadable", StoppedBy::Panel, false, false), "{text}");
            assert!(mark.at > 1_700_000_000_000, "{}", mark.at);
            assert_eq!(read(&path), Some(mark.clone()), "the same one each time");
            assert!(take(&path, &mark).unwrap(), "it can be taken off as any other");
            assert!(names(&dir).is_empty());
        }
        fs::create_dir(&path).unwrap();
        assert_eq!(read(&path).unwrap().id, "unreadable", "no file at all");
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn a_mark_is_taken_only_as_it_was_seen() {
        let dir = tmpdir("take");
        let path = dir.join("crm.json");
        write(&path, &stop("a1", "b2")).unwrap();
        assert!(!take(&path, &stop("a1", "")).unwrap(), "another request has come since");
        assert_eq!(read(&path), Some(stop("a1", "b2")), "it is back");
        assert_eq!(names(&dir), ["crm.json"]);
        assert!(take(&path, &stop("a1", "b2")).unwrap());
        assert!(names(&dir).is_empty());
        assert!(take(&path, &stop("a1", "b2")).is_err(), "nothing to take is no mark taken");
        fs::remove_dir_all(&dir).unwrap();
    }
}
