#!/bin/sh
# Tests of the host of addons v3 as an admin, the units and the panel run it: the real command on a
# server of stand-ins (test-lib/fakes.sh). Run ONLY inside a disposable Linux container or on a CI
# runner; no real Docker, nftables or systemd is asked for anything.
set -eu
[ "${MIKAN_INSTALLER_TEST:-}" = 1 ] || { echo 'Set MIKAN_INSTALLER_TEST=1 inside a disposable container' >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo 'Run as root: the host takes its lock in /run' >&2; exit 1; }
for there in /opt/mikan /run/mikan-addons /usr/local/bin/mikan; do
  [ ! -e "$there" ] || { echo "$there already exists; refusing to touch it" >&2; exit 1; }
done
bin=$(realpath "${1:-target/debug/mikan}")
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
# The mark of a server with systemd; a container has none.
made_systemd=''
[ -d /run/systemd/system ] || { mkdir -p /run/systemd/system; made_systemd=1; }
clean_up() {
  rm -rf "${tmp:?}" /opt/mikan /run/mikan-addons /run/mikan-addons-net.lock
  rm -f /etc/systemd/system/mikan-addon-*.* /etc/systemd/system/mikan-addons-*.*
  [ ! "$made_systemd" ] || rmdir /run/systemd/system
}
trap clean_up EXIT
trap 'exit 1' INT TERM

# shellcheck source=test-lib/fakes.sh
. "$here/test-lib/fakes.sh"
fakes_install "$tmp"

panel=/opt/mikan/data/panel/addons
root_state=/opt/mikan/addons/state.json
all_features='["addons-v3", "bridge-subnet", "nft", "stop", "uid", "egress"]'

say() { echo "== $*"; }
die() {
  echo "FAILED: $*" >&2
  echo '-- the last commands:' >&2
  tail -n 25 "$tmp/trace" >&2
  echo '-- what mikan said:' >&2
  tail -n 25 "$tmp/output" >&2
  exit 1
}

# mikan COMMAND...: what it says goes to the output of the scenario.
mikan() { fakes_run "$bin" "$@" >>"$tmp/output" 2>&1; }

now() { date +%s%3N; }

# field FILE KEY...: the value there, none when it is not.
field() {
  python3 -c '
import json, sys
value = json.load(open(sys.argv[1]))
for key in sys.argv[2:]:
    value = value.get(key) if isinstance(value, dict) else None
print("none" if value is None else json.dumps(value) if isinstance(value, (bool, dict, list)) else value)' "$@"
}

# is EXPECTED FILE KEY...: the value there is this one.
is() {
  expected=$1
  shift
  found=$(field "$@") || die "$1 does not read"
  [ "$found" = "$expected" ] || die "$* is $found, not $expected"
}

# in_state EXPECTED KEY...: the same of the state, in root's copy and in the panel's.
in_state() {
  expected_state=$1
  shift
  is "$expected_state" "$root_state" "$@"
  is "$expected_state" "$panel/state.json" "$@"
}

runs() { [ -e "$tmp/docker/addons/$1/running" ]; }

# rests IID: its container does not run, and Docker does not start it again by itself.
rests() {
  ! runs "$1" || die "$1 runs"
  [ ! -d "$tmp/docker/addons/$1" ] || [ "$(cat "$tmp/docker/addons/$1/restart")" = no ] || die "Docker starts $1 again"
}

# first PATTERN, last PATTERN: the line of the trace that has it; the check fails when none does.
first() { grep -n -m 1 -- "$1" "$tmp/trace" | cut -d: -f1 | grep . || die "no command has: $1"; }
last() { grep -n -- "$1" "$tmp/trace" | tail -n 1 | cut -d: -f1 | grep . || die "no command has: $1"; }

# in_order PATTERN PATTERN: every command that has the first came before any that has the second.
in_order() {
  before=$(last "$1")
  after=$(first "$2")
  [ "$before" -lt "$after" ] || die "'$1' (line $before) is to come before '$2' (line $after)"
}

never() { ! grep -q -- "$1" "$tmp/trace" || die "a command has: $1"; }

forget_trace() {
  cat "$tmp/trace" >>"$tmp/trace-before"
  : >"$tmp/trace"
}

# The panel and an addon that is well, at the moment Docker starts its container: the panel has read
# the new epoch in the state, the addon its token, and they have shaken hands. What the host is to
# have done by then is looked at here, on every start of every scenario.
cat >"$tmp/on-up" <<'ON_UP'
#!/usr/bin/env python3
import hashlib, json, os, sys, time

iid, stand = sys.argv[1], os.environ["TEST_STATE"]


def refuse(why):
    with open(stand + "/unexpected", "a") as unexpected:
        unexpected.write(f"the container of {iid} is started, and {why}\n")
    sys.exit(why)


def installs(path):
    return json.load(open(path))["installs"].get(iid, {})


entry = installs("/opt/mikan/data/panel/addons/state.json")
service = json.load(open("/opt/mikan/addons/v3/compose.json"))["services"][iid]
if entry != installs("/opt/mikan/addons/state.json"):
    refuse("the two copies of the state are not one")
if str(entry.get("epoch")) != service["labels"]["mikan.epoch"]:
    refuse(f"the state has the epoch {entry.get('epoch')} and not that of the container")
files = {"bootstrap": "bootstrap_sha256", "bot_token": "bot_token_sha256"}
for name, sha256 in files.items():
    path = f"/run/mikan-addons/{iid}/{name}"
    token = open(path, "rb").read() if os.path.exists(path) else None
    if (token and hashlib.sha256(token).hexdigest()) != (entry.get(sha256) or None):
        refuse(f"its {name} is not the one of the state")
tables = {"inet mikan_addons", "bridge mikan_addons", "inet mikan_egress", "inet mikan_addons_stop"}
if missing := tables - set(os.listdir(stand + "/nft/tables")):
    refuse(f"there is no table {missing}")

# A scenario holds the start up for as long as hold-up is there.
if os.path.exists(stand + "/hold-up"):
    open(stand + "/held-up", "w").close()
    until = time.monotonic() + 60
    while os.path.exists(stand + "/hold-up") and time.monotonic() < until:
        time.sleep(0.05)

shake = {"format": 1, "at": int(time.time() * 1000), **{key: entry[key] for key in ("epoch", "digest", "manifest_sha256")}}
place = f"/opt/mikan/data/panel/addons/v3/handshakes/{iid}.json"
os.makedirs(os.path.dirname(place), exist_ok=True)
with open(place + ".tmp", "w") as file:
    json.dump(shake, file)
os.rename(place + ".tmp", place)
ON_UP
chmod +x "$tmp/on-up"

# want IID[=LIFT]...: the panel's snapshot of the admin's own builds, all of them to run. The addon
# crm holds the bot.
want() {
  python3 - "$panel/v3" "$@" <<'WANT'
import hashlib, json, os, sys, time

place, installs = sys.argv[1], {}
for arg in sys.argv[2:]:
    iid, _, lift = arg.partition("=")
    digest = "sha256:" + hashlib.sha256(iid.encode()).hexdigest()
    runtime = {"type": "container", "image": f"registry.test/{iid}", "digest": digest}
    manifest = json.dumps({"manifest": 3, "ref": f"local/{iid}", "version": "1.0.0", "runtime": runtime}).encode()
    sha256 = hashlib.sha256(manifest).hexdigest()
    with open(f"{place}/manifests/{sha256}", "wb") as file:
        file.write(manifest)
    installs[iid] = {
        "ref": f"local/{iid}", "version": "1.0.0", "tier": "local", "source_kind": "local", "digest": digest,
        "manifest_sha256": sha256, "rev": 1, "holder": iid == "crm", "run": True, **({"lift": lift} if lift else {}),
    }
with open(place + "/want.tmp", "w") as file:
    json.dump({"format": 1, "gen": int(time.time() * 1000), "installs": installs}, file)
os.rename(place + "/want.tmp", place + "/want.json")
WANT
}

# ask IID ID: the panel asks to stop it at once, by a file that is whole from the start.
ask() {
  printf '{"format":1,"id":"%s","at":%s}' "$2" "$(now)" >"$panel/stop.tmp/$2"
  mv "$panel/stop.tmp/$2" "$panel/stop/$1"
}

# server: a panel that runs, with addons v3 off.
server() {
  fakes_strict
  rm -rf /opt/mikan /run/mikan-addons
  rm -f /etc/systemd/system/mikan-addon-*.* /etc/systemd/system/mikan-addons-*.*
  fakes_reset
  : >"$tmp/output"
  mkdir -p "$panel/stop" "$panel/stop.tmp" "$panel/v3/manifests" "$panel/v3/handshakes" /opt/mikan/secrets
  chown -R 65532:65532 /opt/mikan/data/panel
  echo '{"MIKAN_IMAGE":"registry.test/mikan","MIKAN_VERSION":"0.6.0.0","PANEL_PORT":"21355"}' >/opt/mikan/config.json
  # That of the release before: any command that brings it up to date writes the current one.
  printf 'services:\n  panel:\n  postgres:\n' >/opt/mikan/compose.yaml
  echo 'postgresql://mikan:livepassword@localhost/mikan?host=/run/postgresql' >/opt/mikan/secrets/database_url
  echo livepassword >/opt/mikan/secrets/postgres_password
  echo running >"$tmp/docker/services/panel"
  echo running >"$tmp/docker/services/postgres"
}

# with_addons IID...: a server whose addons v3 are on, and these run.
with_addons() {
  server
  mikan addon v3 on || die 'addons v3 did not go on'
  want "$@"
  mikan addon apply || die 'the apply failed'
  for iid in "$@"; do runs "$iid" || die "$iid does not run"; done
}

# Another mikan command at work: it holds the shared lock until release_lock.
hold_lock() {
  : >"$tmp/lock-wanted"
  (
    flock 9
    : >"$tmp/lock-held"
    while [ -e "$tmp/lock-wanted" ]; do sleep 0.05; done
  ) 9>/run/mikan.lock &
  holder=$!
  wait_for "$tmp/lock-held"
}
release_lock() {
  is_locked || die 'nobody held the lock'
  rm "$tmp/lock-wanted" "$tmp/lock-held"
  wait "$holder"
}
is_locked() { ! flock -n /run/mikan.lock true; }

# wait_for FILE: up to 30 seconds.
wait_for() {
  tries=600
  while [ ! -e "$1" ]; do
    tries=$((tries - 1))
    [ "$tries" -gt 0 ] || die "${1##*/} did not come"
    sleep 0.05
  done
}

# stop_requested: the run of the units, which waits for no other command: five seconds are plenty.
stop_requested() {
  began=$(now)
  mikan addon stop --requested || die 'the stop failed'
  took=$(($(now) - began))
  [ "$took" -le 5000 ] || die "the stop took $took ms"
}

say '1. the panel stops 64 addons while another command holds the shared lock'
crowd=$(seq -f 'addon-%g' 64)
# shellcheck disable=SC2086 # an id has no space
with_addons $crowd
hold_lock
for iid in $crowd; do ask "$iid" "ask-$iid"; done
forget_trace
stop_requested
is_locked || die 'the stop waited for the lock'
release_lock
echo "64 stops in $took ms"
[ "$(grep -c '^nft -f -$' "$tmp/trace")" = 1 ] || die 'the drops are to be one script of nft'
[ "$(wc -l <"$tmp/nft/stopped")" = 64 ] || die 'not every address is dropped'
in_order '^nft: add element inet mikan_addons_stop stopped' '^docker stop'
for iid in $crowd; do rests "$iid"; done
[ "$(grep -c '^docker stop -t 10 mikan-addon-' "$tmp/trace")" = 64 ] || die 'Docker is to stop each of them once'
python3 - "$panel/v3/stops.json" <<'STOPS' || die 'the panel is not told of every stop'
import json, sys
stops = json.load(open(sys.argv[1]))["stops"]
sys.exit(len(stops) != 64 or not all(stop["nft"] and stop["container"] for stop in stops.values()))
STOPS

say '2. a stop in the middle of a start that holds the lock'
with_addons mailer
: >"$tmp/hold-up"
want mailer crm
mikan addon apply &
apply=$!
wait_for "$tmp/held-up"
is_locked || die 'the apply does not hold the lock'
address=$(field "$root_state" installs crm addr)
ask crm first-stop
stop_requested
kill -0 "$apply" || die 'the apply is over already'
is true "$panel/v3/stops.json" stops crm nft
grep -qxF "$address" "$tmp/nft/stopped" || die 'crm is not cut off'
# Docker starts the container now, after the stop has been told that there is none.
rm "$tmp/hold-up" "$tmp/held-up"
wait "$apply" || die 'the apply failed'
grep -q '^docker compose .* crm$' "$tmp/trace" || die 'crm was not on its way up'
rests crm
in_state stopped installs crm status
runs mailer || die 'mailer is not to be touched'

say '3. what is stopped stays so until the admin starts it'
forget_trace
mikan addon apply || die 'the apply failed'
rests crm
mikan addon net up || die 'net up failed'
rests crm
want mailer crm=another-stop
mikan addon apply || die 'the apply failed'
rests crm
never '^docker compose -p'
grep -qxF "$address" "$tmp/nft/stopped" || die 'crm is not cut off any more'
want mailer crm="$(field "$panel/v3/stops.json" stops crm id)"
mikan addon apply || die 'the apply failed'
runs crm || die 'the admin has started crm, and it does not run'
in_state running installs crm status
is none "$panel/v3/stops.json" stops crm
[ ! -s "$tmp/nft/stopped" ] || die 'crm runs and is still cut off'
in_order '^nft: flush set inet mikan_addons_stop stopped' '^docker compose -p'

say '4. new tokens in a new epoch'
credentials=/run/mikan-addons/crm
epoch=$(field "$root_state" installs crm epoch)
sha256sum "$credentials/bootstrap" "$credentials/bot_token" | cut -d' ' -f1 >"$tmp/before"
forget_trace
mikan addon rotate crm || die 'the rotate failed'
in_state $((epoch + 1)) installs crm epoch
[ "$(cat "$tmp/docker/addons/crm/epoch")" = $((epoch + 1)) ] || die 'crm runs in the epoch before'
# That the state had it before the start, and the files its tokens, is looked at by on-up.
in_order '^docker stop -t 10 mikan-addon-crm' '^docker compose -p'
[ "$(ls -A "$credentials")" = "$(printf 'bootstrap\nbot_token')" ] || die 'there are other files than those of the tokens'
if sha256sum "$credentials"/* | cut -d' ' -f1 | grep -qxFf "$tmp/before"; then die 'a token of before is there still'; fi
mikan addon stop crm || die 'the stop failed'
forget_trace
mikan addon rotate crm || die 'the rotate of a stopped addon failed'
in_state $((epoch + 2)) installs crm epoch
in_state stopped installs crm status
never '^docker compose -p'
rests crm

say '5. what is no request to stop goes'
cd "$panel/stop"
echo precious >"$tmp/target"
printf x >junk.txt
mkdir -p dir/deep
ln -s "$tmp/target" link
ln -s "$tmp/target" mailer
mkfifo fifo
head -c 5000 /dev/zero >big
printf '{' >crm
printf x >"$(printf '\377\033[2J')"
printf x >.half-written
touch -d '2 minutes ago' .half-written
cd /
forget_trace
stop_requested
[ -z "$(ls -A "$panel/stop")" ] || die "left there: $(find "$panel/stop" -mindepth 1 | cat -v)"
[ "$(cat "$tmp/target")" = precious ] || die 'the target of a link is changed'
never '^docker stop'
runs mailer || die 'nobody has asked to stop mailer'

say '6. no token outside of its file'
mikan addon health --requested || die 'the check of every minute failed'
for file in "$root_state" "$panel/state.json" /opt/mikan/addons/v3/compose.json "$panel/v3/want.json" "$panel/v3/stops.json" \
  "$panel/v3/health.json"; do
  [ -s "$file" ] || die "$file is not there"
done
grep -q '^mab_' "$credentials/bootstrap" || die 'the bootstrap has no token'
grep -q '^0:mbt_' "$credentials/bot_token" || die 'the holder of the bot has no token for it'
# Nor in what mikan said and what it asked Docker for, which are in the journal and in ps.
if holders=$(grep -rlE '(^|[^a-z])m(ab|bt|at)_' /opt/mikan "$tmp/output" "$tmp/trace" "$tmp/trace-before" "$tmp/docker"); then die "a token is in $holders"; fi
for dir in /run/mikan-addons "$credentials"; do
  [ "$(stat -c '%a %u:%g' "$dir")" = '711 0:0' ] || die "$dir: $(stat -c '%a %u:%g' "$dir")"
done
for file in "$credentials/bootstrap" "$credentials/bot_token"; do
  [ "$(stat -c '%a %u:%g' "$file")" = "400 $(field "$root_state" installs crm uid):0" ] || die "$file: $(stat -c '%a %u:%g' "$file")"
done

say '7. a server that has lost nft'
in_state "$all_features" host_features
mv "$tmp/bin/nft" "$tmp/nft-taken"
# Whatever comes of an update, the panel is told what the host can do.
if mikan update nothing-there; then die 'there is no such image'; fi
mv "$tmp/nft-taken" "$tmp/bin/nft"
in_state '["bridge-subnet", "uid"]' host_features

# nothing_left: of the bridge, the tables, the units and the containers. They went in this order: all that
# runs, while the watch still put back what holds it, then the units, and only then the tables and the bridge.
nothing_left() {
  in_order '^docker stop -t 10 mikan-addon-' '^systemctl disable --now .*mikan-addons-watch.service'
  in_order '^systemctl disable --now .*mikan-addons-watch.service' '^nft: delete table'
  in_order '^docker .*mikan-addon-' '^nft: delete table'
  in_order "$1" '^nft: delete table'
  in_order '^nft: delete table' '^docker network rm mikan-addons-v3'
  for left in "$tmp/docker/addons" "$tmp/nft/tables" "$tmp/units"; do
    [ -z "$(ls -A "$left")" ] || die "left there: $(ls -A "$left")"
  done
  [ ! -e "$tmp/docker/networks/mikan-addons-v3" ] || die 'the bridge is there still'
  for unit in /etc/systemd/system/mikan-addon*; do [ ! -e "$unit" ] || die "$unit is there still"; done
  is none /opt/mikan/config.json MIKAN_ADDONS_V3
}
master_key=/opt/mikan/secrets/addon_master_key
# has_key KEY WHEN
has_key() { [ "$(cat "$master_key")" = "$1" ] || die "the master key is another one $2"; }

say '8. addons v3 off and on again'
with_addons crm mailer
key=$(cat "$master_key")
forget_trace
mikan addon v3 off || die 'addons v3 did not go off'
nothing_left '^docker rm --force service-egress'
in_state none installs
in_state none host_features
if grep -q 'egress' /opt/mikan/compose.yaml; then die 'compose.yaml has the proxy still'; fi
mikan addon v3 on || die 'addons v3 did not go on again'
has_key "$key" 'after off and on'
mikan addon apply || die 'the apply failed'
runs crm || die 'crm does not run again'

say '   a firewall of the server that would shut the addons out'
server
# server_rules RULE: what comes in is dropped, but for SSH and what RULE lets in.
server_rules() {
  printf 'table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy drop;\n\t\ttcp dport 22 accept\n%s\t}\n}\n' \
    "${1:+		$1
}" >"$tmp/nft/ruleset"
}
server_rules ''
if mikan addon v3 on; then die 'addons v3 are on behind a firewall that is closed to them'; fi
is none /opt/mikan/config.json MIKAN_ADDONS_V3
never '^nft: table inet mikan_addons'
never '^docker network create'
# The command it names lets them in, and the ports are the same the next time.
way_in=$(grep -o "nft insert rule inet filter input iifname mikan-addons-v3 .* accept" "$tmp/output") || die 'the way in is not told'
server_rules "$(echo "${way_in#nft insert rule inet filter input }" | sed "s/iifname mikan-addons-v3/iifname \"mikan-addons-v3\"/; s/'//g")"
mikan addon v3 on || die 'addons v3 did not go on once the firewall lets them in'
in_state "$all_features" host_features

say '   the end of mikan on this server'
with_addons crm mailer
key=$(cat "$master_key")
mikan addon stop mailer || die 'the stop failed'
forget_trace
mikan uninstall -y || die 'the uninstall failed'
nothing_left '^docker compose --project-directory /opt/mikan down'
for left in "$tmp/docker/services" "$tmp/docker/volumes"; do
  [ -z "$(ls -A "$left")" ] || die "left there: $(ls -A "$left")"
done
for left in /run/mikan-addons /opt/mikan/addons/v3/stops; do [ ! -e "$left" ] || die "$left is there still"; done
has_key "$key" 'after the uninstall: the data stay'

say '   a backup of before addons v3, on a server that has them'
server
mikan backup || die 'the backup failed'
mv /opt/mikan/backups/mikan-*.tar.gz "$tmp/before-v3.tar.gz"
mikan addon v3 on || die 'addons v3 did not go on'
want crm
mikan addon apply || die 'the apply failed'
key=$(cat "$master_key")
cp /opt/mikan/config.json "$tmp/config-before"
epoch=$(field "$root_state" installs crm epoch)
forget_trace
mikan restore -y "$tmp/before-v3.tar.gz" || die 'the restore failed'
grep -q '^docker compose .* panel database restore ' "$tmp/trace" || die 'the database is not restored'
cmp -s /opt/mikan/config.json "$tmp/config-before" || die 'the settings of addons v3 are not those of this server'
is on /opt/mikan/config.json MIKAN_ADDONS_V3
has_key "$key" 'after the restore'
[ "$(cat "$tmp/docker/services/egress")" = running ] || die 'the proxy does not run'
[ "$(find "$tmp/nft/tables" -type f | wc -l)" = 4 ] || die 'a table is gone'
in_state "$all_features" host_features
# The panel of the backup knows no addon; once it wants one, no epoch is given twice.
want crm
mikan addon apply || die 'the apply failed'
in_state $((epoch + 1)) installs crm epoch

say '   a backup with addons v3, on a new server'
with_addons crm mailer
mikan addon stop mailer || die 'the stop failed'
want crm mailer="$(field "$panel/v3/stops.json" stops mailer id)"
mikan backup || die 'the backup failed'
mv /opt/mikan/backups/mikan-*.tar.gz "$tmp/with-v3.tar.gz"
key=$(cat "$master_key")
server
mikan restore -y "$tmp/with-v3.tar.gz" || die 'the restore failed'
is on /opt/mikan/config.json MIKAN_ADDONS_V3
has_key "$key" 'after the restore'
in_state "$all_features" host_features
for iid in crm mailer; do runs "$iid" || die "$iid does not run on the new server"; done

say '   ...and on one without nft'
server
mv "$tmp/bin/nft" "$tmp/nft-taken"
mikan restore -y "$tmp/with-v3.tar.gz" || die 'the restore failed'
mv "$tmp/nft-taken" "$tmp/bin/nft"
[ "$(cat "$tmp/docker/services/panel")" = running ] || die 'the panel does not run'
is none /opt/mikan/config.json MIKAN_ADDONS_V3
has_key "$key" 'after the restore'
never '^docker compose -p mikan-addons-v3'
[ ! -e "$tmp/docker/networks/mikan-addons-v3" ] || die 'a bridge without its tables'

fakes_strict
echo 'host of addons v3: 64 stops past a held lock by one script of nft, a stop in the middle of a start, no start of what is stopped but the admin'"'"'s, new tokens, junk among the requests, no token outside of its file, a server without nft, addons v3 off and on again, a firewall that has to let the addons in first, mikan uninstalled, backups of before and after addons v3 restored'
