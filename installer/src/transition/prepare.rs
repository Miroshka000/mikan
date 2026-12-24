//! What the update to v3 does with the panel stopped, before the database moves: addons v3 go on, and the
//! panel gets its copy of the plan. It goes back whole (enable::take_away, clear_panel), and the server is as
//! it was.

use std::path::Path;

use anyhow::{Context, Result, bail};

use super::plan::{self, Plan};
use super::ports;
use crate::DIR;
use crate::addon::r#gen::FEATURE_ADDONS_V3;
use crate::addon::v3::{enable, features, support};
use crate::addon::{self, PANEL_DIR};
use crate::config::Config;
use crate::docker::{self, EGRESS_SERVICE};
use crate::panelfs::Dir;

/// Switches addons v3 on in config and on this server, and gives the panel the plan. Where the server cannot
/// have them and has no addon that needs them it goes on without: the reason is given back.
pub fn prepare(config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
    prepare_on(Path::new(DIR), &mut Here, config, say)
}

/// Fails, with the reason, where prepare would once the panel has stopped, as far as this server tells it before:
/// a panel that updates by itself would stop every night for nothing. Nothing is changed but the note of the
/// ports, which the reason may name.
pub fn rehearse(config: &Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    let (root, mut config) = (Path::new(DIR), config.clone());
    ports::recall(root, &mut config)?;
    enable::choose(&mut config, known_port(), say)?;
    ports::keep(root, &config)?;
    enable::check(&config)?;
    if !support::own_users(&support::security_options()?)? {
        bail!("Docker gives containers users of its own here, and addons need those of the server (userns-remap in its settings)");
    }
    Ok(())
}

/// The port of the API from before v3, which the processes of the admin's know: they are told there what became
/// of it.
fn known_port() -> Option<u16> {
    addon::load_state().ok().and_then(|state| state.panel_api.rsplit_once(':')?.1.parse().ok())
}

/// What is asked of a server; a test has a server of its own.
trait Server {
    /// enable::keep_on.
    fn switch_on(&mut self, config: &mut Config, needed: bool, say: &mut dyn FnMut(&str)) -> Result<Option<String>>;
    /// enable::disable.
    fn switch_off(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()>;
    /// What the server was seen to do of addons v3, once they are on.
    fn features(&mut self, config: &Config, say: &mut dyn FnMut(&str)) -> Result<Vec<String>>;
}

fn prepare_on(root: &Path, server: &mut dyn Server, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
    let plan = plan::read(root)?.context("there is no plan of the move to addons v3")?;
    clear_panel(root)?;
    let needed = !(plan.adopt.is_empty() && plan.install.is_empty());
    let (off, host_features) = switch_on(server, config, needed, say)?;
    if needed && !host_features.iter().any(|name| name == FEATURE_ADDONS_V3.name) {
        bail!("addons v3 are on, and none would run on this server: what it lacks is said above");
    }
    plan::publish(root, &Plan { host_features, ..plan }).context("give the panel the plan of the move")?;
    Ok(off)
}

/// Switches addons v3 on and looks at what they can do then. Where nothing needs them they are off again after
/// any failure, and the reason is given back.
fn switch_on(
    server: &mut dyn Server,
    config: &mut Config,
    needed: bool,
    say: &mut dyn FnMut(&str),
) -> Result<(Option<String>, Vec<String>)> {
    if let Some(why) = server.switch_on(config, needed, say)? {
        return Ok((Some(why), Vec::new()));
    }
    match server.features(config, say) {
        Err(e) if !needed => {
            server.switch_off(config, say).with_context(|| format!("{e:#}; take away what was made for addons v3"))?;
            Ok((Some(format!("{e:#}")), Vec::new()))
        }
        found => found.map(|found| (None, found)),
    }
}

/// Takes away all that lies where the panel of v3 and this host talk of its addons, while the panel is one from
/// before: that one knows nothing of it, so it is the plan of a try that went back, or whoever broke into the
/// panel has put it there.
pub fn clear_panel(root: &Path) -> Result<()> {
    let Some(dir) = Dir::open(root, PANEL_DIR, false)? else { return Ok(()) };
    dir.discard("v3")?;
    dir.sync()
}

/// This server, whose panel is stopped.
struct Here;

impl Server for Here {
    fn switch_on(&mut self, config: &mut Config, needed: bool, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
        ports::recall(Path::new(DIR), config)?;
        enable::keep_on(config, known_port(), needed, say)
    }

    fn switch_off(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
        enable::disable(config, say)
    }

    fn features(&mut self, config: &Config, say: &mut dyn FnMut(&str)) -> Result<Vec<String>> {
        // It comes with the panel otherwise, and what it does not do yet this host cannot say it does.
        docker::compose_run(&["up", "-d", "--no-deps", EGRESS_SERVICE]).context("start the egress proxy")?;
        features::seen(config, say)
    }
}

#[cfg(test)]
mod tests {
    use std::fs;
    use std::os::unix::fs::symlink;
    use std::path::PathBuf;

    use super::super::plan::tests::{BYTES, plan};
    use super::*;
    use crate::testdir::{file, tmpdir};

    /// A server that has these features once addons v3 are on, or cannot switch them on.
    struct Fake {
        features: Result<Vec<&'static str>, &'static str>,
        needed: Option<bool>,
        /// The egress proxy does not start, though all else is made.
        no_proxy: bool,
        switched_off: bool,
    }

    impl Fake {
        fn of(features: Result<Vec<&'static str>, &'static str>) -> Self {
            Self { features, needed: None, no_proxy: false, switched_off: false }
        }

        fn has(features: &[&'static str]) -> Self {
            Self::of(Ok(features.to_vec()))
        }
    }

    impl Server for Fake {
        fn switch_on(&mut self, _: &mut Config, needed: bool, _: &mut dyn FnMut(&str)) -> Result<Option<String>> {
            self.needed = Some(needed);
            match self.features {
                Err(why) if needed => bail!(why),
                Err(why) => Ok(Some(why.into())),
                Ok(_) => Ok(None),
            }
        }
        fn switch_off(&mut self, _: &mut Config, _: &mut dyn FnMut(&str)) -> Result<()> {
            self.switched_off = true;
            Ok(())
        }
        fn features(&mut self, _: &Config, _: &mut dyn FnMut(&str)) -> Result<Vec<String>> {
            if self.no_proxy {
                bail!("the proxy does not start");
            }
            Ok(self.features.clone().unwrap().into_iter().map(str::to_owned).collect())
        }
    }

    fn server(name: &str, plan: &Plan) -> PathBuf {
        let root = tmpdir(name);
        fs::create_dir_all(root.join(PANEL_DIR)).unwrap();
        plan::write(&root, plan, &BYTES).unwrap();
        root
    }

    fn run(root: &Path, server: &mut Fake) -> Result<Option<String>> {
        prepare_on(root, server, &mut Config::new(root), &mut |_| {})
    }

    fn given(root: &Path) -> Option<Plan> {
        let text = fs::read(root.join(PANEL_DIR).join("v3/plan.json")).ok()?;
        Some(plan::parse(&text).unwrap())
    }

    // A panel that was broken into may have put there a plan of its own, a mark, or a link to a file of root's.
    #[test]
    fn the_panel_finds_the_plan_of_this_host_and_nothing_else() {
        let root = server("planted", &plan());
        file(&root, "outside/kept", "root's");
        for name in ["plan.json", "status.json", "want.json", "plan/x"] {
            file(&root, &format!("{PANEL_DIR}/v3/{name}"), "{}");
        }
        symlink(root.join("outside"), root.join(PANEL_DIR).join("v3/ui")).unwrap();
        let mut fake = Fake::has(&["addons-v3", "uid"]);
        assert_eq!(run(&root, &mut fake).unwrap(), None);
        assert_eq!(fake.needed, Some(true), "an official addon goes over");
        let there = Dir::open(&root, &format!("{PANEL_DIR}/v3"), false).unwrap().unwrap().names().unwrap();
        assert_eq!(there.into_iter().collect::<std::collections::BTreeSet<_>>(), ["plan", "plan.json"].map(str::to_owned).into());
        let want = Plan { phase: None, host_features: vec!["addons-v3".into(), "uid".into()], ..plan() };
        assert_eq!(given(&root), Some(want));
        assert_eq!(fs::read_to_string(root.join("outside/kept")).unwrap(), "root's");

        // The directory itself may be the link.
        fs::remove_dir_all(root.join(PANEL_DIR).join("v3")).unwrap();
        symlink(root.join("outside"), root.join(PANEL_DIR).join("v3")).unwrap();
        run(&root, &mut Fake::has(&["addons-v3"])).unwrap();
        assert!(given(&root).is_some() && fs::read_dir(root.join("outside")).unwrap().count() == 1);
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_server_without_addons_v3_moves_only_where_it_has_no_use_for_them() {
        let root = server("needed", &plan());
        let no_proxy = || Fake { no_proxy: true, ..Fake::has(&["addons-v3"]) };
        for mut fake in [Fake::of(Err("no nf_tables")), Fake::has(&["bridge-subnet", "uid"]), no_proxy()] {
            assert!(run(&root, &mut fake).is_err() && !fake.switched_off, "whoever goes back takes away what was made");
            assert_eq!(given(&root), None, "the panel would carry it out");
        }
        // Those that stop need nothing of v3.
        let none = Plan { adopt: Vec::new(), ..plan() };
        assert!(none.install.is_empty() && !none.stop.is_empty());
        plan::write(&root, &none, &BYTES).unwrap();
        for (mut fake, why, off) in [(Fake::of(Err("no nf_tables")), "no nf_tables", false), (no_proxy(), "the proxy does not start", true)]
        {
            assert_eq!(run(&root, &mut fake).unwrap().as_deref(), Some(why));
            assert_eq!((fake.needed, fake.switched_off), (Some(false), off), "{why}");
            assert_eq!(given(&root), Some(Plan { phase: None, host_features: Vec::new(), ..none.clone() }), "{why}");
        }

        fs::remove_file(root.join(plan::ROOT_DIR).join("plan.json")).unwrap();
        assert!(run(&root, &mut Fake::has(&["addons-v3"])).unwrap_err().to_string().contains("no plan"));
        fs::remove_dir_all(&root).unwrap();
    }
}
