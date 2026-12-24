#!/usr/bin/env sh
# The move of the addons to v3 on what does not fit into CI (spec §16, step 10, part 10.7):
#
#   run.sh [ARCHIVE]
#
# It moves a KV of 256 MiB, and with ARCHIVE the database of a real panel from before v3: a copy mikan
# backup made (.tar.gz), or its data/panel/backup.dump. The copy has personal data and live keys, so all of
# it stays here: PostgreSQL and the test have no network and no disk but a folder that goes with them, and
# only numbers, outcomes and codes are printed.
#
# It takes Docker, Go ($GO, go by default) and the image of PostgreSQL ($POSTGRES_IMAGE), which is to be there
# already: nothing is pulled. The test calls its pg_restore.
set -eu
export MSYS_NO_PATHCONV=1
# Docker of Windows takes the paths of Windows.
here() { pwd -W 2>/dev/null || pwd; }
root=$(cd "$(dirname "$0")/../.." && here)
: "${GO:=go}" "${POSTGRES_IMAGE:=postgres:18-alpine}"
archive=${1:-}
[ $# -le 1 ] || { sed -n '2,12s/^# \{0,1\}//p' "$0" >&2; exit 2; }

work=$(mktemp -d) name=mikan-move-$$
work=$(cd "$work" && here)
cleanup() {
  status=$?
  trap - EXIT INT TERM
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT INT TERM

mkdir "$work/bin" "$work/data"
tests='^TestAMoveWithABigKV$'
if [ -n "$archive" ]; then
  tests='^(TestAMoveWithABigKV|TestARealDatabaseGoesOver)$'
  case $archive in
    *.tar.gz | *.tgz) tar -xzOf - data/panel/backup.dump <"$archive" >"$work/data/backup.dump" ;;
    *) cp "$archive" "$work/data/backup.dump" ;;
  esac
fi
(cd "$root" && GOOS=linux CGO_ENABLED=0 "$GO" test -c -o "$work/bin/move.test" ./internal/panel/addons/v3migrate)

docker run -d --name "$name" --pull never --network none --shm-size 1g --tmpfs /var/lib/postgresql:rw \
  -e POSTGRES_USER=mikan_test -e POSTGRES_DB=mikan_test -e POSTGRES_HOST_AUTH_METHOD=trust "$POSTGRES_IMAGE" \
  -c fsync=off -c full_page_writes=off -c max_wal_size=256MB >/dev/null
tries=0
# The server the image starts to set itself up listens on no address.
until docker exec "$name" pg_isready -q -h 127.0.0.1 -U mikan_test -d mikan_test; do
  tries=$((tries + 1))
  [ "$tries" -lt 60 ] || { echo "PostgreSQL does not start" >&2; exit 1; }
  sleep 1
done
docker run --rm --pull never --network "container:$name" --tmpfs /tmp:rw --entrypoint /bin/move.test \
  -v "$work/bin/move.test:/bin/move.test:ro" -v "$root:/src:ro" -v "$work/data:/data:ro" -w /src/internal/panel/addons/v3migrate \
  -e MIKAN_TEST_DATABASE_URL='postgres://mikan_test@127.0.0.1:5432/mikan_test?sslmode=disable' \
  -e MIKAN_MOVE_BIG=1 ${archive:+-e MIKAN_REAL_DUMP=/data/backup.dump} "$POSTGRES_IMAGE" -test.v -test.run "$tests"
