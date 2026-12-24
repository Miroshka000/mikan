# shellcheck shell=sh
# The server of the addons' network stand (§16.12), as functions run.sh calls on it, as root:
#
#   stand_docker [MIRROR]
#                   Docker without its userland proxy and without a DNS of its own, once before the
#                   rest; MIRROR is where it takes the images of Docker Hub from
#   stand_up        an internet behind this server, with a DNS of its own, and a look at what this
#                   server can show at all
#   stand_install   a mikan in /opt/mikan with addons v3 on, by the commands of the installer
#   stand_panel     PostgreSQL and the panel of that mikan, with an admin, and the units by which the
#                   panel wakes its host
#   stand_local MANIFEST [SIG]
#                   an addon of the admin's own, approved in that panel; prints its id. The host starts
#                   it by itself: mikan addon apply waits for that
#   stand_off       switches addons v3 off, and fails when that leaves something on the server
#   stand_remove    takes the mikan off again, and its database
#   stand_down      takes the internet away
#
# Without stand_panel no panel runs, and the driver plays it (test/addons-net/driver). What it has to
# know it gets by stand_env, so the same checks run on a server these functions have not made.
#
# STAND_PROGRAMS   the directory of mikan, mikan-egress, probe, dnsauth and target; of admin for
#                  stand_local
# STAND_IMAGE      the image of mikan, which Docker has here; without it one is made of mikan-egress,
#                  and of mikan-panel where that is
# STAND_POSTGRES   the image of PostgreSQL; without it the one of compose.yaml, from a mirror
# STAND_UFW=1      ufw is on and lets nothing in
# STAND_SLACK      by how much the limits of time are longer than on a server with nothing else to do
#
# The internet is a network namespace with a wire to this server, 11.77.0.0/24. Nobody on the real
# internet uses these addresses in public, and the proxy takes them for public ones. Private
# networks and the clouds' metadata are there under their own addresses, and they answer: that
# an addon does not get to them must be the firewall's doing.
STAND_ROOT=/opt/mikan # as the installer has it: nothing else can be here
STAND_RUN=/run/netstand
# The programs that run here, for every user of the server: the driver has the probe run as the proxy's,
# whom a directory below somebody's home shuts out. /run may be mounted noexec.
STAND_BIN=/usr/local/lib/netstand
STAND_ZONE=addons-net.test
STAND_WIRE=netstand0
STAND_SERVER=11.77.0.1
STAND_SERVER6=2a11:7700::1
STAND_INTERNET=11.77.0.10
STAND_INTERNET6=2a11:7700::10
STAND_OTHER=11.77.0.11
STAND_DNS=11.77.0.53
STAND_CLOSED='10.77.0.10 172.20.77.10 192.168.77.10 100.64.77.10 169.254.169.254 100.100.100.200'
STAND_SUBNET=172.30.0.0/24
STAND_GATEWAY=172.30.0.1
STAND_PANEL_PORT=2054
STAND_PANEL_NAME=panel.$STAND_ZONE
STAND_ADMIN='admin'
# The secret path of the panel, which it would choose by itself otherwise.
STAND_ADMIN_PATH=netstand-admin-path-0000
# What tells systemd-resolved of the zone.
STAND_RESOLVED=/etc/systemd/resolved.conf.d/netstand.conf
# Whom the image of mikan runs as (installer/src/docker.rs).
STAND_APP=65532
# What the installer watches a panel with, without the terminal of support (installer/src/host.rs).
STAND_UNITS='mikan-update.timer mikan-update-request.path mikan-doctor-request.path mikan-restart-request.path'
STAND_LACKS=''

stand_say() { echo "stand: $*" >&2; }

stand_fail() {
  stand_say "$*"
  exit 1
}

# What the kernel and the system can show, once their modules are asked for. A stand that cannot
# make a table of nftables shows nothing at all, and that is a failure, not a pass.
stand_coverage() {
  for module in nf_tables br_netfilter nft_meta_bridge nft_connlimit nft_fib_inet nft_reject_inet; do
    modprobe "$module" 2>/dev/null || true # built in, or missing: what counts is below
  done
  stand_has_family inet || stand_fail 'the kernel makes no table of nftables: none of this can be shown here'
  STAND_LACKS=''
  stand_has_family bridge || STAND_LACKS="$STAND_LACKS bridge-family"
  [ -e /proc/sys/net/bridge/bridge-nf-call-iptables ] || STAND_LACKS="$STAND_LACKS br_netfilter"
  [ -e /proc/sys/net/ipv6 ] || STAND_LACKS="$STAND_LACKS ipv6"
  # units.sh plays systemd where there is none.
  if [ ! -d /run/systemd/system ] || [ -d "$STAND_RUN/units" ]; then STAND_LACKS="$STAND_LACKS systemd"; fi
  stand_say "kernel $(uname -r), $(nft --version), Docker $(docker version --format '{{.Server.Version}}'), not covered:${STAND_LACKS:- nothing}"
}

stand_has_family() {
  printf 'table %s netstand_look {}\ndelete table %s netstand_look\n' "$1" "$1" | "$(stand_real_nft)" -f - 2>/dev/null
}

# nobridge.sh may stand before the nft of this server.
stand_real_nft() { if [ -x /usr/sbin/nft ]; then echo /usr/sbin/nft; else command -v nft; fi; }

# stand_docker sets this server's Docker as some admins have it, and as dind's is: without the userland
# proxy a published port is a rule of the firewall alone. Some of CI's machines name a DNS of their own
# there. Every container gets it instead of the server's, and it knows nothing of the stand's zone.
stand_docker() {
  mkdir -p /etc/docker
  settings=$(cat /etc/docker/daemon.json 2>/dev/null || echo '{}')
  printf '%s' "$settings" | jq "del(.dns) + {\"userland-proxy\": false} ${1:+| .\"registry-mirrors\" = [\"$1\"]}" >/etc/docker/daemon.json
  systemctl restart docker
}

stand_up() {
  mkdir -p "$STAND_RUN"
  install -d -m 755 "$STAND_BIN"
  for name in probe dnsauth target; do install -m 755 "$STAND_PROGRAMS/$name" "$STAND_BIN/$name"; done
  stand_coverage
  # The network namespace lives as long as this process.
  unshare -n sleep 1000000 &
  echo $! >"$STAND_RUN/internet.pid"
  stand_wait 'the namespace of the internet' stand_is_apart
  # The far end is found by its index: BusyBox gives it no name of ours.
  ip link add "$STAND_WIRE" type veth
  end=$(grep -lx "$(cat "/sys/class/net/$STAND_WIRE/iflink")" /sys/class/net/*/ifindex | cut -d/ -f5)
  ip link set "$end" netns "$(cat "$STAND_RUN/internet.pid")"
  ip addr add "$STAND_SERVER/24" dev "$STAND_WIRE"
  ip link set "$STAND_WIRE" up
  stand_far ip link set lo up
  for addr in $STAND_INTERNET $STAND_OTHER $STAND_DNS; do stand_far ip addr add "$addr/24" dev "$end"; done
  for addr in $STAND_CLOSED; do stand_far ip addr add "$addr/32" dev "$end"; done
  stand_far ip link set "$end" up
  stand_far ip route add default via "$STAND_SERVER"
  for addr in $STAND_CLOSED; do ip route add "$addr/32" via "$STAND_INTERNET"; done
  if [ -e /proc/sys/net/ipv6 ]; then
    echo 0 >"/proc/sys/net/ipv6/conf/$STAND_WIRE/disable_ipv6"
    ip -6 addr add "$STAND_SERVER6/64" dev "$STAND_WIRE"
    stand_far ip -6 addr add "$STAND_INTERNET6/64" dev "$end"
  fi
  # Without these the kernel itself would drop a packet that comes from the wrong side.
  echo 0 >/proc/sys/net/ipv4/conf/all/rp_filter
  echo 0 >"/proc/sys/net/ipv4/conf/$STAND_WIRE/rp_filter"
  # As on a server that gives a VPN's clients the internet: whoever asks gets out under its address.
  iptables -t nat -A POSTROUTING -o "$STAND_WIRE" -j MASQUERADE
  stand_internet
  stand_resolver
  if [ "${STAND_UFW:-0}" = 1 ]; then
    ufw allow 22/tcp >/dev/null
    ufw default deny incoming >/dev/null
    ufw --force enable >/dev/null
  fi
}

# The namespace is one of its own by now, not this server's.
stand_is_apart() {
  [ "$(readlink "/proc/$(cat "$STAND_RUN/internet.pid")/ns/net")" != "$(readlink /proc/self/ns/net)" ]
}

# stand_far runs a command on the internet.
stand_far() { nsenter -t "$(cat "$STAND_RUN/internet.pid")" -n "$@"; }

# stand_wait WHAT COMMAND...: until the command succeeds, for up to a minute.
stand_wait() {
  what=$1
  shift
  tries=0
  until "$@" >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ "$tries" -lt 300 ] || stand_fail "$what is not there after a minute"
    sleep 0.2
  done
}

# The hosts of the internet, one program on all of its addresses, and the DNS of the zone. Both
# write down what comes to them. No name that is allowed leads where the panel's does: the proxy
# closes that address too.
stand_internet() {
  names=''
  for name in allowed other panel private metadata mixed rebind rebound; do names="$names${names:+,}$name.$STAND_ZONE"; done
  stand_far "$STAND_BIN/target" -journal -tls :443 -tls-name "$names" -tls-dir "$STAND_RUN" >"$STAND_RUN/target.log" &
  stand_far "$STAND_BIN/probe" listen -udp "$STAND_INTERNET:443" >/dev/null &
  stand_far "$STAND_BIN/dnsauth" -zone "$STAND_ZONE" -listen "$STAND_DNS:53" \
    -rr "allowed 0 A $STAND_INTERNET" -rr "other 0 A $STAND_OTHER" -rr "panel 0 A $STAND_OTHER" \
    -rr 'private 0 A 10.77.0.10' -rr 'metadata 0 A 169.254.169.254' -rr 'loop 0 A 127.0.0.1' \
    -rr "server 0 A $STAND_SERVER" -rr "server6 0 AAAA $STAND_SERVER6" -rr "gateway 0 A $STAND_GATEWAY" \
    -rr 'telegram4 0 A 149.154.167.220' -rr 'telegram6 0 AAAA 2001:b28:f23d:f001::a' \
    -rr "mixed 0 A 127.0.0.1,$STAND_INTERNET" -rr 'mixed 0 AAAA ::1' \
    -rr "rebind 0 A $STAND_INTERNET | 127.0.0.1 | $STAND_INTERNET | $STAND_SERVER" \
    -rr "rebound 0 A 127.0.0.1 | $STAND_INTERNET | $STAND_SERVER | $STAND_INTERNET" >"$STAND_RUN/dnsauth.log" &
  stand_wait 'the internet' stand_answers
}

# The probe ends well whatever it finds, and says so in its report.
stand_answers() {
  report=$("$STAND_BIN/probe" tcp -timeout 1s "$STAND_INTERNET:443" "$STAND_DNS:53") &&
    [ "$(echo "$report" | grep -o '"outcome":"passed"' | wc -l)" = 2 ]
}

# The proxy asks this server's own name servers. A container gets those systemd-resolved has, all in one
# list, and the proxy believes the first that answers: that is the one of the server's own setting,
# as those of its links come after it and in any order.
stand_resolver() {
  if [ -e /run/systemd/resolve/resolv.conf ]; then
    mkdir -p "$(dirname "$STAND_RESOLVED")"
    printf '[Resolve]\nDNS=%s\nDomains=~%s\n' "$STAND_DNS" "$STAND_ZONE" >"$STAND_RESOLVED"
    systemctl restart systemd-resolved
    stand_wait "the zone's name server, before the others," stand_dns_first
  else
    echo "nameserver $STAND_DNS" >/etc/resolv.conf
  fi
}

stand_dns_first() { [ "$(sed -n 's/^nameserver //p' /run/systemd/resolve/resolv.conf | head -n 1)" = "$STAND_DNS" ]; }

stand_install() {
  [ ! -e "$STAND_ROOT" ] || stand_fail "$STAND_ROOT is there already: this is no server to try things on"
  if [ -z "${STAND_IMAGE:-}" ]; then
    # The proxy, and the panel for whoever starts it: nothing else of the image runs here.
    install -D -m 755 "$STAND_PROGRAMS/mikan-egress" "$STAND_RUN/image/usr/local/bin/mikan-egress"
    if [ -e "$STAND_PROGRAMS/mikan-panel" ]; then
      install -m 755 "$STAND_PROGRAMS/mikan-panel" "$STAND_RUN/image/usr/local/bin/mikan"
    fi
    STAND_IMAGE=mikan-netstand:egress
    tar -C "$STAND_RUN/image" -c usr |
      docker import --change 'ENV PATH=/usr/local/bin' --change 'ENTRYPOINT ["/usr/local/bin/mikan"]' - "$STAND_IMAGE" >/dev/null
  fi
  install -m 755 "$STAND_PROGRAMS/mikan" /usr/local/bin/mikan
  touch "$STAND_RUN/installed"
  mkdir -p "$STAND_ROOT/data/panel" "$STAND_ROOT/secrets"
  chown "$STAND_APP:$STAND_APP" "$STAND_ROOT/data/panel"
  chmod 700 "$STAND_ROOT/secrets"
  cat >"$STAND_ROOT/config.json" <<EOF
{
  "MIKAN_IMAGE": "$STAND_IMAGE",
  "MIKAN_VERSION": "0.0.0-netstand",
  "MIKAN_LOCAL_NODE": "off",
  "MIKAN_UFW": "${STAND_UFW:-0}",
  "PANEL_PORT": "$STAND_PANEL_PORT",
  "MIKAN_ADDONS_SUBNET": "$STAND_SUBNET"
}
EOF
  # Of a database that only stand_panel starts, and nobody reaches but by its socket.
  printf 'netstand' >"$STAND_ROOT/secrets/postgres_password"
  printf 'postgresql://mikan:netstand@localhost/mikan?host=/run/postgresql' >"$STAND_ROOT/secrets/database_url"
  chmod 600 "$STAND_ROOT/secrets/postgres_password" "$STAND_ROOT/secrets/database_url"
  mikan addon v3 on
  docker compose --project-directory "$STAND_ROOT" up -d --no-deps egress
  # Now that the proxy is there the host can tell that it is.
  mikan addon v3 on
  tr -d ' \n' <"$STAND_ROOT/data/panel/addons/state.json" | grep -q '"host_features":\["addons-v3"' ||
    stand_fail "the host does not say that it runs addons v3: $(cat "$STAND_ROOT/data/panel/addons/state.json")"
}

stand_compose() { docker compose --project-directory "$STAND_ROOT" "$@"; }

stand_panel() {
  if [ -z "${STAND_POSTGRES:-}" ]; then
    STAND_POSTGRES=mirror.gcr.io/library/$(sed -n 's/^ *image: \(postgres:.*\)$/\1/p' "$STAND_ROOT/compose.yaml")
  fi
  # Compose reads this file with compose.yaml, which the installer writes anew.
  printf 'services:\n  postgres:\n    image: %s\n' "$STAND_POSTGRES" >"$STAND_ROOT/compose.override.yaml"
  stand_compose up -d --wait --wait-timeout $((180 * ${STAND_SLACK:-1})) postgres
  (umask 077 && head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$STAND_RUN/admin-password")
  stand_compose run --rm -T --no-deps panel admin bootstrap --username "$STAND_ADMIN" --password-stdin \
    --public-host "$STAND_PANEL_NAME" --port "$STAND_PANEL_PORT" --admin-path "$STAND_ADMIN_PATH" <"$STAND_RUN/admin-password" >/dev/null
  # The installer's way to put its units there and to bring up the panel by them, short of an update.
  mikan support-access off
  touch "$STAND_RUN/panel"
}

stand_local() { stand_env "$STAND_PROGRAMS/admin" install "$@"; }

# stand_env runs a command with all the driver has to know of this server.
stand_env() {
  if [ -e "$STAND_RUN/panel" ]; then
    set -- NETSTAND_PANEL="https://127.0.0.1:$STAND_PANEL_PORT/$STAND_ADMIN_PATH" NETSTAND_PANEL_NAME="$STAND_PANEL_NAME" \
      NETSTAND_PANEL_CERT="$STAND_ROOT/data/panel/tls/self.crt" NETSTAND_ADMIN="$STAND_ADMIN" \
      NETSTAND_ADMIN_PASSWORD_FILE="$STAND_RUN/admin-password" "$@"
  fi
  env NETSTAND_ROOT="$STAND_ROOT" NETSTAND_PROGRAMS="$STAND_BIN" NETSTAND_JOURNALS="$STAND_RUN" NETSTAND_ZONE="$STAND_ZONE" \
    NETSTAND_INTERNET="$STAND_INTERNET" NETSTAND_OTHER="$STAND_OTHER" NETSTAND_DNS="$STAND_DNS" NETSTAND_SERVER="$STAND_SERVER" \
    NETSTAND_NETNS="$(cat "$STAND_RUN/internet.pid")" NETSTAND_CLOSED="$STAND_CLOSED" NETSTAND_UFW="${STAND_UFW:-0}" \
    NETSTAND_LACKS="$STAND_LACKS" NETSTAND_SLACK="${STAND_SLACK:-1}" "$@"
}

# What there is of addons v3 on this server, a line each.
stand_traces() {
  nft list tables | grep mikan_ || true
  docker network ls --filter name=mikan-addons-v3 --format 'network {{.Name}}'
  docker ps -a --filter label=mikan.iid --format 'addon {{.Names}}'
  docker ps -a --filter label=com.docker.compose.service=egress --format 'proxy {{.Names}}'
  find /etc/systemd/system -name 'mikan-addon*' | sed 's/^/unit /'
  if [ "${STAND_UFW:-0}" = 1 ]; then ufw status | grep mikan-addons-v3 | sed 's/^/door /'; fi
}

# The switch as an admin turns it, with the addons of the driver still there.
stand_off() {
  before=$(stand_traces)
  for kind in table network addon proxy unit; do
    case "$before" in
      *"$kind "*) ;;
      *) stand_fail "there is no $kind to switch off, so nothing would be known of the switch: $before" ;;
    esac
  done
  mikan addon v3 off
  left=$(stand_traces)
  for unit in $(echo "$before" | sed -n 's/^unit .*\///p' | sort -u); do
    if systemctl is-active "$unit" >/dev/null 2>&1; then left="$left
running $unit"; fi
  done
  [ -z "$left" ] || stand_fail "mikan addon v3 off has left on this server: $left"
}

# The mikan stand_install has put here, and no other.
stand_remove() {
  if [ ! -e "$STAND_RUN/installed" ]; then return 0; fi
  if [ -e "$STAND_ROOT/config.json" ]; then mikan addon v3 off; fi
  if [ -e "$STAND_ROOT/compose.override.yaml" ]; then
    stand_compose down -v
    # shellcheck disable=SC2086 # a list
    systemctl disable --now $STAND_UNITS
    rm -f /etc/systemd/system/mikan-update* /etc/systemd/system/mikan-doctor* /etc/systemd/system/mikan-restart*
    systemctl daemon-reload
  fi
  rm -rf /opt/mikan
}

stand_down() {
  if [ "${STAND_UFW:-0}" = 1 ]; then ufw --force disable >/dev/null; fi
  iptables -t nat -D POSTROUTING -o "$STAND_WIRE" -j MASQUERADE 2>/dev/null || true # a check has flushed it
  # The wire with its routes. The kernel would take it with the namespace, but in its own time, and
  # the next run may be here before.
  ip link del "$STAND_WIRE" 2>/dev/null || true
  if [ -e "$STAND_RESOLVED" ]; then
    rm -f "$STAND_RESOLVED"
    systemctl restart systemd-resolved
  fi
  # Whatever still runs on the internet, a probe a check has left there too.
  if [ -s "$STAND_RUN/internet.pid" ] && stand_is_apart; then
    internet=$(readlink "/proc/$(cat "$STAND_RUN/internet.pid")/ns/net")
    for process in /proc/[0-9]*; do
      if [ "$(readlink "$process/ns/net")" = "$internet" ]; then kill "${process#/proc/}" 2>/dev/null || true; fi
    done
  fi
  rm -rf /run/netstand /usr/local/lib/netstand
}
