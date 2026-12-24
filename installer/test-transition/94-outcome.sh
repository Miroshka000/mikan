#!/bin/sh
# C14: how the update ends, on the card of the panel, and what the command of before does once the one of v3
# has ended: nothing.

say 'a request of the panel of before'
old_server yookassa telegram
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
mkdir "$panel/requests"
# shellcheck disable=SC2016 # the script is of the stand-in
after_stop ' stop panel$' 'echo "{\"action\":\"remove\",\"id\":\"yookassa\",\"at\":\"x\"}" >/opt/mikan/data/panel/addons/requests/0000000001-yookassa.json'
press_update "$NEW" || die 'the update failed'
done_after_stop
[ -z "$(ls -A "$panel/requests")" ] || die 'a request is left for the command of before'
runs_command "$NEW"
runs_panel "$NEW"
told ok
[ -z "$(field "$data/update/status.json" error)" ] || die 'the card has a warning'
cmp "$root_state" "$panel/state.json" || die 'the two copies of the state are not one'
is "$NEW" "$root_state" host_version
is '{}' "$root_state" adapters
is none "$root_state" panel_api
for id in yookassa telegram; do is running "$root_state" installs "$id" status; done

say 'several things to know are one line'
old_server yookassa cryptobot telegram
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0 getmikan/cryptobot=3.0.0 getmikan/telegram=3.0.0
printf '%s\n' 'cryptobot failed catalog_stale' 'yookassa failed secret_not_declared' >"$tmp/panel/outcomes"
press_update "$NEW" || die 'the update failed'
told ok 'cryptobot has not moved to v3 yet (catalog_stale)'
told ok 'yookassa has not moved to v3 yet (secret_not_declared)'
[ "$(field "$data/update/status.json" error | wc -l)" = 1 ] || die 'the card has more than a line'
