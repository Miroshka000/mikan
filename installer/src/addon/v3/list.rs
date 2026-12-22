//! What this server has of addons v3, as mikan addon list shows it.

use std::path::Path;

use anyhow::Result;

use super::sound::one_line;
use super::want::Want;
use super::{Net, enabled, state};
use crate::addon::r#gen::{Outcome, StateInstall, Status, Tier, WantInstall};
use crate::config::Config;

/// A line for every installation, and one more where the last build of want.json does not run. The
/// server at root (DIR) has none where addons v3 are off.
pub fn lines(root: &Path) -> Result<Vec<String>> {
    let config = Config::load(root)?;
    if !enabled(&config) {
        return Ok(Vec::new());
    }
    let host = state::load(root, &Net::from_config(&config)?)?;
    // The state has no version: it is told by the manifest of want.json, when that is the build here.
    let want = Want::load(root).ok().flatten();
    let wanted = |iid: &str| want.as_ref().and_then(|want| want.install(iid).ok().flatten());
    Ok(host.v3.installs.iter().flat_map(|(iid, entry)| of(iid, entry, wanted(iid))).collect())
}

fn of(iid: &str, entry: &StateInstall, wanted: Option<WantInstall>) -> Vec<String> {
    let tier = wanted.as_ref().map_or("", |wanted| tier(wanted.tier));
    let same = wanted.filter(|wanted| wanted.manifest_sha256 == entry.manifest_sha256);
    let version = same.map(|wanted| one_line(&wanted.version)).unwrap_or_default();
    let mut lines = vec![format!("{iid:<16} {version:<10} {:<8} {tier:<9} {}", status(entry.status), entry.addr).trim_end().to_owned()];
    if let Some(last) = entry.last.as_ref().filter(|last| last.state != Outcome::Done) {
        let how = if last.state == Outcome::Failed { "did not come up" } else { "is not started" };
        lines.push(format!("  the build asked for last {how}: {}", if last.error.is_empty() { &last.code } else { &last.error }));
    }
    lines
}

fn status(status: Status) -> &'static str {
    match status {
        Status::Starting => "starting",
        Status::Running => "running",
        Status::Stopped => "stopped",
        Status::Crashloop => "crashloop",
        Status::Failed => "failed",
    }
}

fn tier(tier: Tier) -> &'static str {
    match tier {
        Tier::Official => "official",
        Tier::Verified => "verified",
        Tier::Community => "community",
        Tier::Local => "local",
    }
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;
    use crate::addon::v3::fixture::server;
    use crate::addon::{PANEL_DIR, ROOT_STATE};
    use crate::testdir::file;

    const STATE: &str = include_str!("../../../../testdata/addons-v3/host/state.json");
    const WANT: &str = include_str!("../../../../testdata/addons-v3/host/want.json");

    // The build of want.json is another one than the one here where an update did not come up: the
    // version is not that of what runs.
    #[test]
    fn a_line_for_every_installation() {
        let (root, _) = server("lines", "172.30.0.0/24");
        assert!(lines(&root).unwrap().is_empty(), "no addon yet");
        file(&root, ROOT_STATE, STATE);
        file(&root, &format!("{PANEL_DIR}/v3/want.json"), WANT);
        let want = [
            "crm              2.1.0      crashloop verified  172.30.0.4",
            "exporter                    failed",
            "  the build asked for last is not started: unknown field region",
            "mailer           0.9.1      failed   community 172.30.0.5",
            "  the build asked for last is not started: the layers are 3.1 GiB, the limit is 2 GiB",
            "own-bot          0.3.0      stopped  local     127.0.0.1",
            "referrals                   starting community 172.30.0.3",
            "  the build asked for last did not come up: no handshake in 60 s, twice",
            "telegram         3.0.2      running  official  172.30.0.2",
        ];
        assert_eq!(lines(&root).unwrap(), want);
        // what the panel has written may not read, and the installations are here all the same
        file(&root, &format!("{PANEL_DIR}/v3/want.json"), "{");
        assert_eq!(lines(&root).unwrap()[8], "telegram                    running            172.30.0.2");
        file(&root, crate::config::FILE, "{}");
        assert!(lines(&root).unwrap().is_empty(), "addons v3 are off");
        fs::remove_dir_all(&root).unwrap();
    }
}
