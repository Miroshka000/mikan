#!/bin/sh
# C9: the database is of v3, and its panel does not come up. There is no way back, so the panel stands, and
# the next update goes on from there, whoever starts it.

say 'the archive of the panel from before is there however often the update is tried'
waiting_server yookassa
after_stop ' stop panel$' 'echo " up -d panel$" >"$TEST_STATE/fail-on"'
if mikan update; then die 'the update must fail'; fi
rm -f "$tmp/on-command"
kept=$(ls /opt/mikan/backups)
[ "$(echo "$kept" | wc -l)" = 1 ] || die "one archive is to go back by: $kept"
for _ in 1 2 3 4 5 6; do
  if mikan update; then die 'the update must fail'; fi
done
[ -e "/opt/mikan/backups/$kept" ] || die "the archive of before v3 is gone, of what is left: $(ls /opt/mikan/backups)"
rm "$tmp/fail-on"
mikan update || die 'the update does not go on'
runs_panel "$NEW"

for asks in 'mikan update' press_update nightly_update; do
  say "the panel of v3 does not start, then $asks"
  waiting_server yookassa shop-bot
  policy true beta
  after_stop ' up -d panel$' 'exit 1'
  if mikan update --stop-addons; then die 'the update must fail'; fi
  done_after_stop
  [ "$(cat "$tmp/docker/services/panel")" = exited ] || die 'a panel runs'
  is "$NEW" /opt/mikan/config.json MIKAN_VERSION
  told failed 'there is no way back: run mikan update again'
  if field "$data/update/status.json" error | grep -q 'nothing was changed'; then die 'the panel is told that nothing was changed'; fi
  phase changing
  no_way_back
  given=$(field /opt/mikan/addons/v3/plan.json id)
  forget_trace
  $asks || die 'the update does not go on'
  runs_panel "$NEW"
  told ok
  is "$given" /opt/mikan/addons/v3/plan.json id
  never ' panel database restore '
done
