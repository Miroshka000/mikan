#!/bin/sh
# What a server that waits for the move says of itself: mikan update --check, mikan status with the lists as
# long as they can be had, and mikan doctor, whose report the panel of before shows as well. None of it
# changes a file.

waits_line="the mikan command is $NEW, and this server waits for the move to addons v3"

# every_file: but the date of the newest index of releases seen, which holds an older one off (release.rs).
every_file() { find /opt/mikan -type f ! -path '/opt/mikan/release/*-published' -exec sha256sum {} + | sort -k 2; }
# looks COMMAND...: it says what it says and leaves every file as it was. mikan status ends well whatever it
# finds; the doctor of a stand has always something to complain of.
looks() {
  every_file >"$tmp/every-before"
  status=0
  mikan "$@" || status=$?
  [ "$1" != status ] || [ "$status" = 0 ] || die "mikan $* fails"
  every_file | diff "$tmp/every-before" - >&2 || die "mikan $* changes a file"
}
said() { grep -qF -- "$1" "$tmp/output" || die "mikan did not say: $1"; }
unsaid() { ! grep -qF -- "$1" "$tmp/output" || die "mikan said: $1"; }

say 'a server that waits'
old_server yookassa crm
install -m 755 "$stand/installers/$NEW/mikan" "$command"
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
looks status
said "mikan $OLD, panel"
said "Note: $waits_line: mikan update"
said "mikan $NEW is out: mikan update"
said '  yookassa 1.4.0 → 3.0.0'
said '  crm: a process of your own'
looks update --check
said '  crm: a process of your own'

say 'a server whose database is stopped'
echo exited >"$tmp/docker/services/postgres"
looks status
said "$waits_line"
said 'what becomes of the addons is not known'
never ' up '
echo running >"$tmp/docker/services/postgres"

say 'a server without the marketplace'
rm -rf "$tmp/www/github.com" "$tmp/www/ghcr.io"
looks status
said "$waits_line"
said 'Cannot check for updates'
said 'what becomes of the addons is not known'

say 'a server whose network swallows what it sends'
python3 - "$tmp/deaf" <<'DEAF' &
import os, socket, sys, time

deaf = socket.socket()
deaf.bind(("127.0.0.1", 0))
deaf.listen(64)
with open(sys.argv[1] + ".new", "w") as port:
    port.write(str(deaf.getsockname()[1]))
os.rename(sys.argv[1] + ".new", sys.argv[1])
time.sleep(120)
DEAF
deaf=$!
wait_for "$tmp/deaf"
heard=$www_port
www_port=$(cat "$tmp/deaf")
began=$(now)
looks status
[ $(($(now) - began)) -lt 20000 ] || die 'the status takes longer than it may'
said "$waits_line"
said 'What becomes of the addons was not read in time'
unsaid 'yookassa'
www_port=$heard
kill "$deaf"

say 'the doctor names the command, to the panel too'
looks doctor
said "Addons v3         $waits_line"
said 'fix: mikan update'
mkdir -p "$data/doctor"
echo '{"id":"a1"}' >"$data/doctor/request"
chown -R 65532:65532 "$data/doctor"
mikan doctor --requested || die 'the report is not written'
python3 - "$data/doctor/report.json" "$waits_line" <<'REPORT' || die 'the panel is not told'
import json, sys

report = json.load(open(sys.argv[1]))
assert report["id"] == "a1"
item = {"level": "warn", "label": "Addons v3", "detail": sys.argv[2], "fix": "mikan update"}
assert item in report["items"], report["items"]
REPORT

say 'a server that has moved'
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
mikan update --stop-addons || die 'the update failed'
looks status
said "mikan $NEW, panel"
unsaid 'waits for the move'
unsaid 'yookassa'
