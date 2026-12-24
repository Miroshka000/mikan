#!/bin/sh
# A server that waits for the move to addons v3: its panel is from before v3, the mikan command is not.
# What would write the files of that panel is refused and leaves every one of them as it was; the rest goes
# on. Run ONLY inside a disposable Linux container or on a CI runner, with the path of a mikan built with
# MIKAN_VERSION=3.0.0-rc.1: Docker and systemd are stand-ins (test-lib/fakes.sh).
set -eu
[ "${MIKAN_INSTALLER_TEST:-}" = 1 ] || { echo 'Set MIKAN_INSTALLER_TEST=1 inside a disposable container' >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo 'Run as root: mikan takes its lock in /run' >&2; exit 1; }
[ ! -e /opt/mikan ] || { echo '/opt/mikan already exists; refusing to touch it' >&2; exit 1; }
bin=$(realpath "$1")
case "$("$bin" --version)" in 'mikan 3.'*) ;; *) echo "$bin is not a mikan of v3" >&2; exit 1 ;; esac
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "${tmp:?}" /opt/mikan' EXIT
trap 'exit 1' INT TERM

# shellcheck source=test-lib/fakes.sh
. "$here/test-lib/fakes.sh"
fakes_install "$tmp"

panel=/opt/mikan/data/panel
root_state=/opt/mikan/addons/state.json
examples=$here/../testdata/addons-v3/migrate/transition
reason='addons v1 and v2 do not change until the move to v3: run mikan update on the server'

say() { echo "== $*"; }
die() {
  echo "FAILED: $*" >&2
  echo '-- the commands:' >&2
  cat "$tmp/trace" >&2
  echo '-- what mikan said:' >&2
  cat "$tmp/output" >&2
  exit 1
}
mikan() {
  : >"$tmp/output"
  : >"$tmp/trace"
  fakes_run "$bin" "$@" >>"$tmp/output" 2>&1 </dev/null
}
said() { grep -qF -- "$1" "$tmp/output" || die "mikan did not say: $1"; }
ran() { grep -qF -- "$1" "$tmp/trace" || die "no command has: $1"; }
never() { ! grep -qF -- "$1" "$tmp/trace" || die "a command has: $1"; }

# server VERSION STATE: a panel of VERSION that runs with the addons of STATE. Its state has a key and an
# entry this mikan cannot read, and its compose.yaml is not one this mikan would write.
server() {
  rm -rf /opt/mikan
  fakes_reset
  mkdir -p "$panel/addons/requests" "$panel/update" "$panel/restart" /opt/mikan/data/node /opt/mikan/addons /opt/mikan/secrets
  python3 - "$2" "$root_state" "$panel/addons/state.json" <<'STATE'
import json, sys

state = json.load(open(sys.argv[1]))
state["from_tomorrow"] = {"a": [1, 2.5, None]}
if state["adapters"].get("yookassa"):
    state["adapters"]["odd"] = {"status": "running", "version": "?"}
for path in sys.argv[2:]:
    with open(path, "w") as file:
        json.dump(state, file, indent=2)
STATE
  echo "{\"MIKAN_IMAGE\":\"registry.test/mikan\",\"MIKAN_UFW\":\"0\",\"MIKAN_VERSION\":\"$1\",\"PANEL_PORT\":\"21355\"}" >/opt/mikan/config.json
  printf 'name: mikan\nservices:\n  panel:\n    environment:\n      MIKAN_SUPPORT_ACCESS: "on"\n    x-old: 1\n  postgres:\n' >/opt/mikan/compose.yaml
  printf 'postgresql://mikan:livepassword@localhost/mikan?host=/run/postgresql' >/opt/mikan/secrets/database_url
  printf livepassword >/opt/mikan/secrets/postgres_password
  chown -R 65532:65532 "$panel"
  echo running >"$tmp/docker/services/panel"
  echo running >"$tmp/docker/services/postgres"
}

# The units of mikan's that are here: none, or those another test has left on the runner.
units() { cat /etc/systemd/system/mikan* 2>/dev/null | cksum; }

keep() {
  rm -rf "$tmp/kept"
  mkdir "$tmp/kept"
  cp -a /opt/mikan "$tmp/kept"
  units >"$tmp/kept/units"
}
# same [NAME...]: nothing below /opt/mikan and no unit has changed since keep, but for files of these names.
same() {
  for but in "$@"; do set -- "$@" -x "$but"; shift; done
  diff -r "$@" "$tmp/kept/mikan" /opt/mikan >>"$tmp/output" 2>&1 || die 'the files are not the same'
  [ "$(units)" = "$(cat "$tmp/kept/units")" ] || die 'the units are not the same'
}

# refused COMMAND...: fails, asks Docker for nothing and changes nothing.
refused() {
  keep
  ! mikan "$@" || die "mikan $* is not refused"
  said 'mikan update'
  [ ! -s "$tmp/trace" ] || die "mikan $* has run commands"
  same
}

ask() { printf '{"action":"%s","id":"%s","at":"2026-12-24T10:00:00Z"}' "$2" "$3" >"$panel/addons/requests/$1-$3.json"; }

# answered ID: both copies of the state say that the request for ID failed and why, and are what they were
# in everything else.
answered() {
  python3 - "$1" "$reason" "$tmp/kept/mikan/addons/state.json" "$root_state" "$panel/addons/state.json" <<'ANSWERED' || die "the request for $1 has no answer"
import json, sys

iid, reason, before, *copies = sys.argv[1:]
before = json.load(open(before))
before.pop("request", None)
for path in copies:
    state = json.load(open(path))
    request = state.pop("request")
    assert (request["id"], request["state"], request["error"]) == (iid, "failed", reason), request
    assert state == before, path
ANSWERED
  [ -z "$(ls -A "$panel/addons/requests")" ] || die 'the queue is not empty'
}

say 'what would write the files of the panel is refused'
server 0.5.3.1 "$examples/state-v2.json"
echo 'not looked into' >"$tmp/backup.tar.gz"
mkdir "$tmp/addon"
for command in \
  "restore -y $tmp/backup.tar.gz" 'move -y root@203.0.113.7' 'move --dry-run root@203.0.113.7' post-update \
  'local-node add -y' 'local-node remove -y' 'cert proxy -y vpn.example.com' \
  'support-access on' 'support-access on --for 1h' \
  'addon install yookassa' 'addon remove yookassa' 'addon apply' "addon build $tmp/addon" 'addon v3 on' 'addon v3 off'; do
  # shellcheck disable=SC2086 # no word of these has a space
  refused $command
done

say 'the requests of the panel are refused, and it is told'
ask 0000000001 install crm
ask 0000000002 remove yookassa
echo junk >"$panel/addons/requests/junk"
keep
echo '{"do":"addons"}' >"$panel/update/request"
! mikan update --requested || die 'the requests are carried out'
said "$reason"
answered yookassa
same state.json requests
[ ! -s "$tmp/trace" ] || die 'a refused request has run commands'

say 'the nightly timer writes nothing into the state'
keep
mikan update --auto || die 'the timer fails'
same

say 'a restart is of the containers alone'
keep
mikan restart || die 'mikan restart fails'
ran 'docker compose --project-directory /opt/mikan restart'
never ' up '
same
echo '{"id":"a1"}' >"$panel/restart/request"
mikan restart --requested || die 'the restart the panel asked for fails'
ran 'docker compose --project-directory /opt/mikan restart'
same

say 'support access goes off, and stays off after the move'
echo '{"until":4102444800}' >/opt/mikan/support-terminal.json
keep
mikan support-access off || die 'support access does not go off'
[ ! -e /opt/mikan/support-terminal.json ] || die 'the support terminal is still allowed'
ran 'docker compose --project-directory /opt/mikan up -d panel'
sed 's/MIKAN_SUPPORT_ACCESS: "on"/MIKAN_SUPPORT_ACCESS: "off"/' "$tmp/kept/mikan/compose.yaml" | cmp -s - /opt/mikan/compose.yaml ||
  die 'compose.yaml has more than one change'
grep -q '"MIKAN_SUPPORT_ACCESS": "off"' /opt/mikan/config.json || die 'the settings would turn it on again'
same compose.yaml config.json support-terminal.json

say 'the support terminal ends even where compose.yaml has no switch'
server 0.5.3.1 "$examples/state-v2.json"
sed -i '/MIKAN_SUPPORT_ACCESS/d' /opt/mikan/compose.yaml
echo '{"until":4102444800}' >/opt/mikan/support-terminal.json
keep
! mikan support-access off || die 'nobody is told that support access is not off'
[ ! -e /opt/mikan/support-terminal.json ] || die 'the support terminal is still allowed'
same config.json support-terminal.json

say 'what is left of protocols 1 and 2 stays in the state after the start of a panel of v3 as well'
server 3.0.0-rc.1 "$examples/state-v2.json"
refused addon install yookassa
keep
mikan update --auto || die 'the timer fails'
same

fakes_strict
echo 'wait: ok'
