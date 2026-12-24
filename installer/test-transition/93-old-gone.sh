#!/bin/sh
# C12: the containers of before, the file with their tokens, their network and ufw's door to it go. What of it
# fails holds up nothing, and the next mikan addon apply, which the panel asks for, does it.

compose=/opt/mikan/addons/compose.yml
network=$tmp/docker/networks/mikan-addons

# all_gone: nothing of the addons of before is left, and the move is over.
all_gone() {
  [ -z "$(ls "$tmp/docker/legacy")" ] || die 'a container of before runs still'
  [ ! -e "$compose" ] || die 'the file with the tokens is there'
  [ ! -e "$network" ] || die 'the network is there'
  moved
}
moved() {
  phase moved
  [ -e "$tmp/docker/addons/yookassa/running" ] || die 'yookassa does not run'
}

say 'all of it goes, and the door closes'
waiting_server yookassa shop-bot
mkdir -p "$tmp/ufw"
: >"$tmp/ufw/active"
echo '172.18.0.1 41890/tcp on mikan-addons ALLOW       Anywhere                   # mikan-addons' >"$tmp/ufw/rules"
mikan update --stop-addons || die 'the update failed'
told ok
all_gone
in_order '^docker compose -p mikan-addons .* down --remove-orphans$' '^docker network rm mikan-addons$'
last '^ufw --force delete allow in on mikan-addons to 172.18.0.1 port 41890 proto tcp$' >/dev/null

say 'somebody else has a container on the network'
waiting_server yookassa shop-bot
sed -i 's/"Containers":{}/"Containers":{"1":{"Name":"theirs","IPv4Address":"172.18.0.9\/16"}}/' "$network"
mikan update --stop-addons || die 'the update failed'
told ok
[ -e "$network" ] || die 'the network of others is gone'
never '^docker network rm mikan-addons$'
grep -q 'others are on it: theirs' "$tmp/output" || die 'the admin is not told why the network stays'
moved

for step in '^docker compose -p mikan-addons .* down ' '^docker network rm mikan-addons$'; do
  say "Docker fails: $step"
  waiting_server yookassa shop-bot
  echo "$step" >"$tmp/fail-on"
  mikan update --stop-addons || die 'the update failed'
  told ok 'what is left of the addons of before v3 could not be taken away'
  phase changing
  [ -e "$tmp/docker/addons/yookassa/running" ] || die 'yookassa waits for it'
  rm "$tmp/fail-on"
  mikan addon apply || die 'mikan addon apply fails'
  all_gone

  say "mikan is killed: $step"
  waiting_server yookassa shop-bot
  after_stop "$step" 'kill -9 "$MIKAN_PID"; exit 1'
  if mikan update --stop-addons; then die 'the update must end there'; fi
  done_after_stop
  mikan addon apply || die 'mikan addon apply fails'
  all_gone
done
