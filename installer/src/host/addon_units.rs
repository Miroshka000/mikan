//! The units of addons v3, which a panel has while its settings switch them on (addon::v3).
//!
//!   mikan-addons-net.service     after a boot: the firewall tables, the bridge, the credentials and
//!                                the containers. With nftables.service: the tables again
//!   mikan-addons-watch.service   puts a table back the moment it is gone
//!   mikan-addon-stop.path        sees the panel's emergency stops as they come, .timer looks for
//!                                them once a minute as well; both run mikan-addon-stop.service
//!   mikan-addon-health.timer     once a minute runs mikan-addon-health.service, which looks at the
//!                                containers and the tables, and brings back what is down of the
//!                                units above and of WAKE_PATH
//!
//! Only the first takes the lock an update may hold for two hours (crate::lock): a stop, the watch
//! and the health wait for no other mikan command. The admin's own unit of a bot is to be
//! After=mikan-addons-net.service (own-bot.mdx), as its credentials are there by the end of that.

use super::minute_timer;

/// It takes the lock that whoever installs the units holds, so it is started without waiting for it.
pub const NET: &str = "mikan-addons-net.service";

/// The only one of mikan's that always runs.
pub const WATCH: &str = "mikan-addons-watch.service";

pub const STOP_SERVICE: &str = "mikan-addon-stop.service";
const STOP_PATH: &str = "mikan-addon-stop.path";
const STOP_TIMER: &str = "mikan-addon-stop.timer";
pub const HEALTH_SERVICE: &str = "mikan-addon-health.service";
const HEALTH_TIMER: &str = "mikan-addon-health.timer";

/// The units that are enabled and started: all of them are active on a server that is well.
pub const ENABLED: [&str; 5] = [NET, WATCH, STOP_PATH, STOP_TIMER, HEALTH_TIMER];

/// What the panel wakes the server by for its want.json: the path unit of the updates, which every server
/// has (host.rs), with addons v3 or without. With it down the panel installs and removes nothing.
pub const WAKE_PATH: &str = "mikan-update-request.path";

/// Every unit, in the order they are stopped: first the timers, which would start others again.
pub const NAMES: [&str; 7] = [HEALTH_TIMER, STOP_TIMER, STOP_PATH, WATCH, NET, STOP_SERVICE, HEALTH_SERVICE];

const NET_TEXT: &str = "[Unit]
Description=mikan: the firewall tables, the bridge and the containers of addons v3
Wants=docker.service
After=docker.service nftables.service ufw.service
# After a boot the addons come first: an update may hold mikan's lock for two hours.
Before=mikan-update.service mikan-update-request.service
# /etc/nftables.conf begins with a flush of the whole ruleset, the addons' tables with it.
PartOf=nftables.service
ReloadPropagatedFrom=nftables.service

[Service]
Type=oneshot
RemainAfterExit=yes
# Most of it is for the lock, when an update is what starts this. Past it
# mikan-addon-health.timer tries again.
TimeoutStartSec=10min
ExecStart=/usr/local/bin/mikan addon net up
ExecReload=/usr/local/bin/mikan addon net up --tables

[Install]
WantedBy=multi-user.target
";

const WATCH_TEXT: &str = "[Unit]
Description=mikan: put the firewall tables of addons v3 back when they are gone
# systemd gives up a service it has started five times in ten seconds. Never this one: while a
# flushed table is gone, the addons reach this server and the network.
StartLimitIntervalSec=0

[Service]
Type=simple
Restart=always
RestartSec=1
ExecStart=/usr/local/bin/mikan addon net watch

[Install]
WantedBy=multi-user.target
";

const STOP_TEXT: &str = "[Unit]
Description=mikan: stop the addons the panel asked to stop
# After no other unit, Docker's neither: the firewall cuts an addon off first, and that does not
# wait for a Docker that is starting anew.
# Without a limit of its own, a sixth stop in ten seconds would fail this unit and the path unit.
StartLimitIntervalSec=10s
StartLimitBurst=30

[Service]
Type=oneshot
# Most of it is for docker stop and docker kill.
TimeoutStartSec=2min
ExecStart=/usr/local/bin/mikan addon stop --requested
";

const STOP_PATH_TEXT: &str = "[Unit]
Description=mikan: wait for the panel to ask for a stop of an addon

[Path]
DirectoryNotEmpty=/opt/mikan/data/panel/addons/stop
Unit=mikan-addon-stop.service

[Install]
WantedBy=paths.target
";

const HEALTH_TEXT: &str = "[Unit]
Description=mikan: look at the containers and the firewall tables of addons v3
After=docker.service
# These have to be up all the time: one that failed, or was stopped with nftables.service, comes
# back within a minute.
Wants=mikan-addons-net.service mikan-addons-watch.service mikan-addon-stop.path mikan-addon-stop.timer mikan-update-request.path

[Service]
Type=oneshot
TimeoutStartSec=2min
ExecStart=/usr/local/bin/mikan addon health --requested
";

/// The mikan command every ExecStart and ExecReload of them runs, without the program: the switch
/// goes on only where this mikan has them all, or the watch would fail once a second.
pub fn commands() -> Vec<String> {
    let of_unit = |text: &str| -> Vec<String> {
        let runs = text.lines().filter(|line| line.starts_with("Exec"));
        runs.filter_map(|line| line.split_once("=/usr/local/bin/mikan ")).map(|(_, command)| command.to_owned()).collect()
    };
    units().iter().flat_map(|(_, text)| of_unit(text)).collect()
}

pub fn units() -> Vec<(&'static str, String)> {
    vec![
        (NET, NET_TEXT.into()),
        (WATCH, WATCH_TEXT.into()),
        (STOP_SERVICE, STOP_TEXT.into()),
        (STOP_PATH, STOP_PATH_TEXT.into()),
        (STOP_TIMER, minute_timer("look for stops of addons that the path unit has missed", STOP_SERVICE)),
        (HEALTH_SERVICE, HEALTH_TEXT.into()),
        (HEALTH_TIMER, minute_timer("look at addons v3 once a minute", HEALTH_SERVICE)),
    ]
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::addon::r#gen::{HEALTH_PERIOD_SECS, STOP_DIR};

    fn unit(name: &str) -> String {
        units().into_iter().find(|(n, _)| *n == name).unwrap_or_else(|| panic!("no unit {name}")).1
    }

    /// Whether the unit has this line, whole.
    fn has(name: &str, line: &str) -> bool {
        unit(name).lines().any(|l| l == line)
    }

    /// The values of every line key= of a unit, split at blanks.
    fn values(name: &str, key: &str) -> Vec<String> {
        let lines = unit(name).lines().filter_map(|l| l.strip_prefix(key)?.strip_prefix('=')).map(str::to_owned).collect::<Vec<_>>();
        lines.iter().flat_map(|l| l.split(' ')).map(str::to_owned).collect()
    }

    // Each runs mikan with words nothing outside can change, and nothing that systemd fills in.
    #[test]
    fn the_units_run_fixed_commands() {
        let commands = [
            (NET, "addon net up"),
            (WATCH, "addon net watch"),
            (STOP_SERVICE, "addon stop --requested"),
            (HEALTH_SERVICE, "addon health --requested"),
        ];
        for (name, command) in commands {
            assert!(has(name, &format!("ExecStart=/usr/local/bin/mikan {command}")), "{name}");
        }
        assert!(has(NET, "ExecReload=/usr/local/bin/mikan addon net up --tables"));
        for (name, text) in units() {
            assert!(!text.contains('$') && !text.contains('%'), "{name}: nothing is expanded from outside");
            let runs = text.lines().filter(|l| l.starts_with("Exec")).count();
            assert_eq!(runs, usize::from(name.ends_with(".service")) + usize::from(name == NET), "{name}");
        }
    }

    // A oneshot unit has no time limit unless it is given one, and a stuck one starts no more.
    #[test]
    fn the_services_that_end_have_a_time_limit() {
        for (name, limit) in [(NET, "10min"), (STOP_SERVICE, "2min"), (HEALTH_SERVICE, "2min")] {
            assert!(has(name, "Type=oneshot") && has(name, &format!("TimeoutStartSec={limit}")), "{name}");
        }
    }

    #[test]
    fn what_is_enabled_says_when_it_starts_and_the_rest_is_started_by_it() {
        for (name, text) in units() {
            assert_eq!(text.contains("\n[Install]\nWantedBy="), ENABLED.contains(&name), "{name}");
        }
        assert_eq!(units().len(), NAMES.len());
        assert!(NAMES.iter().chain(&ENABLED).all(|name| !unit(name).is_empty()));
        for (name, starts) in [(STOP_PATH, STOP_SERVICE), (STOP_TIMER, STOP_SERVICE), (HEALTH_TIMER, HEALTH_SERVICE)] {
            assert_eq!(values(name, "Unit"), [starts], "{name}");
        }
    }

    // After a boot the addons come up before an update can take the lock, and the credentials of the
    // admin's own bot are there once the unit is done (own-bot.mdx names it).
    #[test]
    fn the_net_comes_up_after_docker_and_before_an_update() {
        assert_eq!(NET, "mikan-addons-net.service");
        assert!(has(NET, "RemainAfterExit=yes"));
        assert_eq!(values(NET, "Wants"), ["docker.service"]);
        assert_eq!(values(NET, "After"), ["docker.service", "nftables.service", "ufw.service"]);
        assert_eq!(values(NET, "Before"), ["mikan-update.service", "mikan-update-request.service"]);
        assert!(values(NET, "Before").iter().all(|unit| super::super::UNIT_NAMES.contains(&unit.as_str())));
        assert_eq!(values(NET, "WantedBy"), ["multi-user.target"]);
    }

    // PartOf= hands on a stop and a restart alone, and Debian's /etc/nftables.conf begins with a
    // flush of the whole ruleset on a reload as well.
    #[test]
    fn the_tables_come_back_with_nftables() {
        for key in ["PartOf", "ReloadPropagatedFrom"] {
            assert_eq!(values(NET, key), ["nftables.service"], "{key}");
        }
        assert!(values(NET, "After").contains(&"nftables.service".to_owned()), "the flush is over by then");
    }

    #[test]
    fn the_watch_is_never_given_up() {
        for line in ["Type=simple", "Restart=always", "RestartSec=1", "StartLimitIntervalSec=0"] {
            assert!(has(WATCH, line), "{line}");
        }
        assert_eq!(values(WATCH, "After"), Vec::<String>::new(), "it is there before Docker starts a container");
        assert_eq!(values(WATCH, "WantedBy"), ["multi-user.target"]);
    }

    // An emergency stop is there within seconds whatever else goes on: an update, a restart of
    // Docker, a stop of another addon a moment ago.
    #[test]
    fn an_emergency_stop_waits_for_nothing() {
        assert!(has(STOP_PATH, &format!("DirectoryNotEmpty=/opt/mikan/data/panel/addons/{STOP_DIR}")));
        for key in ["After", "Requires", "Wants"] {
            assert_eq!(values(STOP_SERVICE, key), Vec::<String>::new(), "{key}");
        }
        // One start too many in the interval fails the path unit for good. The interval is over
        // before the timer comes, which would be refused as well.
        assert!(has(STOP_SERVICE, "StartLimitIntervalSec=10s") && has(STOP_SERVICE, "StartLimitBurst=30"));
        assert_eq!(values(STOP_PATH, "WantedBy"), ["paths.target"]);
    }

    #[test]
    fn the_timers_run_once_a_minute() {
        assert_eq!(HEALTH_PERIOD_SECS, 60, "the panel counts on a health.json of every minute");
        for name in [STOP_TIMER, HEALTH_TIMER] {
            for line in ["OnBootSec=1min", "OnUnitActiveSec=1min", "AccuracySec=10s", "WantedBy=timers.target"] {
                assert!(has(name, line), "{name}: {line}");
            }
        }
    }

    // A unit that is up already is left alone by a start.
    #[test]
    fn the_health_check_starts_again_what_is_down() {
        assert!(super::super::WATCHES.contains(&WAKE_PATH), "a server has it whether addons v3 are on or not");
        let others: Vec<&str> = ENABLED.into_iter().filter(|name| *name != HEALTH_TIMER).chain([WAKE_PATH]).collect();
        assert_eq!(values(HEALTH_SERVICE, "Wants"), others);
        assert_eq!(values(HEALTH_SERVICE, "After"), ["docker.service"], "it waits for none of them");
    }
}
