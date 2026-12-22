//! The Runner a move runs on for real: ssh to the new server (the backup goes over its stdin),
//! the backup and the old panel's stop here.

use std::fs::File;
use std::io::Read;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};

use anyhow::{Context, Result, bail};
use sha2::{Digest, Sha256};

use super::{Runner, UPDATE_TIMER};
use crate::{docker, host, lock, release, system};

/// The move through the system's ssh and this server.
pub(super) struct System {
    pub(super) target: String,
    pub(super) ssh_port: Option<u16>,
}

impl System {
    fn ssh(&self) -> Command {
        let mut c = Command::new("ssh");
        // Never a password prompt: the key, the agent or nothing. A dead connection ends
        // in two minutes, a long install with no output keeps it.
        c.args(["-o", "BatchMode=yes", "-o", "ConnectTimeout=20", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=8"]);
        if let Some(p) = self.ssh_port {
            c.args(["-p", &p.to_string()]);
        }
        c.arg("--").arg(&self.target);
        c
    }
}

impl Runner for System {
    fn remote(&mut self, command: &str, input: Option<&Path>, capture: bool) -> Result<String> {
        let mut c = self.ssh();
        c.arg(command);
        c.stdin(match input {
            Some(f) => Stdio::from(File::open(f).with_context(|| format!("open {}", f.display()))?),
            None => Stdio::null(),
        });
        if capture {
            let out = c.stderr(Stdio::inherit()).output().context("ssh")?;
            if !out.status.success() {
                bail!("ssh: exit status {}", out.status.code().unwrap_or(-1));
            }
            return Ok(String::from_utf8_lossy(&out.stdout).into_owned());
        }
        let status = c.status().context("ssh")?;
        if !status.success() {
            bail!("exit status {}", status.code().unwrap_or(-1));
        }
        Ok(String::new())
    }

    fn backup(&mut self) -> Result<PathBuf> {
        crate::backup::backup(&mut crate::out)
    }

    fn sha256(&mut self, file: &Path) -> Result<String> {
        let mut f = File::open(file).with_context(|| format!("open {}", file.display()))?;
        let mut h = Sha256::new();
        let mut buf = vec![0u8; 1 << 16];
        loop {
            let n = f.read(&mut buf)?;
            if n == 0 {
                break;
            }
            h.update(&buf[..n]);
        }
        Ok(h.finalize().iter().map(|x| format!("{x:02x}")).collect())
    }

    fn stop_old(&mut self) -> Result<()> {
        let _lock = lock::acquire(lock::Wait::Block, &mut crate::out)?;
        // They bring the addons back, now or after a reboot, with the bots the new panel answers for.
        host::remove_v3_units().context("the units of addons v3")?;
        crate::addon::down();
        docker::compose_run(&["stop"])?;
        if Path::new("/etc/systemd/system").join(UPDATE_TIMER).exists() {
            system::run_quiet("systemctl", &["disable", "--now", UPDATE_TIMER]).context("turn the daily update off")?;
        }
        Ok(())
    }

    fn latest_stable(&mut self) -> Result<String> {
        Ok(release::find(None, release::Channel::Stable)?.manifest.version)
    }

    fn say(&mut self, line: &str) {
        crate::out(line);
    }
}
