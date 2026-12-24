//! What addons v3 need of a server: the kernel, Docker and systemd, which mikan cannot give it, and
//! the command nft, which it installs.

use std::fs;

use anyhow::{Context, Result, bail};

use super::Net;
use crate::addon::r#gen::{CONTAINER_UID_BASE, V3OffCode};
use crate::docker::ASK_LIMIT;
use crate::dockerrepo::Repo;
use crate::nft::{Firewall, Nft, NftFault};
use crate::{apt, host, system};

/// What a server lacks for addons v3.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Lack {
    pub code: V3OffCode,
    /// The same for the admin, with what the server said and what he can do.
    pub why: String,
}

/// What this server lacks, None when addons v3 can run here. An error is a question that got no
/// answer: it says nothing of the server.
pub fn check() -> Result<Option<Lack>> {
    check_by(host::need_systemd().is_ok(), &mut Nft, &mut security_options)
}

fn check_by(systemd: bool, fw: &mut dyn Firewall, security_options: &mut dyn FnMut() -> Result<String>) -> Result<Option<Lack>> {
    if !systemd {
        let why = "there is no systemd here, whose units watch over addons";
        return Ok(Some(Lack { code: V3OffCode::NoSystemd, why: why.into() }));
    }
    if let Some(lack) = nftables(fw)? {
        return Ok(Some(lack));
    }
    if !seccomp(&security_options()?)? {
        let why = "Docker runs containers without seccomp here: nothing would limit what an addon asks of the kernel (mikan doctor)";
        return Ok(Some(Lack { code: V3OffCode::NoSeccomp, why: why.into() }));
    }
    Ok(None)
}

/// The package manager of the server; a test has one of its own.
trait Packages {
    /// Returns once no other package manager runs.
    fn wait(&mut self, say: &mut dyn FnMut(&str)) -> Result<()>;
    fn get(&mut self, args: &[&str]) -> Result<()>;
}

struct Apt;

impl Packages for Apt {
    fn wait(&mut self, say: &mut dyn FnMut(&str)) -> Result<()> {
        apt::wait(say)
    }

    fn get(&mut self, args: &[&str]) -> Result<()> {
        apt::get(args, &mut |_| {})
    }
}

/// Installs the command nft where mikan installs Docker. The service nftables that comes with the
/// package stays as the package leaves it, off: its /etc/nftables.conf begins with flush ruleset,
/// which would take Docker's rules away.
pub fn install_nft(say: &mut dyn FnMut(&str)) -> Result<()> {
    if Repo::here().is_none() {
        bail!("{NO_NFT}");
    }
    install_nft_by(&mut Apt, say)
}

fn install_nft_by(packages: &mut dyn Packages, say: &mut dyn FnMut(&str)) -> Result<()> {
    packages.wait(say)?;
    say("installing nft from the package nftables");
    // A source of the admin's that does not answer need not be the one that has the package.
    if let Err(e) = packages.get(&["update"]) {
        say(&format!("apt-get update: {e:#}"));
    }
    packages.get(&["install", "-y", "--no-install-recommends", "nftables"]).context("install the package nftables")
}

const NO_NFT: &str = "nft is not installed: install the package nftables (its service is not needed)";

/// How Docker confines containers on this server, for seccomp and own_users.
pub fn security_options() -> Result<String> {
    system::ask(&["docker", "info", "--format", "{{json .SecurityOptions}}"], ASK_LIMIT)
}

/// What the server lacks for the tables of addons v3 (§10.2): nft, or nf_tables with the families inet
/// and bridge. Each table is made and taken away by one script, so nothing of it is ever there.
fn nftables(fw: &mut dyn Firewall) -> Result<Option<Lack>> {
    for (family, code) in [("inet", V3OffCode::NoNfTables), ("bridge", V3OffCode::NoBridgeFamily)] {
        let table = format!("{family} mikan_probe");
        let Err(e) = fw.apply(&format!("table {table} {{}}\ndelete table {table}\n")) else { continue };
        return match e.downcast_ref() {
            Some(NftFault::Absent) => Ok(Some(Lack { code: V3OffCode::NoNft, why: NO_NFT.into() })),
            Some(NftFault::Refused(_)) => {
                let why = format!(
                    "addons are held apart by nftables, and the kernel of this server makes no table of the family {family}: {e:#}"
                );
                Ok(Some(Lack { code, why }))
            }
            None => Err(e),
        };
    }
    Ok(None)
}

/// Whether Docker runs containers under a seccomp profile (§11.1), by the text of
/// `docker info --format '{{json .SecurityOptions}}'`: it names seccomp only on a kernel that has
/// it, and with the profile unconfined where daemon.json turns it off.
pub fn seccomp(security_options: &str) -> Result<bool> {
    Ok(options(security_options)?.iter().any(|option| {
        let mut parts = option.split(',');
        parts.next() == Some("name=seccomp") && !parts.any(|part| part == "profile=unconfined")
    }))
}

/// Whether a user of a container is that user of the server (§11.1), by the same text: under
/// userns-remap, or a Docker without root, the UID of an addon is another one outside, whose files
/// and tokens are not those mikan gives it.
pub fn own_users(security_options: &str) -> Result<bool> {
    let remapped = |option: &String| matches!(option.split(',').next(), Some("name=userns" | "name=rootless"));
    Ok(!options(security_options)?.iter().any(remapped))
}

fn options(security_options: &str) -> Result<Vec<String>> {
    let options: Option<Vec<String>> = serde_json::from_str(security_options).context("docker info is malformed")?;
    Ok(options.unwrap_or_default())
}

/// Whether this server has the users the containers and the egress proxy run as; the error says which
/// it has not. In a container of its own, such as LXC, a server has the ones its host has mapped into
/// it, and nothing can be given to any other: not a file, not a tmpfs, not a process.
pub fn users(net: &Net) -> Result<()> {
    for (path, kind) in [("/proc/self/uid_map", "users"), ("/proc/self/gid_map", "groups")] {
        let map = fs::read_to_string(path).with_context(|| format!("read {path}"))?;
        if let Some(missing) = unmapped(&map, net).with_context(|| format!("{path} is malformed"))? {
            bail!("the {kind} of addons are not on this server: it is a container that has no {missing}");
        }
    }
    Ok(())
}

/// The first id that addons need and map has not, by the text of /proc/self/uid_map or gid_map: on
/// each line the first id here, the one it is outside, and how many follow.
fn unmapped(map: &str, net: &Net) -> Result<Option<u32>> {
    let mut mapped = Vec::new();
    for line in map.lines() {
        let numbers = line.split_whitespace().map(str::parse).collect::<Result<Vec<u64>, _>>()?;
        let [first, _, count] = numbers[..] else { bail!("{line:?} is not three numbers") };
        mapped.push(first..first.saturating_add(count));
    }
    let containers = net.subnet.containers().map(|number| CONTAINER_UID_BASE + number);
    Ok(containers.chain([net.egress_uid]).find(|id| !mapped.iter().any(|ids| ids.contains(&u64::from(*id)))))
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeSet;

    use super::*;
    use crate::addon::v3::fixture::net;
    use crate::nft::fake::Kernel;

    const CONFINED: &str = r#"["name=seccomp,profile=builtin"]"#;

    /// An nft that answers every script with this; None: it hangs.
    struct Answers(Option<NftFault>);

    impl Firewall for Answers {
        fn apply(&mut self, _: &str) -> Result<()> {
            Err(self.0.clone().map_or_else(|| anyhow::anyhow!("nft did not finish in 10 s and was stopped"), Into::into))
        }
        fn list_tables(&mut self) -> Result<BTreeSet<String>> {
            unreachable!()
        }
        fn has_rules(&mut self, _: &str) -> Result<bool> {
            unreachable!()
        }
    }

    #[test]
    fn what_a_server_lacks_has_its_code_and_a_good_one_keeps_no_trace() {
        let code = |systemd: bool, fw: &mut dyn Firewall, options: &str| {
            check_by(systemd, fw, &mut || Ok(options.to_owned())).unwrap().map(|lack| lack.code)
        };
        let mut kernel = Kernel::default();
        assert_eq!(code(true, &mut kernel, CONFINED), None);
        assert!(kernel.names().is_empty());
        assert_eq!(code(true, &mut kernel, "[]"), Some(V3OffCode::NoSeccomp));
        assert_eq!(code(false, &mut kernel, CONFINED), Some(V3OffCode::NoSystemd));
        assert_eq!(code(true, &mut Answers(Some(NftFault::Absent)), CONFINED), Some(V3OffCode::NoNft));
        for (table, family, refused) in
            [("table inet", "inet", V3OffCode::NoNfTables), ("table bridge", "bridge", V3OffCode::NoBridgeFamily)]
        {
            kernel.refuse(Some(table));
            let lack = nftables(&mut kernel).unwrap().unwrap();
            assert_eq!(lack.code, refused);
            assert!(lack.why.contains(&format!("no table of the family {family}: nft: ")), "{}", lack.why);
        }
    }

    // A question without an answer is no reason to switch addons v3 off.
    #[test]
    fn what_did_not_answer_is_an_error_and_no_lack() {
        assert!(check_by(true, &mut Answers(None), &mut || Ok(CONFINED.into())).is_err());
        assert!(check_by(true, &mut Kernel::default(), &mut || bail!("docker info did not finish")).is_err());
    }

    /// Notes what it is told; the call that starts with fails does.
    #[derive(Default)]
    struct Noting {
        calls: Vec<String>,
        fails: &'static str,
    }

    impl Noting {
        fn call(&mut self, call: String) -> Result<()> {
            let fails = !self.fails.is_empty() && call.starts_with(self.fails);
            self.calls.push(call);
            if fails { bail!("it failed") } else { Ok(()) }
        }
    }

    impl Packages for Noting {
        fn wait(&mut self, _: &mut dyn FnMut(&str)) -> Result<()> {
            self.call("wait".into())
        }
        fn get(&mut self, args: &[&str]) -> Result<()> {
            self.call(args.join(" "))
        }
    }

    // The package alone, once no other package manager runs: its service would flush Docker's rules.
    // A source that does not answer an update is not the end.
    #[test]
    fn nft_comes_from_its_package_and_no_service_is_started() {
        let all = ["wait", "update", "install -y --no-install-recommends nftables"];
        for (fails, calls, done) in [("", 3, true), ("update", 3, true), ("install", 3, false), ("wait", 1, false)] {
            let mut packages = Noting { fails, ..Noting::default() };
            assert_eq!(install_nft_by(&mut packages, &mut |_| {}).is_ok(), done, "{fails:?}");
            assert_eq!(packages.calls, all[..calls], "{fails:?}");
        }
    }

    #[test]
    fn a_remapped_user_is_not_the_servers() {
        for (options, own) in [
            (r#"["name=apparmor","name=seccomp,profile=builtin","name=cgroupns"]"#, true),
            ("null", true),
            (r#"["name=seccomp,profile=builtin","name=userns"]"#, false),
            (r#"["name=rootless","name=seccomp,profile=builtin"]"#, false),
        ] {
            assert_eq!(own_users(options).unwrap(), own, "{options}");
        }
        assert!(own_users("").is_err());
    }

    // An unprivileged LXC container of Proxmox has the ids up to 65535: addons run there.
    #[test]
    fn a_server_has_the_users_of_addons_or_says_which_not() {
        let net = net("172.30.0.0/24");
        for (map, missing) in [
            ("         0          0 4294967295\n", None),
            ("         0     100000      65536\n", None),
            ("0 100000 61000\n61000 161000 4536\n", None),
            ("0 100000 60000\n", Some(60902)),
            ("0 100000 61153\n65533 165533 1\n", Some(61153)),
            ("0 100000 65533\n", Some(65533)),
            ("", Some(60902)),
        ] {
            assert_eq!(unmapped(map, &net).unwrap(), missing, "{map:?}");
        }
        for malformed in ["0 100000\n", "0 x 65536\n", "0 -1 65536\n"] {
            assert!(unmapped(malformed, &net).is_err(), "{malformed:?}");
        }
    }

    #[test]
    fn docker_says_whether_it_confines_containers() {
        for options in [
            r#"["name=apparmor","name=seccomp,profile=builtin","name=cgroupns"]"#,
            r#"["name=seccomp,profile=default"]"#,
            r#"["name=seccomp,profile=/etc/docker/seccomp.json"]"#,
            r#"["name=seccomp"]"#,
        ] {
            assert!(seccomp(options).unwrap(), "{options}");
        }
        for options in [
            "null",
            "[]",
            r#"["name=apparmor","name=cgroupns"]"#,
            r#"["name=apparmor","name=seccomp,profile=unconfined"]"#,
            r#"["name=seccomp-of-another-kind"]"#,
        ] {
            assert!(!seccomp(options).unwrap(), "{options}");
        }
        assert!(seccomp("").is_err() && seccomp("Cannot connect to the Docker daemon").is_err());
    }
}
