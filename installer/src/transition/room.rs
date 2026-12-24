//! Whether the disks have the room for a move (§16.5, step 4). The panel is archived a second time once it
//! has stopped, and a disk that fills up then would leave the server without one: so both archives and the
//! images of the addons are counted together, before the first of them.

use std::path::Path;

use anyhow::{Result, bail};

use crate::addon::v3::engine::Engine;
use crate::addon::v3::image;

/// What a move writes, in bytes.
#[derive(Debug, Clone, Copy)]
pub struct Needs {
    /// The archives of the data, where mikan keeps them (backup::room_for).
    pub archives: u64,
    /// The compressed layers of the images that are not here yet.
    pub layers: u64,
}

/// Fails where a disk lacks the room for its part of needs. free is what the disk of root has, None where
/// that is not known.
pub fn check(engine: &dyn Engine, root: &Path, free: Option<u64>, needs: Needs) -> Result<()> {
    let pulls = if needs.layers > 0 { image::disk_needed(needs.layers) } else { 0 };
    let shared = pulls > 0 && engine.pulls_onto(root)?;
    let (here, what) = if shared {
        (needs.archives.saturating_add(pulls), "two backups of the data and the images of the addons")
    } else {
        (needs.archives, "two backups of the data")
    };
    if let Some(free) = free {
        hold(free, here, what, &root.display().to_string(), root)?;
    }
    if pulls > 0 {
        let free = engine.disks_free()?.into_iter().min().unwrap_or_default();
        hold(free, pulls, "the images of the addons", "the directory of Docker", root)?;
    }
    Ok(())
}

fn hold(free: u64, needed: u64, what: &str, place: &str, root: &Path) -> Result<()> {
    if free < needed {
        bail!(
            "not enough free disk: {} MiB in {place}, and {what} need {}; free some space (old archives are in {}) and try again",
            free >> 20,
            needed.div_ceil(1 << 20),
            root.join("backups").display()
        );
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::v3::engine::fake::FakeEngine;

    const MIB: u64 = 1 << 20;
    const GIB: u64 = 1 << 30;

    fn said(engine: FakeEngine, free: u64, archives: u64, layers: u64) -> Option<String> {
        let fault = check(&engine, Path::new("/opt/mikan"), Some(free), Needs { archives, layers }).err()?;
        Some(fault.to_string().split("; ").next().unwrap().to_owned())
    }

    // Of 100 MiB of layers come 300 on the disk, and a gibibyte is to stay free beside them.
    #[test]
    fn archives_and_images_need_the_room_of_their_disks() {
        let docker = |free: u64| FakeEngine::default().with_disk(&[free]);
        let (archives, layers, pulls) = (2 * GIB, 100 * MIB, 300 * MIB + GIB);
        assert_eq!(said(docker(0), archives, archives, 0), None, "nothing is pulled");
        assert_eq!(
            said(docker(0), archives - 1, archives, 0).unwrap(),
            "not enough free disk: 2047 MiB in /opt/mikan, and two backups of the data need 2048"
        );

        let one = archives + pulls;
        assert_eq!(said(docker(one), one, archives, layers), None);
        assert_eq!(
            said(docker(one - 1), one - 1, archives, layers).unwrap(),
            "not enough free disk: 3371 MiB in /opt/mikan, and two backups of the data and the images of the addons need 3372"
        );

        assert_eq!(said(docker(pulls).on_another_disk(), archives, archives, layers), None, "each has its own");
        assert_eq!(
            said(docker(pulls - 1).on_another_disk(), archives, archives, layers).unwrap(),
            "not enough free disk: 1323 MiB in the directory of Docker, and the images of the addons need 1324"
        );
        assert_eq!(said(docker(one), 0, u64::MAX, layers).unwrap().split(',').next().unwrap(), "not enough free disk: 0 MiB in /opt/mikan");
    }

    #[test]
    fn a_docker_that_does_not_tell_its_disk_is_no_room() {
        let engine = FakeEngine::default().failing("disk_free", "Cannot connect to the Docker daemon");
        assert!(said(engine, u64::MAX, 0, MIB).unwrap().contains("Cannot connect"));
    }
}
