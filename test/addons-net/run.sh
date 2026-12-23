#!/usr/bin/env sh
# The checks of the addons' network (§16.12): real containers, the real Docker and nftables, the
# commands of the installer and the egress proxy. stand.sh makes the server and driver/ checks it.
#
#   run.sh --build DIR            builds the programs into DIR with this machine's Go (on Linux, with
#                                 gcc and a static libc)
#   run.sh --mode host --programs DIR --image IMAGE [--ufw | --panel] [-- ARGS]
#                                 as root on a server nobody needs, with systemd: CI's virtual machine.
#                                 It must show everything, with --ufw only what ufw has a say in, and
#                                 with --panel what takes the panel itself, which runs there then
#   run.sh --mode dind --programs DIR [--image IMAGE] [--server IMAGE] [--panel] [-- ARGS]
#                                 in a Docker inside of this machine's, Docker Desktop's too. What
#                                 its kernel and a server without systemd cannot show is named
#
# --postgres IMAGE is another PostgreSQL for --panel than the installer's, one this machine has.
#
# DIR has mikan as well, the installer's binary: for dind it is linked statically, as the server is
# Alpine (RUSTFLAGS='-C target-feature=+crt-static' cargo build --target x86_64-unknown-linux-gnu).
# IMAGE is the image of mikan; without it one is made of DIR's mikan-egress and, for --panel,
# mikan-panel. --server is the image of the server, which is built of Dockerfile.stand otherwise.
# ARGS go to the driver: -test.run TestFlushedFirewall.
set -eu
here=$(cd "$(dirname "$0")" && pwd)

usage() {
  sed -n '2,21s/^# \{0,1\}//p' "$0" >&2
  exit 2
}

build() {
  mkdir -p "$1"
  to=$(cd "$1" && pwd)
  cd "$here/../.."
  CGO_ENABLED=1 go build -ldflags '-linkmode external -extldflags -static' -o "$to/probe" ./test/addons-net/probe
  export CGO_ENABLED=0
  go build -o "$to/dnsauth" ./test/addons-net/dnsauth
  go build -o "$to/target" ./test/e2e/target
  go build -o "$to/admin" ./test/addons-net/admin
  go build -o "$to/mikan-egress" ./cmd/mikan-egress
  # For an image made here: the panel has the web interface in it, which not every checkout has built.
  if [ -e web/dist/index.html ]; then go build -o "$to/mikan-panel" ./cmd/mikan; fi
  go vet -tags addonsnet ./test/addons-net/driver # the only place it is built
  go test -c -tags addonsnet -o "$to/driver" ./test/addons-net/driver
}

# checks makes the server, runs the driver on it with the arguments, and takes everything off again.
checks() {
  # shellcheck source=test/addons-net/stand.sh
  . "$here/stand.sh"
  STAND_PROGRAMS=$programs STAND_IMAGE=$image STAND_UFW=$ufw STAND_POSTGRES=$postgres
  trap stand_ends EXIT
  trap 'exit 130' INT TERM
  stand_up
  if [ "$mode" = host ] && [ -n "$STAND_LACKS" ]; then stand_fail 'this server has to show everything'; fi
  stand_install
  if [ "$panel" = 1 ]; then stand_panel; fi
  stand_env "$programs/driver" -test.v -test.timeout 25m "$@"
  # What the panel wakes its host by is up still, after all the checks have asked of it.
  if [ "$panel" = 1 ]; then systemctl is-active mikan-update-request.path || stand_fail 'the host hears the panel no more'; fi
  stand_off
}

# What there is to see when a check fails, then the end.
stand_ends() {
  status=$?
  trap - EXIT
  set +e
  if [ "$status" != 0 ]; then
    nft list ruleset | head -n 300
    docker ps -a
    docker compose --project-directory "$STAND_ROOT" logs --tail 40
    # Whom the proxy asks for names, and whom the server does.
    cat /etc/docker/daemon.json
    cat "$(docker inspect --format '{{.ResolvConfPath}}' mikan-egress-1)" /etc/resolv.conf /run/systemd/resolve/resolv.conf
    if [ "$mode" = host ]; then
      journalctl --no-pager -n 150 -u 'mikan-*'
    else
      tail -n 30 "$STAND_RUN"/units/*.log
    fi
  fi
  stand_remove
  stand_down
  exit "$status"
}

# docker_settings sets this server's Docker as some admins have it, and as dind's is: without the userland
# proxy a published port is a rule of the firewall alone. Some of CI's machines name a DNS of their own
# there. Every container gets it instead of the server's, and it knows nothing of the stand's zone.
docker_settings() {
  mkdir -p /etc/docker
  settings=$(cat /etc/docker/daemon.json 2>/dev/null || echo '{}')
  printf '%s' "$settings" | jq 'del(.dns) + {"userland-proxy": false}' >/etc/docker/daemon.json
  systemctl restart docker
}

# inside is the server of dind. Its Docker must not take units.sh for the systemd that makes cgroups.
inside() {
  mkdir -p /run/netstand/units /run/systemd/system /etc/systemd/system /etc/docker
  echo '{"userland-proxy": false, "exec-opts": ["native.cgroupdriver=cgroupfs"]}' >/etc/docker/daemon.json
  install -m 755 "$here/units.sh" /usr/local/bin/systemctl
  printf 'table bridge netstand_look {}\ndelete table bridge netstand_look\n' | nft -f - 2>/dev/null ||
    install -m 755 "$here/nobridge.sh" /usr/local/bin/nft
  systemctl start docker
  tries=0
  until docker info >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ "$tries" -lt 120 ] || { tail -n 40 /run/netstand/units/docker.log >&2; exit 1; }
    sleep 0.5
  done
  if [ -n "$image$postgres" ]; then docker load -i "$programs/images.tar"; fi
  STAND_SLACK=4 # somebody works on this machine
  checks "$@"
}

# What ufw has a say in.
under_ufw='TestGatewayIsReached|TestServerIsClosed|TestNoWayOut|TestNobodyComesIn|TestUfwHasTwoDoors|TestProxyLetsOutToTheListAlone'

# What takes the panel itself, and what the rest must be with it there too: the addons it has installed
# get to its listener and no further.
with_panel='TestPanel|TestGatewayIsReached|TestServerIsClosed|TestProxyLetsOutToTheListAlone|TestConnectionsOfOneAddress|TestEmergencyStop|TestDockerRestart'

mode='' programs='' image='' server='' postgres='' ufw=0 panel=0
while [ $# -gt 0 ]; do
  case "$1" in
    --build)
      build "${2:?a directory}"
      exit ;;
    --mode) mode=${2:?host or dind}; shift 2 ;;
    --programs) programs=${2:?a directory}; shift 2 ;;
    --image) image=${2:?an image}; shift 2 ;;
    --server) server=${2:?an image}; shift 2 ;;
    --postgres) postgres=${2:?an image}; shift 2 ;;
    --ufw) ufw=1; shift ;;
    --panel) panel=1; shift ;;
    --) shift; break ;;
    *) usage ;;
  esac
done
[ -n "$programs" ] && [ "$ufw$panel" != 11 ] || usage
if [ "$panel" = 1 ] && [ $# = 0 ]; then set -- -test.run "$with_panel"; fi
if [ "$mode" != dind ]; then programs=$(cd "$programs" && pwd); fi

case "$mode" in
  host)
    [ "$(id -u)" = 0 ] || { echo 'run.sh --mode host changes the server it runs on: as root' >&2; exit 1; }
    docker_settings
    if [ "$ufw" = 1 ] && [ $# = 0 ]; then set -- -test.run "$under_ufw"; fi
    checks "$@" ;;
  dind)
    [ "$ufw" = 0 ] || usage
    if [ -z "$server" ]; then
      server=mikan-addons-net-server
      docker build -t "$server" -f "$here/Dockerfile.stand" "$here"
    fi
    # shellcheck disable=SC2086 # either may be empty
    if [ -n "$image$postgres" ]; then docker save -o "$programs/images.tar" $image $postgres; fi
    if [ "$panel" = 1 ]; then set -- --panel -- "$@"; else set -- -- "$@"; fi
    exec docker run --rm --privileged --sysctl net.ipv6.conf.all.disable_ipv6=0 \
      -v "$here:/stand:ro" -v "$programs:/programs:ro" --entrypoint sh "$server" \
      /stand/run.sh --mode inside --programs /programs ${image:+--image "$image"} ${postgres:+--postgres "$postgres"} "$@" ;;
  inside) inside "$@" ;;
  *) usage ;;
esac
