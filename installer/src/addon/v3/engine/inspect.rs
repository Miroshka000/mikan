//! What docker inspect prints of containers and of images.

use std::collections::BTreeMap;

use anyhow::{Context, Result};
use serde::Deserialize;
use serde::de::IgnoredAny;

use super::{Container, LABEL_EPOCH, LABEL_IID, container_name};
use crate::addon::validate::valid_id;
use crate::clock;

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Inspected {
    id: String,
    name: String,
    restart_count: u32,
    state: State,
    config: Config,
}

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct State {
    running: bool,
    restarting: bool,
    #[serde(rename = "OOMKilled")]
    oom_killed: bool,
    started_at: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Config {
    labels: Option<BTreeMap<String, String>>,
}

impl Inspected {
    /// The container as one of addons v3. An image brings labels of its own to every container made
    /// of it, so a label alone proves nothing: None unless the name, which only who makes the container
    /// gives, is that of the label's installation.
    fn into_ours(self) -> Option<Container> {
        let labels = self.config.labels?;
        let iid = labels.get(LABEL_IID).filter(|iid| valid_id(iid))?;
        if self.name.strip_prefix('/')? != container_name(iid) {
            return None;
        }
        let started = clock::parse_rfc3339(&self.state.started_at).and_then(|secs| u64::try_from(secs).ok());
        Some(Container {
            iid: iid.clone(),
            epoch: labels.get(LABEL_EPOCH).and_then(|epoch| epoch.parse().ok()).unwrap_or(0),
            id: self.id,
            running: self.state.running,
            restarting: self.state.restarting,
            restarts: self.restart_count,
            oom_killed: self.state.oom_killed,
            started_at: started.unwrap_or(0).saturating_mul(1000),
        })
    }
}

/// The containers of addons v3 in what docker container inspect prints.
pub fn containers(json: &[u8]) -> Result<Vec<Container>> {
    let inspected: Vec<Inspected> = serde_json::from_slice(json).context("docker container inspect printed no list of containers")?;
    Ok(inspected.into_iter().filter_map(Inspected::into_ours).collect())
}

/// The VOLUMEs in the config of an image, as docker image inspect prints it.
pub fn config_volumes(json: &[u8]) -> Result<Vec<String>> {
    #[derive(Deserialize)]
    struct ImageConfig {
        #[serde(rename = "Volumes")]
        volumes: Option<BTreeMap<String, IgnoredAny>>,
    }
    let config: Option<ImageConfig> = serde_json::from_slice(json).context("docker image inspect printed no config of an image")?;
    Ok(config.and_then(|config| config.volumes).unwrap_or_default().into_keys().collect())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Containers of Docker 29, cut to what is read of them and what is near it.
    const INSPECTED: &str = r#"[
    {
        "Id": "9227fe2cc44b19fb5535d8cbd630f065cb9bc64b37f3295f7db7143c2d2ac599",
        "State": {"Status": "running", "Running": true, "Paused": false, "Restarting": false, "OOMKilled": false, "Dead": false,
            "Pid": 719, "ExitCode": 0, "Error": "", "StartedAt": "2026-12-22T10:52:57.543988952Z", "FinishedAt": "0001-01-01T00:00:00Z"},
        "Name": "/mikan-addon-crm",
        "RestartCount": 0,
        "Config": {"User": "60902:60902", "Labels": {"com.docker.compose.project": "mikan-addons-v3", "mikan.epoch": "7", "mikan.iid": "crm"}}
    },
    {
        "Id": "e54c50514fcf3f71c063333e6ba2a64e2840e4ce6871405fe5c39964efcf2a09",
        "State": {"Status": "restarting", "Running": true, "Paused": false, "Restarting": true, "OOMKilled": true, "Dead": false,
            "Pid": 0, "ExitCode": 137, "Error": "", "StartedAt": "2026-12-22T10:57:17Z", "FinishedAt": "2026-12-22T10:57:20.262339296Z"},
        "Name": "/mikan-addon-pay-2",
        "RestartCount": 4,
        "Config": {"Labels": {"mikan.epoch": "x", "mikan.iid": "pay-2"}}
    },
    {
        "Id": "aaaa", "State": {"Running": false, "Restarting": false, "OOMKilled": false, "StartedAt": "0001-01-01T00:00:00Z"},
        "Name": "/mikan-addon-new", "RestartCount": 0, "Config": {"Labels": {"mikan.epoch": "1", "mikan.iid": "new"}}
    },
    {
        "Id": "bbbb", "State": {"Running": true, "Restarting": true, "OOMKilled": false, "StartedAt": "2026-12-22T10:57:17Z"},
        "Name": "/somebodys", "RestartCount": 99, "Config": {"Labels": {"mikan.epoch": "7", "mikan.iid": "crm"}}
    },
    {
        "Id": "cccc", "State": {"Running": true, "Restarting": false, "OOMKilled": false, "StartedAt": "2026-12-22T10:57:17Z"},
        "Name": "/mikan-addon-../x", "RestartCount": 0, "Config": {"Labels": {"mikan.iid": "../x"}}
    },
    {
        "Id": "dddd", "State": {"Running": true, "Restarting": false, "OOMKilled": false, "StartedAt": "2026-12-22T10:57:17Z"},
        "Name": "/mikan-addon-bare", "RestartCount": 0, "Config": {"Labels": null}
    }
]"#;

    #[test]
    fn a_container_is_known_by_its_name_and_its_label() {
        let crm = Container {
            iid: "crm".into(),
            epoch: 7,
            id: "9227fe2cc44b19fb5535d8cbd630f065cb9bc64b37f3295f7db7143c2d2ac599".into(),
            running: true,
            restarting: false,
            restarts: 0,
            oom_killed: false,
            started_at: 1_797_936_777_000,
        };
        let pay = Container {
            iid: "pay-2".into(),
            epoch: 0,
            id: "e54c50514fcf3f71c063333e6ba2a64e2840e4ce6871405fe5c39964efcf2a09".into(),
            restarting: true,
            restarts: 4,
            oom_killed: true,
            started_at: 1_797_937_037_000,
            ..crm.clone()
        };
        let new = Container { iid: "new".into(), epoch: 1, id: "aaaa".into(), running: false, started_at: 0, ..crm.clone() };
        assert_eq!(containers(INSPECTED.as_bytes()).unwrap(), [crm, pay, new]);
        assert_eq!(containers(b"[]").unwrap(), []);
        assert!(containers(b"").is_err() && containers(b"{}").is_err());
    }

    #[test]
    fn the_volumes_of_a_config() {
        for (config, want) in [
            (r#"{"Env":["PATH=/bin"],"Volumes":{"/data":{},"/var/lib/x/":{}},"Labels":{"a":"b"}}"#, vec!["/data", "/var/lib/x/"]),
            (r#"{"Volumes":{}}"#, vec![]),
            (r#"{"Volumes":null}"#, vec![]),
            (r#"{"Cmd":["/bin/sh"]}"#, vec![]),
            ("null\n", vec![]),
        ] {
            assert_eq!(config_volumes(config.as_bytes()).unwrap(), want, "{config}");
        }
        for bad in ["", "[]", r#"{"Volumes":["/data"]}"#, r#"{"Volumes":"/data"}"#] {
            assert!(config_volumes(bad.as_bytes()).is_err(), "{bad:?}");
        }
    }
}
