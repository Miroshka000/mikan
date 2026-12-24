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
