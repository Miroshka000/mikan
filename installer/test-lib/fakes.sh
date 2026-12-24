#!/bin/sh
# A server for the installer's own tests, made of stand-ins: docker, nft, systemctl, ip and ss keep
# what they are asked for in files below TEST_STATE and write every call into TEST_STATE/trace. A
# command they do not know ends with 99 and goes into TEST_STATE/unexpected, so a wrong argument is
# caught even where mikan ignores the result.
#
# Sourced, never run, and only inside a disposable container or on a CI runner:
#
#   . test-lib/fakes.sh
#   fakes_install DIR      the stand-ins into DIR/bin, TEST_STATE=DIR
#   fakes_reset            the server of before the first command: no container, no table, no unit. It fails
#                          as fakes_strict does, for what the server before was asked for goes with it
#   fakes_run COMMAND...   a command whose PATH has the stand-ins and no other tool that changes a
#                          server; one that hangs is ended after five minutes
#   fakes_strict           fails when a stand-in was asked for what it does not know
#
# What a test may put or look for in TEST_STATE:
#
#   on-up                      a program that is run with the id of an addon where docker compose up
#                              is about to start its container; when it fails the container does not
#   docker/addons/<iid>/       a container of addons v3: running (while it does), epoch, restart
#   docker/services/<name>     a service of mikan's own compose.yaml: running or exited
#   docker/database            what is in the database: a dump is a copy of it
#   docker/volumes/<name>      a volume of that compose.yaml, of the egress proxy's
#   docker/networks/<name>     a network, as docker network inspect prints it
#   docker/images              the images that are here
#   nft/tables/<family name>   a table of nftables with its text
#   nft/stopped                the addresses of the set of stops, one on a line
#   nft/ruleset                the rules of the server's own, as nft list ruleset prints them
#   units/<name>               a unit that is enabled and active

fakes_install() {
  TEST_STATE=$1
  export TEST_STATE
  mkdir -p "$TEST_STATE/bin"
  fakes_common >"$TEST_STATE/common"
  for fake in docker nft systemctl ip ss; do
    "fake_$fake" >"$TEST_STATE/bin/$fake"
    chmod +x "$TEST_STATE/bin/$fake"
  done
  # The real tools mikan works with: it limits the memory of a docker command, and packs a backup.
  for tool in sh tar gzip; do ln -sf "$(command -v "$tool")" "$TEST_STATE/bin/$tool"; done
}

fakes_reset() {
  fakes_strict || return 1
  rm -rf "${TEST_STATE:?}/docker" "${TEST_STATE:?}/nft" "${TEST_STATE:?}/units" "${TEST_STATE:?}/unexpected"
  mkdir -p "$TEST_STATE/docker/addons" "$TEST_STATE/docker/services" "$TEST_STATE/docker/networks" "$TEST_STATE/docker/volumes" \
    "$TEST_STATE/nft/tables" "$TEST_STATE/units"
  : >"$TEST_STATE/docker/images"
  : >"$TEST_STATE/docker/database"
  : >"$TEST_STATE/nft/stopped"
  printf 'table inet filter {\n\tchain input {\n\t\ttype filter hook input priority filter; policy accept;\n\t}\n}\n' >"$TEST_STATE/nft/ruleset"
  : >"$TEST_STATE/trace"
  echo '{"Name":"bridge","Driver":"bridge","Internal":false,"EnableIPv6":false,"IPAM":{"Driver":"default","Config":[{"Subnet":"172.17.0.0/16","Gateway":"172.17.0.1"}]},"Options":{},"Containers":{}}' \
    >"$TEST_STATE/docker/networks/bridge"
  echo '{"Name":"host","Driver":"host","Internal":false,"EnableIPv6":false,"IPAM":{"Driver":"default","Config":null},"Options":{},"Containers":{}}' \
    >"$TEST_STATE/docker/networks/host"
}

fakes_run() { timeout 300 env PATH="$TEST_STATE/bin" "$@"; }

fakes_strict() {
  [ -e "$TEST_STATE/unexpected" ] || return 0
  echo 'mikan ran commands nobody expected:' >&2
  cat "$TEST_STATE/unexpected" >&2
  return 1
}

# The beginning of every stand-in: mikan's PATH has none of the tools it is written with.
fakes_common() {
  cat <<'COMMON'
set -eu
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# One write a line: several stand-ins may be at work at once.
trace() { printf '%s\n' "$*" >>"$TEST_STATE/trace"; }
unexpected() {
  echo "stand-in: unexpected command: $*" >&2
  printf '%s\n' "$*" >>"$TEST_STATE/unexpected"
  exit 99
}
fail() {
  echo "$1" >&2
  exit 1
}
COMMON
}

fake_docker() {
  cat <<'DOCKER'
#!/bin/sh
. "$TEST_STATE/common"
trace "docker $*"
state="$TEST_STATE/docker"

# find_addon NAME: iid, of the container of an addon that is there.
find_addon() {
  iid=${1#mikan-addon-}
  [ "$iid" != "$1" ] || unexpected "docker: the container $1"
  [ -d "$state/addons/$iid" ] || fail "Error response from daemon: No such container: $1"
}

create_network() {
  driver='' internal=false ipv6=true subnet='' gateway='' aux='' options=''
  while [ $# -gt 1 ]; do
    case "$1" in
      --internal) internal=true; shift; continue ;;
      --ipv6=false) ipv6=false; shift; continue ;;
      --driver) driver=$2 ;;
      --subnet) subnet=$2 ;;
      --gateway) gateway=$2 ;;
      --aux-address) aux="\"${2%%=*}\":\"${2#*=}\"" ;;
      --opt) options="$options${options:+,}\"${2%%=*}\":\"${2#*=}\"" ;;
      *) unexpected "docker network create: $1" ;;
    esac
    shift 2
  done
  [ ! -e "$state/networks/$1" ] || fail "Error response from daemon: network with name $1 already exists"
  printf '{"Name":"%s","Driver":"%s","Internal":%s,"EnableIPv6":%s,"IPAM":{"Driver":"default","Config":[{"Subnet":"%s","IPRange":"","Gateway":"%s","AuxiliaryAddresses":{%s}}]},"Options":{%s},"Containers":{}}\n' \
    "$1" "$driver" "$internal" "$ipv6" "$subnet" "$gateway" "$aux" "$options" >"$state/networks/$1"
}

remove_network() {
  [ -e "$state/networks/$1" ] || fail "Error response from daemon: network $1 not found"
  for running in "$state"/addons/*/running; do
    [ ! -e "$running" ] || fail "Error response from daemon: network $1 has active endpoints"
  done
  rm "${state:?}/networks/${1:?}"
}

# The containers by their ids, which are <epoch>.<iid>: one made anew has another.
inspect_addons() {
  comma=''
  printf '['
  for id in "$@"; do
    iid=${id#*.}
    [ "$(cat "$state/addons/$iid/epoch" 2>/dev/null)" = "${id%%.*}" ] || fail "Error response from daemon: No such container: $id"
    running=false
    [ ! -e "$state/addons/$iid/running" ] || running=true
    printf '%s{"Id":"%s","Name":"/mikan-addon-%s","RestartCount":0,"State":{"Running":%s,"Restarting":false,"OOMKilled":false,"StartedAt":"2026-12-01T10:00:00.5Z"},"Config":{"Labels":{"mikan.iid":"%s","mikan.epoch":"%s"}}}' \
      "$comma" "$id" "$iid" "$running" "$iid" "${id%%.*}"
    comma=,
  done
  echo ']'
}

# up_addon IID: the one container of the compose file of addons v3.
up_addon() {
  file=/opt/mikan/addons/v3/compose.json
  grep -q "\"mikan.iid\": \"$1\"" "$file" || fail "no such service: $1"
  epoch=$(sed -n 's/.*"mikan\.epoch": "\([0-9]*\)".*/\1/p' "$file")
  image=$(sed -n 's/.*"image": "\([^"]*\)".*/\1/p' "$file")
  grep -qxF "$image" "$state/images" || fail "Error response from daemon: No such image: $image"
  [ -e "$state/networks/mikan-addons-v3" ] || fail 'network mikan-addons-v3 declared as external, but could not be found'
  [ -d "/run/mikan-addons/$1" ] || fail "invalid mount config for type \"bind\": bind source path does not exist: /run/mikan-addons/$1"
  if [ -x "$TEST_STATE/on-up" ]; then "$TEST_STATE/on-up" "$1"; fi
  mkdir -p "$state/addons/$1"
  echo "$epoch" >"$state/addons/$1/epoch"
  echo unless-stopped >"$state/addons/$1/restart"
  : >"$state/addons/$1/running"
}

# start_services NAME...: services of mikan's own compose.yaml.
start_services() {
  for service in "$@"; do
    grep -qx "  $service:" /opt/mikan/compose.yaml || fail "no such service: $service"
    echo running >"$state/services/$service"
    [ "$service" != egress ] || : >"$state/volumes/mikan_egress-policy"
    [ "$service" != egress ] || : >"$state/volumes/mikan_egress-spool"
  done
}

runs() { [ "$(cat "$state/services/$1" 2>/dev/null)" = running ]; }

# compose for mikan's own project, the panel and what is beside it.
compose_mikan() {
  case "$*" in
    'ps --all --format json')
      for service in "$state"/services/*; do
        [ -e "$service" ] || continue
        printf '{"ID":"service-%s","Service":"%s","State":"%s"}\n' "${service##*/}" "${service##*/}" "$(cat "$service")"
      done ;;
    'up -d --no-deps '*)
      shift 3
      start_services "$@" ;;
    'up -d --wait --wait-timeout 120 postgres') start_services postgres ;;
    'up -d panel') start_services panel ;;
    # shellcheck disable=SC2046 # a service's name has no space
    'up -d') start_services $(sed -n 's/^  \([a-z]*\):$/\1/p' /opt/mikan/compose.yaml) ;;
    'restart')
      for service in "$state"/services/*; do
        [ ! -e "$service" ] || echo running >"$service"
      done ;;
    'stop')
      for service in "$state"/services/*; do
        [ ! -e "$service" ] || echo exited >"$service"
      done ;;
    'down')
      for service in "$state"/services/*; do
        [ ! -e "$service" ] || rm "${state:?}/services/${service##*/}"
      done ;;
    'exec -T panel mikan health') runs panel ;;
    'run --rm --no-deps -T --name mikan-database-'*' panel database backup /data/panel/backup.dump')
      runs postgres || fail 'the database does not run'
      cp "$state/database" /opt/mikan/data/panel/backup.dump ;;
    'run --rm --no-deps -T --name mikan-database-'*' panel database restore /data/panel/restore.dump')
      runs postgres || fail 'the database does not run'
      cp /opt/mikan/data/panel/restore.dump "$state/database" ;;
    *) unexpected "docker compose $*" ;;
  esac
}

case "$*" in
  'info --format {{json .SecurityOptions}}') echo '["name=seccomp,profile=builtin","name=cgroupns"]' ;;
  'info --format {{.DockerRootDir}}
{{json .DriverStatus}}')
    printf '%s\n[["Backing Filesystem","extfs"]]\n' "$TEST_STATE" ;;
  'network ls --no-trunc --format {{.ID}} {{.Name}}')
    for network in "$state"/networks/*; do echo "network-${network##*/} ${network##*/}"; done ;;
  'network inspect --format {{json .}} '*)
    shift 4
    for id in "$@"; do cat "$state/networks/${id#network-}"; done ;;
  'network create '*)
    shift 2
    create_network "$@" ;;
  'network rm mikan-addons' | 'network rm mikan-addons-v3') remove_network "$3" ;;
  'volume inspect --format {{.Mountpoint}} mikan_pg-data') fail 'Error response from daemon: get mikan_pg-data: no such volume' ;;
  'volume rm --force mikan_egress-policy mikan_egress-spool')
    [ ! -e "$state/services/egress" ] || fail 'Error response from daemon: remove mikan_egress-policy: volume is in use'
    rm -f "${state:?}/volumes/$4" "${state:?}/volumes/$5" ;;
  # An image is of a few megabytes and has no VOLUME.
  'manifest inspect '*) echo '{"schemaVersion":2,"layers":[{"size":4194304}]}' ;;
  'image inspect --format {{json .Config}} '*)
    grep -qxF "$5" "$state/images" || fail "Error response from daemon: No such image: $5"
    echo '{"Entrypoint":["/addon"],"Volumes":null}' ;;
  'image inspect '*) grep -qxF "$3" "$state/images" || fail "Error response from daemon: No such image: $3" ;;
  # Nothing was built here with mikan addon build.
  'image ls --format {{.Repository}}:{{.Tag}} --filter reference=mikan-local/*') ;;
  'pull --quiet '*) echo "$3" >>"$state/images" ;;
  # A name without a digest is that of a release: this server's registry has none.
  'pull '*) fail "Error response from daemon: manifest for $2 not found: manifest unknown" ;;
  'ps -a -q --no-trunc --filter label=mikan.iid')
    for addon in "$state"/addons/*; do
      [ ! -e "$addon/epoch" ] || echo "$(cat "$addon/epoch").${addon##*/}"
    done ;;
  'ps --all --quiet --filter label=com.docker.compose.project=mikan --filter label=com.docker.compose.service='*)
    if [ -e "$state/services/${7##*=}" ]; then echo "service-${7##*=}"; fi ;;
  'container inspect '*)
    shift 2
    inspect_addons "$@" ;;
  'inspect --format {{.Config.User}} service-egress') echo 65533:65533 ;;
  'stop -t 10 '*)
    find_addon "$4"
    rm -f "${state:?}/addons/${iid:?}/running" ;;
  'kill '*)
    find_addon "$2"
    [ -e "$state/addons/$iid/running" ] || fail "Error response from daemon: cannot kill container: $2: container is not running"
    rm "${state:?}/addons/${iid:?}/running" ;;
  'update --restart=no '*)
    find_addon "$3"
    echo no >"$state/addons/$iid/restart" ;;
  'rm -f -v '*)
    find_addon "$4"
    rm -r "${state:?}/addons/${iid:?}" ;;
  'stop service-'*) ;;
  'rm --force service-'*)
    service=${3#service-}
    rm "${state:?}/services/${service:?}" ;;
  'compose -p mikan-addons-v3 -f /opt/mikan/addons/v3/compose.json up -d --force-recreate --renew-anon-volumes --remove-orphans=false '*)
    [ $# = 11 ] || unexpected "docker $*"
    up_addon "${11}" ;;
  'compose --project-directory /opt/mikan '*)
    shift 3
    compose_mikan "$@" ;;
  *) unexpected "docker $*" ;;
esac
DOCKER
}

# Tables are made and taken away, and a set has its elements; the rules in them are text.
fake_nft() {
  cat <<'NFT'
#!/bin/sh
. "$TEST_STATE/common"
state="$TEST_STATE/nft"

# The script on stdin, statement by statement. Each goes into the trace once it is done.
run_script() {
  inside=''
  while IFS= read -r line; do
    if [ "$inside" ]; then
      if [ "$line" = '}' ]; then inside=''; else printf '%s\n' "$line" >>"$inside"; fi
      continue
    fi
    table=${line#delete }
    table=${table#flush }
    table=${table#table }
    table=${table%% \{*}
    case "$line" in
      'table '*' {}') [ -e "$state/tables/$table" ] || : >"$state/tables/$table" ;;
      'table '*' {') inside="$state/tables/$table" ;;
      'delete table '*)
        [ -e "$state/tables/$table" ] || fail 'Error: Could not process rule: No such file or directory'
        rm "${state:?}/tables/${table:?}"
        [ "$table" != 'inet mikan_addons_stop' ] || : >"$state/stopped" ;;
      'flush table '*) : >"$state/tables/$table" ;;
      'flush set inet mikan_addons_stop stopped') : >"$state/stopped" ;;
      'add element inet mikan_addons_stop stopped { '*' }')
        addresses=${line#*\{ }
        printf '%s\n' "${addresses% \}}" | sed 's/, /\n/g' | sort -u - "$state/stopped" -o "$state/stopped" ;;
      *) unexpected "nft: $line" ;;
    esac
    trace "nft: $line"
  done
}

show_table() {
  echo "table $1 {"
  cat "$state/tables/$1"
  echo '}'
}

trace "nft $*"
case "$*" in
  '-f -') run_script ;;
  '-s -t list ruleset')
    cat "$state/ruleset"
    for table in "$state"/tables/*; do
      [ ! -e "$table" ] || show_table "${table##*/}"
    done ;;
  'list tables')
    for table in "$state"/tables/*; do
      [ ! -e "$table" ] || echo "table ${table##*/}"
    done ;;
  '-s -t list table '*)
    [ -e "$state/tables/$5 $6" ] || fail 'Error: No such file or directory'
    show_table "$5 $6" ;;
  *) unexpected "nft $*" ;;
esac
NFT
}

fake_systemctl() {
  cat <<'SYSTEMCTL'
#!/bin/sh
. "$TEST_STATE/common"
trace "systemctl $*"
units="$TEST_STATE/units"
case "$*" in
  daemon-reload | 'reset-failed '*) ;;
  'enable --now '*)
    shift 2
    [ "$1" != --no-block ] || shift
    [ $# = 1 ] || unexpected "systemctl enable --now $*"
    [ -e "/etc/systemd/system/$1" ] || fail "Failed to enable unit: Unit file $1 does not exist."
    : >"$units/$1" ;;
  'disable --now '*)
    shift 2
    for unit in "$@"; do rm -f "${units:?}/${unit:?}"; done ;;
  'is-active '*)
    shift
    code=0
    for unit in "$@"; do
      if [ -e "$units/$unit" ]; then echo active; else echo inactive; code=3; fi
    done
    exit "$code" ;;
  *) unexpected "systemctl $*" ;;
esac
SYSTEMCTL
}

fake_ip() {
  cat <<'IP'
#!/bin/sh
. "$TEST_STATE/common"
[ "$*" = '-4 route show table all' ] || unexpected "ip $*"
echo 'default via 203.0.113.1 dev eth0 proto static'
echo '203.0.113.0/24 dev eth0 proto kernel scope link src 203.0.113.10'
IP
}

# The egress proxy listens where compose.yaml tells it to for as long as it runs. No other port is asked for
# but to find it free.
fake_ss() {
  cat <<'SS'
#!/bin/sh
. "$TEST_STATE/common"
case "$*" in
  -Hltnp) ;;
  '-Hlntp sport = :'*) exit 0 ;;
  *) unexpected "ss $*" ;;
esac
[ "$(cat "$TEST_STATE/docker/services/egress" 2>/dev/null)" = running ] || exit 0
listen=$(sed -n 's/.*MIKAN_EGRESS_LISTEN: "\(.*\)"/\1/p' /opt/mikan/compose.yaml)
echo "LISTEN 0 4096 $listen 0.0.0.0:* users:((\"mikan-egress\",pid=77,fd=5))"
SS
}
