#!/usr/bin/env sh
# The browser test of the addons' pages in the admin panel (§16.12): a panel with its host on the
# server of the network stand (test/addons-net/stand.sh), addons of the admin's own with hostile
# pages, and ui.test.mjs, which opens them in Chromium and Firefox.
#
#   npm ci --prefix test/addons-ui
#   CHROME=/path/to/chrome FIREFOX=/path/to/firefox run.sh --programs DIR --image IMAGE [-- ARGS]
#                  as root through sudo, on a server nobody needs, with systemd: CI's virtual machine.
#                  The browsers run as the user who has called sudo
#
# DIR is what test/addons-net/run.sh --build makes, with the installer's binary, mikan, beside it.
# IMAGE is the image of mikan. --postgres IMAGE is another PostgreSQL than the installer's. ARGS go to
# node: --test-name-pattern=flood.
#
# Elsewhere ui.test.mjs runs by itself against any panel with those addons, by the variables below.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=test/addons-net/stand.sh
. "$here/../addons-net/stand.sh"

UI_ADDONS='good thief navigator flooder' # those of addon.mjs
UI_SUPPORT_BOT=http://127.0.0.1:41999
UI_DIR=/run/addons-ui

usage() {
  sed -n '2,16s/^# \{0,1\}//p' "$0" >&2
  exit 2
}

ui_as_user() { runuser -u "$SUDO_USER" -- "$@"; }

# The operator of support comes by a link the panel hands to the support bot, which ui.test.mjs plays.
# stand_panel has switched support off as it put the panel's units there.
ui_support() {
  printf '  panel:\n    environment:\n      MIKAN_SUPPORT_BOT_URL: %s\n' "$UI_SUPPORT_BOT" >>"$STAND_ROOT/compose.override.yaml"
  mikan support-access on
}

# Installs an addon as the admin does and gives its credentials to the user the test runs as. The
# command prints where the addon reaches the panel.
ui_addon() {
  node "$here/addon.mjs" "$1" >"$UI_DIR/$1.json"
  stand_local "$UI_DIR/$1.json"
  mikan addon apply
  mikan addon credentials "$1" --owner "$SUDO_USER" >"$UI_DIR/$1.told"
}

# What the test has to read of the server, for the user it runs as alone.
ui_files() {
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -subj /CN=127.0.0.1 \
    -addext subjectAltName=IP:127.0.0.1 -keyout "$UI_DIR/key.pem" -out "$UI_DIR/cert.pem" 2>/dev/null
  cp "$STAND_ROOT/data/panel/tls/self.crt" "$UI_DIR/panel.pem"
  cp "$STAND_RUN/admin-password" "$UI_DIR/admin-password"
  chown -R "$SUDO_USER" "$UI_DIR"
}

ui_test() {
  listener=$(sed -n 's/^MIKAN_API=//p' "$UI_DIR/good.told")
  sleep 2 # the panel looks at the host's files once a second
  cd "$here"
  ui_as_user env HOME="$UI_DIR" CHROME="$CHROME" FIREFOX="$FIREFOX" \
    UI_PANEL="https://127.0.0.1:$STAND_PANEL_PORT/$STAND_ADMIN_PATH" UI_PANEL_NAME="$STAND_PANEL_NAME" UI_PANEL_CERT="$UI_DIR/panel.pem" \
    UI_TLS_KEY="$UI_DIR/key.pem" UI_TLS_CERT="$UI_DIR/cert.pem" UI_ADMIN="$STAND_ADMIN" UI_ADMIN_PASSWORD="$UI_DIR/admin-password" \
    UI_LISTENER="$listener" UI_CREDENTIALS=/run/mikan-addons UI_SUPPORT_BOT="$UI_SUPPORT_BOT" \
    node --test "$@" ui.test.mjs
}

ui_ends() {
  status=$?
  trap - EXIT
  set +e
  if [ "$status" != 0 ]; then
    docker compose --project-directory "$STAND_ROOT" logs --tail 60
    journalctl --no-pager -n 60 -u 'mikan-*'
  fi
  stand_remove
  stand_down
  rm -rf "$UI_DIR"
  exit "$status"
}

STAND_PROGRAMS='' STAND_IMAGE=''
while [ $# -gt 0 ]; do
  case "$1" in
    --programs) STAND_PROGRAMS=$(cd "${2:?a directory}" && pwd); shift 2 ;;
    --image) STAND_IMAGE=${2:?an image}; shift 2 ;;
    --postgres) export STAND_POSTGRES="${2:?an image}"; shift 2 ;;
    --) shift; break ;;
    *) usage ;;
  esac
done
[ -n "$STAND_PROGRAMS" ] && [ -n "$STAND_IMAGE" ] || usage
[ "$(id -u)" = 0 ] && [ -n "${SUDO_USER:-}" ] || stand_fail 'this changes the server it runs on: as root, by sudo'
: "${CHROME:?the program of Chromium}" "${FIREFOX:?the program of Firefox}"

trap ui_ends EXIT
trap 'exit 130' INT TERM
stand_up
stand_install
stand_panel
install -d -m 700 "$UI_DIR"
ui_support
for addon in $UI_ADDONS; do ui_addon "$addon"; done
ui_files
ui_test "$@"
