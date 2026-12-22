//! The compose file of the containers of addons v3 (§11.1), written by serde as JSON: no value can be
//! read as anything but a value, and none has a dollar, which compose would read as a variable. A
//! container has the bridge under an address of its own and publishes no port; it has a user of its
//! own, no capability and a read-only root; and what it does write is in memory, out of the limit the
//! admin approved. It is told where the panel and the egress proxy are, and gets its tokens in files:
//! there is none in here, nor in what docker inspect tells.
//!
//! An external process has no container, and so no service.

#![cfg_attr(not(test), expect(dead_code, reason = "installations are started by later parts of step 6 (§19)"))]

use std::collections::BTreeMap;
use std::fmt::Display;
use std::net::Ipv4Addr;
use std::path::Path;

use anyhow::{Context, Result, bail};
use serde::Serialize;

use super::Net;
use super::alloc::Place;
use super::engine::{LABEL_EPOCH, LABEL_IID, container_name};
use super::image::{RunRef, VolumePath};
use crate::addon::r#gen::{
    CONTAINER_CPUS, CONTAINER_LOG_FILES, CONTAINER_LOG_MIB, CONTAINER_MEM_MB, CONTAINER_NOFILE, CONTAINER_OOM_SCORE_ADJ, CONTAINER_PIDS,
    CONTAINER_PING_GROUP_RANGE, CONTAINER_SHM_MIB, CONTAINER_TMP_MIB, CONTAINER_VOLUME_MIB, CREDENTIALS_DIR, CREDENTIALS_HOST_DIR, Limit,
};
use crate::addon::validate::valid_id;
use crate::panelfs;

/// The compose project of addons v3. It is not that of protocols 1 and 2, whose up takes away every
/// container of the project that is not in their file.
pub const PROJECT: &str = "mikan-addons-v3";

/// The compose file below DIR, root's own.
pub const FILE: &str = "addons/v3/compose.json";

/// Where a container may write whatever it runs.
const TMP: &str = "/tmp";

/// What the docker client gives every container besides, when the admin's ~/.docker/config.json has
/// proxies: their addresses, with the password if there is one. They are nobody's business here, and
/// curl and undici would take https_proxy before the HTTPS_PROXY a container is to use. A variable
/// without a value is taken off, that of the image too, as long as compose does not have it in its
/// own environment (engine::Docker sees to that).
pub const CLIENT_PROXIES: [&str; 8] =
    ["HTTP_PROXY", "FTP_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "ftp_proxy", "all_proxy", "no_proxy"];

/// The memory and the CPU of a container: runtime of the manifest, held to the bounds of its schema
/// here as well. Docker takes 0 CPUs for all of them.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Limits {
    mem_mb: u32,
    cpus: f64,
}

impl Limits {
    /// Takes what the manifest has; what it leaves out is the schema's default.
    pub fn new(mem_mb: Option<u32>, cpus: Option<f64>) -> Result<Self> {
        Ok(Self { mem_mb: within("runtime.mem_mb", mem_mb, CONTAINER_MEM_MB)?, cpus: within("runtime.cpus", cpus, CONTAINER_CPUS)? })
    }
}

fn within<T: PartialOrd + Display + Copy>(field: &str, value: Option<T>, limit: Limit<T>) -> Result<T> {
    let value = value.or(limit.default).with_context(|| format!("{field} of the manifest is not set"))?;
    if !(limit.min..=limit.max).contains(&value) {
        bail!("{field} of the manifest is {value}, not {} to {}", limit.min, limit.max);
    }
    Ok(value)
}

/// What a container is made of.
#[derive(Debug, Clone, PartialEq)]
pub struct ContainerSpec {
    pub iid: String,
    pub epoch: u64,
    pub place: Place,
    /// The installation has bot:holder: it gets the address of the Bot API.
    pub holder: bool,
    pub image: RunRef,
    pub limits: Limits,
    /// The VOLUME paths of the image (image::volumes).
    pub volumes: Vec<VolumePath>,
}

/// Writes the file for these containers over the one before. A container whose installation is not
/// among them stays as it is: only what Engine::up names is made and started.
pub fn write(root: &Path, net: &Net, containers: &[ContainerSpec]) -> Result<()> {
    panelfs::write_root(&root.join(FILE), compose_json(net, containers)?.as_bytes())
}

/// The text of the file.
pub fn compose_json(net: &Net, containers: &[ContainerSpec]) -> Result<String> {
    let mut services = BTreeMap::new();
    for container in containers {
        let iid = container.iid.as_str();
        if !valid_id(iid) {
            bail!("{iid:?} is no addon's id");
        }
        if services.insert(iid, Service::new(net, container)).is_some() {
            bail!("two containers for the addon {iid:?}");
        }
    }
    let networks = BTreeMap::from([(net.iface, ExternalNetwork { external: true })]);
    Ok(serde_json::to_string_pretty(&Compose { name: PROJECT, services, networks })?)
}

#[derive(Serialize)]
struct Compose<'a> {
    name: &'static str,
    services: BTreeMap<&'a str, Service>,
    networks: BTreeMap<&'static str, ExternalNetwork>,
}

/// The bridge is made by the host itself, with options compose does not check.
#[derive(Serialize)]
struct ExternalNetwork {
    external: bool,
}

/// The service of a container: the keys of the contract (SERVICE_KEYS of gen.rs), each of them.
#[derive(Serialize)]
struct Service {
    container_name: String,
    image: String,
    /// The image is here (image::ready); one that is not must not send compose to a registry.
    pull_policy: &'static str,
    restart: &'static str,
    user: String,
    cap_drop: [&'static str; 1],
    security_opt: [&'static str; 1],
    read_only: bool,
    tmpfs: Vec<String>,
    mem_limit: String,
    /// With the memory: the same number is no swap.
    memswap_limit: String,
    cpus: f64,
    pids_limit: u32,
    ulimits: Ulimits,
    shm_size: String,
    oom_score_adj: u32,
    sysctls: BTreeMap<&'static str, &'static str>,
    healthcheck: Healthcheck,
    logging: Logging,
    labels: BTreeMap<&'static str, String>,
    /// None takes a variable off.
    environment: BTreeMap<&'static str, Option<String>>,
    dns: [Ipv4Addr; 1],
    networks: BTreeMap<&'static str, Endpoint>,
    volumes: [Bind; 1],
}

#[derive(Serialize)]
struct Ulimits {
    nofile: Ulimit,
    core: u32,
}

#[derive(Serialize)]
struct Ulimit {
    soft: u32,
    hard: u32,
}

/// That of the image is off: the host looks at the process, not at what it says of itself.
#[derive(Serialize)]
struct Healthcheck {
    disable: bool,
}

#[derive(Serialize)]
struct Logging {
    driver: &'static str,
    options: BTreeMap<&'static str, String>,
}

#[derive(Serialize)]
struct Endpoint {
    ipv4_address: Ipv4Addr,
}

/// The directory of the credentials. Docker does not make it when it is missing, as after a reboot:
/// the container does not start until the host has given it new ones.
#[derive(Serialize)]
struct Bind {
    r#type: &'static str,
    source: String,
    target: &'static str,
    read_only: bool,
    bind: BindOptions,
}

#[derive(Serialize)]
struct BindOptions {
    create_host_path: bool,
}

impl Service {
    fn new(net: &Net, container: &ContainerSpec) -> Self {
        let ContainerSpec { iid, epoch, place, limits, .. } = container;
        let memory = format!("{}m", limits.mem_mb);
        let log_size = format!("{CONTAINER_LOG_MIB}m");
        Self {
            container_name: container_name(iid),
            image: container.image.to_string(),
            pull_policy: "never",
            restart: "unless-stopped",
            user: format!("{0}:{0}", place.uid),
            cap_drop: ["ALL"],
            security_opt: ["no-new-privileges:true"],
            read_only: true,
            tmpfs: tmpfs(place.uid, &container.volumes),
            mem_limit: memory.clone(),
            memswap_limit: memory,
            cpus: limits.cpus,
            pids_limit: CONTAINER_PIDS,
            ulimits: Ulimits { nofile: Ulimit { soft: CONTAINER_NOFILE, hard: CONTAINER_NOFILE }, core: 0 },
            shm_size: format!("{CONTAINER_SHM_MIB}m"),
            oom_score_adj: CONTAINER_OOM_SCORE_ADJ,
            sysctls: BTreeMap::from([("net.ipv4.ping_group_range", CONTAINER_PING_GROUP_RANGE)]),
            healthcheck: Healthcheck { disable: true },
            logging: Logging {
                driver: "json-file",
                options: BTreeMap::from([("max-size", log_size), ("max-file", CONTAINER_LOG_FILES.to_string())]),
            },
            labels: BTreeMap::from([(LABEL_IID, iid.clone()), (LABEL_EPOCH, epoch.to_string())]),
            environment: environment(net, container),
            dns: [net.stub],
            networks: BTreeMap::from([(net.iface, Endpoint { ipv4_address: place.addr })]),
            volumes: [Bind {
                r#type: "bind",
                source: format!("{CREDENTIALS_HOST_DIR}/{iid}"),
                target: CREDENTIALS_DIR,
                read_only: true,
                bind: BindOptions { create_host_path: false },
            }],
        }
    }
}

/// /tmp, and a tmpfs at every VOLUME of the image that is not mounted anyway. Docker would give one
/// the mode of the directory in the image, which is often another user's: these are the container's
/// own.
fn tmpfs(uid: u32, volumes: &[VolumePath]) -> Vec<String> {
    let volumes = volumes.iter().map(VolumePath::as_str).filter(|path| ![TMP, CREDENTIALS_DIR].contains(path));
    let own = volumes.map(|path| format!("{path}:size={CONTAINER_VOLUME_MIB}m,mode=0700,uid={uid},gid={uid}"));
    std::iter::once(format!("{TMP}:size={CONTAINER_TMP_MIB}m,mode=1777")).chain(own).collect()
}

/// What a container is told, and what of the docker client's is kept from it.
fn environment(net: &Net, container: &ContainerSpec) -> BTreeMap<&'static str, Option<String>> {
    let Net { gateway, listen_port, egress_port, .. } = net;
    let mut variables: BTreeMap<_, _> = CLIENT_PROXIES.into_iter().map(|name| (name, None)).collect();
    variables.extend([
        ("MIKAN_API", Some(format!("http://{gateway}:{listen_port}"))),
        ("MIKAN_IID", Some(container.iid.clone())),
        ("HTTPS_PROXY", Some(format!("http://{gateway}:{egress_port}"))),
        ("NO_PROXY", Some(gateway.to_string())),
        ("NODE_USE_ENV_PROXY", Some("1".to_owned())),
    ]);
    if container.holder {
        variables.insert("MIKAN_BOT_API", Some(format!("http://{gateway}:{listen_port}")));
    }
    variables
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeSet;
    use std::fs;
    use std::os::unix::fs::PermissionsExt;

    use serde_json::Value;

    use super::*;
    use crate::addon::r#gen::{CONTAINER_ENV, CONTAINER_HOLDER_ENV, SERVICE_KEYS};
    use crate::addon::v3::fixture::net;
    use crate::addon::v3::image::run_ref;
    use crate::testdir::tmpdir;

    const GOLDEN: &str = include_str!("../../../testdata/compose-v3.json");

    fn place(last: u8) -> Place {
        Place { addr: Ipv4Addr::new(172, 30, 0, last), uid: 70000 + u32::from(last) }
    }

    fn volumes(paths: &[&str]) -> Vec<VolumePath> {
        paths.iter().map(|path| VolumePath::parse(path).unwrap()).collect()
    }

    /// An addon whose image has two VOLUME paths and whose manifest leaves its limits out.
    fn crm() -> ContainerSpec {
        ContainerSpec {
            iid: "crm".into(),
            epoch: 7,
            place: place(2),
            holder: false,
            image: run_ref("ghcr.io/acme/crm", &format!("sha256:{}", "a".repeat(64))).unwrap(),
            limits: Limits::new(None, None).unwrap(),
            volumes: volumes(&["/data", "/var/lib/crm"]),
        }
    }

    /// The holder of the bot, at the top of the limits.
    fn telegram() -> ContainerSpec {
        ContainerSpec {
            iid: "telegram".into(),
            epoch: 1,
            place: place(3),
            holder: true,
            image: run_ref("registry.example.com:5000/acme/bot", &format!("sha256:{}", "b".repeat(64))).unwrap(),
            limits: Limits::new(Some(512), Some(1.0)).unwrap(),
            volumes: Vec::new(),
        }
    }

    fn written(containers: &[ContainerSpec]) -> Value {
        serde_json::from_str(&compose_json(&net("172.30.0.0/24"), containers).unwrap()).unwrap()
    }

    fn keys(value: &Value) -> BTreeSet<&str> {
        value.as_object().unwrap().keys().map(String::as_str).collect()
    }

    // testdata/compose-v3.json is what docker compose config was seen to take.
    #[test]
    fn the_file_of_an_addon_and_of_the_bots_holder() {
        let want: Value = serde_json::from_str(GOLDEN).unwrap();
        let got = written(&[telegram(), crm()]);
        assert_eq!(got, want, "{got:#}");
    }

    // The list of the contract is closed: a key that is not on it, such as network_mode, ports,
    // cap_add, privileged, devices, volumes_from, pid or ipc, would open the container.
    #[test]
    fn a_service_has_the_keys_of_the_contract_and_no_other() {
        let file = written(&[telegram(), crm()]);
        for iid in ["crm", "telegram"] {
            assert_eq!(keys(&file["services"][iid]), BTreeSet::from_iter(SERVICE_KEYS.iter().copied()), "{iid}");
        }
        assert_eq!(keys(&file), BTreeSet::from(["name", "services", "networks"]), "no secrets, no volumes");
    }

    // A variable that is not of the contract is either the docker client's own, which is taken off,
    // or a mistake; and no value is a token, since docker inspect shows them all.
    #[test]
    fn the_environment_is_that_of_the_contract() {
        let file = written(&[telegram(), crm()]);
        for (iid, own) in [("crm", CONTAINER_ENV.to_vec()), ("telegram", [CONTAINER_ENV, CONTAINER_HOLDER_ENV].concat())] {
            let environment = file["services"][iid]["environment"].as_object().unwrap();
            let (off, set): (Vec<_>, Vec<_>) = environment.iter().partition(|(_, value)| value.is_null());
            let names = |list: Vec<(&String, &Value)>| BTreeSet::from_iter(list.into_iter().map(|(name, _)| name.clone()));
            assert_eq!(names(set), own.iter().map(|name| (*name).to_owned()).collect(), "{iid}");
            assert_eq!(names(off), CLIENT_PROXIES.iter().map(|name| (*name).to_owned()).collect(), "{iid}");
        }
        let text = compose_json(&net("172.30.0.0/24"), &[telegram(), crm()]).unwrap();
        for token in ["mab_", "mbt_", "mat_"] {
            assert!(!text.contains(token), "{token}");
        }
        assert!(!text.contains('$'), "compose reads a variable there");
    }

    // The bridge, its ports and the DNS server nobody answers at are this server's.
    #[test]
    fn the_addresses_are_those_of_the_bridge() {
        let net = Net { listen_port: 2000, egress_port: 2001, ..net("10.7.0.16/28") };
        let at = Place { addr: Ipv4Addr::new(10, 7, 0, 18), uid: 70002 };
        let file: Value = serde_json::from_str(&compose_json(&net, &[ContainerSpec { place: at, ..telegram() }]).unwrap()).unwrap();
        let service = &file["services"]["telegram"];
        assert_eq!(service["environment"]["MIKAN_API"], "http://10.7.0.17:2000");
        assert_eq!(service["environment"]["MIKAN_BOT_API"], "http://10.7.0.17:2000");
        assert_eq!(service["environment"]["HTTPS_PROXY"], "http://10.7.0.17:2001");
        assert_eq!(service["environment"]["NO_PROXY"], "10.7.0.17");
        assert_eq!(service["dns"], serde_json::json!(["10.7.0.30"]));
        assert_eq!(service["networks"], serde_json::json!({"mikan-addons-v3": {"ipv4_address": "10.7.0.18"}}));
    }

    #[test]
    fn limits_are_held_to_the_manifests_schema() {
        let least = Limits::new(Some(64), Some(0.1)).unwrap();
        let service = |limits| written(&[ContainerSpec { limits, ..crm() }])["services"]["crm"].clone();
        assert_eq!((&service(least)["mem_limit"], &service(least)["cpus"]), (&"64m".into(), &0.1.into()));
        for mem_mb in [0, 63, 513, u32::MAX] {
            let e = Limits::new(Some(mem_mb), None).unwrap_err().to_string();
            assert_eq!(e, format!("runtime.mem_mb of the manifest is {mem_mb}, not 64 to 512"));
        }
        for cpus in [0.0, -0.0, -1.0, 0.099, 1.001, f64::MIN_POSITIVE, f64::INFINITY, f64::NAN] {
            let e = Limits::new(None, Some(cpus)).unwrap_err().to_string();
            assert_eq!(e, format!("runtime.cpus of the manifest is {cpus}, not 0.1 to 1"));
        }
    }

    // A path the container has anyway is not mounted twice: over the credentials a tmpfs would hide
    // them, and there is one /tmp.
    #[test]
    fn a_volume_at_a_path_that_is_mounted_anyway_adds_nothing() {
        let file = written(&[ContainerSpec { volumes: volumes(&["/run/mikan", "/tmp", "/tmp/cache", "/run"]), ..crm() }]);
        assert_eq!(
            file["services"]["crm"]["tmpfs"],
            serde_json::json!([
                "/tmp:size=16m,mode=1777",
                "/tmp/cache:size=16m,mode=0700,uid=70002,gid=70002",
                "/run:size=16m,mode=0700,uid=70002,gid=70002"
            ])
        );
        assert_eq!(file["services"]["crm"]["volumes"][0]["target"], "/run/mikan");
    }

    #[test]
    fn an_installation_has_one_service_under_a_sound_id() {
        let net = net("172.30.0.0/24");
        let twice = compose_json(&net, &[crm(), ContainerSpec { place: place(4), ..crm() }]).unwrap_err().to_string();
        assert_eq!(twice, "two containers for the addon \"crm\"");
        for iid in ["", "-a", "A", "../x", "a\n", "${HOME}"] {
            let e = compose_json(&net, &[ContainerSpec { iid: iid.into(), ..crm() }]).unwrap_err().to_string();
            assert_eq!(e, format!("{iid:?} is no addon's id"));
        }
    }

    #[test]
    fn the_file_is_roots_own() {
        let root = tmpdir("write");
        write(&root, &net("172.30.0.0/24"), &[crm()]).unwrap();
        write(&root, &net("172.30.0.0/24"), &[crm(), telegram()]).unwrap();
        let path = root.join(FILE);
        assert_eq!(serde_json::from_slice::<Value>(&fs::read(&path).unwrap()).unwrap(), serde_json::from_str::<Value>(GOLDEN).unwrap());
        assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        assert_eq!(fs::metadata(path.parent().unwrap()).unwrap().permissions().mode() & 0o777, 0o700);
        fs::remove_dir_all(&root).unwrap();
    }
}
