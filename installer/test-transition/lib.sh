#!/bin/sh
# The stand of the move to addons v3 (§16.4-§16.6): a server of stand-ins with the command and the panel
# of a release from before, and a GitHub with the release of v3 and the catalog, signed with keys made for
# the run. The commands are real builds with those keys (build.sh). Sourced by ../test-transition.sh,
# which then runs every file of scenarios, NN-name.sh, in a shell of its own.
#
# From test-transition.sh: here (installer/), stand (what was prepared), OLD, NEW and NEXT, the versions of
# the commands.
#
# A scenario begins with old_server and publish, and goes on with mikan, press_update or nightly_update.
# What it may put into the stand-ins is told in stand-ins/ and in test-lib/fakes.sh.
# shellcheck disable=SC2154 # here, stand, OLD, NEW and NEXT

tmp=$(mktemp -d)
command=/usr/local/bin/mikan
data=/opt/mikan/data/panel
panel=$data/addons
root_state=/opt/mikan/addons/state.json
image=ghcr.io/miroshka000/mikan
# What the panel of before knows of the database, and the one of v3.
old_schema=98
new_schema=108

# shellcheck source=../test-lib/fakes.sh
. "$here/test-lib/fakes.sh"
# shellcheck source=../test-lib/checks.sh
. "$here/test-lib/checks.sh"

# take_over NAME: this stand-in in place of the one of fakes.sh, which it calls for the rest.
take_over() {
  [ ! -e "$tmp/bin/$1" ] || mv "$tmp/bin/$1" "$tmp/$1-v3"
  cp "$here/test-transition/stand-ins/$1.sh" "$tmp/bin/$1"
  chmod +x "$tmp/bin/$1"
}

# start_www: GitHub, for the scenarios of this file.
start_www() {
  mkdir -p "$tmp/www"
  python3 "$here/test-transition/www.py" "$tmp/www" "$stand/keys" "$tmp" &
  www=$!
  wait_for "$tmp/www.port"
  www_port=$(cat "$tmp/www.port")
}

stand_up() {
  fakes_install "$tmp"
  cat "$here/test-transition/stand-ins/common.sh" >>"$tmp/common"
  for name in docker systemctl ufw apt-get; do take_over "$name"; done
  cp "$here/test-transition/stand-ins/panel.py" "$tmp/panel.py"
  cp "$here/test-lib/on-up.py" "$tmp/on-up"
  chmod +x "$tmp/panel.py" "$tmp/on-up"
  : >"$tmp/output"
  : >"$tmp/trace"
  # The mark of a server with systemd; a container has none.
  made_systemd=''
  [ -d /run/systemd/system ] || { mkdir -p /run/systemd/system; made_systemd=1; }
  start_www
}

stand_down() {
  stop_new_panel
  [ ! "${www:-}" ] || kill "$www" 2>/dev/null || true
  rm -rf "${tmp:?}" /opt/mikan "$command" /run/mikan-addons /run/mikan-addons-net.lock
  rm -f /etc/systemd/system/mikan-*
  [ ! "${made_systemd:-}" ] || rmdir /run/systemd/system
}

# stop_new_panel: the stand-in of the panel of v3 (panel.py), when one runs.
stop_new_panel() { [ ! -e "$tmp/docker/panel-pid" ] || kill "$(cat "$tmp/docker/panel-pid")" 2>/dev/null || true; }

# wait_for FILE: up to 30 seconds.
wait_for() {
  tries=600
  while [ ! -e "$1" ]; do
    tries=$((tries - 1))
    [ "$tries" -gt 0 ] || die "${1##*/} did not come"
    sleep 0.05
  done
}

# on_stand COMMAND...: it has the stand's GitHub and no other network; what listens on the server itself is
# not asked for through it. What it says takes the place of what the one before has said.
on_stand() {
  fakes_run /usr/bin/env -u ALL_PROXY -u all_proxy -u https_proxy -u no_proxy \
    HTTPS_PROXY="http://127.0.0.1:$www_port" NO_PROXY=127.0.0.1,localhost "$@" </dev/null >"$tmp/output" 2>&1
}

# mikan COMMAND...: the server's own command, whichever is there.
mikan() { on_stand "$command" "$@"; }

# at_terminal ANSWERS COMMAND...: the same at a terminal, with these words for its questions (terminal.py).
at_terminal() {
  answers=$1
  shift
  status=0
  # shellcheck disable=SC2086 # an answer is a word
  on_stand "$(command -v python3)" "$here/test-transition/terminal.py" $answers -- "$command" "$@" || status=$?
  [ "$status" != 98 ] || die "mikan $* does not ask what is to be answered: $answers"
  return "$status"
}

# publish VERSION [CHANNEL [FROM]]: a release with the installer built for it, in the index and in the
# registry of images. A pre-release is on the beta channel alone, which old_server takes.
publish() {
  python3 "$here/test-transition/publish.py" release "$stand" "$tmp/www" "$1" "${3:-0.5.2.0}" "${2:-beta}"
  echo "$(reference "$1") $1 $new_schema" >>"$tmp/releases"
}

# publish_catalog REF=VERSION...: the catalog of addons v3 with these alone.
publish_catalog() { python3 "$here/test-transition/publish.py" catalog "$stand" "$tmp/www" "$@"; }

# reference VERSION: the image of a release.
reference() { printf '%s@sha256:%s' "$image" "$(printf %s "$1" | sha256sum | cut -d' ' -f1)"; }

# old_server [ID...]: a server that runs OLD, with these addons of protocols 1 and 2, of those in
# state-v2.json: yookassa, cryptobot, telegram, the admin's shop-bot, and crm, which is a process of theirs.
old_server() {
  stop_new_panel
  rm -rf /opt/mikan /run/mikan-addons "$tmp/www/github.com" "$tmp/www/ghcr.io" "$tmp/panel" "$tmp/ufw"
  rm -f /etc/systemd/system/mikan-* "$tmp/releases" "$tmp/callers" "$tmp/fail-on" "$tmp/on-command" "$tmp/ports" "$tmp/facts"
  fakes_reset
  : >"$tmp/output"
  # A host with no file is there and answers 404, as GitHub does.
  mkdir -p "$tmp/www/github.com" "$tmp/www/ghcr.io" "$tmp/panel" "$data/update" "$panel" /opt/mikan/data/node /opt/mikan/secrets
  install -m 755 "$stand/installers/$OLD/mikan" "$command"
  echo "$(reference "$OLD") $OLD $old_schema" >"$tmp/releases"
  printf '{\n  "MIKAN_IMAGE": "%s",\n  "MIKAN_VERSION": "%s",\n  "PANEL_PORT": "21355"\n}\n' "$(reference "$OLD")" "$OLD" >/opt/mikan/config.json
  printf 'services:\n  node:\n  panel:\n  postgres:\n' >/opt/mikan/compose.yaml
  printf 'postgresql://mikan:livepassword@localhost/mikan?host=/run/postgresql' >/opt/mikan/secrets/database_url
  printf livepassword >/opt/mikan/secrets/postgres_password
  chmod 600 /opt/mikan/config.json /opt/mikan/secrets/*
  printf 'schema %s\nlive users, payment77\n' "$old_schema" >"$tmp/docker/database"
  for service in node panel postgres; do echo running >"$tmp/docker/services/$service"; done
  reference "$OLD" >"$tmp/docker/panel-image"
  [ $# = 0 ] || with_old_addons "$@"
  policy false beta
  chown -R 65532:65532 "$data"
}

# waiting_server ID...: old_server once a try has brought the command of v3 and nothing else. The release and
# the catalog are out, and all that same_server looks at is noted.
waiting_server() {
  old_server "$@"
  publish "$NEW"
  publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
  install -m 755 "$stand/installers/$NEW/mikan" "$command"
  keep_server
}

# after_stop PATTERN SCRIPT: the script runs once, before the first command with the pattern is carried out from
# the one that stops the panel on. It ends that command where it fails, and has it as $1 and mikan as MIKAN_PID.
after_stop() {
  rm -f "$tmp/panel-stops"
  printf '%s\n' "$1" >"$tmp/then-at"
  printf '%s\n' "$2" >"$tmp/then"
  cat >"$tmp/on-command" <<'THEN'
#!/bin/sh
case "$1" in *' stop panel') : >"$TEST_STATE/panel-stops" ;; esac
[ -e "$TEST_STATE/panel-stops" ] && [ -e "$TEST_STATE/then" ] || exit 0
printf '%s\n' "$1" | grep -q -f "$TEST_STATE/then-at" || exit 0
mv "$TEST_STATE/then" "$TEST_STATE/then-now"
sh "$TEST_STATE/then-now" "$1"
THEN
  chmod +x "$tmp/on-command"
}

# done_after_stop: the script of after_stop has run, and nothing is in the way any more.
done_after_stop() {
  [ ! -e "$tmp/then" ] || die "no command came that has: $(cat "$tmp/then-at")"
  rm -f "$tmp/on-command" "$tmp/fail-on"
}

# with_old_addons ID...: their entries in both copies of the state, and their containers.
with_old_addons() {
  mkdir -p /opt/mikan/addons "$tmp/docker/legacy"
  chmod 700 /opt/mikan/addons
  python3 - "$here/../testdata/addons-v3/migrate/transition/state-v2.json" "$OLD" "$@" >"$root_state" <<'STATE'
import json, sys

state = json.load(open(sys.argv[1]))
state["adapters"] = {iid: state["adapters"][iid] for iid in sys.argv[3:]}
state["host_version"] = sys.argv[2]
del state["request"]
json.dump(state, sys.stdout, indent=2)
STATE
  chmod 600 "$root_state"
  cp -p "$root_state" "$panel/state.json"
  echo '{"Name":"mikan-addons","Driver":"bridge","Internal":false,"EnableIPv6":false,"IPAM":{"Driver":"default","Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"}]},"Options":{"com.docker.network.bridge.enable_icc":"false"},"Containers":{}}' \
    >"$tmp/docker/networks/mikan-addons"
  printf 'name: mikan-addons\n\nservices:\n' >/opt/mikan/addons/compose.yml
  for id in "$@"; do
    # A process of the admin's has no container.
    [ "$id" != crm ] || continue
    printf '  %s:\n' "$id" >>/opt/mikan/addons/compose.yml
    : >"$tmp/docker/legacy/$id"
  done
}

# without_nft: the server has no nft until apt-get installs it.
without_nft() { mv "$tmp/bin/nft" "$tmp/nft-taken"; }

# policy AUTO CHANNEL: what the panel's settings say of updates.
policy() { printf '{"auto":%s,"channel":"%s"}' "$1" "$2" >"$data/update/policy.json"; }

# press_update [VERSION]: the panel's button, as the path unit answers to it.
press_update() {
  printf '{"at":"2026-12-01T10:00:00Z"%s}' "${1:+,\"version\":\"$1\"}" >"$data/update/request"
  mikan update --requested
}

nightly_update() { mikan update --auto; }

# told STATE [WORDS]: the end of the update as the card of the panel shows it.
told() {
  is "$1" "$data/update/status.json" state
  [ -z "${2:-}" ] || field "$data/update/status.json" error | grep -qF -- "$2" || die "the panel is not told: $2"
}

# asked PATTERN: a command of mikan's asked Docker for something, with a command line that has it.
asked() { grep -q -- "$1" "$tmp/callers" || die "no mikan ran as: $1"; }

# runs_panel VERSION: the panel of it runs, and it is what the settings and the command say.
runs_panel() {
  [ "$(cat "$tmp/docker/services/panel")" = running ] || die 'the panel does not run'
  [ "$(cat "$tmp/docker/panel-image")" = "$(reference "$1")" ] || die "the panel is not of $1"
  is "$1" /opt/mikan/config.json MIKAN_VERSION
  is "$(reference "$1")" /opt/mikan/config.json MIKAN_IMAGE
}

# schema_now: the version of the schema the database has.
schema_now() { sed -n 's/^schema //p' "$tmp/docker/database"; }

runs_command() { "$command" --version | grep -qwF "$1" || die "the command is $("$command" --version), not $1"; }

# files_of_server: what an update that failed has to leave as it was, by the sha256 of every file. The
# master key of addons v3 stays for the next try.
files_of_server() {
  find /opt/mikan/config.json /opt/mikan/compose.yaml /opt/mikan/secrets /etc/systemd/system -type f \
    \( ! -path '/etc/*' -o -name 'mikan-*' \) ! -name addon_master_key -exec sha256sum {} + | sort -k 2
}
states_of_server() { sha256sum "$root_state" "$panel/state.json" 2>/dev/null || true; }

# keep_server: what same_files and same_server hold the server to from now on. The card of the panel is
# empty then: what it shows after the next command is of that one.
keep_server() {
  rm -f "$data/update/status.json"
  files_of_server >"$tmp/files-before"
  states_of_server >"$tmp/states-before"
  forget_trace
}

same_files() {
  files_of_server >"$tmp/files-now"
  diff "$tmp/files-before" "$tmp/files-now" >&2 || die 'the files of the server are not those of before'
}

# same_server [WORDS]: an update that failed before the panel of v3 has left the server as it was, to its
# addons too, and has told the panel why.
same_server() {
  same_files
  states_of_server >"$tmp/states-now"
  diff "$tmp/states-before" "$tmp/states-now" >&2 || die 'the state of the addons is not that of before'
  runs_panel "$OLD"
  runs_command "$NEW"
  told failed "${1:-}"
  never '^docker compose -p mikan-addons '
  nothing_of_v3
}

# phase WORD: how far this host notes that the try has come.
phase() { is "$1" /opt/mikan/addons/v3/plan.json phase; }

# no_way_back: this host keeps no copy of what the server was, which has its passwords.
no_way_back() { [ ! -e /opt/mikan/addons/v3/before.json ] || die 'what the server was is kept still'; }

# nothing_of_v3: no bridge, no table and no unit of addons v3.
nothing_of_v3() {
  [ ! -e "$tmp/docker/networks/mikan-addons-v3" ] || die 'the bridge of addons v3 is there'
  [ -z "$(ls -A "$tmp/nft/tables")" ] || die "a table of addons v3 is there: $(ls "$tmp/nft/tables")"
  for unit in /etc/systemd/system/mikan-addon*; do [ ! -e "$unit" ] || die "$unit is there"; done
}
