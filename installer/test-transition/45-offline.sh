#!/bin/sh
# A server that does not reach ghcr.io: the images come from archives, that of the addon with mikan addon load
# and that of the panel with the update, and Docker's older image store knows the addon's by its ID alone.

config=sha256:$(printf 'the config of yookassa' | sha256sum | cut -d' ' -f1)
archived=$image:$NEW

waiting_server yookassa shop-bot
digest=sha256:$(printf 'getmikan/yookassa 3.0.0' | sha256sum | cut -d' ' -f1)
printf '{"%s":"%s"}' "$digest" "$config" >/opt/mikan/addons/loaded.json
chmod 600 /opt/mikan/addons/loaded.json
echo "$config" >>"$tmp/docker/images"
echo '{"ref":"getmikan/yookassa","version":"3.0.0","addon_api":">=3.0 <4"}' >"$tmp/self-check"
echo "$archived" >"$tmp/mikan.tar"
echo "$archived $NEW $new_schema" >>"$tmp/releases"
echo '^docker \(pull\|manifest inspect\) .*ghcr\.io/' >"$tmp/fail-on"

say 'the update goes by the archive'
mikan update --image-tar "$tmp/mikan.tar" --stop-addons || die 'the update failed'
told ok
is "$NEW" /opt/mikan/config.json MIKAN_VERSION
is "$archived" /opt/mikan/config.json MIKAN_IMAGE
phase moved
[ -e "$tmp/docker/addons/yookassa/running" ] || die 'yookassa does not run'
is "$config" /opt/mikan/addons/v3/compose.json services yookassa image
never '^docker pull .*ghcr\.io/'
