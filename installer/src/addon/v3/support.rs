//! What addons v3 need of a server and mikan cannot give it.

use anyhow::{Context, Result, bail};

use crate::docker::ASK_LIMIT;
use crate::nft::Firewall;
use crate::system;

/// How Docker confines containers on this server, for seccomp and own_users.
pub fn security_options() -> Result<String> {
    system::ask(&["docker", "info", "--format", "{{json .SecurityOptions}}"], ASK_LIMIT)
}

/// Whether the kernel has the tables of addons v3 (§10.2): nftables with the families inet and
/// bridge. Each is made and taken away by one script, so nothing of it is ever there.
pub fn nftables(fw: &mut dyn Firewall) -> Result<()> {
    for family in ["inet", "bridge"] {
        let table = format!("{family} mikan_probe");
        fw.apply(&format!("table {table} {{}}\ndelete table {table}\n"))
            .with_context(|| format!("the addons are held apart by nftables, and this server makes no table of the family {family}"))?;
    }
    Ok(())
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

#[cfg(test)]
mod tests {
    use super::*;
    use crate::nft::fake::Kernel;

    #[test]
    fn a_kernel_without_the_family_bridge_is_refused_and_a_good_one_keeps_no_trace() {
        let mut kernel = Kernel::default();
        nftables(&mut kernel).unwrap();
        assert!(kernel.names().is_empty());
        kernel.refuse(Some("table bridge"));
        let e = format!("{:#}", nftables(&mut kernel).unwrap_err());
        assert!(e.contains("no table of the family bridge: nft: "), "{e}");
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
