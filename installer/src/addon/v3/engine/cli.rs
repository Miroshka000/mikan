//! Docker through its command, as an admin would run it by hand.

use std::fs;
use std::os::unix::fs::MetadataExt;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::OnceLock;
use std::sync::mpsc::RecvTimeoutError;
use std::time::{Duration, Instant};

use anyhow::{Context, Result, bail};

use super::inspect::{config_volumes, containers};
use super::manifest::layers_size;
use super::{Container, Engine, LABEL_IID, container_name, taken};
use crate::addon::archive::arch;
use crate::addon::v3::compose::{CLIENT_PROXIES, FILE, PROJECT};
use crate::addon::v3::image::RunRef;
use crate::{DIR, docker, system};

/// The longest a registry may take to say what an image is of: a few small documents.
const MANIFEST_LIMIT: Duration = Duration::from_secs(2 * 60);

/// The memory docker manifest inspect may take, in KiB. It reads a document of the registry whole
/// before it checks the digest, however long it is, and a registry may be the author's own.
const MANIFEST_MEMORY_KIB: u32 = 512 << 10;

/// How often a pull is asked whether to go on.
const PULL_TICK: Duration = Duration::from_secs(1);

/// How long a pull that was stopped is given to leave the disk as it was: Docker takes what it has
/// unpacked away in the background.
const GIVE_BACK_LIMIT: Duration = Duration::from_secs(60);

/// How much less than before may be free then, in bytes: the server writes to the disk meanwhile.
const GIVE_BACK_SLACK: u64 = 64 << 20;

/// Lets go of what stopped pulls have left. containerd keeps the layers of one for eight hours, for
/// the next try, and any docker image prune ends that. It would take the admin's images without a
/// name as well: the filter is for a label no image has.
const PRUNE_PULLS: [&str; 5] = ["image", "prune", "-f", "--filter", "label=mikan.no-image-has-this"];

/// What docker info is asked for: where Docker keeps its files, and on the next line how it keeps the
/// images.
const DISKS: &str = "{{.DockerRootDir}}\n{{json .DriverStatus}}";

/// How docker info says that the images are containerd's, and where they are then. Docker does not
/// tell where, and its own directory may be on another disk.
const CONTAINERD_STORE: &str = "io.containerd.snapshotter";
const CONTAINERD_ROOT: &str = "/var/lib/containerd";

/// The engine of this server.
pub struct Docker {
    /// The docker command without its arguments; a test has its own.
    program: Box<dyn Fn() -> Command + Send + Sync>,
    limit: Duration,
    /// The bytes free on the disk of a directory; a test has its own.
    free: fn(&Path) -> Option<u64>,
    /// The directories a pull writes to, Docker's own first, once docker info has told.
    disks: OnceLock<Vec<PathBuf>>,
}

impl Default for Docker {
    /// Every call has the limit of a compose command.
    fn default() -> Self {
        Self::within(docker::COMPOSE_LIMIT)
    }
}

impl Docker {
    /// Every call has this limit, for who cannot wait as long as a compose command may take.
    pub fn within(limit: Duration) -> Self {
        Self { program: Box::new(|| Command::new("docker")), limit, free: system::disk_free_bytes, disks: OnceLock::new() }
    }

    fn command(&self, args: &[&str]) -> Command {
        let mut cmd = (self.program)();
        cmd.args(args);
        cmd
    }

    /// What docker args prints; an error says what docker said last.
    fn ask(&self, args: &[&str]) -> Result<Vec<u8>> {
        self.ask_within(args, self.limit)
    }

    fn ask_within(&self, args: &[&str], limit: Duration) -> Result<Vec<u8>> {
        let out = docker::output_within(self.command(args), limit)?;
        Ok(docker::check(out).with_context(|| format!("docker {}", args.join(" ")))?.stdout)
    }

    /// How long docker may take to do what takes no time, unless it hangs.
    fn brief(&self) -> Duration {
        self.limit.min(docker::ASK_LIMIT)
    }

    /// Runs docker args, which are to leave a container in some state. idle is what docker says when the
    /// container is in it already: that is no error.
    fn settle(&self, limit: Duration, args: &[&str], idle: &[&str]) -> Result<()> {
        match self.ask_within(args, limit) {
            Err(e) if !says(&e, idle) => Err(e),
            _ => Ok(()),
        }
    }

    /// compose up for one service, whatever the admin's shell tells compose besides. Its container is
    /// made anew, with no volume of the one before, and one whose service is not in the file stays.
    fn compose_up(&self, iid: &str) -> Command {
        let mut cmd = self.command(&["compose", "-p", PROJECT, "-f"]);
        cmd.arg(Path::new(DIR).join(FILE));
        cmd.args(["up", "-d", "--force-recreate", "--renew-anon-volumes", "--remove-orphans=false", iid]);
        for name in CLIENT_PROXIES {
            cmd.env_remove(name);
        }
        cmd
    }

    /// The manifest of an image, as its registry has it.
    fn manifest(&self, image: &RunRef) -> Result<Vec<u8>> {
        let cmd = with_memory(&self.command(&["manifest", "inspect", &image.to_string()]), MANIFEST_MEMORY_KIB);
        let out = docker::output_within(cmd, self.limit.min(MANIFEST_LIMIT))?;
        if out.status.success() {
            return Ok(out.stdout);
        }
        // The first line it said: a client out of memory goes on with its stacks.
        let said = String::from_utf8_lossy(&out.stderr);
        bail!("docker manifest inspect: {}", said.lines().find(|line| !line.trim().is_empty()).unwrap_or("it failed"))
    }

    /// The directories a pull writes to, Docker's own first.
    fn dirs(&self) -> Result<&[PathBuf]> {
        if self.disks.get().is_none() {
            let info = self.ask(&["info", "--format", DISKS])?;
            // Another thread may have asked at the same time, and been told the same.
            let _ = self.disks.set(image_dirs(&String::from_utf8_lossy(&info)));
        }
        Ok(self.disks.get().map_or(&[], Vec::as_slice))
    }

    /// Has Docker take what a stopped pull wrote off the disks, which had before bytes free; the bytes
    /// that are still there in the end.
    fn give_back(&self, before: &[u64]) -> Result<u64> {
        let containerds = self.disks.get().is_some_and(|dirs| dirs.iter().any(|dir| dir == Path::new(CONTAINERD_ROOT)));
        wait_back(before, GIVE_BACK_LIMIT, PULL_TICK, &mut |left| {
            // Each time: the pull may end in Docker later than its command. Docker's older store lets
            // go by itself.
            if containerds {
                self.ask_within(&PRUNE_PULLS, self.limit.min(left))?;
            }
            self.disks_free()
        })
    }
}

impl Engine for Docker {
    fn up(&self, iid: &str) -> Result<()> {
        let out = docker::output_within(self.compose_up(iid), self.limit)?;
        docker::check(out).context("docker compose up").map(drop)
    }

    fn stop(&self, iid: &str, grace: Duration) -> Result<()> {
        self.settle(self.limit, &["stop", "-t", &grace.as_secs().to_string(), &container_name(iid)], &[GONE])
    }

    fn kill(&self, iid: &str) -> Result<()> {
        self.settle(self.brief(), &["kill", &container_name(iid)], &[GONE, ENDED])
    }

    fn rm(&self, iid: &str) -> Result<()> {
        self.settle(self.limit, &["rm", "-f", "-v", &container_name(iid)], &[GONE])
    }

    fn update_restart_no(&self, iid: &str) -> Result<()> {
        self.settle(self.brief(), &["update", "--restart=no", &container_name(iid)], &[GONE])
    }

    fn inspect(&self) -> Result<Vec<Container>> {
        let ids = self.ask(&["ps", "-a", "-q", "--no-trunc", "--filter", &format!("label={LABEL_IID}")])?;
        let ids = String::from_utf8_lossy(&ids);
        if ids.trim().is_empty() {
            return Ok(Vec::new());
        }
        let mut cmd = self.command(&["container", "inspect"]);
        cmd.args(ids.split_whitespace());
        let out = docker::output_within(cmd, self.limit)?;
        let found = out.stdout.clone();
        match docker::check(out).context("docker container inspect") {
            Err(e) if !says(&e, &[GONE]) => Err(e),
            // One that went between the two questions is an error, and the others are printed all the same.
            _ => containers(&found),
        }
    }

    fn image_present(&self, image: &RunRef) -> Result<bool> {
        match self.ask_within(&["image", "inspect", &image.to_string()], self.brief()) {
            Err(e) if says(&e, &[NO_IMAGE]) => Ok(false),
            asked => asked.map(|_| true),
        }
    }

    fn image_volumes(&self, image: &RunRef) -> Result<Vec<String>> {
        config_volumes(&self.ask(&["image", "inspect", "--format", "{{json .Config}}", &image.to_string()])?)
    }

    fn manifest_size(&self, image: &RunRef) -> Result<u64> {
        layers_size(image, arch(), &mut |image| self.manifest(image))
    }

    fn disk_free(&self) -> Result<u64> {
        self.disks_free()?.into_iter().min().context("Docker has no disk")
    }

    fn disks_free(&self) -> Result<Vec<u64>> {
        free_of_each(self.dirs()?.iter().map(|dir| (self.free)(dir)))
    }

    fn pulls_onto(&self, path: &Path) -> Result<bool> {
        let device = |dir: &Path| fs::metadata(dir).map(|found| found.dev());
        let own = device(path).with_context(|| format!("the disk of {}", path.display()))?;
        // A containerd that keeps its files elsewhere has nothing at its usual place (free_of_each).
        Ok(self.dirs()?.iter().any(|dir| device(dir).is_ok_and(|device| device == own)))
    }

    fn pull(&self, image: &RunRef, go_on: &mut dyn FnMut() -> bool) -> Result<()> {
        let before = self.disks_free();
        let pull = self.command(&["pull", "--quiet", &image.to_string()]);
        let Ended::Stopped(why) = run_while(pull, self.limit, PULL_TICK, go_on).context("docker pull")? else { return Ok(()) };
        match before.and_then(|before| self.give_back(&before)) {
            Ok(0) => bail!("docker pull: {why}"),
            Ok(left) => bail!("docker pull: {why}, and {} MiB of it are still on the disk: docker image prune", left.div_ceil(1 << 20)),
            Err(e) => bail!("docker pull: {why}, and what it wrote may still be on the disk: {e:#}"),
        }
    }
}

/// Asks free every tick for up to limit until as much is free on each disk as before; the bytes that
/// are missing in the end, 0 for none. free is told how long it may take: a docker that hangs is
/// waited for no longer than one that has not let go yet.
fn wait_back(before: &[u64], limit: Duration, tick: Duration, free: &mut dyn FnMut(Duration) -> Result<Vec<u64>>) -> Result<u64> {
    let started = Instant::now();
    loop {
        let missing = taken(before, &free(limit.saturating_sub(started.elapsed()).max(tick))?);
        if missing <= GIVE_BACK_SLACK {
            return Ok(0);
        }
        if started.elapsed() >= limit {
            return Ok(missing);
        }
        std::thread::sleep(tick);
    }
}

/// What is free in each of the directories a pull writes to, Docker's own first. A containerd that
/// keeps its files elsewhere has nothing at its usual place.
fn free_of_each(mut free: impl Iterator<Item = Option<u64>>) -> Result<Vec<u64>> {
    let own = free.next().flatten().context("the free disk where Docker keeps its files is not known")?;
    Ok(std::iter::once(own).chain(free.flatten()).collect())
}

/// The directories a pull writes to, in what docker info says to DISKS.
fn image_dirs(info: &str) -> Vec<PathBuf> {
    let (root, store) = info.split_once('\n').unwrap_or((info, ""));
    let containerds = store.contains(CONTAINERD_STORE).then(|| CONTAINERD_ROOT.into());
    std::iter::once(root.into()).chain(containerds).collect()
}

/// What docker says of a container that is not there, and a kill of one that has no process.
const GONE: &str = "No such container";
const ENDED: &str = "is not running";

/// What it says of an image that is not there.
const NO_IMAGE: &str = "No such image";

fn says(error: &anyhow::Error, words: &[&str]) -> bool {
    let error = format!("{error:#}");
    words.iter().any(|word| error.contains(word))
}

/// cmd with a limit on the memory of its process.
fn with_memory(cmd: &Command, kib: u32) -> Command {
    let mut limited = Command::new("sh");
    limited.args(["-c", &format!("ulimit -d {kib} && exec \"$@\""), "sh"]).arg(cmd.get_program()).args(cmd.get_args());
    limited
}

/// How a command that did not fail came to its end.
#[derive(Debug, PartialEq, Eq)]
enum Ended {
    Itself,
    /// It was killed, and why.
    Stopped(String),
}

/// Runs cmd for up to limit and for as long as go_on, asked every tick, says so; when it fails, the
/// last line it wrote says why.
fn run_while(cmd: Command, limit: Duration, tick: Duration, go_on: &mut dyn FnMut() -> bool) -> Result<Ended> {
    let (mut child, lines) = docker::follow(cmd)?;
    let started = Instant::now();
    let mut last = String::new();
    let stopped = loop {
        match lines.recv_timeout(tick) {
            Ok(line) if line.trim().is_empty() => {}
            Ok(line) => last = line,
            Err(RecvTimeoutError::Timeout) => {}
            Err(RecvTimeoutError::Disconnected) => break None,
        }
        if started.elapsed() > limit {
            break Some(format!("it did not finish in {} s and was stopped", limit.as_secs()));
        }
        if !go_on() {
            break Some("it was stopped".to_owned());
        }
    };
    if let Some(why) = stopped {
        // It may have ended by itself in between.
        let _ = child.kill();
        child.wait()?;
        return Ok(Ended::Stopped(why));
    }
    let status = child.wait()?;
    if status.success() {
        return Ok(Ended::Itself);
    }
    if last.is_empty() {
        bail!("it failed ({status})");
    }
    bail!(last)
}

#[cfg(test)]
mod tests {
    use std::ffi::OsStr;

    use super::*;
    use crate::addon::v3::image::run_ref;
    use crate::testdir::{file, tmpdir};

    const SECOND: Duration = Duration::from_secs(1);

    /// An engine whose docker is a shell script of the test's, answers, that writes down how it is
    /// called: $dir is the directory of the test, which comes with it.
    #[track_caller]
    fn engine(name: &str, answers: &str) -> (PathBuf, Docker) {
        let dir = tmpdir(name);
        file(&dir, "docker", &format!("dir=$(dirname \"$0\")\necho \"$*\" >>\"$dir/trace\"\n{answers}\n"));
        let script = dir.join("docker");
        let program = move || {
            let mut cmd = Command::new("sh");
            cmd.arg(&script);
            cmd
        };
        (dir, Docker { program: Box::new(program), ..Docker::within(20 * SECOND) })
    }

    /// The docker commands so far.
    fn trace(dir: &Path) -> Vec<String> {
        fs::read_to_string(dir.join("trace")).unwrap_or_default().lines().map(str::to_owned).collect()
    }

    fn bot() -> RunRef {
        run_ref("ghcr.io/acme/bot", &format!("sha256:{}", "a".repeat(64))).unwrap()
    }

    #[test]
    fn a_container_is_asked_for_by_its_name() {
        let (dir, docker) = engine("names", "");
        docker.up("crm").unwrap();
        docker.stop("crm", 10 * SECOND).unwrap();
        docker.kill("crm").unwrap();
        docker.update_restart_no("crm").unwrap();
        docker.rm("crm").unwrap();
        assert_eq!(
            trace(&dir),
            [
                "compose -p mikan-addons-v3 -f /opt/mikan/addons/v3/compose.json up -d --force-recreate --renew-anon-volumes --remove-orphans=false crm",
                "stop -t 10 mikan-addon-crm",
                "kill mikan-addon-crm",
                "update --restart=no mikan-addon-crm",
                "rm -f -v mikan-addon-crm",
            ]
        );
        fs::remove_dir_all(&dir).unwrap();
    }

    // Compose gives a variable without a value the one it has itself: the admin's shell may have
    // proxies as well as the docker client.
    #[test]
    fn compose_does_not_have_the_proxies_of_the_admins_shell() {
        let cmd = Docker::default().compose_up("crm");
        assert_eq!(cmd.get_program(), "docker");
        let unset: Vec<&OsStr> = cmd.get_envs().filter(|(_, value)| value.is_none()).map(|(name, _)| name).collect();
        for name in CLIENT_PROXIES {
            assert!(unset.contains(&OsStr::new(name)), "{name}");
        }
    }

    // As Docker 29 says it, and older ones. up has no container to miss.
    #[test]
    fn a_container_that_is_not_there_is_as_it_should_be() {
        for (n, (said, there)) in [
            ("Error response from daemon: No such container: mikan-addon-crm", false),
            ("Error response from daemon: cannot kill container: mikan-addon-crm: No such container: mikan-addon-crm", false),
            ("Error response from daemon: cannot kill container: mikan-addon-crm: container be06a38afd7e is not running", true),
            ("Error response from daemon: Cannot kill container: mikan-addon-crm: Container be06a38afd7e is not running", true),
        ]
        .iter()
        .enumerate()
        {
            let (dir, docker) = engine(&format!("gone-{n}"), &format!("echo '{said}' >&2; exit 1"));
            docker.kill("crm").unwrap();
            for settled in [docker.stop("crm", SECOND), docker.update_restart_no("crm"), docker.rm("crm")] {
                assert_eq!(settled.is_err(), *there, "{said}: {settled:?}");
            }
            assert_eq!(format!("{:#}", docker.up("crm").unwrap_err()), format!("docker compose up: {said}"));
            fs::remove_dir_all(&dir).unwrap();
        }
        let down = "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?";
        let (dir, docker) = engine("down", &format!("echo '{down}' >&2; exit 1"));
        assert_eq!(format!("{:#}", docker.kill("crm").unwrap_err()), format!("docker kill mikan-addon-crm: {down}"));
        assert!(docker.stop("crm", SECOND).is_err() && docker.rm("crm").is_err() && docker.update_restart_no("crm").is_err());
        assert!(docker.inspect().is_err() && docker.image_present(&bot()).is_err() && docker.image_volumes(&bot()).is_err());
        assert!(docker.disk_free().is_err());
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn a_docker_that_hangs_is_left() {
        let (dir, docker) = engine("hangs", "exec sleep 30");
        let docker = Docker { limit: SECOND / 5, ..docker };
        let started = Instant::now();
        let e = format!("{:#}", docker.stop("crm", 10 * SECOND).unwrap_err());
        assert!(e.contains("stop -t 10 mikan-addon-crm did not finish in 0 s and was stopped"), "{e}");
        assert!(docker.up("crm").is_err() && docker.manifest_size(&bot()).is_err() && docker.image_present(&bot()).is_err());
        let e = format!("{:#}", docker.pull(&bot(), &mut || true).unwrap_err());
        assert!(
            e.starts_with("docker pull: it did not finish in 0 s and was stopped, and what it wrote may still be on the disk: "),
            "{e}"
        );
        assert!(started.elapsed() < 15 * SECOND);
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn the_containers_are_found_by_their_label() {
        let answers = r#"case "$*" in
  'ps '*) cat "$dir/ids" ;;
  *) echo '[{"Id":"aa","Name":"/mikan-addon-crm","RestartCount":2,"State":{"Running":true,"Restarting":false,"OOMKilled":false,"StartedAt":"1970-01-01T00:00:05Z"},"Config":{"Labels":{"mikan.iid":"crm","mikan.epoch":"3"}}}]'
     if [ "$*" = 'container inspect aa gone' ]; then echo 'Error response from daemon: No such container: gone' >&2; exit 1; fi ;;
esac"#;
        let (dir, docker) = engine("inspect", answers);
        file(&dir, "ids", "");
        assert_eq!(docker.inspect().unwrap(), []);
        let list = "ps -a -q --no-trunc --filter label=mikan.iid";
        assert_eq!(trace(&dir), [list], "inspect of no container would be an error");
        let crm = Container {
            iid: "crm".into(),
            epoch: 3,
            id: "aa".into(),
            running: true,
            restarting: false,
            restarts: 2,
            oom_killed: false,
            started_at: 5000,
        };
        for ids in ["aa\n", "aa\ngone\n"] {
            file(&dir, "ids", ids);
            assert_eq!(docker.inspect().unwrap(), std::slice::from_ref(&crm), "{ids:?}");
        }
        assert_eq!(trace(&dir)[1..], [list, "container inspect aa", list, "container inspect aa gone"]);
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn an_image_is_asked_about_pulled_and_asked_what_it_has() {
        let answers = r#"case "$*" in
  'image inspect --format '*) echo '{"Volumes":{"/data":{}}}' ;;
  'image inspect '*) if [ ! -e "$dir/pulled" ]; then echo "Error response from daemon: No such image: $3" >&2; exit 1; fi ;;
  'info '*) echo "$dir"; echo '[["driver-type","io.containerd.snapshotter.v1"]]' ;;
  'pull '*) echo "$3"; touch "$dir/pulled" ;;
esac"#;
        let (dir, docker) = engine("image", answers);
        let image = bot();
        assert!(!docker.image_present(&image).unwrap());
        assert!(docker.disk_free().unwrap() > 0);
        docker.pull(&image, &mut || true).unwrap();
        docker.disk_free().unwrap();
        assert!(docker.image_present(&image).unwrap());
        assert_eq!(docker.image_volumes(&image).unwrap(), ["/data"]);
        assert_eq!(
            trace(&dir),
            [
                format!("image inspect {image}"),
                "info --format {{.DockerRootDir}}".into(),
                "{{json .DriverStatus}}".into(),
                format!("pull --quiet {image}"),
                format!("image inspect {image}"),
                format!("image inspect --format {{{{json .Config}}}} {image}"),
            ],
            "where the disk is was asked once"
        );
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn a_pull_writes_where_docker_keeps_the_images() {
        let overlay2 = "/mnt/big disk/docker\n[[\"Backing Filesystem\",\"extfs\"],[\"Supports d_type\",\"true\"]]\n";
        assert_eq!(image_dirs(overlay2), [Path::new("/mnt/big disk/docker")]);
        let containerds = "/var/lib/docker\n[[\"driver-type\",\"io.containerd.snapshotter.v1\"]]\n";
        assert_eq!(image_dirs(containerds), [Path::new("/var/lib/docker"), Path::new("/var/lib/containerd")]);
        let (dir, docker) = engine("no-root", "echo; echo null");
        assert_eq!(docker.disk_free().unwrap_err().to_string(), "the free disk where Docker keeps its files is not known");
        fs::remove_dir_all(&dir).unwrap();
    }

    // containerd keeps what a pull that was stopped has fetched, for hours; the images of the admin that
    // have no name are not mikan's to take.
    #[test]
    fn a_pull_that_may_not_go_on_is_stopped_and_leaves_nothing() {
        let prune = "image prune -f --filter label=mikan.no-image-has-this";
        for (store, pruned) in [("io.containerd.snapshotter.v1", vec![prune]), ("overlay2", vec![])] {
            let answers = format!(
                r#"case "$*" in
  'info '*) echo "$dir"; echo '[["driver-type","{store}"]]' ;;
  'pull '*) exec sleep 30 ;;
esac"#
            );
            let (dir, docker) = engine("stops", &answers);
            let docker = Docker { free: |_| Some(1 << 40), ..docker };
            let started = Instant::now();
            let e = docker.pull(&bot(), &mut || false).unwrap_err();
            assert_eq!(format!("{e:#}"), "docker pull: it was stopped", "{store}");
            assert!(started.elapsed() < 15 * SECOND, "not waited for");
            let trace = trace(&dir);
            let pull = trace.iter().position(|line| line.starts_with("pull ")).unwrap();
            assert_eq!(trace[pull + 1..], pruned, "{store}");
            fs::remove_dir_all(&dir).unwrap();
        }
    }

    #[test]
    fn a_stopped_pull_is_waited_for_until_the_disk_is_as_it_was() {
        const GIB: u64 = 1 << 30;
        let waited = |free: &[u64], limit: Duration| {
            let mut answers = free.iter();
            let mut ask = |left: Duration| {
                assert!(left <= limit.max(TICK), "{left:?} of {limit:?}");
                Ok(vec![100 * GIB, *answers.next().context("asked once more")?])
            };
            let missing = wait_back(&[100 * GIB, 10 * GIB], limit, TICK, &mut ask).unwrap();
            (missing, answers.len())
        };
        assert_eq!(waited(&[GIB, 9 * GIB, 10 * GIB - GIVE_BACK_SLACK, 0], 20 * SECOND), (0, 1));
        assert_eq!(waited(&[11 * GIB], 20 * SECOND), (0, 0));
        assert_eq!(waited(&[9 * GIB, 0], Duration::ZERO), (GIB, 1), "still there in the end");
    }

    // Docker's directory and containerd's may be on two disks: the pull writes to both.
    #[test]
    fn each_disk_a_pull_writes_to_is_asked() {
        for (free, want) in [
            (vec![Some(7)], Some(vec![7])),
            (vec![Some(7), Some(3)], Some(vec![7, 3])),
            (vec![Some(7), None], Some(vec![7])),
            (vec![None, Some(3)], None),
        ] {
            assert_eq!(free_of_each(free.clone().into_iter()).ok(), want, "{free:?}");
        }
        let (dir, docker) = engine("two-disks", "echo /var/lib/docker; echo '[[\"driver-type\",\"io.containerd.snapshotter.v1\"]]'");
        let docker = Docker { free: |dir| Some(if dir == Path::new(CONTAINERD_ROOT) { 3 } else { 7 }), ..docker };
        assert_eq!((docker.disks_free().unwrap(), docker.disk_free().unwrap()), (vec![7, 3], 3));
        fs::remove_dir_all(&dir).unwrap();
        let (dir, docker) = engine("one-disk", r#"echo "$dir"; echo '[]'"#);
        assert!(docker.pulls_onto(&dir).unwrap());
        assert!(!docker.pulls_onto(Path::new("/proc")).unwrap(), "another disk than Docker's");
        fs::remove_dir_all(&dir).unwrap();
    }

    // The registry is asked by the client on the host, outside of any container: what it sends there
    // is held to a limit of memory.
    #[test]
    fn a_manifest_is_asked_for_within_a_limit_of_memory() {
        let answers = r#"ulimit -d >>"$dir/trace"
case "$*" in
  *:aaaa*) printf '{"manifests":[{"digest":"sha256:%064d","platform":{"os":"linux","architecture":"ARCH"}}]}' 7 ;;
  *) echo '{"layers":[{"size":5},{"size":6}]}' ;;
esac"#;
        let (dir, docker) = engine("manifest", &answers.replace("ARCH", arch()));
        assert_eq!(docker.manifest_size(&bot()).unwrap(), 11);
        let amd64 = bot().sibling(&format!("sha256:{:064}", 7)).unwrap();
        assert_eq!(
            trace(&dir),
            [format!("manifest inspect {}", bot()), "524288".into(), format!("manifest inspect {amd64}"), "524288".into()]
        );
        fs::remove_dir_all(&dir).unwrap();
        for (n, (says, want)) in [
            ("echo 'manifest unknown' >&2", "docker manifest inspect: manifest unknown"),
            ("printf 'fatal error: out of memory\\n\\ngoroutine 1\\nx.go:1\\n' >&2", "docker manifest inspect: fatal error: out of memory"),
            ("true", "docker manifest inspect: it failed"),
        ]
        .iter()
        .enumerate()
        {
            let (dir, docker) = engine(&format!("no-manifest-{n}"), &format!("{says}; exit 2"));
            assert_eq!(format!("{:#}", docker.manifest_size(&bot()).unwrap_err()), *want);
            fs::remove_dir_all(&dir).unwrap();
        }
    }

    fn sh(script: &str) -> Command {
        let mut cmd = Command::new("sh");
        cmd.args(["-c", script]);
        cmd
    }

    #[test]
    fn a_command_with_a_limit_of_memory_does_not_take_more() {
        let mut cmd = sh("ulimit -d; echo \"$1\"");
        let out = with_memory(cmd.args(["sh", "a b $HOME"]), 65536).output().unwrap();
        assert_eq!((String::from_utf8_lossy(&out.stdout).as_ref(), out.status.success()), ("65536\na b $HOME\n", true), "{out:?}");
        let hungry = sh("x=x; while :; do x=\"$x$x\"; done");
        assert!(!with_memory(&hungry, 65536).output().unwrap().status.success());
    }

    const TICK: Duration = Duration::from_millis(50);

    #[test]
    fn a_command_runs_while_it_may() {
        let mut asked = 0;
        let ended = run_while(sh("echo one; sleep 0.4; echo two"), 20 * SECOND, TICK, &mut || {
            asked += 1;
            true
        });
        assert_eq!(ended.unwrap(), Ended::Itself);
        assert!(asked >= 3, "asked {asked} times");
        let dir = tmpdir("stopped");
        let started = Instant::now();
        let mut left = 3;
        let slow = sh(&format!("sleep 5; touch {}/survived", dir.display()));
        let stopped = run_while(slow, 20 * SECOND, TICK, &mut || {
            left -= 1;
            left > 0
        });
        assert_eq!(stopped.unwrap(), Ended::Stopped("it was stopped".into()));
        assert!(started.elapsed() < 4 * SECOND, "not waited for");
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn a_command_that_fails_says_why() {
        let e = run_while(sh("echo 'Error response from daemon: denied' >&2; echo >&2; exit 1"), 20 * SECOND, TICK, &mut || true);
        assert_eq!(e.unwrap_err().to_string(), "Error response from daemon: denied");
        let e = run_while(sh("exit 3"), 20 * SECOND, TICK, &mut || true);
        assert_eq!(e.unwrap_err().to_string(), "it failed (exit status: 3)");
        assert!(run_while(Command::new("/no/such/command"), 20 * SECOND, TICK, &mut || true).is_err());
    }
}
