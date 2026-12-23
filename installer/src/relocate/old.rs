//! The panel a move leaves behind, stopped: the new one answers for its bots and payments from now on.
//! The order:
//!
//!   the panel          first, so that nothing asks for an addon any more
//!   addons v3          switched off, as by `mikan addon v3 off`. With the switch on, a mikan restart
//!                      would bring them back without the units that watch over them
//!   the other addons   and the daily update, which would start the panel again

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::UPDATE_TIMER;
use crate::addon::v3::enable;
use crate::config::Config;
use crate::lock::{self, Wait};
use crate::{DIR, addon, docker, signals, system};

pub(super) fn stop() -> Result<()> {
    let _lock = lock::acquire(Wait::Block, &mut crate::out)?;
    let mut config = Config::load(DIR)?;
    let _critical = signals::critical();
    stop_on(&mut Here, &mut config)
}

/// What is stopped, a step each; a test notes them.
trait Site {
    fn stop_mikan(&mut self) -> Result<()>;
    fn switch_addons_v3_off(&mut self, config: &mut Config) -> Result<()>;
    fn stop_other_addons(&mut self);
    fn turn_updates_off(&mut self) -> Result<()>;
}

/// A step that fails keeps none after it from being done: all of them stop something.
fn stop_on(site: &mut dyn Site, config: &mut Config) -> Result<()> {
    let mut steps = vec![site.stop_mikan().context("stop the panel")];
    if enable::ever_on(config) {
        steps.push(site.switch_addons_v3_off(config).context("switch addons v3 off"));
    }
    site.stop_other_addons();
    steps.push(site.turn_updates_off().context("turn the daily update off"));
    let faults: Vec<String> = steps.into_iter().filter_map(|step| Some(format!("{:#}", step.err()?))).collect();
    if faults.is_empty() {
        return Ok(());
    }
    bail!("{}", faults.join("; "))
}

/// This server.
struct Here;

impl Site for Here {
    fn stop_mikan(&mut self) -> Result<()> {
        docker::compose_run(&["stop"]).map(drop)
    }

    fn switch_addons_v3_off(&mut self, config: &mut Config) -> Result<()> {
        let off = enable::disable(config, &mut crate::out);
        addon::touch(&mut crate::out);
        off
    }

    fn stop_other_addons(&mut self) {
        addon::down();
    }

    fn turn_updates_off(&mut self) -> Result<()> {
        if !Path::new("/etc/systemd/system").join(UPDATE_TIMER).exists() {
            return Ok(());
        }
        system::run_quiet("systemctl", &["disable", "--now", UPDATE_TIMER])
    }
}

#[cfg(test)]
mod tests {
    use super::*;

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
        fn stop_other_addons(&mut self) {
            self.steps.push("other addons");
        }
        fn turn_updates_off(&mut self) -> Result<()> {
            self.step("updates")
        }
    }

    // The switch of addons v3 goes off with the panel, on a server that has ever had it on; and whatever
    // fails is told once everything was tried.
    #[test]
    fn the_old_panel_is_stopped_with_its_addons_switched_off() {
        let (with, without) = (["mikan", "addons v3", "other addons", "updates"], ["mikan", "other addons", "updates"]);
        for (more, steps) in [("MIKAN_ADDONS_V3=on\n", &with[..]), ("MIKAN_ADDONS_SUBNET=172.30.0.0/24\n", &with), ("", &without)] {
            let settings = format!("PANEL_PORT=2053\nMIKAN_DATABASE_URL=postgres://x\n{more}");
            let mut config = Config::from_env_text("unused", &settings).unwrap();
            for fails in [None, Some("mikan"), Some("addons v3"), Some("updates")] {
                let mut site = Noting { fails, ..Noting::default() };
                let stopped = stop_on(&mut site, &mut config);
                assert_eq!(site.steps, steps, "{more} {fails:?}");
                assert_eq!(stopped.is_err(), fails.is_some_and(|step| steps.contains(&step)), "{more} {fails:?}");
            }
        }
    }
}
