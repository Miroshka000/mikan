#!/bin/sh
# C11: the addons of v3 start once those of before are gone, all in one update. One that does not start is
# told by its name, and is no failure of the update.

say 'the old ones go first'
waiting_server yookassa telegram
mikan update || die 'the update failed'
told ok
in_order '^docker compose -p mikan-addons .* down --remove-orphans$' '^docker compose -p mikan-addons-v3 .* up '
for id in yookassa telegram; do
  [ -e "$tmp/docker/addons/$id/running" ] || die "$id does not run"
  is 1 "$root_state" installs "$id" epoch
done
field "$root_state" host_features | grep -q '"addons-v3"' || die 'the panel is not told what the host can do'

say 'once more, and nothing of the move is done again'
forget_trace
mikan addon apply || die 'mikan addon apply fails'
never '^docker compose -p mikan-addons'
never '^docker network'

say 'one that does not start'
waiting_server yookassa telegram
mv "$tmp/on-up" "$tmp/on-up-kept"
printf '#!/bin/sh\n[ "$1" != yookassa ] || exit 1\nexec "%s" "$1"\n' "$tmp/on-up-kept" >"$tmp/on-up"
chmod +x "$tmp/on-up"
mikan update || die 'the update failed'
runs_panel "$NEW"
told ok 'yookassa has moved to v3 and has not started'
[ -e "$tmp/docker/addons/telegram/running" ] || die 'the other one does not run'
mv "$tmp/on-up-kept" "$tmp/on-up"
