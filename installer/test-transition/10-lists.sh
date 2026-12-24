#!/bin/sh
# C2: where it is not known what the move would do with the addons, the update has not begun: the panel from
# before runs on, and the reason is on its card. Every try after the first is of the command of v3.

catalog=$tmp/www/github.com/getmikan/marketplace/releases/latest/download

# unknown WORDS: the update fails with them, before a backup and before the panel stops.
unknown() {
  keep_server
  if mikan update; then die "the update must fail: $1"; fi
  same_server "$1"
  told failed 'what becomes of the addons is not known'
  never ' panel database backup '
  never ' stop panel$'
}

say 'the catalog of v3 addons is not there'
old_server yookassa
publish "$NEW"
unknown 'is not published yet'

say 'the catalog is signed by another key'
publish_catalog getmikan/yookassa=3.0.0
cp -p "$catalog/index.v3.json.sig" "$tmp/kept.sig"
cp "$catalog/timestamp.v3.json.sig" "$catalog/index.v3.json.sig"
unknown signature
cp "$tmp/kept.sig" "$catalog/index.v3.json.sig"

say 'the database does not answer'
echo 'exec -T postgres psql$' >"$tmp/fail-on"
unknown 'ask PostgreSQL about the addons'
rm "$tmp/fail-on"
echo 'psql: oops' >"$tmp/facts"
unknown 'not in its form'
rm "$tmp/facts"

say 'the database does not start'
echo exited >"$tmp/docker/services/postgres"
echo '^docker .* up -d --wait .* postgres$' >"$tmp/fail-on"
keep_server
if mikan update; then die 'the update must fail'; fi
same_server 'start the database, which knows what the addons are'
rm "$tmp/fail-on"

say 'the state of the addons does not read'
cp -p "$root_state" "$tmp/kept.json"
echo '{' >"$root_state"
unknown 'addons/state.json is malformed'
cp -p "$tmp/kept.json" "$root_state"

say 'nothing is in the way any more'
mikan update || die 'the update failed'
runs_panel "$NEW"
told ok

say 'a server without addons does not ask for the catalog'
old_server
publish "$NEW"
mikan update || die 'the update failed'
runs_panel "$NEW"
