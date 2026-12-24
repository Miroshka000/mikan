//! The install: what the admin chose (Plan) and the steps that carry it out. The TUI and
//! the plain mode drive the same steps; progress goes out as events.

use std::fs;
use std::path::Path;
use std::sync::mpsc::Sender;
use std::thread;
use std::time::{Duration, Instant, SystemTime};

use anyhow::{Context, Result, anyhow, bail};

use crate::config::{Config, Kind};
use crate::lock::{self, Wait};
use crate::system::{self, Proto};
use crate::{DIR, acme, apt, docker, hello, host, release};

mod addons;
mod files;
mod plan;
mod random;
mod sandbox;

pub use addons::Addons;
pub use files::{addon_master_key_env, postgres_env};
pub use plan::{Event, Options, Outcome, Plan, Step, check_host, check_port, ports_allowed};
pub use random::{free_port, token, urandom};
pub use sandbox::{SelfCheck, image_version, node_port, self_check};

use files::write_files;
use random::{ALNUM, LOWER, LOWER_DIGITS};
use sandbox::node_host;

/// Present from the first file written until the last step is done: a server with it and
/// a .env is an install that stopped half way, and `mikan install` continues it.
const UNFINISHED: &str = ".installing";

fn unfinished(root: &Path) -> bool {
    crate::config::installed(root) && root.join(UNFINISHED).exists()
}

/// Port 80 of a panel with a domain, when something else holds it.
enum Port80 {
    /// nginx or Caddy, and the local port the panel answers Let's Encrypt on behind it.
    Front(acme::Front, u16),
    Other(String),
}

fn port80(plan: &Plan) -> Option<Port80> {
    if plan.node() || plan.domain.is_empty() {
        return None;
    }
    let who = system::port_owner(80, Proto::Tcp)?;
    // The panel of the attempt before this one.
    if who == "mikan" {
        return None;
    }
    let Some(front) = acme::Front::from_process(&who) else { return Some(Port80::Other(who)) };
    // A continued install keeps the port the attempt before it chose.
    let earlier =
        plan.resume.then(|| Config::load(DIR).ok()).flatten().and_then(|e| e.get("MIKAN_ACME_LISTEN").and_then(acme::listen_port));
    Some(Port80::Front(front, earlier.unwrap_or_else(acme::free_port)))
}

/// Runs the install and reports through tx; the last event is Finished or Failed.
pub fn execute(plan: Plan, tx: Sender<Event>) {
    // Only one change to the server at a time. The install does not wait: whoever holds the
    // lock is an update or a restore of the server this one is about to be made on.
    let held = lock::acquire(Wait::Skip, &mut |_| {});
    let result = match held {
        Ok(Some(_guard)) => {
            // A panic in a step must end the install with a reason, not leave the screen
            // waiting for events that never come.
            std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| run(&plan, &tx))).unwrap_or_else(|panic| {
                let why = panic.downcast_ref::<&str>().map(|s| (*s).to_owned()).or_else(|| panic.downcast_ref::<String>().cloned());
                Err((CURRENT.with(std::cell::Cell::get), anyhow!("the installer stopped unexpectedly: {}", why.unwrap_or_default())))
            })
        }
        Ok(None) => Err((Step::Packages, anyhow!("another mikan operation is running: wait for it to finish and run the installer again"))),
        Err(e) => Err((Step::Packages, e)),
    };
    if let Err((step, e)) = result {
        let _ = tx.send(Event::Failed(step, format!("{e:#}")));
    }
}

type StepResult<T> = std::result::Result<T, (Step, anyhow::Error)>;

thread_local! {
    /// The step that runs, for a panic to be reported at.
    static CURRENT: std::cell::Cell<Step> = const { std::cell::Cell::new(Step::Packages) };
}

fn step<T>(tx: &Sender<Event>, s: Step, f: impl FnOnce() -> Result<T>) -> StepResult<T> {
    CURRENT.with(|c| c.set(s));
    let _ = tx.send(Event::Start(s));
    let v = f().map_err(|e| (s, e))?;
    let _ = tx.send(Event::Done(s));
    Ok(v)
}

fn note(tx: &Sender<Event>, s: Step, text: impl Into<String>) {
    let _ = tx.send(Event::Note(s, text.into()));
}

fn run(plan: &Plan, tx: &Sender<Event>) -> StepResult<()> {
    let node = plan.node();
    step(tx, Step::Packages, || wait_packages(tx))?;
    step(tx, Step::Clock, || {
        let mut log = |l: &str| {
            let _ = tx.send(Event::Log(l.to_owned()));
        };
        note(tx, Step::Clock, crate::timesync::ensure(&mut log));
        Ok(())
    })?;
    step(tx, Step::Docker, || ensure_docker(plan, tx))?;
    let (image, version) = step(tx, Step::Image, || prepare_images(plan, tx))?;

    let port80 = port80(plan);
    let acme_port = match &port80 {
        Some(Port80::Front(_, p)) => Some(*p),
        _ => None,
    };
    let api_port = step(tx, Step::Files, || prepare_files(plan, tx, &image, &version, acme_port))?;

    let creds = if node {
        None
    } else {
        Some(step(tx, Step::Bootstrap, || {
            docker::postgres_ready()?;
            docker::database(&["migrate"])?;
            bootstrap(plan, tx)
        })?)
    };
    // What the admin must not lose: the password is shown once, and it exists from here on.
    let kept = |(s, e): (Step, anyhow::Error)| match creds.as_ref().and_then(|c| c.password.as_ref().map(|p| (c, p))) {
        Some((c, p)) => (
            s,
            anyhow!(
                "{e:#}\n\nThe admin was created before this: login {}, password {p} (shown once, keep it). The install continues where it stopped: mikan install",
                c.login
            ),
        ),
        None => (s, e),
    };

    let (acme, addons) = step(tx, Step::System, || configure_system(plan, tx, &version, api_port, port80.as_ref())).map_err(kept)?;
    let hello = step(tx, Step::Start, || start_services(tx, plan.kind(), api_port)).map_err(kept)?;
    // Everything is done: the install is not unfinished any more.
    let _ = fs::remove_file(Path::new(DIR).join(UNFINISHED));
    if plan.join.is_none() {
        // The panel tells by it which addons this host can run.
        crate::addon::touch(&mut |_| {});
    }

    let port80 = match &plan.join {
        Some(key) => node_port80(system::port_owner(80, Proto::Tcp).as_deref(), node_host(&image, key).as_deref()),
        None => None,
    };
    let (node_port, url, login, password) = match creds {
        Some(c) => (None, c.url, c.login, c.password.unwrap_or_default()),
        None => (api_port, String::new(), String::new(), String::new()),
    };
    let alone = plan.kind() == Kind::PanelAlone;
    let outcome = Outcome { version, node_port, alone, url, login, password, acme, hello, port80, addons };
    let _ = tx.send(Event::Finished(Box::new(outcome)));
    Ok(())
}

fn wait_packages(tx: &Sender<Event>) -> Result<()> {
    apt::wait(&mut |said| note(tx, Step::Packages, said))?;
    note(tx, Step::Packages, "free");
    Ok(())
}

fn ensure_docker(plan: &Plan, tx: &Sender<Event>) -> Result<()> {
    let log = |l: &str| {
        let _ = tx.send(Event::Log(l.to_owned()));
    };
    match docker::version() {
        Some(v) if docker::compose_ok() => {
            note(tx, Step::Docker, format!("Docker {v}"));
            return Ok(());
        }
        Some(v) => {
            // The distribution's Docker (Ubuntu 22.04's docker.io 24.0.7) has no compose v2.
            if !plan.replace_docker {
                bail!("Docker {v} has no compose v2: agree to replace it in the installer, or add --replace-docker");
            }
            note(tx, Step::Docker, format!("Docker {v} has no compose v2: replacing it with Docker CE from Docker's apt repository"));
            docker::replace(log)?;
        }
        None => {
            note(tx, Step::Docker, "installing Docker CE from Docker's apt repository");
            docker::install(log)?;
        }
    }
    note(tx, Step::Docker, format!("Docker {} installed", docker::version().unwrap_or_default()));
    Ok(())
}

fn prepare_images(plan: &Plan, tx: &Sender<Event>) -> Result<(String, String)> {
    let progress = |p| {
        let _ = tx.send(Event::Progress(Step::Image, p));
    };
    let earlier = plan.resume.then(|| Config::load(DIR).ok()).flatten().and_then(|e| e.get("MIKAN_IMAGE").map(str::to_owned));
    let image = if let Some(tar) = &plan.image_tar {
        note(tx, Step::Image, format!("loading {tar}"));
        docker::load(tar)?
    } else if let Some(image) = earlier.filter(|i| plan.image.is_none() && docker::image_present(i)) {
        note(tx, Step::Image, format!("{image}, from the earlier attempt"));
        image
    } else if let Some(image) = &plan.image {
        note(tx, Step::Image, format!("pulling {image}"));
        docker::pull(image, progress)?;
        image.clone()
    } else {
        let m = release::latest()?;
        note(tx, Step::Image, format!("mikan {}, signed release", m.version));
        docker::pull(&m.reference(), progress)?;
        m.reference()
    };
    let version = image_version(&image)?;
    note(tx, Step::Image, format!("mikan {version}"));
    if !plan.node() {
        note(tx, Step::Image, "PostgreSQL 18");
        docker::pull_postgres(progress)?;
    }
    Ok((image, version))
}

fn prepare_files(plan: &Plan, tx: &Sender<Event>, image: &str, version: &str, acme_port: Option<u16>) -> Result<Option<u16>> {
    let api_port = match &plan.join {
        Some(key) => {
            let p = node_port(image, key)?;
            // On a continued install the node's own containers may hold the port.
            if !plan.resume
                && let Some(who) = system::port_owner(p, Proto::Tcp)
            {
                bail!("port {p}, where the panel will reach the node, is taken ({who})");
            }
            Some(p)
        }
        None => None,
    };
    // An uninstall keeps the database's volume; its password went with the .env, and a
    // new one does not open it. The data are never removed for the admin.
    if !plan.node() && !plan.resume && docker::volume_mountpoint(docker::PG_VOLUME)?.is_some() {
        bail!(
            "the Docker volume {v} holds the database of an earlier mikan, whose password was in the .env that is gone, so this install cannot open it. To keep those data, put the old .env and compose.yaml back in {DIR} (every mikan backup archive has them) and run the installer again; if they are not needed: docker volume rm {v}, then run the installer again",
            v = docker::PG_VOLUME
        );
    }
    write_files(plan, image, version, api_port, acme_port)?;
    note(tx, Step::Files, DIR);
    Ok(api_port)
}

fn configure_system(
    plan: &Plan,
    tx: &Sender<Event>,
    version: &str,
    api_port: Option<u16>,
    port80: Option<&Port80>,
) -> Result<(Option<acme::Report>, Addons)> {
    let node = plan.node();
    let mut done = Vec::new();
    if plan.tune {
        done.push(match host::tune() {
            Ok(()) => "BBR on".to_string(),
            Err(e) => format!("no BBR ({e})"),
        });
    }
    if plan.firewall {
        // A node's API port may be opened for its panel's address alone.
        let port = if node { api_port.filter(|_| plan.panel_ip.is_none()) } else { Some(plan.port) };
        let opened = host::open(&host::rules(plan.kind(), port)).and_then(|on| match (on, api_port, plan.panel_ip) {
            (true, Some(p), Some(ip)) => host::allow_from(ip, p).map(|()| true),
            _ => Ok(on),
        });
        // A firewall that does not take a rule is a warning, not the end of the install.
        done.push(match opened {
            Ok(true) => "ports open in ufw".to_string(),
            Ok(false) => "ufw is off".to_string(),
            Err(e) => format!("ufw did not take the rules ({e}): open the ports yourself"),
        });
    }
    host::install_self()?;
    done.push(match host::install_units(!node) {
        Ok(()) => "daily update check".into(),
        Err(e) => format!("no update timer ({e})"),
    });
    // Their units run the command installed above, and the panel starts with their bridge.
    let addons = if node { Addons::NotYet } else { addons::switch_on(version, &mut |said| note(tx, Step::System, said)) };
    done.extend(addons.note().map(str::to_owned));
    // Before the panel starts, so that its first try at the certificate gets through.
    let acme = match port80 {
        Some(Port80::Front(front, port)) => Some(acme::setup(*front, &plan.domain, *port, plan.proxy_rule)),
        Some(Port80::Other(who)) => Some(acme::Report::other(who)),
        None => None,
    };
    done.extend(acme.as_ref().map(acme::Report::note));
    note(tx, Step::System, done.join(" · "));
    Ok((acme, addons))
}

fn start_services(tx: &Sender<Event>, kind: Kind, api_port: Option<u16>) -> Result<Option<Vec<(system::Level, String)>>> {
    let since = SystemTime::now();
    docker::up(kind)?;
    wait_ready(api_port, Duration::from_secs(90))?;
    note(tx, Step::Start, "running");
    // A node tells how its first contact with the panel went; a panel has no one to
    // wait for. What it says never fails the install.
    let Some(port) = api_port else { return Ok(None) };
    note(tx, Step::Start, "waiting for the panel to connect");
    Ok(hello::wait(since, hello::LIMIT).map(|h| hello::lines(&h, Some(port))))
}

/// The panel's first admin. The password goes in on stdin and nothing secret on the command
/// line; the secret paths are the panel's own to choose and are read back from `admin url`.
/// An install that is continued finds the admin made already and does not make another.
fn bootstrap(plan: &Plan, tx: &Sender<Event>) -> Result<Credentials> {
    let known = docker::admin_once(&["url"], None)?;
    if known.status.success() {
        let c = credentials_from_url(&known, None);
        note(tx, Step::Bootstrap, "the admin exists from the earlier attempt: a new password with mikan reset-password");
        return Ok(c);
    }
    let login = token(1, LOWER)? + &token(11, LOWER_DIGITS)?;
    let password = token(32, ALNUM)?;
    let port = plan.port.to_string();
    let mut args = vec!["bootstrap", "--public-host", plan.host.as_str(), "--port", port.as_str(), "--username", login.as_str()];
    args.extend(["--password-stdin", "--lang", plan.lang.as_str()]);
    if let Some(mode) = &plan.mode {
        args.extend(["--node-mode", mode.as_str()]);
    }
    if !plan.domain.is_empty() {
        args.extend(["--domain", plan.domain.as_str()]);
    }
    if !plan.email.is_empty() {
        args.extend(["--email", plan.email.as_str()]);
    }
    docker::check(docker::admin_once(&args, Some(&format!("{password}\n")))?)?;
    let url = docker::check(docker::admin_once(&["url"], None)?).map(|o| credentials_from_url(&o, Some(password.clone())));
    // The admin exists, so the password must not be lost to a failed read of the URL.
    let c = url.unwrap_or(Credentials { url: String::new(), login: login.clone(), password: Some(password) });
    note(tx, Step::Bootstrap, format!("login {}", c.login));
    Ok(c)
}

/// What `mikan admin url` printed: the address on stdout, "Login: x" on stderr.
fn credentials_from_url(out: &std::process::Output, password: Option<String>) -> Credentials {
    let url = String::from_utf8_lossy(&out.stdout).lines().rev().find(|l| l.starts_with("https://")).unwrap_or_default().trim().to_owned();
    let login = String::from_utf8_lossy(&out.stderr).lines().find_map(|l| l.strip_prefix("Login: ")).unwrap_or_default().trim().to_owned();
    Credentials { url, login, password }
}

struct Credentials {
    url: String,
    login: String,
    /// None when the admin was made by an earlier attempt: the password is not known.
    password: Option<String>,
}

/// What a node with port 80 held by another program needs for its public certificate: the
/// node takes the port only while Let's Encrypt checks it. None when the port is free.
pub fn node_port80(owner: Option<&str>, host: Option<&str>) -> Option<String> {
    let who = owner.filter(|w| !matches!(*w, "mikan" | "mikan-node"))?;
    let command = format!("mikan cert proxy {}", host.unwrap_or("<the node's domain>"));
    Some(match acme::Front::from_process(who) {
        Some(front) => format!(
            "Let's Encrypt: {} holds port 80, where it checks this node for its public certificate. To pass those checks on to the node, run: {command}",
            front.name()
        ),
        None => format!(
            "Let's Encrypt: port 80 is taken ({who}), where it checks this node for its public certificate. Free it and the node gets one by itself; until then it uses a self-signed one."
        ),
    })
}

/// Waits for the panel to answer, or for a node's API port to listen.
pub fn wait_ready(node_port: Option<u16>, limit: Duration) -> Result<()> {
    let start = Instant::now();
    // A health check is a `docker compose exec` into a container that is just starting:
    // asked every second at first, then less often, up to every 5 s.
    let mut pause = Duration::from_secs(1);
    loop {
        let left = limit.saturating_sub(start.elapsed());
        let ready = match node_port {
            Some(p) => system::port_owner(p, Proto::Tcp).is_some(),
            None => docker::panel_healthy_within(left.clamp(Duration::from_secs(1), Duration::from_secs(10))),
        };
        if ready {
            return Ok(());
        }
        if start.elapsed() > limit {
            let logs = docker::compose(&["logs", "--tail", "30"])
                .output()
                .map(|o| String::from_utf8_lossy(&o.stdout).into_owned())
                .unwrap_or_default();
            return Err(anyhow!("mikan did not start in {} s. Its last logs:\n{}", limit.as_secs(), logs.trim_end()));
        }
        thread::sleep(pause);
        if node_port.is_none() {
            pause = (pause + Duration::from_secs(1)).min(Duration::from_secs(5));
        }
    }
}

/// Where a panel alone has its nodes, said once it is installed.
pub const ALONE_NODES: &str = concat!(
    "Its nodes run on other servers: the panel's Servers page gives each one its install command. A node on this server too: ",
    crate::localnode::command!(),
    "\n"
);

/// What a finished install tells the admin, for the terminal: the link and the login whole,
/// for copying from any terminal. The installer's last screen shows the password; without
/// with_password it stays out of the terminal's scrollback.
pub fn summary(o: &Outcome, with_password: bool) -> String {
    let mut text = match o.node_port {
        Some(p) => {
            // An image that does not report says nothing: the panel is only expected.
            let contact = match &o.hello {
                Some(lines) => hello::render(lines).join("\n"),
                None => "The panel connects within 30 seconds: see its Servers page.".to_owned(),
            };
            format!(
                "mikan {} node is running and waits for its panel on port {p}.\n{contact}\nCommands on this server: mikan (menu), mikan status, mikan doctor, mikan update",
                o.version
            )
        }
        None => {
            let password = if o.password.is_empty() {
                "not known: the admin was made by the attempt before this one; set a new password with: mikan reset-password".to_owned()
            } else if with_password {
                format!("{}   ← shown once, keep it in a password manager", o.password)
            } else {
                "shown on the installer's last screen only; a new one: mikan reset-password".to_owned()
            };
            let (what, nodes) = if o.alone { (": the panel alone, with no node on this server.", ALONE_NODES) } else { (".", "") };
            format!(
                "mikan {} is running{what}\n\n  Panel     {}\n  Login     {}\n  Password  {password}\n\n{nodes}Commands on this server: mikan (menu), mikan status, mikan doctor, mikan update",
                o.version, o.url, o.login
            )
        }
    };
    for t in o.addons.text().into_iter().chain(o.acme.as_ref().and_then(acme::Report::text)).chain(o.port80.clone()) {
        text.push_str("\n\n");
        text.push_str(&t);
    }
    text
}

/// Whether an install stopped half way here: `mikan install` continues it.
pub fn unfinished_install() -> bool {
    unfinished(Path::new(DIR))
}

/// `mikan install`: the TUI in a terminal, the plain mode with --yes or without one. On
/// an installed server it opens the menu, or with --yes updates: the one-line install
/// is also how a server of 0.3.8 and before moves to this installer. An install that
/// stopped half way is continued, in the plain mode, from what its settings say.
pub fn install(mut opts: Options) -> Result<()> {
    let root = Path::new(DIR);
    if unfinished(root) {
        crate::out("An earlier install did not finish: continuing it.");
        let earlier = Config::load(root)?;
        // A node's install that stopped has its key in its settings: it is not asked again.
        if earlier.get("MIKAN_NODE_JOIN").is_none() {
            resolve_join(&mut opts)?;
        }
        return plain(opts, Some(earlier));
    }
    if crate::config::installed(root) {
        let joining = opts.join.is_some() || crate::ops::join_env().is_some();
        if joining && !crate::ops::Install::load()?.node {
            bail!("this server runs a mikan panel: a node of another panel needs a server of its own");
        }
        resolve_join(&mut opts)?;
        // The menu would lose the answer.
        if opts.join.is_none() && crate::tui::interactive() && !opts.yes && !opts.answer.stop_addons {
            return crate::tui::menu();
        }
        crate::out(&format!("mikan is already installed in {DIR}: updating it."));
        let args = crate::update::UpdateArgs { image: opts.image, image_tar: opts.image_tar, answer: opts.answer, ..Default::default() };
        crate::update::update(&args, &mut crate::out, &mut |_| {})?;
        // The panel's node command run again on a node (a second try, a new key): the key
        // it carries is the one the panel now waits for, and an update alone would keep the
        // old one, which the panel refuses.
        return match opts.join {
            Some(key) => crate::ops::join(key.trim(), opts.panel_ip),
            None => Ok(()),
        };
    }
    resolve_join(&mut opts)?;
    if crate::tui::interactive() && !opts.yes {
        return crate::tui::wizard(opts);
    }
    plain(opts, None)
}

/// The key of a node's install, asked for before anything runs: `--join` alone (the panel's
/// command) asks for it unseen or takes MIKAN_JOIN_KEY, a key after it is taken with a
/// warning (ops::join_key), and MIKAN_JOIN_KEY without --join makes a node as it did.
fn resolve_join(opts: &mut Options) -> Result<()> {
    opts.join = match opts.join.take() {
        Some(arg) => Some(crate::ops::join_key(Some(arg))?),
        None => crate::ops::join_env(),
    };
    if opts.panel_ip.is_some() && opts.join.is_none() {
        bail!("--panel-ip is for a node: add --join");
    }
    // clap keeps --panel-only from --join; the key of the environment makes a node too.
    if opts.panel_only && opts.join.is_some() {
        bail!("--panel-only installs a panel, and {} a node of another panel: unset it, or leave --panel-only out", crate::ops::JOIN_ENV);
    }
    Ok(())
}

/// The install without the TUI: every step as a line.
fn plain(opts: Options, earlier: Option<Config>) -> Result<()> {
    let mut plan = Plan::from(&opts);
    if let Some(env) = &earlier {
        plan = plan.resumed(env);
    }
    let checks = system::checks_for(plan.kind(), plan.resume);
    for c in &checks {
        crate::out(&format!("{} {:<16} {}", mark(c.level), c.label, c.detail));
    }
    if checks.iter().any(|c| c.level == system::Level::Error) {
        bail!("fix the problems above and run the installer again");
    }
    if system::docker_to_replace(&checks).is_some() && !plan.replace_docker {
        bail!(
            "this Docker has no compose v2: add --replace-docker to replace it with Docker CE from Docker's apt repository (images and containers stay)"
        );
    }
    if !plan.node() {
        if plan.host.is_empty() {
            plan.host = crate::net::public_ipv4().context("cannot tell the server's IP: pass --host")?.to_string();
        }
        check_host(&plan.host).map_err(|why| anyhow!("--host {:?} is not {why}", plan.host))?;
        // An install that continues has its port from the first run, where it was checked
        // (and the panel may hold it now).
        if !plan.resume {
            check_port(plan.port, plan.kind()).map_err(|why| anyhow!("--port {}: {why}", plan.port))?;
        }
        crate::out(&format!("Server address: {}", plan.host));
        if !plan.domain.is_empty() {
            if !crate::net::valid_domain(&plan.domain) {
                bail!("--domain {:?} is not a domain name", plan.domain);
            }
            let ip = plan.host.parse().context("--domain needs --host to be the server's IPv4 address")?;
            let check = crate::net::check_domain(&plan.domain, ip);
            for n in &check.notes {
                crate::out(&format!("{} {}", mark(n.level), n.text));
            }
            if check.level() == system::Level::Error {
                bail!("the domain does not lead to this server; fix its DNS or install without --domain");
            }
        }
        if !plan.email.is_empty() && !crate::net::valid_email(&plan.email) {
            bail!("--email {:?} is not an email address", plan.email);
        }
    }
    let (tx, rx) = std::sync::mpsc::channel();
    let p = plan.clone();
    thread::spawn(move || execute(p, tx));
    let mut last = -1i64;
    for ev in rx {
        match ev {
            Event::Start(s) => crate::out(&format!("▸ {}", s.label())),
            Event::Note(_, t) => crate::out(&format!("  {t}")),
            Event::Progress(_, p) => {
                let pct = (p * 100.0) as i64;
                if pct / 25 != last / 25 {
                    crate::out(&format!("  {pct}%"));
                    last = pct;
                }
            }
            Event::Log(_) | Event::Done(_) => {}
            Event::Failed(s, e) => bail!("{}: {e}", s.label()),
            Event::Finished(o) => {
                // The camouflage sites are the panel's own node's: a panel alone has none.
                if plan.kind() == Kind::Panel {
                    crate::sites::auto(crate::out);
                }
                // Plain mode has no screen to show the password on: the terminal is the place.
                crate::out(&format!("\n{}", summary(&o, true)));
                return Ok(());
            }
        }
    }
    bail!("the install stopped")
}

pub fn mark(l: system::Level) -> &'static str {
    match l {
        system::Level::Ok => "✓",
        system::Level::Warn => "!",
        system::Level::Error => "✗",
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // A password that exists only in memory must not be lost to a failure after it: the
    // summary of a continued install says why there is none.
    #[test]
    fn the_summary_tells_a_lost_password_from_a_shown_one() {
        let shown = Outcome {
            version: "0.4.4".into(),
            node_port: None,
            alone: false,
            url: "https://h:1/x/".into(),
            login: "l".into(),
            password: "p4ssw0rd".into(),
            acme: None,
            hello: None,
            port80: None,
            addons: Addons::On,
        };
        assert!(summary(&shown, true).contains("Password  p4ssw0rd"));
        // after the installer's screen the terminal gets the link and login, not the password
        let after_tui = summary(&shown, false);
        assert!(after_tui.contains("  Panel     https://h:1/x/\n  Login     l\n"), "no link and login after the screen");
        assert!(!after_tui.contains("p4ssw0rd") && after_tui.contains("last screen only"));
        let lost = Outcome { password: String::new(), ..shown.clone() };
        assert!(summary(&lost, true).contains("mikan reset-password") && !summary(&lost, true).contains("shown once"));
        assert!(after_tui.starts_with("mikan 0.4.4 is running.\n") && !after_tui.contains("Servers page"));
        // a panel alone is told where its nodes go, and how one comes on this server
        let alone = summary(&Outcome { alone: true, ..shown.clone() }, false);
        assert!(alone.starts_with("mikan 0.4.4 is running: the panel alone, with no node on this server.\n"), "a panel alone is not said");
        assert!(
            alone.contains(&format!("{ALONE_NODES}Commands on this server")) && alone.contains(crate::localnode::COMMAND),
            "no word on the nodes or on the node of this server"
        );
        // a server without addons says why and what to do; one with them has nothing to say
        assert!(!after_tui.contains("ddons"));
        let without = summary(&Outcome { addons: Addons::Off("no nf_tables".into()), ..shown.clone() }, false);
        assert!(without.contains("\n\nAddons do not run on this server: no nf_tables\n") && without.ends_with("mikan addon v3 on"));
        // a rule for Let's Encrypt left to the admin comes last
        let report = acme::Report::other("apache2");
        let with_acme = summary(&Outcome { acme: Some(report.clone()), ..shown }, false);
        assert!(with_acme.ends_with(&report.text().unwrap()), "the rule is not last");
    }

    // A node says how its panel's first contact went; an old image says nothing, and the
    // summary then only expects the panel.
    #[test]
    fn the_summary_of_a_node_tells_how_the_panel_connected() {
        let silent = Outcome {
            version: "0.5.0.6".into(),
            node_port: Some(31234),
            alone: false,
            url: String::new(),
            login: String::new(),
            password: String::new(),
            acme: None,
            hello: None,
            port80: None,
            addons: Addons::NotYet,
        };
        assert!(summary(&silent, true).contains("The panel connects within 30 seconds"));
        let ok = Outcome { hello: Some(vec![(system::Level::Ok, "The panel connected to this node.".into())]), ..silent.clone() };
        let text = summary(&ok, true);
        assert!(
            text.contains("\n✓ The panel connected to this node.\n") && !text.contains("within 30 seconds"),
            "the summary does not tell the panel connected"
        );
        let blocked =
            Outcome { hello: Some(vec![(system::Level::Error, "The panel could not reach port 31234 here".into())]), ..silent.clone() };
        assert!(summary(&blocked, true).contains("\n✗ The panel could not reach port 31234 here\n"));
        let behind = Outcome { port80: node_port80(Some("nginx"), Some("node.example.com")), ..silent };
        assert!(summary(&behind, true).ends_with("To pass those checks on to the node, run: mikan cert proxy node.example.com"));
    }

    // A key makes a node, wherever it came from: --panel-only beside one is refused before
    // anything runs, as clap refuses it beside --join.
    #[test]
    fn a_panel_alone_takes_no_join_key() {
        let mut both = Options { panel_only: true, join: Some("mk1.key".into()), ..Default::default() };
        let e = resolve_join(&mut both).unwrap_err().to_string();
        assert!(e.contains("--panel-only installs a panel") && e.contains("MIKAN_JOIN_KEY"), "{e}");
    }

    #[test]
    fn a_node_behind_a_web_server_is_told_the_command() {
        assert_eq!(node_port80(None, Some("node.example.com")), None);
        assert_eq!(node_port80(Some("mikan-node"), None), None);
        assert!(node_port80(Some("caddy"), None).unwrap().ends_with("mikan cert proxy <the node's domain>"));
        assert!(node_port80(Some("apache2"), None).unwrap().contains("port 80 is taken (apache2)"));
    }

    #[test]
    fn the_url_and_login_come_from_admin_url() {
        use std::os::unix::process::ExitStatusExt;
        let out = std::process::Output {
            status: std::process::ExitStatus::from_raw(0),
            stdout: b"https://203.0.113.7:21355/AbCdEf/\n".to_vec(),
            stderr: b"Login: abc123\n".to_vec(),
        };
        let c = credentials_from_url(&out, Some("pw".into()));
        assert_eq!((c.url.as_str(), c.login.as_str(), c.password.as_deref()), ("https://203.0.113.7:21355/AbCdEf/", "abc123", Some("pw")));
    }
}
