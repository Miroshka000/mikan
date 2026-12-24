#!/bin/sh
# From a release from before to v3, as it goes when nothing is in the way.

say 'the admin updates a server without addons'
old_server
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
mikan update || die 'the update failed'
runs_panel "$NEW"
runs_command "$NEW"
told ok
grep -qx "schema $new_schema" "$tmp/docker/database" || die 'the database is not that of v3'
grep -q 'live users, payment77' "$tmp/docker/database" || die 'the data are gone'
[ "$(first '^docker .* panel database backup ')" -lt "$(first '^docker .* stop panel$')" ] || die 'the panel stops before there is a backup'
in_order '^docker .* stop panel$' '^docker .* panel database migrate$'
