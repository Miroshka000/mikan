//! The user of this server an external process runs as, whom its credentials are for.

use std::process::Command;

use anyhow::{Context, Result, bail};

use crate::addon::v3::sound::is_user;
use crate::docker;

/// The UID of owner, a UID or a user's name: what --owner of mikan addon credentials takes and the
/// state remembers.
pub fn uid(owner: &str) -> Result<u32> {
    find(owner, passwd)
}

/// The user name in the form of /etc/passwd; None when there is none. It may be a user of a
/// directory service, which that file does not have and which may never answer.
fn passwd(name: &str) -> Result<Option<String>> {
    let mut getent = Command::new("getent");
    getent.args(["passwd", name]);
    let out = docker::output_within(getent, docker::ASK_LIMIT)?;
    Ok(out.status.success().then(|| String::from_utf8_lossy(&out.stdout).into_owned()))
}

/// uid, by what passwd says of a name.
fn find(owner: &str, passwd: impl FnOnce(&str) -> Result<Option<String>>) -> Result<u32> {
    if owner.is_empty() || !is_user(owner) {
        bail!("{owner:?} is neither a UID nor a user's name");
    }
    let number = if owner.bytes().all(|b| b.is_ascii_digit()) {
        owner.to_owned()
    } else {
        let user = passwd(owner)?.with_context(|| format!("this server has no user {owner:?}"))?;
        user.split(':').nth(2).unwrap_or_default().to_owned()
    };
    // chown takes the last number for "leave it as it is": the file would stay root's.
    number.parse().ok().filter(|uid| *uid != u32::MAX).with_context(|| format!("{owner:?} has no UID a file can have: {number:?}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn of(owner: &str) -> Result<u32> {
        find(owner, |name| match name {
            "bot" => Ok(Some("bot:x:1001:1002:The bot:/home/bot:/usr/sbin/nologin\n".into())),
            "svc.bot@corp" => Ok(Some("svc.bot@corp:*:738201105:738200513::/home/svc:/bin/sh\n".into())),
            "nobody-at-all" => Ok(None),
            "broken" => Ok(Some("broken:x\n".into())),
            "last" => Ok(Some("last:x:4294967295:1::/:/bin/sh\n".into())),
            "slow" => bail!("getent passwd slow did not finish in 20 s and was stopped"),
            _ => panic!("asked for {name:?}"),
        })
    }

    #[test]
    fn an_owner_is_a_uid_or_a_users_name() {
        for (owner, uid) in [("0", 0), ("1001", 1001), ("4294967294", 4_294_967_294), ("bot", 1001), ("svc.bot@corp", 738_201_105)] {
            assert_eq!(of(owner).unwrap(), uid, "{owner}");
        }
        for (bad, want) in [
            ("", "neither a UID nor a user's name"),
            ("-u", "neither a UID nor a user's name"),
            ("+5", "neither a UID nor a user's name"),
            ("a b", "neither a UID nor a user's name"),
            ("bot:x", "neither a UID nor a user's name"),
            ("bot\n", "neither a UID nor a user's name"),
            ("../bot", "neither a UID nor a user's name"),
            ("nobody-at-all", "no user \"nobody-at-all\""),
            ("slow", "did not finish"),
            ("broken", "no UID a file can have"),
            ("last", "no UID a file can have"),
            ("4294967295", "no UID a file can have"),
            ("4294967296", "no UID a file can have"),
            ("18446744073709551617", "no UID a file can have"),
        ] {
            let e = of(bad).unwrap_err().to_string();
            assert!(e.contains(want), "{bad:?}: {e}");
        }
    }

    #[test]
    fn a_name_is_looked_up_on_the_server() {
        assert_eq!(uid("root").unwrap(), 0);
        assert!(uid("no-such-user-here").unwrap_err().to_string().contains("no user"));
    }
}
