#!/bin/sh
# Tests of the move of a server from a release of before to addons v3 (§16.4-§16.6), by the real command of
# that release and the one of this tree, on stand-ins (test-transition/lib.sh). In two steps, for the
# commands are built by whoever has cargo and run by root:
#
#   sh test-transition.sh prepare STAND [TREE]
#       makes the keys and builds the commands with them into STAND, a new directory. TREE is the
#       repository as OLD had it; without it, it is taken from the tag of this one
#   MIKAN_INSTALLER_TEST=1 sh test-transition.sh run STAND [NN-name...]
#       runs the files of scenarios of test-transition/, all or these. ONLY inside a disposable Linux
#       container or on a CI runner; no real Docker, nftables, systemd or GitHub is asked for anything
set -eu
# The newest release of before v3, whose command nearly every server moves with, and what it moves to.
OLD=0.5.3.1
NEW=3.0.0-rc.1
# The release after it, whose update makes no move any more.
NEXT=3.0.0-rc.2
here=$(cd "$(dirname "$0")" && pwd)

# sources: the sha256 of all the build could have written into.
sources() { find "$here" -path "$here/target" -prune -o -type f -exec sha256sum {} + | sort -k 2; }

prepare() {
  mkdir -p "$1"
  stand=$(cd "$1" && pwd)
  tree=${2:-}
  if [ -z "$tree" ]; then
    tree=$stand/tree
    mkdir -p "$tree"
    # Not through a pipe: a tag that is not here would leave tar with nothing to complain of. And from the
    # root: below it git looks for the directory it is in within the tree, and the archive is empty.
    git -C "$here/.." archive -o "$stand/tree.tar" "v$OLD:installer"
    mkdir -p "$tree/installer"
    tar -C "$tree/installer" -xf "$stand/tree.tar"
  fi
  # One target for all: they are made of the same crates.
  export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$here/target}"
  sources >"$stand/sources-before"
  python3 "$here/test-transition/publish.py" keys "$stand"
  STAND=$stand sh "$here/test-transition/build.sh" "$tree" "$OLD"
  STAND=$stand sh "$here/test-transition/build.sh" "$here/.." "$NEW"
  STAND=$stand sh "$here/test-transition/build.sh" "$here/.." "$NEXT"
  sources | diff "$stand/sources-before" - || { echo 'the build has changed the tree' >&2; exit 1; }
}

run() {
  [ "${MIKAN_INSTALLER_TEST:-}" = 1 ] || { echo 'Set MIKAN_INSTALLER_TEST=1 inside a disposable container' >&2; exit 1; }
  [ "$(id -u)" = 0 ] || { echo 'Run as root: the command takes its lock in /run' >&2; exit 1; }
  for there in /opt/mikan /run/mikan-addons /usr/local/bin/mikan; do
    [ ! -e "$there" ] || { echo "$there already exists; refusing to touch it" >&2; exit 1; }
  done
  stand=$(cd "$1" && pwd)
  shift
  if [ $# = 0 ]; then
    for file in "$here"/test-transition/[0-9][0-9]-*.sh; do
      name=${file##*/}
      set -- "$@" "${name%.sh}"
    done
  fi
  for name in "$@"; do scenarios "$name"; done
}

# scenarios NAME: one file of them, on a stand of its own.
scenarios() (
  echo "=== $1"
  # shellcheck source=test-transition/lib.sh
  . "$here/test-transition/lib.sh"
  trap stand_down EXIT
  trap 'exit 1' INT TERM
  stand_up
  # shellcheck source=/dev/null
  . "$here/test-transition/$1.sh"
  fakes_strict
)

case "${1:-}" in
  prepare | run)
    [ $# -ge 2 ] || { echo 'name the directory of the stand' >&2; exit 1; }
    "$@" ;;
  *)
    sed -n '2,/^set -eu/{/^#/s/^# \{0,1\}//p}' "$0" >&2
    exit 1 ;;
esac
