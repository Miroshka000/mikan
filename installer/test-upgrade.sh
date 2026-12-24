#!/bin/sh
# Fault-injection tests of the real host updater. Run ONLY inside a disposable Linux
# container; Docker is replaced by a recording stand-in, no real daemon is contacted.
set -eu
[ "${MIKAN_INSTALLER_TEST:-}" = 1 ] || { echo 'Set MIKAN_INSTALLER_TEST=1 inside a disposable container' >&2; exit 1; }
[ ! -e /opt/mikan ] || { echo '/opt/mikan already exists; refusing to touch it' >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo "Run as root: the updater takes its lock in /run" >&2; exit 1; }
bin=$(realpath "${1:-target/debug/mikan}")
tmp=$(mktemp -d)
# A check that is a plain test ends the script without a word: what the updater said last tells why.
ended() {
  status=$?
  trap - EXIT
  if [ "$status" != 0 ] && [ -s "$tmp/output" ]; then
    echo 'the last output of the updater:' >&2
    tail -n 40 "$tmp/output" >&2
  fi
  rm -rf "$tmp" /opt/mikan
  exit "$status"
}
trap ended EXIT
trap 'exit 130' INT TERM
mkdir -p "$tmp/bin"
export TEST_STATE="$tmp"
export PATH="$tmp/bin:$PATH"
# The stand-in knows every command the updater may run and fails on any other, so a
# wrong argument is caught even where the updater ignores the result (`unexpected`).
cat >"$tmp/bin/docker" <<'DOCKER'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$TEST_STATE/trace"
unexpected() {
  echo "fake docker: unexpected command: docker $*" >&2
  printf '%s\n' "$*" >>"$TEST_STATE/unexpected"
  exit 99
}
# A second Ctrl+C, pressed while the operation goes back: once, the compose command named in
# $TEST_STATE/sigint gets SIGINT where it would do its work. A command of the way back ignores
# it (signals::steadfast), goes on and is noted in survived; any other one ends there.
second_ctrl_c() {
  if [ ! -f "$TEST_STATE/sigint" ] || [ "$*" != "$(cat "$TEST_STATE/sigint")" ]; then return 0; fi
  rm "$TEST_STATE/sigint"
  kill -INT $$
  printf '%s\n' "$*" >>"$TEST_STATE/survived"
}
case "$1" in
  pull)
    [ $# = 2 ] || unexpected "$@"
    case "$2" in new-image | next-image | postgres:18-alpine@sha256:*) exit 0 ;; *) unexpected "$@" ;; esac ;;
  run)
    # setup::image_version: the sandboxed `IMAGE version`, answered per image
    last='' image=''
    for a in "$@"; do image=$last; last=$a; done
    [ "$last" = version ] || unexpected "$@"
    case "$image" in new-image) echo 0.5.0.1 ;; next-image) echo 0.5.1.0 ;; *) unexpected "$@" ;; esac
    exit 0 ;;
  image)
    # the database's image is never there yet: the update pulls it
    case "$*" in 'image inspect postgres:18-alpine@sha256:'*) exit 1 ;; *) unexpected "$@" ;; esac ;;
  volume)
    case "$*" in 'volume inspect --format {{.Mountpoint}} mikan_pg-data') exit 1 ;; *) unexpected "$@" ;; esac ;;
  rm)
    case "$*" in 'rm -f mikan-database-'*) exit 0 ;; *) unexpected "$@" ;; esac ;;
  # a failed migration has left no container at work
  ps)
    case "$*" in 'ps --all --filter name=mikan-database- --format {{.Names}}') exit 0 ;; *) unexpected "$@" ;; esac ;;
  # With addons v3 on it looks, once the panel runs, at what keeps the addons apart: Docker's own
  # confinement and their network, which is not there. This server has one Docker makes itself.
  info)
    [ "$*" = 'info --format {{json .SecurityOptions}}' ] || unexpected "$@"
    echo '["name=seccomp,profile=builtin","name=cgroupns"]'
    exit 0 ;;
  network)
    case "$*" in
      'network ls --no-trunc --format {{.ID}} {{.Name}}') echo 'f0e1 none' ;;
      'network inspect --format {{json .}} f0e1')
        echo '{"Name":"none","Driver":"null","Internal":false,"EnableIPv6":false,"IPAM":{"Driver":"default","Config":null},"Options":{},"Containers":{}}' ;;
      *) unexpected "$@" ;;
    esac
    exit 0 ;;
  compose) ;;
  *) unexpected "$@" ;;
esac
[ "$2 $3" = '--project-directory /opt/mikan' ] || unexpected "$@"
shift 3
# The settings the updater means to run: config.json, which it writes before any start.
new() { grep -q "\"MIKAN_IMAGE\": \"new-image\"" /opt/mikan/config.json; }
# compose.yaml runs the panel's own node.
with_node() { grep -qx '  node:' /opt/mikan/compose.yaml 2>/dev/null; }
db='run --rm --no-deps -T --name mikan-database-'
case "$*" in
  'exec -T panel mikan admin backup /data/panel/backup.db')
    cp /opt/mikan/data/panel/mikan.db /opt/mikan/data/panel/backup.db ;;
  "$db"*' panel database backup /data/panel/backup.dump')
    [ ! -f "$TEST_STATE/dump-fail" ] || { echo 'pg_dump: relation is corrupt' >&2; exit 1; }
    cp "$TEST_STATE/pg" /opt/mikan/data/panel/backup.dump ;;
  "$db"*' panel database migrate')
    [ -f "$TEST_STATE/pg" ] || echo 'imported users, payment42' >"$TEST_STATE/pg"
    [ ! -f "$TEST_STATE/migrate-fail" ] || { echo 'lost response after commit' >&2; exit 1; }
    echo "PostgreSQL schema version: $(cat "$TEST_STATE/schema" 2>/dev/null || echo "1 -> 1")" ;;
  "$db"*' panel database restore /data/panel/restore.dump')
    [ ! -f "$TEST_STATE/restore-fail" ] || { echo 'pg_restore failed' >&2; exit 1; }
    cp /opt/mikan/data/panel/restore.dump "$TEST_STATE/pg" ;;
  'up -d --wait --wait-timeout 120 postgres')
    [ ! -f "$TEST_STATE/pg-fail" ] || { echo 'database startup failed' >&2; exit 1; }
    if [ -f "$TEST_STATE/pg-fail-new" ] && new; then echo "database startup failed" >&2; exit 1; fi ;;
  # A panel alone also takes away a node's container that is not in compose.yaml any more.
  'up -d' | 'up -d --remove-orphans')
    [ ! -f "$TEST_STATE/start-fail" ] || { echo 'panel startup failed' >&2; exit 1; }
    if [ -f "$TEST_STATE/start-fail-new" ] && new; then echo "new panel startup failed" >&2; exit 1; fi
    if [ -f "$TEST_STATE/start-fail-old" ] && ! new; then echo "old panel refuses the schema" >&2; exit 1; fi
    # The containers do not start on the compose.yaml this installer writes, only on the one of before.
    if [ -f "$TEST_STATE/start-fail-compose" ] && ! grep -q '^legacy compose' /opt/mikan/compose.yaml; then
      echo 'the containers do not start on this compose.yaml' >&2
      exit 1
    fi
    if [ -f "$TEST_STATE/start-fail-node" ] && with_node; then echo 'the node does not start' >&2; exit 1; fi
    if [ -f "$TEST_STATE/start-fail-alone" ] && ! with_node; then echo 'the panel alone does not start' >&2; exit 1; fi
    second_ctrl_c "$@"
    touch "$TEST_STATE/healthy" ;;
  'up -d panel')
    second_ctrl_c "$@"
    touch "$TEST_STATE/healthy" ;;
  'restart' | 'restart node panel postgres' | 'restart egress') touch "$TEST_STATE/healthy" ;;
  'exec -T panel mikan health')
    [ -f "$TEST_STATE/healthy" ] ;;
  # The ports the panel answers on: its own and a subscription port of its own, as a
  # scenario sets them.
  'exec -T panel mikan admin ports')
    if [ -f "$TEST_STATE/ports" ]; then cat "$TEST_STATE/ports"; else echo '{"panel":0,"sub":0}'; fi ;;
  'ps --all --format json')
    state=exited
    [ ! -f "$TEST_STATE/healthy" ] || state=running
    printf '{"Service":"panel","State":"%s"}\n' "$state"
    if with_node; then printf '{"Service":"node","State":"%s"}\n' "$state"; fi ;;
  'stop panel' | 'stop')
    second_ctrl_c "$@"
    rm -f "$TEST_STATE/healthy"
    # Once, as Ctrl+C ends it: the panel is down and the command fails.
    if [ -f "$TEST_STATE/stop-fail" ]; then rm "$TEST_STATE/stop-fail"; echo 'context canceled' >&2; exit 130; fi ;;
  'stop postgres') ;;
  'logs --tail 30') echo 'panel: last log line' ;;
  *) unexpected compose "$@" ;;
esac
DOCKER
chmod +x "$tmp/bin/docker"

# Every scenario ends with no command the stand-in did not know.
strict() {
  if [ -e "$tmp/unexpected" ]; then
    echo 'the updater ran docker commands nobody expected:' >&2
    cat "$tmp/unexpected" >&2
    exit 1
  fi
}

fixture() {
  strict
  rm -rf /opt/mikan
  mkdir -p /opt/mikan/data/panel /opt/mikan/data/node
  printf 'MIKAN_IMAGE=old-image\nMIKAN_VERSION=0.4.4\nPANEL_PORT=21355\n' >/opt/mikan/.env
  # As a compose.yaml of before takes its settings: from .env, by ${...}.
  printf 'legacy compose: image ${MIKAN_IMAGE}\n' >/opt/mikan/compose.yaml
  printf 'original users, payment42\n' >/opt/mikan/data/panel/mikan.db
  printf 'last WAL transaction\n' >/opt/mikan/data/panel/mikan.db-wal
  rm -f "$tmp/pg" "$tmp/trace" "$tmp/healthy" "$tmp/start-fail" "$tmp/pg-fail" "$tmp/migrate-fail" \
    "$tmp/schema" "$tmp/pg-fail-new" "$tmp/start-fail-new" "$tmp/start-fail-old" "$tmp/dump-fail" "$tmp/restore-fail" \
    "$tmp/stop-fail" "$tmp/start-fail-compose" "$tmp/start-fail-node" "$tmp/sigint" "$tmp/survived"
}

# The second Ctrl+C of a scenario reached the command of the way back it was meant for, and
# that command went on.
outlived() {
  [ ! -e "$tmp/sigint" ] || { echo "the way back never ran '$1'" >&2; exit 1; }
  grep -qx -- "$1" "$tmp/survived" || { echo "the way back's '$1' did not outlive a second Ctrl+C" >&2; exit 1; }
}

# A server already on PostgreSQL (0.5.0.0 and later).
pg_fixture() {
  fixture
  rm -f /opt/mikan/data/panel/mikan.db /opt/mikan/data/panel/mikan.db-wal
  printf 'MIKAN_IMAGE=old-image\nMIKAN_VERSION=0.5.0.0\nPANEL_PORT=21355\nMIKAN_POSTGRES_PASSWORD=livepassword\nMIKAN_DATABASE_URL=postgresql://mikan:livepassword@localhost/mikan?host=/run/postgresql\n' >/opt/mikan/.env
  echo 'live users, payment77' >"$tmp/pg"
}

# A panel alone (mikan install --panel-only): no node of its own, no directory for one.
alone_fixture() {
  pg_fixture
  rm -rf /opt/mikan/data/node
  echo 'MIKAN_LOCAL_NODE=off' >>/opt/mikan/.env
}

# The line of the first trace entry that contains $1.
at() { grep -n -- "$1" "$tmp/trace" | head -1 | cut -d: -f1; }
# backups PREFIX: how many archives in /opt/mikan/backups have a name that starts with it.
backups() {
	n=0
	for f in /opt/mikan/backups/"$1"*; do
		[ -e "$f" ] && n=$((n + 1))
	done
	echo "$n"
}
last() { grep -n -- "$1" "$tmp/trace" | tail -1 | cut -d: -f1; }

# 0.5.1.0 and later no longer move SQLite: named by hand, it is refused before anything stops.
fixture
if "$bin" update next-image >"$tmp/output" 2>&1; then echo 'a move by a release that cannot make it must fail' >&2; exit 1; fi
grep -q 'update to mikan 0.5.0.4 first' "$tmp/output"
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
grep -q 'original users' /opt/mikan/data/panel/mikan.db
if grep -q 'stop\|admin backup' "$tmp/trace"; then echo 'unexpected: the refused move changed something' >&2; exit 1; fi

fixture
touch "$tmp/pg-fail"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'startup fault must fail' >&2; exit 1; fi
grep -q 'could not prepare the database' "$tmp/output"
grep -q 'runs again' "$tmp/output"
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
grep -q 'legacy compose' /opt/mikan/compose.yaml
grep -q 'original users' /opt/mikan/data/panel/mikan.db
grep -q 'stop postgres' "$tmp/trace"
[ -e "$tmp/healthy" ]
# The database volume may already be initialized with this password: it must survive, in
# secrets/ and in the .env that 0.4.4 runs on again, which the retry reads.
password=$(cat /opt/mikan/secrets/postgres_password)
[ -n "$password" ]
grep -qx "MIKAN_POSTGRES_PASSWORD=$password" /opt/mikan/.env
if [ -s /opt/mikan/secrets/database_url ] || grep -q 'MIKAN_DATABASE_URL=' /opt/mikan/.env; then echo 'unexpected: a database address' >&2; exit 1; fi
rm "$tmp/pg-fail" "$tmp/trace"
"$bin" update new-image >"$tmp/output" 2>&1
# The new version runs on config.json and secrets/; the .env from before is gone.
[ ! -e /opt/mikan/.env ]
grep -q "\"MIKAN_IMAGE\": \"new-image\"" /opt/mikan/config.json
[ "$(cat /opt/mikan/secrets/postgres_password)" = "$password" ]
grep -q "postgresql://mikan:${password}@" /opt/mikan/secrets/database_url
[ -e "$tmp/healthy" ]
# The database's image is pulled before the backup and the stop, not by `compose up`.
pull=$(at 'pull postgres:18-alpine@sha256:')
[ -n "$pull" ] && [ "$pull" -lt "$(at 'admin backup')" ] && [ "$pull" -lt "$(at 'stop panel')" ]
# One archive per attempt, of the move's own kind: the stopped SQLite with its WAL.
[ "$(backups pre-postgres-)" = 2 ]
for f in /opt/mikan/backups/pre-postgres-*; do tar -tzf "$f" | grep -qx 'data/panel/mikan.db-wal'; done

# PostgreSQL to PostgreSQL: a database that cannot start brings the previous version back.
pg_fixture
touch "$tmp/pg-fail-new"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'database fault must fail' >&2; exit 1; fi
grep -q 'could not prepare the database' "$tmp/output"
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
grep -q 'MIKAN_POSTGRES_PASSWORD=livepassword' /opt/mikan/.env
[ -e "$tmp/healthy" ]
if grep -q 'stop postgres' "$tmp/trace"; then echo 'unexpected: stop postgres' >&2; exit 1; fi

# Ctrl+C ends the command that runs: a stop of the panel cut short fails the update, nothing
# of it is changed, and the panel runs again, whatever a second Ctrl+C says.
pg_fixture
touch "$tmp/stop-fail"
echo 'up -d panel' >"$tmp/sigint"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'a stop cut short must fail the update' >&2; exit 1; fi
grep -q 'the panel runs again' "$tmp/output"
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
[ -e "$tmp/healthy" ]
[ "$(at 'stop panel')" -lt "$(last 'up -d panel')" ]
outlived 'up -d panel'

# A migration that fails on PostgreSQL goes back to the previous version, compose and all,
# and a second Ctrl+C does not stop it.
pg_fixture
touch "$tmp/migrate-fail"
echo 'up -d' >"$tmp/sigint"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'migration fault must fail' >&2; exit 1; fi
grep -q 'could not migrate the database' "$tmp/output"
grep -q 'runs again' "$tmp/output"
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
grep -q 'MIKAN_POSTGRES_PASSWORD=livepassword' /opt/mikan/.env
grep -q 'legacy compose' /opt/mikan/compose.yaml
[ -e "$tmp/healthy" ]
outlived 'up -d'
# The final dump is taken with the panel stopped; the one before it was only the gate.
[ "$(at 'stop panel')" -lt "$(last 'database backup')" ]
[ "$(at 'database backup')" -lt "$(at 'stop panel')" ]
[ "$(backups pre-update-)" = 1 ]

# ...and when the previous version refuses what the migration left, the panel stays stopped.
pg_fixture
touch "$tmp/migrate-fail" "$tmp/start-fail-old"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'migration fault must fail' >&2; exit 1; fi
grep -q 'does not start either' "$tmp/output"
grep -q 'the panel is stopped' "$tmp/output"
[ ! -e "$tmp/healthy" ]
[ "$(tail -1 "$tmp/trace")" = 'compose --project-directory /opt/mikan stop panel' ]

# An unchanged schema lets a release that does not start go back to the previous image.
pg_fixture
touch "$tmp/start-fail-new"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'startup fault must fail' >&2; exit 1; fi
grep -q 'MIKAN_IMAGE=old-image' /opt/mikan/.env
grep -q 'MIKAN_DATABASE_URL=' /opt/mikan/.env
grep -q 'legacy compose' /opt/mikan/compose.yaml
[ -e "$tmp/healthy" ]
grep -q 'runs again' "$tmp/output"

# A schema the new release moved forward stays: the previous binary would refuse it.
pg_fixture
touch "$tmp/start-fail-new"
echo '1 -> 2' >"$tmp/schema"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'startup fault must fail' >&2; exit 1; fi
grep -q '"MIKAN_IMAGE": "new-image"' /opt/mikan/config.json
# What stays is the new release's: config.json and secrets/, and no .env of before for
# the next update to read the server by.
[ ! -e /opt/mikan/.env ]
[ ! -e "$tmp/healthy" ]
grep -q 'No automatic database rollback is safe' "$tmp/output"

fixture
touch "$tmp/migrate-fail"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'lost migration response must fail' >&2; exit 1; fi
grep -q '"MIKAN_IMAGE": "new-image"' /opt/mikan/config.json
[ ! -e /opt/mikan/.env ]
[ -s /opt/mikan/secrets/database_url ]
[ ! -e "$tmp/healthy" ]
echo 'new post-import payment43' >>"$tmp/pg"
rm "$tmp/migrate-fail"
"$bin" update new-image >"$tmp/output" 2>&1
grep -q 'payment43' "$tmp/pg"
grep -q 'original users' /opt/mikan/data/panel/mikan.db
[ -e "$tmp/healthy" ]
# The retry is an update of PostgreSQL: the archive of the original SQLite stays apart.
[ "$(backups pre-postgres-)" -gt 0 ]
[ "$(backups pre-update-)" -gt 0 ]

fixture
touch "$tmp/start-fail"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'panel startup fault must fail' >&2; exit 1; fi
grep -q '"MIKAN_IMAGE": "new-image"' /opt/mikan/config.json
[ ! -e /opt/mikan/.env ]
grep -q 'imported users' "$tmp/pg"
[ ! -e "$tmp/healthy" ]
grep -q 'No automatic database rollback is safe' "$tmp/output"
[ "$(at 'stop panel')" -lt "$(at 'panel database migrate')" ]

# post-update puts this installer's compose.yaml in place of an older one; when the running
# containers do not start on it, the one of before comes back and starts, whatever a second
# Ctrl+C says.
pg_fixture
touch "$tmp/healthy" "$tmp/start-fail-compose"
echo 'up -d' >"$tmp/sigint"
if "$bin" post-update >"$tmp/output" 2>&1; then echo 'a compose.yaml that does not start must fail post-update' >&2; exit 1; fi
grep -q 'the new compose.yaml did not start' "$tmp/output"
grep -q 'legacy compose' /opt/mikan/compose.yaml
[ -e "$tmp/healthy" ]
outlived 'up -d'

# A restore puts the dump into PostgreSQL and leaves no copy of it in data/panel.
pg_fixture
"$bin" backup >"$tmp/output" 2>&1
archive=$(ls /opt/mikan/backups/mikan-*.tar.gz)
echo 'changed after the backup' >"$tmp/pg"
"$bin" restore -y "$archive" >"$tmp/output" 2>&1
grep -q 'live users, payment77' "$tmp/pg"
[ ! -e /opt/mikan/data/panel/restore.dump ]
[ -e "$tmp/healthy" ]
tar -tzf /opt/mikan/backups/pre-restore-*.tar.gz | grep -qx 'data/panel/backup.dump'
# ...also when PostgreSQL does not take it; the panel is stopped then, whatever a second Ctrl+C says.
touch "$tmp/restore-fail"
echo 'stop panel' >"$tmp/sigint"
if "$bin" restore -y "$archive" >"$tmp/output" 2>&1; then echo 'restore fault must fail' >&2; exit 1; fi
grep -q 'mikan does not start' "$tmp/output"
[ ! -e /opt/mikan/data/panel/restore.dump ]
outlived 'stop panel'
rm "$tmp/restore-fail" "$tmp/survived"
# A database that cannot be dumped stops the restore, which names the way past it.
touch "$tmp/dump-fail"
if "$bin" restore -y "$archive" >"$tmp/output" 2>&1; then echo 'snapshot fault must fail' >&2; exit 1; fi
grep -q 'nothing was replaced' "$tmp/output"
grep -q -- "--no-db-snapshot $archive" "$tmp/output"
[ -e "$tmp/healthy" ]
"$bin" restore -y --no-db-snapshot "$archive" >"$tmp/output" 2>&1
grep -q 'NOT saved' "$tmp/output"
grep -q 'live users, payment77' "$tmp/pg"
[ ! -e /opt/mikan/data/panel/restore.dump ]
# A stop cut short (Ctrl+C) replaces nothing, and mikan starts again, whatever a second Ctrl+C says.
rm "$tmp/dump-fail"
echo 'changed after the backup' >"$tmp/pg"
touch "$tmp/stop-fail"
echo 'up -d' >"$tmp/sigint"
if "$bin" restore -y "$archive" >"$tmp/output" 2>&1; then echo 'a stop cut short must fail the restore' >&2; exit 1; fi
grep -q 'could not be stopped, so nothing was replaced' "$tmp/output"
grep -q 'changed after the backup' "$tmp/pg"
[ -e "$tmp/healthy" ]
outlived 'up -d'

# A database-only archive (what the panel sends to Telegram, after age -d) puts the dump
# back and keeps the server's own settings (moved from .env to config.json and secrets/ as
# the panel starts on them), certificates and node data.
pg_fixture
mkdir -p "$tmp/dbonly/data/panel"
echo 'telegram users, payment99' >"$tmp/dbonly/data/panel/backup.dump"
tar -czf "$tmp/dbonly.tar.gz" -C "$tmp/dbonly" data
"$bin" restore -y "$tmp/dbonly.tar.gz" >"$tmp/output" 2>&1
grep -q 'telegram users, payment99' "$tmp/pg"
grep -q "holds only the panel's database" "$tmp/output"
grep -q '"MIKAN_IMAGE": "old-image"' /opt/mikan/config.json
[ "$(cat /opt/mikan/secrets/postgres_password)" = livepassword ]
grep -q 'postgresql://mikan:livepassword@' /opt/mikan/secrets/database_url
[ ! -e /opt/mikan/data/panel/restore.dump ]
[ -e "$tmp/healthy" ]
tar -tzf /opt/mikan/backups/pre-restore-*.tar.gz | grep -qx 'data/panel/backup.dump'

# A server that went back to SQLite restores an SQLite archive and keeps its compose file.
fixture
"$bin" backup >"$tmp/output" 2>&1
archive=$(ls /opt/mikan/backups/mikan-*.tar.gz)
printf 'MIKAN_IMAGE=old-image\nMIKAN_VERSION=0.4.4\nPANEL_PORT=21355\nMIKAN_POSTGRES_PASSWORD=kept\n' >/opt/mikan/.env
echo 'written after the backup' >/opt/mikan/data/panel/mikan.db
"$bin" restore -y "$archive" >"$tmp/output" 2>&1
grep -q 'original users' /opt/mikan/data/panel/mikan.db
grep -q 'legacy compose' /opt/mikan/compose.yaml
grep -q 'MIKAN_POSTGRES_PASSWORD=kept' /opt/mikan/.env
if grep -q 'database restore\|postgres' "$tmp/trace"; then echo 'unexpected: PostgreSQL on an SQLite restore' >&2; exit 1; fi
[ -e "$tmp/healthy" ]

# alone: what compose.yaml says of a panel alone, and that it has no data/node.
alone() {
  grep -q '"MIKAN_LOCAL_NODE": "off"' /opt/mikan/config.json
  grep -q 'MIKAN_LOCAL_NODE: "off"' /opt/mikan/compose.yaml
  if grep -qx '  node:' /opt/mikan/compose.yaml; then echo 'a panel alone has a node in compose.yaml' >&2; exit 1; fi
}

# A panel alone updates as one: the file without a node, no data/node made, and a node's
# container left by a file of before goes.
alone_fixture
"$bin" update new-image >"$tmp/output" 2>&1
alone
[ ! -e /opt/mikan/data/node ]
grep -qx 'compose --project-directory /opt/mikan up -d --remove-orphans' "$tmp/trace"
[ -e "$tmp/healthy" ]

# Its backup holds no node's data, not even what an earlier node left; restored on a panel with
# its node, it makes that server a panel alone, whose node's container goes and whose node's
# ports close in ufw (on here: a stand-in that notes what it is told), the panel's own port and
# a subscription port of its own aside, as the restored panel says them.
mkdir -p /opt/mikan/data/node && echo 'an earlier node' >/opt/mikan/data/node/old
"$bin" backup >"$tmp/output" 2>&1
cp /opt/mikan/backups/mikan-*.tar.gz "$tmp/alone.tar.gz"
if tar -tzf "$tmp/alone.tar.gz" | grep -q '^data/node'; then echo "a panel alone's backup holds data/node" >&2; exit 1; fi
pg_fixture
echo 'the panel with its node' >"$tmp/pg"
cat >"$tmp/bin/ufw" <<'UFW'
#!/bin/sh
if [ "$1" = status ]; then echo 'Status: active'; else printf '%s\n' "$*" >>"$TEST_STATE/ufw"; fi
UFW
chmod +x "$tmp/bin/ufw"
printf '{"panel":0,"sub":2053}\n' >"$tmp/ports"
"$bin" restore -y "$tmp/alone.tar.gz" >"$tmp/output" 2>&1
grep -q 'The backup is of a panel alone' "$tmp/output"
grep -q 'Closed in ufw: 443, 8443' "$tmp/output"
grep -qx -- '--force delete allow 443/udp' "$tmp/ufw"
grep -qx -- '--force delete allow 12443/tcp' "$tmp/ufw"
if grep -q 'allow 21355/tcp\|allow 80/tcp' "$tmp/ufw"; then echo 'a panel alone closed its own port' >&2; exit 1; fi
if grep -q 'allow 2053/tcp' "$tmp/ufw"; then echo "a panel alone closed its subscriptions' port" >&2; exit 1; fi
grep -qx -- '--force delete allow 2053/udp' "$tmp/ufw"
grep -q "The panel's port 2053/tcp stays open" "$tmp/output"
rm "$tmp/bin/ufw" "$tmp/ufw" "$tmp/ports"
alone
grep -q 'live users, payment77' "$tmp/pg"
[ "$(last 'up -d --remove-orphans')" -gt "$(at 'database restore')" ]
[ -e "$tmp/healthy" ]

# mikan local-node add: the usual compose.yaml, data/node for the node, the setting and the
# .env of before gone; asked again, it has nothing to add.
alone_fixture
"$bin" local-node add -y >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
grep -qx '  node:' /opt/mikan/compose.yaml
if grep -q 'MIKAN_LOCAL_NODE' /opt/mikan/config.json /opt/mikan/compose.yaml; then echo 'the node came, the setting stayed' >&2; exit 1; fi
[ -d /opt/mikan/data/node ] && [ ! -e /opt/mikan/.env ]
grep -qx 'compose --project-directory /opt/mikan up -d' "$tmp/trace"
grep -q "The panel's own node runs on this server" "$tmp/output"
if "$bin" local-node add -y >"$tmp/output" 2>&1; then echo 'a panel with its node took another' >&2; exit 1; fi
grep -q 'nothing to add' "$tmp/output"

# mikan local-node remove: a panel that does not start alone gets its node back, as it was.
touch "$tmp/start-fail-alone"
if "$bin" local-node remove -y >"$tmp/output" 2>&1; then echo 'a panel that does not start alone must fail' >&2; exit 1; fi
grep -q 'its node runs beside it again' "$tmp/output"
grep -qx '  node:' /opt/mikan/compose.yaml
if grep -q 'MIKAN_LOCAL_NODE' /opt/mikan/config.json; then echo 'the node came back, the setting stayed' >&2; exit 1; fi
rm "$tmp/start-fail-alone"

# It takes the node off: a panel alone again, the node's container gone, the node's ports closed
# in ufw but the ones the panel answers on (its own, 8443 for its subscriptions); asked again,
# it has nothing to take off.
cat >"$tmp/bin/ufw" <<'UFW'
#!/bin/sh
if [ "$1" = status ]; then echo 'Status: active'; else printf '%s\n' "$*" >>"$TEST_STATE/ufw"; fi
UFW
chmod +x "$tmp/bin/ufw"
printf '{"panel":0,"sub":8443}\n' >"$tmp/ports"
"$bin" local-node remove -y >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
alone
[ "$(last 'up -d --remove-orphans')" -gt "$(last 'compose --project-directory /opt/mikan up -d$')" ]
grep -q 'Closed in ufw: 443, 8443' "$tmp/output"
grep -qx -- '--force delete allow 443/tcp' "$tmp/ufw"
grep -qx -- '--force delete allow 8443/udp' "$tmp/ufw"
if grep -q 'allow 8443/tcp\|allow 21355/tcp\|allow 80/tcp' "$tmp/ufw"; then echo "the panel's ports were closed" >&2; exit 1; fi
grep -q 'The panel runs alone on this server' "$tmp/output"
rm "$tmp/bin/ufw" "$tmp/ufw" "$tmp/ports"
if "$bin" local-node remove -y >"$tmp/output" 2>&1; then echo 'a panel alone took a node off' >&2; exit 1; fi
grep -q 'nothing to take off' "$tmp/output"

# A node that does not start leaves the panel alone, as it was.
alone_fixture
touch "$tmp/start-fail-node"
if "$bin" local-node add -y >"$tmp/output" 2>&1; then echo 'a node that does not start must fail' >&2; exit 1; fi
grep -q 'the panel runs alone again' "$tmp/output"
alone
[ "$(last 'up -d --remove-orphans')" -gt "$(last 'compose --project-directory /opt/mikan up -d$')" ]
[ -e "$tmp/healthy" ]

# mikan restart takes a setting changed by hand in config.json, as the docs have it: a panel
# alone stays one, and without "off" the node's directory is made before its container starts.
alone_fixture
"$bin" restart >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
alone
[ ! -e /opt/mikan/data/node ]
[ "$(last 'up -d --remove-orphans')" -lt "$(last 'restart')" ]
rm /opt/mikan/.env
grep -v '"MIKAN_LOCAL_NODE"' /opt/mikan/config.json >"$tmp/config.json"
cp "$tmp/config.json" /opt/mikan/config.json
"$bin" restart >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
grep -qx '  node:' /opt/mikan/compose.yaml
[ -d /opt/mikan/data/node ]
grep -qx 'compose --project-directory /opt/mikan up -d' "$tmp/trace"

# Without addons v3 an update leaves what it always did: the settings it had with the new image and
# version, and no key of the addons' secrets.
pg_fixture
"$bin" update new-image >"$tmp/output" 2>&1
printf '{\n  "MIKAN_IMAGE": "new-image",\n  "MIKAN_VERSION": "0.5.0.1",\n  "PANEL_PORT": "21355"\n}\n' | cmp - /opt/mikan/config.json
[ "$(ls -A /opt/mikan/secrets)" = "$(printf 'database_url\npostgres_password')" ]

# With addons v3 on the first update makes that key: 64 hex digits in a file for the panel's user
# alone. However this update or one after it ends, the key stays the one it was: no other reads what
# the panel wrote with it.
pg_fixture
# What mikan addon v3 on writes.
printf 'MIKAN_ADDONS_V3=on\nMIKAN_ADDONS_SUBNET=172.30.0.0/24\nMIKAN_ADDONS_PORT=41990\nMIKAN_EGRESS_PORT=41991\n' >>/opt/mikan/.env
touch "$tmp/pg-fail-new"
if "$bin" update new-image >"$tmp/output" 2>&1; then echo 'database fault must fail' >&2; exit 1; fi
rm "$tmp/pg-fail-new"
master=/opt/mikan/secrets/addon_master_key
key=$(cat "$master")
printf '%s\n' "$key" | grep -qx '[0-9a-f]\{64\}'
# same_key AFTER: the key is still that one, and its file the panel's.
same_key() {
  if [ "$(cat "$master")" != "$key" ] || [ "$(stat -c '%a %u:%g' "$master")" != '400 65532:65532' ]; then
    echo "$1: the master key of addons v3 is not what it was" >&2
    exit 1
  fi
}
same_key 'an update that could not be prepared'
# The version it went back to reads .env, and so does the next update.
grep -qx "MIKAN_ADDON_MASTER_KEY=$key" /opt/mikan/.env
# failed FAULT: an update that ends with it, and its key.
failed() {
  touch "$tmp/$1"
  if "$bin" update new-image >>"$tmp/output" 2>&1; then echo "$1: the update must fail" >&2; exit 1; fi
  rm "$tmp/$1"
  same_key "$1"
}
failed migrate-fail
failed start-fail-new
"$bin" update new-image >>"$tmp/output" 2>&1
same_key 'an update'
[ ! -e /opt/mikan/.env ]
"$bin" update next-image >>"$tmp/output" 2>&1
same_key 'the update after it'
# The panel comes first and by itself: the egress proxy ran all along and holds what it wrote down.
[ "$(last 'up -d panel$')" -gt "$(last 'stop panel$')" ]
[ "$(last 'up -d panel$')" -eq "$(($(last 'up -d$') - 1))" ]
# Again, back to a version that reads config.json, and with a schema that keeps the new release.
failed pg-fail-new
failed migrate-fail
failed start-fail-new
[ ! -e /opt/mikan/.env ]
grep -q '"MIKAN_IMAGE": "next-image"' /opt/mikan/config.json
echo '1 -> 2' >"$tmp/schema"
failed start-fail-new
grep -q '"MIKAN_IMAGE": "new-image"' /opt/mikan/config.json
rm "$tmp/schema"
"$bin" update new-image >>"$tmp/output" 2>&1
"$bin" post-update >>"$tmp/output" 2>&1
"$bin" restart >>"$tmp/output" 2>&1
same_key 'a restart'
# Nobody is told the key: of all these updates said, asked of docker and wrote, its own file alone
# has it.
holders=$(grep -rl -- "$key" /opt/mikan "$tmp")
if [ "$holders" != "$master" ]; then
  echo "the master key of addons v3 is where it should not be: $holders" >&2
  exit 1
fi
strict
echo 'host updater: strict docker, provisioning rollback, kept database password, PostgreSQL image pulled first, final dump after the stop, PostgreSQL rollback on a failed migration and on an unchanged schema, a stop cut short in an update and in a restore, ways back that outlive a second Ctrl+C, the previous compose.yaml back after post-update, uncertain commit retry, preserved post-import writes and SQLite archive, startup failure and writer-stop order, restore without a dump left behind, restore without a database snapshot, database-only restore, SQLite restore, no SQLite move by 0.5.1.0, a panel alone updated, backed up, restored, restarted, given its node and alone again, no master key without addons v3, one kept through every end of an update with them passed'
