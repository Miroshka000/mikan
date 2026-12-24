#!/bin/sh
# C8: the database moves whole or not at all. Before that the panel from before comes back; after it there is no
# way back, whatever the answer was. An update that was killed is ended by the next one, which asks nobody.

# killed_at PATTERN: a server whose update was killed at that command, some of its addons to be stopped. Docker
# carries the command out all the same, but for the migration and the start of the panel.
killed_at() {
  waiting_server yookassa shop-bot
  policy true beta
  after_stop "$1" 'kill -9 "$MIKAN_PID"
case "$1" in *" panel database migrate" | *" up -d panel") exit 1 ;; esac'
  if mikan update --stop-addons; then die "it is not killed at: $1"; fi
  done_after_stop
  forget_trace
}

say 'the migration fails'
waiting_server yookassa telegram
after_stop ' panel database migrate$' 'exit 1'
if mikan update; then die 'the update must fail'; fi
done_after_stop
same_server 'mikan 0.5.3.1 runs again'
told failed 'this server waits for the move to v3: run mikan update'
phase returned
no_way_back

# The end of docker compose run does not end its container.
goes_on='echo mikan-database-7-20261201100000 >"$TEST_STATE/docker/at-work"'

say 'Ctrl+C ends the client of the migration, and the panel from before does not wait for the rest of it'
keep_server
after_stop ' panel database migrate$' "$goes_on; exit 1"
if mikan update; then die 'the update must fail'; fi
done_after_stop
same_server 'mikan 0.5.3.1 runs again'
phase returned

say 'its answer is lost once the database has moved'
moved="sed -i 's/^schema .*/schema $new_schema/' \"\$TEST_STATE/docker/database\"; exit 1"
keep_server
after_stop ' panel database migrate$' "$moved"
if mikan update; then die 'the update must fail'; fi
done_after_stop
[ "$(cat "$tmp/docker/services/panel")" = exited ] || die 'a panel runs'
[ "$(cat "$tmp/docker/panel-image")" = "$(reference "$OLD")" ] || die 'the panel is another one'
never ' up -d$'
grep -q 'live users, payment77' "$tmp/docker/database" || die 'the data are gone'
told failed 'there is no way back: run mikan update again'
phase changing
mikan update || die 'the next update failed'
runs_panel "$NEW"

while read -r pattern; do
  say "killed at: $pattern"
  killed_at "$pattern"
  nightly_update || die 'the timer does not end it'
  runs_panel "$NEW"
  told ok
  no_way_back
  killed_at "$pattern"
  after_stop ' panel database migrate$' 'exit 1'
  if nightly_update; then die 'the update must fail'; fi
  done_after_stop
  same_server 'mikan 0.5.3.1 runs again'
  phase returned
  no_way_back
done <<'STEPS'
 stop panel$
 panel database backup
^nft: table .* {$
^docker network create
^systemctl enable --now mikan-addon
^docker .* up -d --no-deps egress$
^docker .* up -d --wait .* postgres$
 panel database migrate$
STEPS

say 'the migration of a killed update is at work still'
waiting_server yookassa telegram
policy true beta
after_stop ' panel database migrate$' "$goes_on; kill -9 \"\$MIKAN_PID\"; exit 1"
if mikan update; then die 'it is not killed'; fi
done_after_stop
nightly_update || die 'the timer does not end it'
grep -q 'was cut short: putting mikan 0.5.3.1 back first' "$tmp/output" || die 'nothing is put back'
runs_panel "$NEW"
told ok

say 'the mikan that has handed the update over is killed, and nobody begins another before this one is done'
old_server yookassa
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
after_stop ' panel database migrate$' 'kill -9 "$(sed -n "s/^PPid:[[:space:]]*//p" "/proc/$MIKAN_PID/status")"
sleep 3'
if mikan update; then die 'it is not killed'; fi
mikan update || die 'the update after it failed'
grep -q 'waiting for it to finish' "$tmp/output" || die "two updates at once: $(cat "$tmp/output")"
done_after_stop
[ "$(grep -c ' panel database migrate$' "$tmp/trace")" = 1 ] || die 'the database has moved twice'
runs_panel "$NEW"
told ok

say 'nothing but mikan update starts a server between two versions'
killed_at ' panel database migrate$'
for command_of in restart 'support-access off' 'addon v3 off'; do
  # shellcheck disable=SC2086 # a command is of a few words
  if mikan $command_of; then die "mikan $command_of is done"; fi
  grep -q 'was cut short.*run mikan update' "$tmp/output" || die "mikan $command_of does not say what to do: $(cat "$tmp/output")"
done
never ' up -d'
mikan status || die 'mikan status fails'
grep -q 'Note: .* was cut short.*run mikan update' "$tmp/output" || die 'mikan status does not say what to do'
[ "$(schema_now)" = "$old_schema" ] || die 'the database has moved'
nightly_update || die 'the timer does not end it'
runs_panel "$NEW"

say 'the update after a killed one does not get far, and the panel from before runs'
killed_at ' panel database migrate$'
echo '^docker pull --quiet ' >"$tmp/fail-on"
: >"$tmp/docker/images"
if nightly_update; then die 'the update must fail'; fi
same_server
phase changing
no_way_back
rm "$tmp/fail-on"
nightly_update || die 'what was confirmed is asked about again'
runs_panel "$NEW"

say 'one more addon would stop'
killed_at ' panel database migrate$'
publish_catalog getmikan/telegram=3.0.0
nightly_update || die 'a night that is left out is no failure'
same_server 'the update that was cut short is to be confirmed anew'

say 'killed once the database has moved'
killed_at ' up -d panel$'
echo kept >"$panel/v3/kept"
after_stop ' up -d panel$' 'exit 1'
if nightly_update; then die 'the update must fail'; fi
done_after_stop
never "$(reference "$OLD")"
runs_panel "$NEW"
[ "$(cat "$panel/v3/kept")" = kept ] || die 'what the panel of v3 keeps is gone'
nightly_update || die 'the next one does not end it'
runs_panel "$NEW"
[ -e "$panel/v3/kept" ] || die 'what the panel of v3 keeps is gone'
