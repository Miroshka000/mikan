//! The addons' compose project: the file written from the state, the images it runs, the bridge
//! custom addons share, and the wait for an addon to come up.

use std::collections::BTreeMap;
use std::fs;
use std::net::Ipv4Addr;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::thread;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use super::archive::loaded;
use super::firewall::sync_firewall;
use super::validate::{bridge_api, gateway_ok, loopback, port_of, sound};
use super::{COMPOSE_DIR, CUSTOM, EXTERNAL, Installed, NETWORK, PROTOCOL, PROTOCOL_2, State, compose, docker, docker_output};
use crate::DIR;

const DEFAULT_MEM_MB: u32 = 128;

/// The compose project of the adapters, hardened like the panel and with even less: no
/// capabilities at all, loopback only (the adapter refuses anything else). Compose never
/// pulls: the images are here already (fetch), so a missing one never sends it to a registry.
/// An addon of protocol 2 also gets the panel's API for addons; with no sound address for it
/// it is left out. A custom addon runs on the bridge, listens on all of its own interfaces
/// and is published on loopback only; an external one has no container. An addon runs by
/// image@digest unless `by_id` holds the ID of its loaded image (by addon id).
pub fn compose_yaml(
    adapters: &BTreeMap<String, Installed>,
    by_id: &BTreeMap<String, String>,
    panel_api: &str,
    panel_api_bridge: &str,
) -> String {
    let mut y = String::from("# Written by `mikan addon`: changes here are lost.\nname: mikan-addons\n\nservices:\n");
    let mut bridged = false;
    for (id, a) in adapters {
        let custom = a.source == CUSTOM;
        if a.source == EXTERNAL || (a.v2() && !loopback(panel_api)) || (custom && !bridge_api(panel_api_bridge)) {
            continue;
        }
        let image = by_id.get(id).cloned().unwrap_or_else(|| format!("{}@{}", a.image, a.digest));
        let mem = if a.mem_mb == 0 { DEFAULT_MEM_MB } else { a.mem_mb };
        let (network, listen, api) = if custom {
            bridged = true;
            let port = port_of(&a.listen);
            // The panel calls it on loopback as any other; a client of the panel serves nothing.
            let ports = if a.mode == "client" { String::new() } else { format!("    ports: [\"{}:{port}\"]\n", a.listen) };
            (format!("    networks: [{NETWORK}]\n{ports}"), format!("0.0.0.0:{port}"), panel_api_bridge)
        } else {
            ("    network_mode: host\n".to_owned(), a.listen.clone(), panel_api)
        };
        y.push_str(&format!(
            r#"  {id}:
    image: "{image}"
    pull_policy: never
{network}    restart: unless-stopped
    user: "65532:65532"
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    read_only: true
    tmpfs: ["/tmp:rw,size=16m"]
    mem_limit: {mem}m
    pids_limit: 64
    logging:
      driver: json-file
      options: {{max-size: "5m", max-file: "2"}}
    environment:
      MIKAN_ADAPTER_LISTEN: "{listen}"
      MIKAN_ADAPTER_TOKEN: "{token}"
"#,
            token = a.token
        ));
        if a.v2() {
            // The same token opens the Bot API proxy; the number before it means nothing
            // (frameworks want one), the bot's id comes from getMe.
            y.push_str(&format!(
                "      MIKAN_PANEL_URL: \"http://{api}/panel/v2\"\n      MIKAN_PANEL_TOKEN: \"{t}\"\n      MIKAN_BOT_API_URL: \"http://{api}\"\n      MIKAN_BOT_TOKEN: \"0:{t}\"\n",
                t = a.panel_token
            ));
        }
    }
    if bridged {
        y.push_str(&format!("\nnetworks:\n  {NETWORK}:\n    external: true\n"));
    }
    y
}

/// Runs what the state lists, and nothing else. Every image is fetched first; an addon whose
/// image cannot be had, or a custom one without the bridge, is left out while the rest run,
/// and the call fails naming it.
pub(super) fn up(state: &mut State, say: &mut dyn FnMut(&str)) -> Result<()> {
    let dir = Path::new(COMPOSE_DIR);
    fs::create_dir_all(dir)?;
    fs::set_permissions(dir, fs::Permissions::from_mode(0o700))?;
    let mut problems = Vec::new();
    let mut running = BTreeMap::new();
    let mut by_id = BTreeMap::new();
    // An external addon has no container: nothing to fetch or run. One that has stopped stays so.
    for (id, a) in state.adapters.iter().filter(|(id, a)| a.source != EXTERNAL && sound(id, a) && !a.is_stopped()) {
        match fetch(a, say) {
            Ok(image_id) => {
                running.insert(id.clone(), a.clone());
                by_id.extend(image_id.map(|i| (id.clone(), i)));
            }
            Err(e) => problems.push(format!("{id}: {e:#}")),
        }
    }
    // The panel listens on the bridge only while a custom addon runs there.
    state.panel_api_bridge.clear();
    if running.values().any(|a| a.source == CUSTOM) {
        match bridge() {
            Ok(gateway) => state.panel_api_bridge = format!("{gateway}:{}", port_of(&state.panel_api)),
            Err(e) => {
                problems.push(format!("{e:#}"));
                running.retain(|_, a| a.source != CUSTOM);
            }
        }
    }
    // Before the addons start: they call the panel at once.
    sync_firewall(&state.panel_api_bridge, say);
    if running.is_empty() {
        if dir.join("compose.yml").exists() {
            compose(&["down", "--remove-orphans"])?;
            fs::remove_file(dir.join("compose.yml"))?;
        }
    } else {
        crate::config::write_private(
            &dir.join("compose.yml"),
            compose_yaml(&running, &by_id, &state.panel_api, &state.panel_api_bridge).as_bytes(),
        )?;
        compose(&["up", "-d", "--remove-orphans"])?;
    }
    if !problems.is_empty() {
        bail!("{}", problems.join("; "));
    }
    Ok(())
}

/// Makes sure the engine has the addon's image, since compose never pulls: there already,
/// loaded by `mikan addon load`, or pulled now. Gives the ID to run a loaded image by where
/// the engine keeps no digest for it (the classic image store); None runs image@digest.
pub(super) fn fetch(a: &Installed, say: &mut dyn FnMut(&str)) -> Result<Option<String>> {
    let reference = format!("{}@{}", a.image, a.digest);
    if a.source == EXTERNAL || docker::image_present(&reference) {
        return Ok(None);
    }
    // Only the catalog's images are ever loaded from an archive and run by their ID.
    if a.source.is_empty()
        && let Some(id) = loaded(Path::new(DIR), &a.digest)
        && docker::image_present(&id)
    {
        return Ok(Some(id));
    }
    say(&format!("Pulling {reference}"));
    docker::pull(&reference, |_| {}).map(|()| None)
}

/// The bridge of custom addons, made once: traffic between its containers is off, so one
/// addon cannot call another's port. Its gateway is where the panel serves them its API.
fn bridge() -> Result<Ipv4Addr> {
    let inspect = [
        "network",
        "inspect",
        "-f",
        r#"{{.Driver}} {{index .Options "com.docker.network.bridge.enable_icc"}} {{range .IPAM.Config}}{{.Gateway}} {{end}}"#,
        NETWORK,
    ];
    let mut out = docker_output(&inspect)?;
    if !out.status.success() {
        let name = format!("com.docker.network.bridge.name={NETWORK}");
        docker(&["network", "create", "--driver", "bridge", "-o", &name, "-o", "com.docker.network.bridge.enable_icc=false", NETWORK])
            .with_context(|| format!("create the network {NETWORK}"))?;
        out = docker(&inspect)?;
    }
    parse_network(&String::from_utf8_lossy(&out.stdout))
}

/// What `docker network inspect` says of mikan-addons: a bridge with no traffic between its
/// containers, and its IPv4 gateway. A network of that name made otherwise is not used.
fn parse_network(s: &str) -> Result<Ipv4Addr> {
    let mut words = s.split_whitespace();
    if words.next() != Some("bridge") || words.next() != Some("false") {
        bail!("the network {NETWORK} is not mikan's (a bridge without traffic between its containers): docker network rm {NETWORK}");
    }
    words
        .filter_map(|w| w.parse::<Ipv4Addr>().ok())
        .find(|ip| gateway_ok(*ip))
        .with_context(|| format!("the network {NETWORK} has no IPv4 gateway"))
}

/// Waits for the addon to come up: one serving HTTP answers its info as itself (/v1/info for
/// a payment adapter, /v2/info for the rest); a client of the panel keeps running. An
/// external addon is not waited for: its process learns its tokens from the panel only now.
pub(super) fn wait_started(id: &str, a: &Installed, limit: Duration) -> Result<()> {
    if a.source == EXTERNAL {
        return Ok(());
    }
    if a.v2() && a.mode == "client" {
        return wait_running(id, limit);
    }
    let agent: ureq::Agent = ureq::Agent::config_builder().timeout_global(Some(Duration::from_secs(3))).build().into();
    let (path, protocol) = if a.v2() { ("v2", PROTOCOL_2) } else { ("v1", PROTOCOL) };
    let url = format!("http://{}/{path}/info", a.listen);
    let start = Instant::now();
    let mut last = String::new();
    while start.elapsed() < limit {
        match agent.get(&url).header("authorization", &format!("Bearer {}", a.token)).call() {
            Ok(mut resp) => {
                let info: serde_json::Value =
                    resp.body_mut().read_json().with_context(|| format!("the addon's /{path}/info is malformed"))?;
                if info["id"] != id || info["protocol"] != protocol {
                    bail!("the addon answers as {} (protocol {})", info["id"], info["protocol"]);
                }
                return Ok(());
            }
            Err(e) => last = e.to_string(),
        }
        thread::sleep(Duration::from_millis(500));
    }
    bail!("the addon does not answer: {last}")
}

/// A client of the panel serves nothing to ask: it has to be running, and still be running a
/// few seconds later, so that one crashing at its start is caught.
fn wait_running(id: &str, limit: Duration) -> Result<()> {
    let start = Instant::now();
    let mut since: Option<Instant> = None;
    while start.elapsed() < limit {
        if running_services()?.iter().any(|s| s == id) {
            let first = *since.get_or_insert_with(Instant::now);
            if first.elapsed() >= Duration::from_secs(5) {
                return Ok(());
            }
        } else {
            since = None;
        }
        thread::sleep(Duration::from_millis(500));
    }
    bail!("the addon does not keep running")
}

fn running_services() -> Result<Vec<String>> {
    Ok(compose(&["ps", "--status", "running", "--services"])?.lines().map(str::to_owned).collect())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::load_from;
    use crate::testdir::tmpdir;

    // A state written by a compromised panel cannot smuggle YAML into the compose file
    // root runs: every field that goes there is checked.
    #[test]
    fn only_sound_entries() {
        let good = Installed {
            version: "1.0.1".into(),
            image: "ghcr.io/getmikan/adapter-yookassa".into(),
            digest: format!("sha256:{}", "c".repeat(64)),
            listen: "127.0.0.1:45615".into(),
            token: "a".repeat(48),
            protocol: PROTOCOL,
            kind: "payment".into(),
            mode: "http".into(),
            status: "running".into(),
            ..Default::default()
        };
        assert!(sound("yookassa", &good));
        let bad = |f: &dyn Fn(&mut Installed)| {
            let mut a = good.clone();
            f(&mut a);
            a
        };
        let cases = [
            (
                "image",
                bad(&|a| {
                    a.image = "ghcr.io/x\"
    privileged: true
    x: \""
                        .into()
                }),
            ),
            ("image elsewhere", bad(&|a| a.image = "docker.io/library/alpine".into())),
            ("another organization", bad(&|a| a.image = "ghcr.io/someone/adapter-yookassa".into())),
            ("a way out of the organization", bad(&|a| a.image = "ghcr.io/getmikan/../someone/x".into())),
            (
                "digest",
                bad(&|a| {
                    a.digest = "sha256:abc
    volumes: [\"/:/host\"]"
                        .into()
                }),
            ),
            ("listen", bad(&|a| a.listen = "0.0.0.0:45615".into())),
            ("low port", bad(&|a| a.listen = "127.0.0.1:22".into())),
            (
                "token",
                bad(&|a| {
                    a.token = format!(
                        "{}\"
    privileged: true",
                        "a".repeat(40)
                    )
                }),
            ),
            ("short token", bad(&|a| a.token = "abc".into())),
            (
                "version",
                bad(&|a| {
                    a.version = "1
"
                    .into()
                }),
            ),
            ("status", bad(&|a| a.status = "hacked".into())),
        ];
        for (what, a) in cases {
            assert!(!sound("yookassa", &a), "{what} passed");
        }
        assert!(
            !sound(
                "x:
  privileged",
                &good
            ),
            "a service name with YAML passed"
        );
        let mut m = BTreeMap::new();
        m.insert(
            "evil".to_owned(),
            bad(&|a| {
                a.image = "ghcr.io/x
    privileged: true"
                    .into()
            }),
        );
        m.insert("yookassa".to_owned(), good.clone());
        let mut s = State { adapters: m, ..Default::default() };
        s.adapters.retain(|id, a| sound(id, a));
        assert_eq!(s.adapters.keys().collect::<Vec<_>>(), ["yookassa"]);
        assert!(!yaml(&s.adapters, "", "").contains("privileged"));
    }

    /// compose_yaml with every image run by image@digest.
    fn yaml(adapters: &BTreeMap<String, Installed>, panel_api: &str, panel_api_bridge: &str) -> String {
        compose_yaml(adapters, &BTreeMap::new(), panel_api, panel_api_bridge)
    }

    #[test]
    fn compose_is_hardened() {
        let mut m = BTreeMap::new();
        m.insert(
            "yookassa".to_owned(),
            Installed {
                image: "ghcr.io/getmikan/adapter-yookassa".into(),
                digest: format!("sha256:{}", "c".repeat(64)),
                listen: "127.0.0.1:41873".into(),
                token: "tok".into(),
                status: "running".into(),
                ..Default::default()
            },
        );
        let y = yaml(&m, "", "");
        for want in [
            "name: mikan-addons",
            "  yookassa:\n",
            &format!("image: \"ghcr.io/getmikan/adapter-yookassa@sha256:{}\"", "c".repeat(64)),
            "user: \"65532:65532\"",
            "cap_drop: [ALL]",
            "read_only: true",
            "no-new-privileges:true",
            "MIKAN_ADAPTER_LISTEN: \"127.0.0.1:41873\"",
            "MIKAN_ADAPTER_TOKEN: \"tok\"",
            "pull_policy: never",
            "network_mode: host",
        ] {
            assert!(y.contains(want), "no {want} in\n{y}");
        }
        assert!(!y.contains("cap_add"), "an adapter needs no capability");
    }

    fn bot() -> Installed {
        Installed {
            version: "1.0.0".into(),
            image: "ghcr.io/getmikan/telegram".into(),
            digest: format!("sha256:{}", "c".repeat(64)),
            listen: "127.0.0.1:45616".into(),
            token: "a".repeat(48),
            protocol: PROTOCOL_2,
            kind: "bot".into(),
            mode: "http".into(),
            panel_token: "b".repeat(48),
            mem_mb: 192,
            status: "running".into(),
            ..Default::default()
        }
    }

    fn bot_v1() -> Installed {
        Installed { protocol: PROTOCOL, kind: "payment".into(), mode: "http".into(), panel_token: String::new(), mem_mb: 0, ..bot() }
    }

    // A state the panel could have touched cannot turn a payment adapter into something it
    // is not, nor smuggle YAML through the fields of protocol 2.
    #[test]
    fn protocol_2_soundness() {
        assert!(sound("telegram", &bot()));
        assert!(sound("telegram", &bot_v1()));
        let cases = [
            ("no panel token", Installed { panel_token: String::new(), ..bot() }),
            ("panel token with YAML", Installed { panel_token: format!("{}\"\n    privileged: true", "b".repeat(40)), ..bot() }),
            ("kind", Installed { kind: "payment".into(), ..bot() }),
            ("unknown kind", Installed { kind: "bot\n    privileged: true".into(), ..bot() }),
            ("mode", Installed { mode: "socket".into(), ..bot() }),
            ("memory", Installed { mem_mb: 100_000, ..bot() }),
            ("protocol", Installed { protocol: 3, ..bot() }),
            ("a payment adapter with a panel token", Installed { panel_token: "b".repeat(48), ..bot_v1() }),
            ("a payment adapter with memory", Installed { mem_mb: 256, ..bot_v1() }),
        ];
        for (what, a) in cases {
            assert!(!sound("telegram", &a), "{what} passed");
        }
    }

    // An addon of protocol 2 gets the panel's API and its own memory; without a sound address
    // for the API it is not started at all.
    #[test]
    fn compose_of_protocol_2() {
        let mut m = BTreeMap::new();
        m.insert("telegram".to_owned(), bot());
        let y = yaml(&m, "127.0.0.1:41990", "");
        for want in [
            "  telegram:\n",
            "mem_limit: 192m",
            "MIKAN_PANEL_URL: \"http://127.0.0.1:41990/panel/v2\"",
            &format!("MIKAN_PANEL_TOKEN: \"{}\"", "b".repeat(48)),
            "MIKAN_BOT_API_URL: \"http://127.0.0.1:41990\"",
            &format!("MIKAN_BOT_TOKEN: \"0:{}\"", "b".repeat(48)),
            "network_mode: host",
            "read_only: true",
        ] {
            assert!(y.contains(want), "no {want} in\n{y}");
        }
        for api in ["", "0.0.0.0:41990", "127.0.0.1:80", "127.0.0.1:1\"\n    privileged: true"] {
            assert!(!yaml(&m, api, "").contains("telegram"), "started with the panel's API at {api:?}");
        }
    }

    fn custom() -> Installed {
        Installed {
            image: "ghcr.io/someone/my-bot".into(),
            digest: format!("sha256:{}", "d".repeat(64)),
            listen: "127.0.0.1:45617".into(),
            source: CUSTOM.into(),
            permissions: vec!["bot".into(), "kv".into()],
            version: String::new(),
            ..bot()
        }
    }

    fn external() -> Installed {
        Installed {
            image: String::new(),
            digest: String::new(),
            listen: "127.0.0.1:45618".into(),
            source: EXTERNAL.into(),
            version: String::new(),
            ..bot()
        }
    }

    // What the admin names in the panel is checked like the catalog's, and cannot pass for a
    // payment adapter or carry YAML through the new fields.
    #[test]
    fn custom_and_external_soundness() {
        assert!(sound("my-bot", &custom()));
        assert!(sound("mine", &external()));
        let cases = [
            ("a tag", Installed { image: "someone/bot:latest".into(), ..custom() }),
            ("YAML in the image", Installed { image: "x\"\n    privileged: true\n    y: \"".into(), ..custom() }),
            ("no digest", Installed { digest: String::new(), ..custom() }),
            ("a digest with YAML", Installed { digest: "sha256:abc\n    privileged: true".into(), ..custom() }),
            (
                "a custom payment adapter",
                Installed {
                    protocol: PROTOCOL,
                    kind: "payment".into(),
                    mode: "http".into(),
                    panel_token: String::new(),
                    mem_mb: 0,
                    permissions: vec![],
                    ..custom()
                },
            ),
            ("an unknown permission", Installed { permissions: vec!["root".into()], ..custom() }),
            ("a permission twice", Installed { permissions: vec!["kv".into(), "kv".into()], ..custom() }),
            ("an unknown source", Installed { source: "elsewhere".into(), ..custom() }),
            ("an external one with an image", Installed { image: "alpine".into(), ..external() }),
            ("an external one off loopback", Installed { listen: "0.0.0.0:45618".into(), ..external() }),
            ("a payment adapter with permissions", Installed { permissions: vec!["kv".into()], ..bot_v1() }),
        ];
        for (what, a) in cases {
            assert!(!sound("my-bot", &a), "{what} passed");
        }
    }

    // The text of one service of a compose file: its line and the lines indented below it.
    fn service<'a>(y: &'a str, id: &str) -> &'a str {
        let start = y.find(&format!("\n  {id}:\n")).unwrap_or_else(|| panic!("no {id} in\n{y}")) + 1;
        let rest = &y[start..];
        let end = rest.match_indices('\n').map(|(i, _)| i).find(|&i| !rest[i + 1..].starts_with("   ")).unwrap_or(rest.len());
        &rest[..end]
    }

    // A custom addon runs on the bridge, published on loopback only, and calls the panel at
    // the gateway; an external one has no service; every service runs only what is here.
    #[test]
    fn compose_of_custom_and_external() {
        let mut m = BTreeMap::new();
        m.insert("telegram".to_owned(), bot());
        m.insert("my-bot".to_owned(), custom());
        m.insert("my-client".to_owned(), Installed { mode: "client".into(), listen: "127.0.0.1:45619".into(), ..custom() });
        m.insert("mine".to_owned(), external());
        let y = yaml(&m, "127.0.0.1:41990", "172.18.0.1:41990");
        let mine = service(&y, "my-bot");
        for want in [
            &format!("image: \"ghcr.io/someone/my-bot@sha256:{}\"", "d".repeat(64)),
            "pull_policy: never",
            "networks: [mikan-addons]",
            "ports: [\"127.0.0.1:45617:45617\"]",
            "MIKAN_ADAPTER_LISTEN: \"0.0.0.0:45617\"",
            "MIKAN_PANEL_URL: \"http://172.18.0.1:41990/panel/v2\"",
            "cap_drop: [ALL]",
            "read_only: true",
        ] {
            assert!(mine.contains(want), "no {want} in\n{mine}");
        }
        assert!(!mine.contains("network_mode"), "a custom addon is not on the host's network:\n{mine}");
        let client = service(&y, "my-client");
        assert!(client.contains("networks: [mikan-addons]") && !client.contains("ports:"), "a client serves nothing:\n{client}");
        let official = service(&y, "telegram");
        assert!(official.contains("network_mode: host") && official.contains("http://127.0.0.1:41990/panel/v2"), "{official}");
        assert!(!y.contains("  mine:"), "an external addon has no container:\n{y}");
        assert_eq!(y.matches("pull_policy: never").count(), 3, "every service:\n{y}");
        assert!(y.ends_with("\nnetworks:\n  mikan-addons:\n    external: true\n"), "{y}");
        // no sound address on the bridge: the custom ones wait, the rest runs
        for bridge in ["", "127.0.0.1:41990", "0.0.0.0:41990", "172.18.0.1:80", "172.18.0.1:41990\"\n    privileged: true"] {
            let y = yaml(&m, "127.0.0.1:41990", bridge);
            assert!(!y.contains("my-bot") && !y.contains("networks:") && y.contains("  telegram:"), "{bridge:?}:\n{y}");
        }
        // a loaded image runs by its ID
        let loaded = BTreeMap::from([("telegram".to_owned(), format!("sha256:{}", "e".repeat(64)))]);
        let y = compose_yaml(&m, &loaded, "127.0.0.1:41990", "");
        assert!(service(&y, "telegram").contains(&format!("image: \"sha256:{}\"", "e".repeat(64))), "{y}");
    }

    // A network called mikan-addons is used only when it is the bridge mikan makes.
    #[test]
    fn the_bridge_network() {
        assert_eq!(parse_network("bridge false 172.18.0.1 \n").unwrap(), Ipv4Addr::new(172, 18, 0, 1));
        assert_eq!(parse_network("bridge false fd00::1 172.19.0.1 ").unwrap(), Ipv4Addr::new(172, 19, 0, 1));
        for bad in [
            "bridge true 172.18.0.1",
            "bridge <no value> 172.18.0.1",
            "macvlan false 172.18.0.1",
            "bridge false ",
            "bridge false 0.0.0.0",
            "",
        ] {
            assert!(parse_network(bad).is_err(), "{bad:?}");
        }
        let d = tmpdir("bridge-api");
        let root_state = d.join("state.json");
        fs::write(&root_state, r#"{"adapters":{},"panel_api":"127.0.0.1:41990","panel_api_bridge":"0.0.0.0:41990"}"#).unwrap();
        assert_eq!(load_from(&root_state).unwrap().panel_api_bridge, "");
        fs::write(&root_state, r#"{"adapters":{},"panel_api":"127.0.0.1:41990","panel_api_bridge":"172.18.0.1:41990"}"#).unwrap();
        assert_eq!(load_from(&root_state).unwrap().panel_api_bridge, "172.18.0.1:41990");
        fs::remove_dir_all(&d).unwrap();
    }
}
