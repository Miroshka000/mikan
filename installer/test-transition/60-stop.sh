#!/bin/sh
# C6: the panel stops for its last backup. What fails here has changed nothing but that, so the panel runs
# again; and no command of the mikan from before is left to undo the move once it is over.

again='the panel could not be stopped and its data saved; the update stopped and the panel runs again; this server waits for the move to v3: run mikan update'

# returned: the update has failed, and the server is what it was.
returned() {
  done_after_stop
  same_server "$again"
  phase returned
  no_way_back
  never ' panel database migrate$'
  [ ! -e "$panel/v3/plan.json" ] || die 'the panel from before has the plan'
}

say 'the panel does not stop'
waiting_server yookassa telegram
after_stop ' stop panel$' 'exit 1'
if mikan update; then die 'the update must fail'; fi
returned

say 'the last backup cannot be made'
keep_server
after_stop ' panel database backup ' 'exit 1'
if mikan update; then die 'the update must fail'; fi
returned

say 'Ctrl+C, and once more while the panel comes back'
keep_server
after_stop ' panel database backup ' 'echo " up -d panel$" >"$TEST_STATE/then-at"
echo "kill -INT \$MIKAN_PID \$PPID; : >\"\$TEST_STATE/twice\"" >"$TEST_STATE/then"
kill -INT "$MIKAN_PID" "$(cut -d" " -f4 "/proc/$PPID/stat")"
sleep 5'
if mikan update; then die 'the update must fail'; fi
[ -e "$tmp/twice" ] || die 'the second Ctrl+C has ended the way back'
returned

say 'a restart the panel had asked for before does not come after the update'
old_server yookassa
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
# The first command is of the mikan from before, which holds the lock and is replaced later.
cat >"$tmp/on-command" <<'WAITS'
#!/bin/sh
[ ! -e "$TEST_STATE/older" ] || exit 0
/usr/local/bin/mikan restart >"$TEST_STATE/older-said" 2>&1 </dev/null &
echo $! >"$TEST_STATE/older"
WAITS
chmod +x "$tmp/on-command"
mikan update || die 'the update failed'
older=$(cat "$tmp/older")
grep -q 'waiting for it to finish' "$tmp/older-said" || die 'the restart has not waited'
if kill -0 "$older" 2>/dev/null; then die 'the restart waits still'; fi
runs_panel "$NEW"
runs_command "$NEW"
rm "$tmp/on-command" "$tmp/older"
