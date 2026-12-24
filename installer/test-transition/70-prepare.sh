#!/bin/sh
# C7: with the panel stopped addons v3 go on and the panel gets the plan. Whichever step of it fails, the
# panel from before runs again and nothing is left of what was made; the next try makes all of it.

prepared='the update could not prepare the database; mikan 0.5.3.1 runs again; this server waits for the move to v3: run mikan update'

# returned: the update has failed, and the server is what it was.
returned() {
  done_after_stop
  same_server "$prepared"
  phase returned
  no_way_back
  never ' panel database migrate$'
  [ ! -e "$tmp/docker/services/egress" ] || die 'the egress proxy is there'
  [ ! -e "$panel/v3" ] || die 'the panel from before has the plan'
  [ ! -s "$tmp/ufw/rules" ] || [ "$(cat "$tmp/ufw/rules")" = '22/tcp                     ALLOW       Anywhere' ] ||
    die "ufw has other rules: $(cat "$tmp/ufw/rules")"
}

waiting_server yookassa telegram
mkdir -p "$tmp/ufw"
: >"$tmp/ufw/active"
echo '22/tcp                     ALLOW       Anywhere' >"$tmp/ufw/rules"
while read -r pattern; do
  say "it fails: $pattern"
  keep_server
  after_stop "$pattern" 'exit 1'
  if mikan update; then die 'the update must fail'; fi
  returned
done <<'STEPS'
^docker info --format {{json .SecurityOptions}}$
^docker network ls
^nft -s -t list ruleset$
^nft: table .* {$
^docker network create
^systemctl enable --now mikan-addon
^docker .* up -d --no-deps egress$
STEPS

say 'the database does not start on the new files'
keep_server
# The backup of the stopped panel has asked for it as well, before anything was made.
after_stop ' up -d --no-deps egress$' 'echo "^docker .* up -d --wait .* postgres$" >"$TEST_STATE/fail-on"'
if mikan update; then die 'the update must fail'; fi
returned

say 'compose.yaml cannot be written'
keep_server
rm -f /opt/mikan/compose.yaml.old
mkdir /opt/mikan/compose.yaml.old
after_stop ' stop panel$' 'exit 0'
if mikan update; then die 'the update must fail'; fi
returned
rmdir /opt/mikan/compose.yaml.old

say 'the panel cannot be given the plan'
keep_server
mv "$panel" "$data/moved"
ln -s moved "$panel"
after_stop ' stop panel$' 'exit 0'
if mikan update; then die 'the update must fail'; fi
returned
rm "$panel"
mv "$data/moved" "$panel"

say 'what was made does not go, and the panel from before runs all the same'
keep_server
after_stop '^systemctl enable --now mikan-addon' 'echo "^docker network rm mikan-addons-v3$" >"$TEST_STATE/fail-on"; exit 1'
if mikan update; then die 'the update must fail'; fi
done_after_stop
runs_panel "$OLD"
same_files
told failed "$prepared"
told failed 'what was made for addons v3 is not all taken away'
phase returned

say 'a second Ctrl+C while the panel comes back'
waiting_server yookassa telegram
after_stop '^docker network create ' 'echo " up -d$" >"$TEST_STATE/then-at"
echo "kill -INT \$MIKAN_PID \$PPID; : >\"\$TEST_STATE/twice\"" >"$TEST_STATE/then"
exit 1'
if mikan update; then die 'the update must fail'; fi
[ -e "$tmp/twice" ] || die 'the second Ctrl+C has ended the way back'
returned

say 'what the panel from before has put where the one of v3 looks is gone'
echo "root's" >"$tmp/kept"
mkdir -p "$panel/v3/ui"
for name in plan.json status.json want.json ui/page.js; do echo planted >"$panel/v3/$name"; done
ln -s "$tmp/kept" "$panel/v3/health.json"
after_stop ' panel database migrate$' 'cp -R /opt/mikan/data/panel/addons/v3 "$TEST_STATE/given"'
mikan update || die 'the update failed'
done_after_stop
runs_panel "$NEW"
told ok
# The marks of the stops are this host's: it writes them with the tables.
[ "$(ls "$tmp/given")" = "$(printf 'plan\nplan.json\nstops.json')" ] || die "the panel finds more than the plan: $(ls "$tmp/given")"
[ "$(field "$tmp/given/plan.json" id)" = "$(field /opt/mikan/addons/v3/plan.json id)" ] || die 'the panel has another plan'
field "$tmp/given/plan.json" host_features | grep -q '"addons-v3"' || die 'the panel is not told what this host can do'
[ "$(cat "$tmp/kept")" = "root's" ] || die 'something was written through a link'

say 'the port the processes of the admin know stays'
[ "$(field /opt/mikan/config.json MIKAN_ADDONS_PORT)" = "$(python3 -c 'import json; print(json.load(open("'"$here"'/../testdata/addons-v3/migrate/transition/state-v2.json"))["panel_api"].split(":")[1])')" ] ||
  die 'the panel listens at another port'
