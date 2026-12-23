//! `mikan uninstall`: what mikan put on the server goes, and the data stay. The order:
//!
//!   the panel, its database and the node    a failure here changes nothing else
//!   addons v3                               their units, containers, proxy, tables and bridge
//!   what those leave on the host            the tokens, the marks of the stops, the proxy's volumes,
//!                                           the images mikan addon build made
//!   the addons of before, their network, the units and the command

use std::fs;
use std::io::ErrorKind;
use std::path::Path;

use anyhow::{Context, Result};

use super::{Install, warn};
use crate::addon::r#gen::CREDENTIALS_HOST_DIR;
use crate::addon::v3::{self, enable, local_build, stops};
use crate::config::{ADDONS_SUBNET, Config, Kind};
use crate::terminal::permit;
use crate::{DIR, addon, docker, host, lock, system};

/// Stops mikan and removes what it put on the host; the data stays, a panel's database in
/// its volume too. True for a panel.
pub fn uninstall() -> Result<bool> {
    let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
    let mut install = Install::load()?;
    take_away(&mut Here, &mut install.config)?;
    Ok(!install.node)
}

/// What is taken away, a step each; a test notes them.
trait Site {
    fn stop_mikan(&mut self) -> Result<()>;
    fn switch_addons_v3_off(&mut self, config: &mut Config) -> Result<()>;
    fn drop_addon_traces(&mut self) -> Result<()>;
    fn remove_the_rest(&mut self) -> Result<()>;
}

fn take_away(site: &mut dyn Site, config: &mut Config) -> Result<()> {
    site.stop_mikan()?;
    if had_addons_v3(config) {
        // Mikan goes either way. Where an addon may still run, the tables that hold it stay.
        for step in [site.switch_addons_v3_off(config), site.drop_addon_traces()] {
            if let Err(e) = step {
                warn(&format!("not all of addons v3 is gone: {e:#}"));
            }
        }
    }
    site.remove_the_rest()
}

/// Whether addons v3 are on here or ever were: the subnet stays in the settings when they go off.
fn had_addons_v3(config: &Config) -> bool {
    // Only a panel on PostgreSQL has them; an older one's compose.yaml is not this release's to write.
    let could = config.kind() != Kind::Node && config.get("MIKAN_DATABASE_URL").is_some();
    could && (v3::enabled(config) || config.get(ADDONS_SUBNET).is_some())
}

/// This server.
struct Here;

impl Site for Here {
    fn stop_mikan(&mut self) -> Result<()> {
        docker::compose_run(&["down"]).map(drop)
    }

    fn switch_addons_v3_off(&mut self, config: &mut Config) -> Result<()> {
        enable::disable(config, &mut crate::out)
    }

    fn drop_addon_traces(&mut self) -> Result<()> {
        remove_dirs(Path::new(DIR), Path::new(CREDENTIALS_HOST_DIR))?;
        docker::run(&[&["volume", "rm", "--force"][..], &docker::EGRESS_VOLUMES].concat(), docker::ASK_LIMIT)?;
        local_build::remove_images()
    }

    fn remove_the_rest(&mut self) -> Result<()> {
        addon::down();
        addon::drop_network();
        host::remove_units();
        // A mikan installed here again starts with the terminal off, as any new install does.
        permit::remove(Path::new(DIR))?;
        crate::apilock::remove();
        if fs::remove_file(host::SYSCTL).is_ok() {
            let _ = system::succeeds("sysctl", &["--system"]);
        }
        let _ = fs::remove_file(host::BIN);
        Ok(())
    }
}

/// Removes the tokens in credentials and the marks of the server at root. The epochs it has given stay
/// with the data: a mikan installed over these gives none of them again.
fn remove_dirs(root: &Path, credentials: &Path) -> Result<()> {
    for dir in [credentials, &root.join(stops::MARKS)] {
        match fs::remove_dir_all(dir) {
            Err(e) if e.kind() != ErrorKind::NotFound => return Err(e).with_context(|| format!("remove {}", dir.display())),
            _ => {}
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use anyhow::bail;

    use super::*;
    use crate::testdir::{file, tmpdir};

    /// A server that notes the steps and does none; the one called fails says so.
    #[derive(Default)]
    struct Noting {
        steps: Vec<&'static str>,
        fails: Option<&'static str>,
    }

    impl Noting {
        fn step(&mut self, step: &'static str) -> Result<()> {
            self.steps.push(step);
            if self.fails == Some(step) { bail!("it failed") } else { Ok(()) }
        }
    }

    impl Site for Noting {
        fn stop_mikan(&mut self) -> Result<()> {
            self.step("mikan")
        }
        fn switch_addons_v3_off(&mut self, _: &mut Config) -> Result<()> {
            self.step("addons v3")
        }
        fn drop_addon_traces(&mut self) -> Result<()> {
            self.step("traces")
        }
        fn remove_the_rest(&mut self) -> Result<()> {
            self.step("the rest")
        }
    }

    // The panel is down before its addons are, or the switch would start it once more on its way out;
    // the tokens go when no container has them. A server that never had addons v3 is asked nothing of
    // them: it may have no nft.
    #[test]
    fn what_goes_and_in_which_order() {
        const PANEL: &str = "MIKAN_DATABASE_URL=postgresql://x\n";
        let all = ["mikan", "addons v3", "traces", "the rest"];
        let without = ["mikan", "the rest"];
        for (settings, fails, steps) in [
            ("MIKAN_ADDONS_V3=on\n", None, &all[..]),
            ("MIKAN_ADDONS_SUBNET=172.30.0.0/24\n", None, &all),
            ("MIKAN_ADDONS_V3=on\n", Some("addons v3"), &all),
            ("MIKAN_ADDONS_V3=on\n", Some("traces"), &all),
            ("MIKAN_ADDONS_V3=on\n", Some("mikan"), &all[..1]),
            ("", None, &without),
            ("MIKAN_MODE=node\nMIKAN_ADDONS_SUBNET=172.30.0.0/24\n", None, &without),
        ] {
            let mut site = Noting { fails, ..Noting::default() };
            let mut config = Config::from_env_text("x", &format!("{PANEL}{settings}")).unwrap();
            assert_eq!(take_away(&mut site, &mut config).is_err(), fails == Some("mikan"), "{settings} {fails:?}");
            assert_eq!(site.steps, steps, "{settings} {fails:?}");
        }
    }

    #[test]
    fn the_tokens_and_the_marks_go_and_the_epochs_stay() {
        let root = tmpdir("uninstall-traces");
        file(&root, "run/crm/bootstrap", "token");
        file(&root, "addons/v3/stops/crm.json", "{}");
        file(&root, "addons/v3/epochs.json", "{}");
        for _ in 0..2 {
            remove_dirs(&root, &root.join("run")).unwrap();
            assert!(!root.join("run").exists() && !root.join(stops::MARKS).exists());
        }
        assert!(root.join("addons/v3/epochs.json").exists());
        fs::remove_dir_all(&root).unwrap();
    }
}
