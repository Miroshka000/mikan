//! Addons v3 on a server that is being installed: a release that has them switches them on by itself. A
//! server that cannot have them is installed all the same, without them, and the summary says why.

use anyhow::Result;

use crate::addon::r#gen::V3OffCode;
use crate::addon::v3::support::{self, Lack};
use crate::addon::v3::{enable, enabled};
use crate::config::Config;
use crate::{DIR, release};

/// What became of addons v3 in an install.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Addons {
    /// The release is from before them.
    NotYet,
    On,
    /// Why they are off.
    Off(String),
}

impl Addons {
    /// A few words for the line of the step.
    pub(super) fn note(&self) -> Option<&'static str> {
        match self {
            Self::NotYet => None,
            Self::On => Some("addons on"),
            Self::Off(_) => Some("no addons (see the end)"),
        }
    }

    /// What the summary tells of them.
    pub(super) fn text(&self) -> Option<String> {
        let Self::Off(why) = self else { return None };
        Some(format!(
            "Addons do not run on this server: {why}\nThe rest of mikan does. Once this is put right, switch them on: mikan addon v3 on"
        ))
    }
}

/// Switches addons v3 on for the panel of version, whose files are written and whose services do not
/// run yet. An install that is continued goes on with the bridge, the ports and the key it has.
pub(super) fn switch_on(version: &str, say: &mut dyn FnMut(&str)) -> Addons {
    if release::is_v3(version) { switch_on_at(&mut Here, say) } else { Addons::NotYet }
}

/// The steps on a server; a test has a server of its own.
trait Server {
    fn check(&mut self) -> Result<Option<Lack>>;
    fn install_nft(&mut self, say: &mut dyn FnMut(&str)) -> Result<()>;
    fn settings(&mut self) -> Result<Config>;
    fn enable(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()>;
    fn disable(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()>;
}

fn switch_on_at(server: &mut dyn Server, say: &mut dyn FnMut(&str)) -> Addons {
    let mut config = match server.settings() {
        Ok(config) => config,
        Err(e) => return Addons::Off(format!("{e:#}")),
    };
    let Err(e) = try_on(server, &mut config, say) else { return Addons::On };
    let mut why = format!("{e:#}");
    // Half of them is nothing to start a panel with: it would wait for a bridge that is not there.
    if enabled(&config)
        && let Err(e) = server.disable(&mut config, say)
    {
        why = format!("{why}; what was made for them is not all taken away: {e:#}");
    }
    Addons::Off(why)
}

fn try_on(server: &mut dyn Server, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
    if server.check()?.is_some_and(|lack| lack.code == V3OffCode::NoNft) {
        server.install_nft(say)?;
    }
    server.enable(config, say)
}

/// This server.
struct Here;

impl Server for Here {
    fn check(&mut self) -> Result<Option<Lack>> {
        support::check()
    }

    fn install_nft(&mut self, say: &mut dyn FnMut(&str)) -> Result<()> {
        support::install_nft(say)
    }

    fn settings(&mut self) -> Result<Config> {
        Config::load(DIR)
    }

    fn enable(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
        enable::enable(config, None, say)
    }

    fn disable(&mut self, config: &mut Config, say: &mut dyn FnMut(&str)) -> Result<()> {
        enable::disable(config, say)
    }
}

#[cfg(test)]
mod tests {
    use anyhow::bail;

    use super::*;
    use crate::config::ADDONS_V3;

    /// A server that lacks something, and whose steps fail that are named.
    #[derive(Default)]
    struct Noting {
        lacks: Option<V3OffCode>,
        fails: Vec<&'static str>,
        steps: Vec<&'static str>,
    }

    impl Noting {
        fn step(&mut self, step: &'static str) -> Result<()> {
            self.steps.push(step);
            if self.fails.contains(&step) { bail!("{step} failed") } else { Ok(()) }
        }
    }

    impl Server for Noting {
        fn check(&mut self) -> Result<Option<Lack>> {
            self.step("check")?;
            Ok(self.lacks.map(|code| Lack { code, why: "it lacks something".into() }))
        }
        fn install_nft(&mut self, _: &mut dyn FnMut(&str)) -> Result<()> {
            self.step("nft")?;
            self.lacks = None;
            Ok(())
        }
        fn settings(&mut self) -> Result<Config> {
            Config::from_env_text("unused", "PANEL_PORT=2053\n")
        }
        fn enable(&mut self, config: &mut Config, _: &mut dyn FnMut(&str)) -> Result<()> {
            if self.lacks.is_some() {
                bail!("it lacks something");
            }
            config.set(ADDONS_V3, "on")?;
            self.step("enable")
        }
        fn disable(&mut self, config: &mut Config, _: &mut dyn FnMut(&str)) -> Result<()> {
            config.remove(ADDONS_V3);
            self.step("disable")
        }
    }

    // nft alone is installed; what the kernel, Docker or the system lacks ends in the reason, and what
    // was half made goes again. None of it ends the install.
    #[test]
    fn a_server_gets_addons_or_the_reason_it_has_none() {
        use V3OffCode::{NoNfTables, NoNft};
        let off = |why: &str| Addons::Off(why.into());
        for (lacks, fails, steps, became) in [
            (None, &[][..], &["check", "enable"][..], Addons::On),
            (Some(NoNft), &[], &["check", "nft", "enable"], Addons::On),
            (Some(NoNft), &["nft"], &["check", "nft"], off("nft failed")),
            (Some(NoNfTables), &[], &["check"], off("it lacks something")),
            (None, &["check"], &["check"], off("check failed")),
            (None, &["enable"], &["check", "enable", "disable"], off("enable failed")),
            (
                None,
                &["enable", "disable"],
                &["check", "enable", "disable"],
                off("enable failed; what was made for them is not all taken away: disable failed"),
            ),
        ] {
            let mut server = Noting { lacks, fails: fails.to_vec(), steps: Vec::new() };
            assert_eq!(switch_on_at(&mut server, &mut |_| {}), became, "{lacks:?} {fails:?}");
            assert_eq!(server.steps, steps, "{lacks:?} {fails:?}");
        }
    }

    #[test]
    fn a_release_before_addons_v3_asks_nothing_and_says_nothing() {
        for version in ["0.5.4.0", "dev"] {
            let addons = switch_on(version, &mut |_| {});
            assert_eq!((&addons, addons.note(), addons.text()), (&Addons::NotYet, None, None), "{version}");
        }
    }
}
