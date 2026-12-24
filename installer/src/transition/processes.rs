//! The commands of the mikan from before v3 that still run when the panel is about to stop. They wait for the
//! lock this update holds, or for a key in the menu, and would go on once it is over with what they know: a
//! restart the panel had asked for would put the image of before on the database of v3.

use std::collections::BTreeSet;
use std::fs;
use std::path::Path;
use std::thread;
use std::time::{Duration, Instant};

use rustix::process::{Pid, Signal, kill_process};

use crate::host;

/// The command of the support terminal's agent, whose session the update may run in.
const AGENT: &str = "terminal-agent";

/// How long they have to end.
const LIMIT: Duration = Duration::from_secs(5);
const PAUSE: Duration = Duration::from_millis(50);

/// Ends them, but for the ones this command was started by. None of them has begun anything: whoever changes
/// this server holds the lock.
pub fn end_older(say: &mut dyn FnMut(&str)) {
    let proc = Path::new("/proc");
    let older = || older(proc, std::process::id());
    for pid in older() {
        if let Some(pid) = i32::try_from(pid).ok().and_then(Pid::from_raw) {
            // It may have ended by itself.
            let _ = kill_process(pid, Signal::TERM);
        }
    }
    let start = Instant::now();
    let mut left = older();
    while !left.is_empty() && start.elapsed() < LIMIT {
        thread::sleep(PAUSE);
        left = older();
    }
    if !left.is_empty() {
        let pids: Vec<String> = left.iter().map(u32::to_string).collect();
        say(&format!(
            "Commands of the mikan from before run still and may undo what this update does, end them: kill -9 {}",
            pids.join(" ")
        ));
    }
}

/// The processes in proc that run the command another one has taken the place of, on this server and not in
/// a container of it: the panel's own command has the same path there.
fn older(proc: &Path, me: u32) -> Vec<u32> {
    let replaced = format!("{} (deleted)", host::BIN);
    let link = |pid: u32, name: &str| fs::read_link(proc.join(pid.to_string()).join(name)).ok();
    let Some(here) = link(me, "ns/mnt") else { return Vec::new() };
    let started_by = started_by(proc, me);
    let pids = fs::read_dir(proc).into_iter().flatten().flatten().filter_map(|entry| entry.file_name().to_str()?.parse().ok());
    let older = pids.filter(|pid| {
        !started_by.contains(pid)
            && link(*pid, "exe").is_some_and(|exe| exe == Path::new(&replaced))
            && link(*pid, "ns/mnt").as_ref() == Some(&here)
            && !is_agent(proc, *pid)
    });
    older.collect()
}

/// This process and all that led to it.
fn started_by(proc: &Path, me: u32) -> BTreeSet<u32> {
    let mut chain = BTreeSet::new();
    let mut next = Some(me);
    while let Some(pid) = next.filter(|pid| *pid > 0 && chain.insert(*pid)) {
        let status = fs::read_to_string(proc.join(pid.to_string()).join("status")).unwrap_or_default();
        next = status.lines().find_map(|line| line.strip_prefix("PPid:")?.trim().parse().ok());
    }
    chain
}

fn is_agent(proc: &Path, pid: u32) -> bool {
    let command = fs::read(proc.join(pid.to_string()).join("cmdline")).unwrap_or_default();
    command.split(|b| *b == 0).nth(1) == Some(AGENT.as_bytes())
}

#[cfg(test)]
mod tests {
    use std::os::unix::fs::symlink;

    use super::*;
    use crate::testdir::{file, tmpdir};

    #[test]
    fn only_commands_of_before_on_this_server_that_did_not_start_this_one_end() {
        const NEW: &str = "/usr/local/bin/mikan";
        const OLD: &str = "/usr/local/bin/mikan (deleted)";
        let proc = tmpdir("proc");
        for (pid, parent, exe, mount, command) in [
            (1, 0, "/usr/lib/systemd/systemd", "here", "init"),
            (20, 1, "/usr/bin/bash", "here", "bash"),
            (21, 20, OLD, "here", "mikan\0update"),
            (22, 21, NEW, "here", "mikan\0update\0--image\0x"),
            (30, 1, OLD, "here", "mikan\0restart\0--requested"),
            (31, 20, OLD, "here", "mikan"),
            (40, 1, OLD, "here", "/usr/local/bin/mikan\0terminal-agent"),
            (50, 1, OLD, "a container", "mikan\0serve"),
            (60, 1, NEW, "here", "mikan\0logs"),
            (70, 1, "/opt/mikan (deleted)", "here", "mikan\0restart"),
        ] {
            let dir = format!("{pid}");
            file(&proc, &format!("{dir}/status"), &format!("Name:\tx\nPid:\t{pid}\nPPid:\t{parent}\n"));
            file(&proc, &format!("{dir}/cmdline"), &format!("{command}\0"));
            fs::create_dir(proc.join(&dir).join("ns")).unwrap();
            symlink(exe, proc.join(&dir).join("exe")).unwrap();
            symlink(mount, proc.join(&dir).join("ns/mnt")).unwrap();
        }
        file(&proc, "self/status", "PPid:\t1\n");
        let mut ended = older(&proc, 22);
        ended.sort_unstable();
        assert_eq!(ended, [30, 31]);
        assert!(older(&proc, 99).is_empty(), "a process that cannot see itself ends nobody");
        fs::remove_dir_all(&proc).unwrap();
    }
}
