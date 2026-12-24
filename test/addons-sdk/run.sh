#!/usr/bin/env sh
# The stand of the SDKs (spec §19, step 8): the examples of the three languages, the contract of §13.6,
# the relay, a signed addon and the bots of own-bot.mdx, on the server of the network stand
# (test/addons-net/stand.sh) with the real host, panel and egress proxy, and a fake Telegram.
#
#   prepare.sh LANG DIR
#   run.sh --lang LANG --dir DIR --programs PROGRAMS --image IMAGE [--postgres IMAGE] [-- ARGS]
#                  as root through sudo, on a server nobody needs, with systemd: CI's virtual machine.
#                  What is a process of the admin's runs as the user who has called sudo
#
# LANG is go, ts, py or other, the same for both. PROGRAMS is what test/addons-net/run.sh --build
# makes, with the installer's binary, mikan, beside it. IMAGE is the image of mikan. --postgres IMAGE is
# another PostgreSQL than the installer's. ARGS go to the driver: -test.run TestHolderSells.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=test/addons-net/stand.sh
. "$here/../addons-net/stand.sh"

# A form of settings opens no host of a reserved zone, as .test is, so the hosts of the internet are in one
# of the repository's own here, which the stand's DNS answers for. The panel keeps its name in .test: for a
# public one it would ask for a certificate.
STAND_ZONE=addons-stand.miroshka000.github.io

SDK_TELEGRAM=sdkstand-telegram
# On the server's loopback, which the panel shares and no addon gets to.
SDK_TELEGRAM_ADDR=127.0.0.1:18081

usage() {
  sed -n '2,15s/^# \{0,1\}//p' "$0" >&2
  exit 2
}

# The panel comes up again with the fake for its Telegram.
sdk_telegram() {
  docker run -d --name "$SDK_TELEGRAM" --network host fakes-telegram -listen "$SDK_TELEGRAM_ADDR" >/dev/null
  printf '  panel:\n    environment:\n      MIKAN_TG_API: %s\n' "http://$SDK_TELEGRAM_ADDR" >>"$STAND_ROOT/compose.override.yaml"
  stand_compose up -d --no-deps --wait --wait-timeout 180 panel
}

sdk_ends() {
  status=$?
  trap - EXIT
  set +e
  if [ "$status" != 0 ]; then
    docker ps -a
    for name in $(docker ps -a --filter label=mikan.iid --format '{{.Names}}') "$SDK_TELEGRAM"; do
      echo "--- $name"
      docker logs --tail 80 "$name"
    done
    stand_compose logs --tail 80
    journalctl --no-pager -n 80 -u 'mikan-*'
  fi
  docker rm -f "$SDK_TELEGRAM" >/dev/null
  stand_remove
  stand_down
  exit "$status"
}

lang='' dir='' STAND_PROGRAMS='' STAND_IMAGE=''
while [ $# -gt 0 ]; do
  case "$1" in
    --lang) lang=${2:?a language}; shift 2 ;;
    --dir) dir=$(cd "${2:?a directory}" && pwd); shift 2 ;;
    --programs) STAND_PROGRAMS=$(cd "${2:?a directory}" && pwd); shift 2 ;;
    --image) STAND_IMAGE=${2:?an image}; shift 2 ;;
    --postgres) export STAND_POSTGRES="${2:?an image}"; shift 2 ;;
    --) shift; break ;;
    *) usage ;;
  esac
done
case "$lang" in
  go | ts | py) tests='^Test(Contract|Holder|Journals)' ;;
  other) tests='^Test(Relay|Signed|OwnBot|Journals)' ;;
  *) usage ;;
esac
[ -n "$dir" ] && [ -n "$STAND_PROGRAMS" ] && [ -n "$STAND_IMAGE" ] || usage
[ "$(id -u)" = 0 ] && [ -n "${SUDO_UID:-}" ] || stand_fail 'this changes the server it runs on: as root, by sudo'

trap sdk_ends EXIT
trap 'exit 130' INT TERM
# The images the examples are built on: Docker Hub turns away the machines of CI that ask too often.
stand_docker https://mirror.gcr.io
stand_up
stand_install
stand_panel
sdk_telegram
# Whom the example has to believe about the site of the settings.
if [ -d "$dir/holder" ]; then install -m 644 "$STAND_RUN/$(hostname).crt" "$dir/holder/stand-ca.pem"; fi
stand_env SDKSTAND_LANG="$lang" SDKSTAND_DIR="$dir" SDKSTAND_TELEGRAM="http://$SDK_TELEGRAM_ADDR" SDKSTAND_OWNER="$SUDO_UID" \
  "$dir/driver" -test.v -test.timeout 35m -test.run "$tests" "$@"
