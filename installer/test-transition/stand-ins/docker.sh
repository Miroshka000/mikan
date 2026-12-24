#!/bin/sh
# docker for an update of mikan: the images of its releases, its database with a schema, the panel of
# either version, and the containers of protocols 1 and 2. All the rest is the stand-in's of addons v3
# (test-lib/fakes.sh). A scenario may put or look for in TEST_STATE:
#
#   releases             the images of mikan the registry has: <reference> <version> <schema>
#   callers              the command lines of mikan that asked for anything, one after another
#   docker/database      its line "schema <n>" is the version of the schema
#   docker/legacy/<id>   a container of an addon of protocol 1 or 2 that runs
#   ports                what the panel says of the ports it answers on
#   self-check           what the image of any addon says is in it; without it, what its manifest has
#   docker/at-work       the name of a container that works on the database still, though its client is gone:
#                        no panel starts beside it, and no migration
#   facts                what the database says of the addons (src/transition/facts.sql); without it, that
#                        there is nothing in it
. "$TEST_STATE/common"
state="$TEST_STATE/docker"
tr '\0' ' ' <"/proc/$MIKAN_PID/cmdline" >>"$TEST_STATE/callers" 2>/dev/null || true
echo >>"$TEST_STATE/callers"

addons_v3() { "$TEST_STATE/docker-v3" "$@"; }

# release FIELD REFERENCE: the version (2) or the schema (3) of an image of mikan, nothing for another.
release() { awk -v ref="$2" -v field="$1" '$1 == ref { print $field; exit }' "$TEST_STATE/releases"; }

# image: the one compose runs mikan's containers of. A version of before config.json has it in .env.
image() {
  sed -n 's/.*"MIKAN_IMAGE": *"\([^"]*\)".*/\1/p; s/^MIKAN_IMAGE=//p' /opt/mikan/config.json /opt/mikan/.env 2>/dev/null | head -n 1
}
schema() { sed -n 's/^schema //p' "$state/database"; }

# start_panel: after compose has made the containers. A panel does not run on a schema newer than its own.
start_panel() {
  image=$(image)
  known=$(release 3 "$image")
  [ "$known" ] || unexpected "a panel of the image $image"
  echo "$image" >"$state/panel-image"
  [ "$(cat "$state/services/panel" 2>/dev/null)" = running ] || return 0
  if [ "$known" -lt "$(schema)" ] || [ -e "$state/at-work" ]; then
    echo exited >"$state/services/panel"
    return 0
  fi
  case "$(release 2 "$image")" in
    0.*) rm -f "$state/panel-run" ;;
    *)
      echo "$$" >"$state/panel-run"
      setsid "$TEST_STATE/panel.py" "$$" >>"$TEST_STATE/panel.log" 2>&1 </dev/null &
      echo "$!" >"$state/panel-pid" ;;
  esac
}

migrate() {
  [ "$(cat "$state/services/postgres" 2>/dev/null)" = running ] || fail 'the database does not run'
  [ ! -e "$state/at-work" ] || fail 'the panel is running (or another database migrate or restore is): stop it first'
  before=$(schema)
  after=$(release 3 "$(image)")
  [ "$after" ] || unexpected "a migration by the image $(image)"
  [ "$before" -le "$after" ] || fail "the database has the schema $before, and this mikan knows $after"
  sed -i "s/^schema .*/schema $after/" "$state/database"
  echo "PostgreSQL schema version: $before -> $after"
}

# self_check IMAGE: what an image says to --mikan-self-check, by the catalog it is in.
self_check() {
  [ ! -e "$TEST_STATE/self-check" ] || { cat "$TEST_STATE/self-check"; return; }
  python3 - "$TEST_STATE/www/github.com/getmikan/marketplace/releases/latest/download" "$1" <<'ANSWER'
import json, sys
from pathlib import Path

for file in Path(sys.argv[1]).glob("manifest.*.json"):
    manifest = json.loads(file.read_bytes())
    if f"{manifest['runtime']['image']}@{manifest['runtime']['digest']}" == sys.argv[2]:
        said = {"ref": manifest["ref"], "version": manifest["version"], "addon_api": manifest["engines"]["addon-api"]}
        print(json.dumps(said))
        sys.exit()
sys.exit(f"no addon has the image {sys.argv[2]}")
ANSWER
}

# legacy ARGUMENTS: the compose project of protocols 1 and 2.
legacy() {
  file=/opt/mikan/addons/compose.yml
  [ -e "$file" ] || fail "open $file: no such file or directory"
  mkdir -p "$state/legacy"
  case "$*" in
    'up -d --remove-orphans')
      rm -f "$state"/legacy/*
      sed -n '/^networks:/q; s/^  \([a-z0-9-]*\):$/\1/p' "$file" | while read -r id; do : >"$state/legacy/$id"; done ;;
    'down' | 'down --remove-orphans') rm -f "$state"/legacy/* ;;
    'ps --status running --services') ls "$state/legacy" ;;
    *) unexpected "docker compose of protocols 1 and 2: $*" ;;
  esac
}

case "$*" in
  'run --rm '*' version')
    trace "docker $*"
    while [ $# -gt 2 ]; do shift; done
    version=$(release 2 "$1")
    [ "$version" ] || fail "Unable to find image '$1' locally"
    echo "$version" ;;
  'run --rm '*' --pull never --name mikan-self-check-'*' --mikan-self-check')
    trace "docker $*"
    while [ $# -gt 2 ]; do shift; done
    self_check "$1" ;;
  'pull '*)
    [ $# = 2 ] || [ "$2" = --quiet ] || unexpected "docker $*"
    case "$2" in
      --quiet) addons_v3 "$@" ;;
      postgres:*@sha256:*)
        trace "docker $*"
        echo "$2" >>"$state/images" ;;
      *)
        [ "$(release 2 "$2")" ] || { addons_v3 "$@"; exit; }
        trace "docker $*"
        echo "$2" >>"$state/images" ;;
    esac ;;
  'version --format {{.Server.Version}}') echo 28.0.1 ;;
  'stats --no-stream --format {{json .}} '*) ;;
  # The archive of an image is a file with the name the image gets.
  'load -i '*)
    trace "docker $*"
    echo "Loaded image: $(cat "$3")" ;;
  'ps --all --filter name=mikan-database- --format {{.Names}}')
    trace "docker $*"
    [ ! -e "$state/at-work" ] || cat "$state/at-work" ;;
  'rm -f mikan-database-'*)
    trace "docker $*"
    rm -f "$state/at-work" ;;
  'network rm mikan-addons')
    [ -z "$(ls "$state/legacy" 2>/dev/null)" ] || { trace "docker $*"; fail "Error response from daemon: network $3 has active endpoints"; }
    trace "docker $*"
    [ -e "$state/networks/$3" ] || fail "Error response from daemon: network $3 not found"
    rm "${state:?}/networks/$3" ;;
  'compose -p mikan-addons -f /opt/mikan/addons/compose.yml '*)
    trace "docker $*"
    shift 5
    legacy "$@" ;;
  'compose --project-directory /opt/mikan up -d --remove-orphans')
    addons_v3 compose --project-directory /opt/mikan up -d
    start_panel ;;
  'compose --project-directory /opt/mikan up -d' | 'compose --project-directory /opt/mikan up -d panel' | \
    'compose --project-directory /opt/mikan restart')
    addons_v3 "$@"
    start_panel ;;
  'compose --project-directory /opt/mikan stop '*)
    trace "docker $*"
    shift 4
    for service in "$@"; do
      [ ! -e "$state/services/$service" ] || echo exited >"$state/services/$service"
    done ;;
  'compose --project-directory /opt/mikan run --rm --no-deps -T --name mikan-database-'*' panel database migrate')
    trace "docker $*"
    migrate ;;
  'compose --project-directory /opt/mikan exec -T panel mikan admin ports')
    trace "docker $*"
    if [ -e "$TEST_STATE/ports" ]; then cat "$TEST_STATE/ports"; else echo '{"panel":0,"sub":0}'; fi ;;
  'compose --project-directory /opt/mikan exec -T postgres sh -c '*psql*)
    trace 'docker compose --project-directory /opt/mikan exec -T postgres psql'
    cat >/dev/null
    [ "$(cat "$state/services/postgres" 2>/dev/null)" = running ] || fail 'service "postgres" is not running'
    if [ -e "$TEST_STATE/facts" ]; then cat "$TEST_STATE/facts"; else
      printf '{"schema":%s,"settings":{},"versions":{},"repos":{},"sourced":[]}\n' "$(schema)"
    fi ;;
  'compose --project-directory /opt/mikan logs --tail 30')
    trace "docker $*"
    echo 'panel: the last line of its log' ;;
  *) addons_v3 "$@" ;;
esac
