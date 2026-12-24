#!/bin/sh
# C10: nothing of the addons of before changes until the panel of v3 has marked the move as done, and then
# each has what the mark says of it. An addon that does not go over holds up no other.

# records ENTRIES: the state has these entries of protocols 1 and 2, each <iid>:<status>:<reason>, and no
# other; no token of theirs is left on the server but in the archives.
records() {
  expected=$1
  for state in "$root_state" "$panel/state.json"; do
    found=$(python3 -c '
import json, sys
entries = json.load(open(sys.argv[1]))["adapters"].items()
print(*sorted(":".join((iid, entry["status"], entry["reason"])) for iid, entry in entries))' "$state")
    [ "$found" = "$expected" ] || die "$state has the entries '$found' and not '$expected'"
  done
  for letter in a b c d e f g h; do
    token=$(printf "%048d" 0 | tr 0 "$letter")
    ! grep -rqF "$token" /opt/mikan/addons "$panel" || die "a token of before is there still: $(grep -rlF "$token" /opt/mikan/addons "$panel")"
  done
}

# up ID: its container of v3 runs, and the state says so.
up() {
  [ -e "$tmp/docker/addons/$1/running" ] || die "$1 does not run"
  is running "$root_state" installs "$1" status
}

say 'the panel takes its time'
waiting_server yookassa telegram shop-bot crm
: >"$tmp/panel/hold"
mikan update --stop-addons &
update=$!
tries=1200
until grep -q 'waiting for it' "$tmp/output"; do
  tries=$((tries - 1))
  [ "$tries" -gt 0 ] || die 'the update does not come to wait for the panel'
  sleep 0.05
done
states_of_server | diff "$tmp/states-before" - >&2 || die 'the state has changed before the mark'
[ "$(ls "$tmp/docker/legacy")" = "$(printf 'shop-bot\ntelegram\nyookassa')" ] || die 'a container of before is gone before the mark'
never '^docker compose -p mikan-addons'
told ok
rm "$tmp/panel/hold"
wait "$update" || die 'the update failed'
runs_panel "$NEW"
told ok
[ -z "$(field "$data/update/status.json" error)" ] || die 'the card has a warning'
records 'crm:stopped:protocol_removed shop-bot:stopped:protocol_removed'
up yookassa
up telegram

say 'one does not go over, and one waits for the admin'
waiting_server yookassa cryptobot telegram
publish_catalog getmikan/yookassa=3.0.0 getmikan/cryptobot=3.0.0 getmikan/telegram=3.0.0
printf 'cryptobot failed secret_not_declared\ntelegram pending_consent\n' >"$tmp/panel/outcomes"
mikan update || die 'the update failed'
told ok 'cryptobot has not moved to v3 yet (secret_not_declared)'
told ok 'telegram has moved to v3 and waits for you to approve it, on its page in the panel: /addons/installed/telegram'
records 'cryptobot:stopped:protocol_removed'
up yookassa
[ -z "$(ls "$tmp/docker/legacy")" ] || die 'a container of before runs still'
[ ! -e "$tmp/docker/addons/telegram" ] || die 'the bot runs without the word of the admin'
