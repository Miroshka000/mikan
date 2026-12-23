#!/bin/sh
# systemctl of a server that has no systemd: run.sh --mode dind puts it there under that name. It
# knows Docker, the units of addons v3 (installer/src/host/addon_units.rs) and the panel's own, and any other word of
# the installer's to systemd is an error. A unit that is started is a process of its own here.
set -eu
state=/run/netstand/units
mkdir -p "$state"

# begin NAME COMMAND...: runs it on its own, unless it runs already.
begin() {
  name=${1:?a unit}
  shift
  if is_up "$name"; then return 0; fi
  setsid "$@" >>"$state/$name.log" 2>&1 </dev/null &
  echo $! >"$state/$name.pid"
}

is_up() { [ -s "$state/$1.pid" ] && kill -0 "$(cat "$state/$1.pid")" 2>/dev/null; }

# An empty file is a unit that is down.
end() {
  if is_up "$1"; then
    pid=$(cat "$state/$1.pid")
    kill -- "-$pid" 2>/dev/null || kill "$pid" 2>/dev/null || true # it ended in between
    while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done
  fi
  : >"$state/$1.pid"
}

start() {
  case "$1" in
    docker)
      begin docker dind dockerd --host=unix:///var/run/docker.sock ;;
    mikan-addons-net.service)
      # Active once it is done; it waits for the lock of whoever starts it.
      begin "$1" sh -c "mikan addon net up && exec sleep 1000000" ;;
    mikan-addons-watch.service)
      begin "$1" sh -c "while :; do mikan addon net watch; sleep 1; done" ;;
    mikan-addon-stop.path)
      begin "$1" sh -c 'while :; do
        [ -z "$(ls -A /opt/mikan/data/panel/addons/stop 2>/dev/null)" ] || mikan addon stop --requested
        sleep 0.1
      done' ;;
    mikan-addon-stop.timer)
      begin "$1" sh -c "while sleep 60; do mikan addon stop --requested; done" ;;
    mikan-addon-health.timer)
      begin "$1" sh -c "while sleep 60; do
        systemctl start mikan-addons-net.service mikan-addons-watch.service mikan-addon-stop.path mikan-addon-stop.timer mikan-update-request.path
        mikan addon health --requested
      done" ;;
    mikan-update-request.path)
      begin "$1" sh -c 'while sleep 0.1; do
        [ ! -e /opt/mikan/data/panel/update/request ] || mikan update --requested
      done' ;;
    # Nobody asks for these here.
    mikan-update.timer | mikan-doctor-request.path | mikan-restart-request.path) begin "$1" sleep 1000000 ;;
    mikan-addon-stop.service) mikan addon stop --requested ;;
    mikan-addon-health.service) mikan addon health --requested ;;
    *) echo "units.sh: no unit $1" >&2; exit 5 ;;
  esac
}

verb=$1
shift
# The switches that change nothing here: a start is the start of a process, which nobody waits for.
units=''
for arg in "$@"; do
  case "$arg" in --now | --no-block) ;; *) units="$units $arg" ;; esac
done
case "$verb" in
  daemon-reload | reset-failed) ;;
  start | enable) for unit in $units; do start "$unit"; done ;;
  stop | disable) for unit in $units; do end "$unit"; done ;;
  restart) for unit in $units; do end "$unit"; start "$unit"; done ;;
  try-restart) for unit in $units; do if is_up "$unit"; then end "$unit"; start "$unit"; fi; done ;;
  is-active)
    status=0
    for unit in $units; do if is_up "$unit"; then echo active; else echo inactive; status=3; fi; done
    exit "$status" ;;
  *) echo "units.sh: systemctl $verb is not played here" >&2; exit 1 ;;
esac
