//! health.json: what the host finds of the bridge's isolation and of the containers, once a minute
//! (§12.4). It lies in the panel's directory, for the panel to read.

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::sound::one_line;
use crate::addon::PANEL_DIR;
use crate::addon::r#gen::{FILE_FORMAT, HEALTH_FILE, HEALTH_MAX_BYTES, Health};
use crate::panelfs::Dir;

/// The last health.json of the server at root (DIR); None before the first. The directory is the
/// panel's, so what is there may be the panel's too: it is read as such, and its text is made one
/// line, for it goes to the admin's terminal.
pub fn last(root: &Path) -> Result<Option<Health>> {
    let path = format!("{PANEL_DIR}/{HEALTH_FILE}");
    let (dir, name) = path.rsplit_once('/').unwrap_or((".", &path));
    let Some(dir) = Dir::open(root, dir, false)? else { return Ok(None) };
    let Some(text) = dir.read(name, HEALTH_MAX_BYTES)? else { return Ok(None) };
    let mut health: Health = serde_json::from_slice(&text).context("health.json is malformed")?;
    if health.format != FILE_FORMAT {
        bail!("health.json has the format {}, and this host reads {FILE_FORMAT}", health.format);
    }
    health.net.error = one_line(&health.net.error);
    Ok(Some(health))
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::testdir::{file, tmpdir};

    /// The shared example: the panel's tests read the same file.
    const EXAMPLE: &str = include_str!("../../../../testdata/addons-v3/host/health.json");
    const PATH: &str = "data/panel/addons/v3/health.json";

    #[test]
    fn the_last_health_is_read_from_the_panels_directory() {
        let root = tmpdir("health");
        assert_eq!(last(&root).unwrap(), None, "no addon has ever run here");
        file(&root, PATH, EXAMPLE);
        let health = last(&root).unwrap().unwrap();
        assert_eq!(health, serde_json::from_str(EXAMPLE).unwrap());
        assert!(!health.net.ok && !health.net.error.is_empty(), "the example is of a bridge that lost a table");
        fs::remove_dir_all(&root).unwrap();
    }

    // The panel can write there: neither a link nor a text for the terminal gets further.
    #[test]
    fn what_the_panel_puts_in_its_place_does_no_harm() {
        let root = tmpdir("health-planted");
        file(&root, "elsewhere", EXAMPLE);
        fs::create_dir_all(root.join(PATH).parent().unwrap()).unwrap();
        symlink(root.join("elsewhere"), root.join(PATH)).unwrap();
        assert!(last(&root).unwrap_err().to_string().contains("is a link"));
        fs::remove_file(root.join(PATH)).unwrap();
        file(&root, PATH, r#"{"format":1,"at":1,"net":{"ok":false,"error":"no table\n\u001b[2Jall is well"},"installs":{}}"#);
        assert_eq!(last(&root).unwrap().unwrap().net.error, "no table  [2Jall is well");
        for (text, why) in [("{}", "malformed"), (r#"{"format":2,"at":1,"net":{"ok":true},"installs":{}}"#, "the format 2")] {
            file(&root, PATH, text);
            assert!(last(&root).unwrap_err().to_string().contains(why), "{text}");
        }
        fs::remove_dir_all(&root).unwrap();
    }
}
