//! mikan addon net up: what a boot leaves undone. The tables and the bridge are not there, and
//! neither are the files of the tokens, so Docker has started no container of addons v3. It may run at
//! any time: what is in place stays.

use anyhow::{Result, bail};

use super::nft::Tables;
use super::resume::raise;
use super::runner::{self, Runner};
use super::stops::Marks;
use super::{Net, enabled};
use crate::config::{ADDONS_V3, Config};
use crate::lock::{self, Wait};
use crate::nft::Nft;
use crate::{DIR, system};

/// Has the tables in place, and unless they are all that is asked for, the bridge and the
/// installations that are to run. The tables wait for no other command: nftables.service may be
/// reloaded in the middle of an update.
pub fn up(tables_only: bool, say: &mut dyn FnMut(&str)) -> Result<()> {
    if !system::is_root() {
        bail!("run as root: sudo mikan addon net up");
    }
    let config = Config::load(DIR)?;
    if !enabled(&config) {
        say(&format!("Addons v3 are off on this server ({ADDONS_V3} is not \"on\")."));
        return Ok(());
    }
    Tables::here(&Net::from_config(&config)?).ensure(&mut Marks::here(&mut Nft))?;
    if tables_only {
        return Ok(());
    }
    let _lock = lock::acquire(Wait::Block, say)?;
    runner::here(|runner| bring_up(runner, say))?;
    // What was missing when the panel was last told, such as an egress proxy that was down, may be here now.
    crate::addon::touch(say);
    Ok(())
}

/// Has the bridge in place, and up what is to run and is not. An error is one of the whole server, and
/// systemd tries it all again in a minute; an installation that does not come up is only said, or it
/// would have new tokens every minute.
fn bring_up(runner: &mut Runner, say: &mut dyn FnMut(&str)) -> Result<()> {
    // There may have been stops while this waited for the lock.
    runner.tools.marks.reassert()?;
    runner.ground()?;
    if let Err(e) = raise(runner, say) {
        runner.ground()?;
        runner.containers()?;
        runner.save()?;
        say(&format!("Not every addon is up: {e:#}"));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;
    use crate::addon::v3::nft::TABLES;
    use crate::addon::v3::runner::stand::Stand;

    /// A server right after a boot: crm and mailer ran before it, and shop was stopped.
    #[track_caller]
    fn booted(name: &str) -> Stand {
        let stand = Stand::new(name);
        let wanted = ["a", "b", "c"].map(|letter| stand.wanted(letter, 1));
        wanted.iter().for_each(|wanted| stand.answers(wanted));
        stand.want(&[("crm", &wanted[0]), ("mailer", &wanted[1]), ("shop", &wanted[2])]);
        stand.applied();
        stand.stop("shop", "r1", 5);
        fs::remove_dir_all(stand.credentials()).unwrap();
        for iid in ["crm", "mailer", "shop"] {
            stand.docker.change(iid, |container| container.running = false);
        }
        stand.kernel.flush();
        stand.docker.calls();
        stand
    }

    // The stand's Docker holds every start to the state and the files that come before it.
    #[test]
    fn a_boot_brings_up_what_is_to_run() {
        let stand = booted("boot");
        stand.run(bring_up).unwrap();
        assert_eq!(stand.docker.containers(), ["crm 2 up", "mailer 2 up", "shop 1 ended"]);
        assert_eq!((stand.is("crm"), stand.is("shop")), ("running 2 a".into(), "stopped 1 c".into()));
        assert!(!stand.credentials().join("shop").exists(), "what is stopped gets no tokens");
        assert_eq!(stand.kernel.names().len(), TABLES.len());
        stand.docker.calls();
        stand.run(bring_up).unwrap();
        assert_eq!((stand.docker.calls(), stand.is("crm")), (vec![], "running 2 a".into()), "once is enough");
    }

    // A state from an archive is behind what this server has given.
    #[test]
    fn an_epoch_is_never_given_twice() {
        let stand = booted("boot-floor");
        let archived = fs::read_to_string(stand.root.join(crate::addon::ROOT_STATE)).unwrap();
        stand.run(bring_up).unwrap();
        for path in [crate::addon::ROOT_STATE.to_owned(), format!("{}/state.json", crate::addon::PANEL_DIR)] {
            crate::testdir::file(&stand.root, &path, &archived);
        }
        fs::remove_dir_all(stand.credentials()).unwrap();
        stand.run(bring_up).unwrap();
        assert_eq!(stand.is("crm"), "running 3 a");
    }

    // One addon that does not start is no reason to try all of it again in a minute; a server without
    // a bridge, a table or a Docker is.
    #[test]
    fn only_a_fault_of_the_server_is_an_error() {
        let stand = booted("boot-fault");
        stand.docker.fail("up crm 2", 1, "no space left on device");
        stand.run(bring_up).unwrap();
        assert_eq!((stand.docker.containers()[1].as_str(), stand.is("crm")), ("mailer 2 up", "running 2 a".into()));
        assert!(stand.said().iter().any(|line| line.contains("crm did not start again")));
        let stand = booted("boot-server");
        stand.no_bridge.set(Some("no bridge"));
        assert_eq!(stand.run(bring_up).unwrap_err().to_string(), "no bridge");
        stand.no_bridge.set(None);
        stand.docker.fail("inspect", 1, "Cannot connect to the Docker daemon");
        assert!(stand.run(bring_up).unwrap_err().to_string().contains("Cannot connect"));
        stand.docker.fail("inspect", 0, "");
        stand.kernel.flush();
        stand.kernel.refuse(Some("ct count"));
        assert!(stand.run(bring_up).is_err());
        assert!(stand.docker.calls().is_empty(), "nothing starts without its isolation");
    }
}
