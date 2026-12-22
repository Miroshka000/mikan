//! What addons v3 need of a server and mikan cannot give it.

use anyhow::{Context, Result};

/// Whether Docker runs containers under a seccomp profile (§11.1), by the text of
/// `docker info --format '{{json .SecurityOptions}}'`: it names seccomp only on a kernel that has
/// it, and with the profile unconfined where daemon.json turns it off.
pub fn seccomp(security_options: &str) -> Result<bool> {
    let options: Option<Vec<String>> = serde_json::from_str(security_options).context("docker info is malformed")?;
    Ok(options.unwrap_or_default().iter().any(|option| {
        let mut parts = option.split(',');
        parts.next() == Some("name=seccomp") && !parts.any(|part| part == "profile=unconfined")
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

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
