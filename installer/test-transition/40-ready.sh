#!/bin/sh
# C4: what can fail with nothing changed yet does so before the first backup: what addons v3 need of the
# server, the room, the images of the addons, what they say is in them, and the plan.

yookassa=ghcr.io/getmikan/adapter-yookassa
bot=ghcr.io/getmikan/tool-telegram

# waits: a server whose addons go over, with the command of v3, as a try before has left it.
waits() {
  old_server yookassa telegram
  publish "$NEW"
  publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
  install -m 755 "$stand/installers/$NEW/mikan" "$command"
  keep_server
}

# before_the_plan: notes every command that changes the server or its data while this host has no plan, and
# the panel's copy of one while the panel from before may still run.
before_the_plan() {
  rm -f "$tmp/too-early"
  cat >"$tmp/on-command" <<'NOTE'
#!/bin/sh
case "$1" in
  *' up '*' postgres') ;;
  *' stop panel' | *' up '* | *' panel database '*) [ -e /opt/mikan/addons/v3/plan.json ] || echo "no plan: $1" >>"$TEST_STATE/too-early" ;;
esac
case "$1" in
  *' stop panel' | *' panel database backup '*)
    [ ! -e /opt/mikan/data/panel/addons/v3/plan.json ] || echo "the panel has a plan: $1" >>"$TEST_STATE/too-early" ;;
esac
NOTE
  chmod +x "$tmp/on-command"
}

# refused WORDS: the update ends with these on the card, and the server is what it was.
refused() {
  if mikan update; then die "it must fail: $1"; fi
  same_server "nothing was changed: $1"
  never ' stop panel$'
  never ' panel database '
  [ ! -e /opt/mikan/addons/v3/plan.json ] || die 'there is a plan'
  : >"$tmp/fail-on"
  rm -f "$tmp/self-check"
}

# says ANSWER WORDS: the image of the first addon says this of itself, and the update is refused for it.
says() {
  keep_server
  echo "$1" >"$tmp/self-check"
  refused "getmikan/yookassa 3.0.0: $2"
}

plan() { field /opt/mikan/addons/v3/plan.json "$@"; }

say 'all is here before the panel stops'
waits
before_the_plan
mikan update || die 'the update failed'
[ ! -e "$tmp/too-early" ] || die "$(cat "$tmp/too-early")"
runs_panel "$NEW"
[ "$(first "^docker manifest inspect $bot@sha256:")" -lt "$(first '^docker pull --quiet ')" ] || die 'an image is pulled before the sizes of all are known'
for image in "$yookassa" "$bot"; do
  in_order "^docker pull --quiet $image@sha256:" "^docker run .*--network none .* $image@sha256:.* --mikan-self-check\$"
  in_order " $image@sha256:.* --mikan-self-check\$" ' panel database backup '
done
[ "$(plan release) $(plan from_release) $(plan basis) $(plan ack)" = "$NEW $OLD update none" ] || die 'the plan is of another update'
[ "$(plan old_bridge subnet)" = 172.18.0.0/16 ] || die 'the plan does not have the network of protocol 2'
rm -f "$tmp/on-command"

say 'an image that is not to be had'
waits
echo "docker manifest inspect $bot" >"$tmp/fail-on"
refused 'getmikan/telegram 3.0.0: the size of the image is not known: '
never '^docker pull --quiet '
keep_server
echo "docker pull --quiet $yookassa" >"$tmp/fail-on"
refused 'getmikan/yookassa 3.0.0: '

say 'an image that is not what was signed for'
keep_server
echo 'mikan-self-check' >"$tmp/fail-on"
refused 'getmikan/yookassa 3.0.0: the image does not say what is in it'
says '{"ref":"getmikan/other","version":"3.0.0","addon_api":">=3.0 <4"}' 'its image has the ref "getmikan/other"'
says '{"ref":"getmikan/yookassa","version":"2.9.0","addon_api":">=3.0 <4"}' 'its image has the version "2.9.0"'
says ready 'what the image says is in it does not read'

say 'room for one archive is no room for the two of the update'
keep_server
free=$(($(stat -f -c '%a * %S' /opt/mikan)))
truncate -s "$((free / 3 * 2))" "$data/movie"
refused 'not enough free disk: '
rm "$data/movie"

say 'a plan that cannot be written'
keep_server
mkdir -p "$tmp/elsewhere" /opt/mikan/addons/v3
ln -s "$tmp/elsewhere" /opt/mikan/addons/v3/plan
refused 'the plan of the move could not be written: '
[ -z "$(ls -A "$tmp/elsewhere")" ] || die 'something was written through the link'
rm /opt/mikan/addons/v3/plan

say 'the kernel makes no table'
keep_server
echo '^nft -f -$' >"$tmp/fail-on"
refused 'addons of this server go over to v3, and none would run on it: '

say 'once nothing is in the way the update goes on'
mikan update || die 'the update failed'
runs_panel "$NEW"
told ok

say 'the command nft is installed, and its service stays as it is'
waits
without_nft
mikan update || die 'the update failed'
runs_panel "$NEW"
in_order '^apt-get install -y --no-install-recommends nftables$' ' panel database backup '
never '^systemctl .*nftables'

say 'a server without addons is updated whatever its kernel is'
old_server
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
echo '^nft -f -$' >"$tmp/fail-on"
mikan update || die 'the update failed'
runs_panel "$NEW"
told ok
nothing_of_v3
: >"$tmp/fail-on"
