//! The user of this server an external process runs as, whom its credentials are for.

use anyhow::{Context, Result, bail};

use crate::addon::v3::sound::is_user;
use crate::system;

/// The UID of owner: --owner of mikan addon credentials, and owner in the state.
pub fn uid(owner: &str) -> Result<u32> {
    // Not /etc/passwd alone: the user may be a directory service's.
    find(owner, |name| system::output("getent", &["passwd", name]))
}

/// uid, with the server's entry of a name in the form of /etc/passwd from passwd.
fn find(owner: &str, passwd: impl FnOnce(&str) -> Option<String>) -> Result<u32> {
    if owner.is_empty() || !is_user(owner) {
        bail!("{owner:?} is neither a UID nor a user's name");
    }
    let number = if owner.bytes().all(|b| b.is_ascii_digit()) {
        owner.to_owned()
    } else {
        let entry = passwd(owner).with_context(|| format!("this server has no user {owner:?}"))?;
        entry.split(':').nth(2).unwrap_or_default().to_owned()
    };
    // chown takes the last number for "as it is": the file would stay root's.
    number.parse().ok().filter(|uid| *uid != u32::MAX).with_context(|| format!("{owner:?} has no UID a file can have: {number:?}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn of(owner: &str) -> Result<u32> {
        find(owner, |name| match name {
            "bot" => Some("bot:x:1001:1002:The bot:/home/bot:/usr/sbin/nologin\n".into()),
            "svc.bot@corp" => Some("svc.bot@corp:*:738201105:738200513::/home/svc:/bin/sh\n".into()),
            "nobody-at-all" => None,
            "broken" => Some("broken:x\n".into()),
            "last" => Some("last:x:4294967295:1::/:/bin/sh\n".into()),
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
    fn a_name_is_the_servers_own() {
        assert_eq!(uid("root").unwrap(), 0);
        assert!(uid("no-such-user-here").is_err());
    }
}
