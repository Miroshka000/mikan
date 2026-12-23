//! The files this host writes for the panel to read, in the panel's own directory.

use std::path::Path;

use anyhow::{Context, Result};

use crate::addon::PANEL_DIR;
use crate::panelfs::Dir;

/// Writes text as file (such as STOPS_FILE) for the panel of the server at root, unless it is there
/// already. Whatever lies there instead is the panel's doing, and is written over.
pub fn write(root: &Path, file: &str, limit: u64, text: &[u8]) -> Result<()> {
    let (parent, name) = file.rsplit_once('/').with_context(|| format!("{file} has no directory"))?;
    let absent = "the panel's directory for the addons is not there";
    Dir::open(root, PANEL_DIR, true)?.context(absent)?;
    let dir = Dir::open(root, &format!("{PANEL_DIR}/{parent}"), true)?.context(absent)?;
    if dir.read(name, limit).is_ok_and(|there| there.as_deref() == Some(text)) {
        return Ok(());
    }
    dir.write(name, text, 0o600)
}
