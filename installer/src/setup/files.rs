//! The files of a new install: the settings (config.json and secrets/), the compose file
//! of its image, and the secrets made once, which survive a resumed install and updates: the
//! database's credentials and the key of the addons' secrets.

use std::fs;
use std::path::Path;

use anyhow::{Context, Result, bail};

use super::random::{ALNUM, HEX, token};
use super::{Plan, UNFINISHED, unfinished};
use crate::addon::v3;
use crate::config::{ADDON_MASTER_KEY, Config, LOCAL_NODE, write_private};
use crate::{DIR, acme, docker, panelfs};

pub(super) fn write_files(plan: &Plan, image: &str, version: &str, api_port: Option<u16>, acme_port: Option<u16>) -> Result<()> {
    let root = Path::new(DIR);
    write_files_in(root, plan, image, version, api_port, acme_port)?;
    // The containers run as 65532 and each mounts its own directory of data/, which a bind
    // mount does not give that owner; data/ itself stays root's (the compose file written
    // above mounts nothing else).
    panelfs::layout(root, plan.kind())
}

/// The files of an install. A first install makes them; a continued one finds the settings
/// there and keeps what it chose, writing only what is missing or has changed. acme_port is
/// where the panel answers Let's Encrypt when a web server holds port 80.
fn write_files_in(root: &Path, plan: &Plan, image: &str, version: &str, api_port: Option<u16>, acme_port: Option<u16>) -> Result<()> {
    use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
    if crate::config::installed(root) && !(plan.resume && unfinished(root)) {
        bail!("mikan is already installed in {}", root.display());
    }
    fs::create_dir_all(root)?;
    // Before the first file, so that an install that stops from here on is known as such.
    write_private(&root.join(UNFINISHED), b"an install of mikan did not finish: run `mikan install` to continue\n")?;
    match fs::DirBuilder::new().mode(0o700).create(root.join("backups")) {
        Ok(()) => {}
        Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => {
            fs::set_permissions(root.join("backups"), fs::Permissions::from_mode(0o700))?
        }
        Err(e) => return Err(e.into()),
    }
    let mut env = if plan.resume { Config::load(root)? } else { Config::new(root) };
    env.set("MIKAN_IMAGE", image)?;
    env.set("MIKAN_VERSION", version)?;
    env.set("MIKAN_UFW", if plan.firewall { "1" } else { "0" })?;
    let node = match (&plan.join, api_port) {
        (Some(key), Some(port)) => {
            env.set("MIKAN_MODE", "node")?;
            env.set("NODE_API_PORT", &port.to_string())?;
            env.set("MIKAN_NODE_JOIN", key)?;
            true
        }
        _ => {
            env.set("PANEL_PORT", &plan.port.to_string())?;
            match acme_port {
                Some(p) => env.set("MIKAN_ACME_LISTEN", &acme::listen(p))?,
                None => env.remove("MIKAN_ACME_LISTEN"),
            }
            if plan.alone {
                env.set(LOCAL_NODE, "off")?;
            }
            false
        }
    };
    if !node {
        postgres_env(&mut env)?;
    }
    // The settings, then the compose.yaml made of them, which mounts the secrets they wrote.
    docker::ensure_compose(root, &env)?;
    env.retire_legacy()
}

/// Credentials persist across updates and resumed installs; never rotate a live database.
pub fn postgres_env(env: &mut Config) -> Result<()> {
    if env.get("MIKAN_POSTGRES_PASSWORD").is_none() {
        env.set("MIKAN_POSTGRES_PASSWORD", &token(48, ALNUM)?)?;
    }
    if env.get("MIKAN_DATABASE_URL").is_none() {
        let password = env.get("MIKAN_POSTGRES_PASSWORD").context("postgres password missing")?;
        let url = format!("postgresql://mikan:{password}@localhost/mikan?host=/run/postgresql");
        env.set("MIKAN_DATABASE_URL", &url)?;
    }
    Ok(())
}

/// The hex digits of the master key, 256 bits: the panel's cipher is AES-256.
const MASTER_KEY_DIGITS: usize = 64;

/// The key the panel encrypts the addons' secrets with, on a server that runs addons v3 and has
/// none. It never rotates: another key reads none of the secrets kept. env is the settings loaded
/// under the lock, or a key made meanwhile would be replaced.
pub fn addon_master_key_env(env: &mut Config) -> Result<()> {
    if v3::enabled(env) && env.get(ADDON_MASTER_KEY).is_none() {
        env.set(ADDON_MASTER_KEY, &token(MASTER_KEY_DIGITS, HEX)?)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::setup::Options;
    use crate::testdir::tmpdir;

    #[test]
    fn postgres_credentials_survive_resumes_and_updates() {
        let mut env = Config::new("unused");
        postgres_env(&mut env).unwrap();
        let before = env.to_env_text().unwrap();
        let password = env.get("MIKAN_POSTGRES_PASSWORD").unwrap();
        assert_eq!(password.len(), 48);
        assert!(password.bytes().all(|b| b.is_ascii_alphanumeric()));
        assert_eq!(
            env.get("MIKAN_DATABASE_URL"),
            Some(format!("postgresql://mikan:{password}@localhost/mikan?host=/run/postgresql").as_str())
        );
        postgres_env(&mut env).unwrap();
        assert_eq!(env.to_env_text().unwrap(), before, "live credentials must never rotate");
    }

    // The key of the addons' secrets is made by the first run that finds none, for this server
    // alone; every later run keeps it, as no other key reads what the panel wrote with it.
    #[test]
    fn the_master_key_is_made_once() {
        let made = |env: &mut Config| {
            addon_master_key_env(env).unwrap();
            env.get(ADDON_MASTER_KEY).unwrap().to_owned()
        };
        let mut env = Config::from_env_text("unused", "MIKAN_ADDONS_V3=on\n").unwrap();
        let key = made(&mut env);
        assert!(key.len() == 64 && key.bytes().all(|b| HEX.contains(&b)), "64 lower-case hex digits");
        assert_eq!(made(&mut env), key, "a second key would lose every secret of the first");
        let mut other = Config::from_env_text("unused", "MIKAN_ADDONS_V3=on\n").unwrap();
        assert_ne!(made(&mut other), key, "a server's key is its own");
    }

    // Addons v3 run on a panel whose settings say so: no other server gets a key, and its settings
    // stay as they were.
    #[test]
    fn only_a_panel_with_addons_v3_gets_a_master_key() {
        for (settings, gets) in [
            ("MIKAN_ADDONS_V3=on\n", true),
            ("MIKAN_ADDONS_V3=on\nMIKAN_LOCAL_NODE=off\n", true),
            ("", false),
            ("MIKAN_ADDONS_V3=off\n", false),
            ("MIKAN_ADDONS_V3=on\nMIKAN_MODE=node\n", false),
        ] {
            let mut env = Config::from_env_text("unused", settings).unwrap();
            addon_master_key_env(&mut env).unwrap();
            assert_eq!(env.get(ADDON_MASTER_KEY).is_some(), gets, "{settings:?}");
            env.remove(ADDON_MASTER_KEY);
            assert_eq!(env.to_env_text().unwrap(), settings);
        }
    }

    // A first install leaves the marker of an unfinished one until the last step removes
    // it; a second `mikan install` on such a server continues with what .env chose.
    #[test]
    fn an_install_that_stopped_is_continued_not_refused_and_not_redone() {
        let root = tmpdir("resume");
        let mut p = plan();
        // nginx holds port 80: the panel answers Let's Encrypt on a local port behind it
        write_files_in(&root, &p, "ghcr.io/miroshka000/mikan@sha256:aa", "0.4.4", None, Some(18080)).unwrap();
        assert!(unfinished(&root), "the marker is there from the first file");
        let env = Config::load(&root).unwrap();
        assert_eq!(env.get("PANEL_PORT"), Some("21355"));
        assert_eq!(env.get("MIKAN_ACME_LISTEN"), Some("127.0.0.1:18080"));
        assert!(docker::PANEL_COMPOSE.contains("MIKAN_ACME_LISTEN: \"${MIKAN_ACME_LISTEN:-:80}\""), "compose passes it on");
        assert_eq!(fs::read_to_string(root.join("compose.yaml")).unwrap(), docker::compose_text(&env).unwrap());
        assert!(
            root.join(crate::config::SECRETS).join("database_url").exists() && !root.join(".env").exists(),
            "secrets in files, no .env"
        );
        // a fresh install over it is refused
        assert!(write_files_in(&root, &p, "x", "0.4.4", None, None).is_err(), "an install does not overwrite another");
        // the continued one takes the port from the settings, whatever it would have drawn
        p = Plan::from(&Options { port: Some(30000), ..Default::default() }).resumed(&env);
        assert!(p.resume);
        assert_eq!(p.port, 21355);
        write_files_in(&root, &p, "ghcr.io/miroshka000/mikan@sha256:bb", "0.4.5", None, None).unwrap();
        let again = Config::load(&root).unwrap();
        assert_eq!((again.get("PANEL_PORT"), again.get("MIKAN_VERSION")), (Some("21355"), Some("0.4.5")));
        assert_eq!(again.get("MIKAN_ACME_LISTEN"), None, "port 80 is free now: the panel takes it");
        // done: the last step removes the marker, and the server is an installed one
        fs::remove_file(root.join(UNFINISHED)).unwrap();
        assert!(!unfinished(&root));
        assert!(write_files_in(&root, &p, "x", "0.4.4", None, None).is_err(), "an installed server is not continued");
        fs::remove_dir_all(&root).unwrap();
    }

    // An install that stopped after addons v3 were switched on goes on with the same bridge, ports and
    // key: a second key would read none of the secrets of the first.
    #[test]
    fn a_continued_install_keeps_what_addons_v3_were_given() {
        let root = tmpdir("resume-addons");
        write_files_in(&root, &plan(), "ghcr.io/miroshka000/mikan@sha256:aa", "3.0.0", None, None).unwrap();
        let mut env = Config::load(&root).unwrap();
        let chosen = [
            ("MIKAN_ADDONS_V3", "on"),
            ("MIKAN_ADDONS_SUBNET", "10.9.0.0/24"),
            ("MIKAN_ADDONS_PORT", "41990"),
            ("MIKAN_EGRESS_PORT", "41991"),
        ];
        for (key, value) in chosen {
            env.set(key, value).unwrap();
        }
        addon_master_key_env(&mut env).unwrap();
        docker::ensure_compose(&root, &env).unwrap();
        let resumed = Plan::from(&Options::default()).resumed(&env);
        write_files_in(&root, &resumed, "ghcr.io/miroshka000/mikan@sha256:aa", "3.0.0", None, None).unwrap();
        let again = Config::load(&root).unwrap();
        for key in chosen.map(|(key, _)| key).into_iter().chain([ADDON_MASTER_KEY]) {
            assert!(again.get(key).is_some() && again.get(key) == env.get(key), "{key}");
        }
        assert_eq!(fs::read_to_string(root.join("compose.yaml")).unwrap(), docker::compose_text(&env).unwrap());
        fs::remove_dir_all(&root).unwrap();
    }

    #[test]
    fn a_node_install_continues_in_node_mode() {
        let root = tmpdir("resume-node");
        let key = "mikan1.AbC_-9";
        let p = Plan::from(&Options { join: Some(key.into()), ..Default::default() });
        write_files_in(&root, &p, "ghcr.io/miroshka000/mikan", "0.4.4", Some(25305), None).unwrap();
        let env = Config::load(&root).unwrap();
        assert_eq!((env.get("MIKAN_MODE"), env.get("NODE_API_PORT"), env.get("MIKAN_NODE_JOIN")), (Some("node"), Some("25305"), Some(key)));
        assert_eq!(fs::read_to_string(root.join("compose.yaml")).unwrap(), docker::compose_text(&env).unwrap());
        assert_eq!(fs::read_to_string(root.join(crate::config::SECRETS).join("node_join")).unwrap(), key);
        let resumed = Plan::from(&Options::default()).resumed(&env);
        assert!(resumed.node() && resumed.join.as_deref() == Some(key));
        fs::remove_dir_all(&root).unwrap();
    }

    // --panel-only: the settings say so, compose.yaml runs the panel and its database and no
    // node, and an install that stopped goes on as one.
    #[test]
    fn a_panel_alone_is_written_as_one() {
        let root = tmpdir("alone");
        let p = Plan::from(&Options { panel_only: true, port: Some(443), ..Default::default() });
        write_files_in(&root, &p, "ghcr.io/miroshka000/mikan@sha256:aa", "0.5.3.0", None, None).unwrap();
        let env = Config::load(&root).unwrap();
        assert_eq!((env.get(LOCAL_NODE), env.get("PANEL_PORT"), env.get("MIKAN_MODE")), (Some("off"), Some("443"), None));
        let compose = fs::read_to_string(root.join("compose.yaml")).unwrap();
        assert_eq!(compose, docker::compose_text(&env).unwrap());
        assert!(compose.contains("MIKAN_LOCAL_NODE: \"off\"") && !compose.contains("\n  node:\n") && compose.contains("\n  postgres:\n"));
        assert!(root.join(crate::config::SECRETS).join("database_url").exists());
        let resumed = Plan::from(&Options::default()).resumed(&env);
        assert!(resumed.alone && resumed.port == 443);
        // A panel with its node has no such setting.
        let with_node = tmpdir("with-node");
        write_files_in(&with_node, &plan(), "ghcr.io/miroshka000/mikan@sha256:aa", "0.5.3.0", None, None).unwrap();
        assert_eq!(Config::load(&with_node).unwrap().get(LOCAL_NODE), None);
        fs::remove_dir_all(&root).unwrap();
        fs::remove_dir_all(&with_node).unwrap();
    }

    fn plan() -> Plan {
        Plan::from(&Options { port: Some(21355), host: Some("203.0.113.7".into()), ..Default::default() })
    }
}
