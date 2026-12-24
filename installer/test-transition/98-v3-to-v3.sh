#!/bin/sh
# From one release of v3 to the next: an update like any other. It asks nothing, looks for no addon of before
# and moves none again; what fails leaves the panel of v3, its addons and all they run on as they were.
# shellcheck disable=SC2154 # NEXT

# moved_server: a server that has moved to v3 with two addons, and a newer release is out.
moved_server() {
  waiting_server yookassa telegram
  [ -z "${1:-}" ] || echo "$1" >"$tmp/panel/outcomes"
  mikan update || die 'the move failed'
  runs_panel "$NEW"
  plan_id=$(field /opt/mikan/addons/v3/plan.json id)
  publish "$NEXT"
  : >"$tmp/output"
  keep_v3
}

# of_v3: all of addons v3 on the server, by the sha256 of every file. The version of the host in the state is
# that of the command, which is a newer one by now.
of_v3() {
  files_of_server
  find "$panel/v3" "$tmp/nft/tables" "$tmp/docker/networks" "$tmp/docker/addons" "$tmp/units" -type f -exec sha256sum {} + | sort -k 2
  for state in "$root_state" "$panel/state.json"; do
    python3 -c '
import json, sys
state = json.load(open(sys.argv[1]))
state.pop("host_version", None)
print(sys.argv[1], json.dumps(state, sort_keys=True))' "$state"
  done
}

keep_v3() {
  keep_server
  of_v3 >"$tmp/v3-before"
}

# no_move: nothing of a move has been done, asked or written.
no_move() {
  never ' exec -T postgres psql$'
  never '^docker compose -p mikan-addons'
  never '^docker network \(create\|rm\) '
  ! grep -q 'move to v3\|would stop' "$tmp/output" || die 'mikan speaks of the move'
  is "$plan_id" /opt/mikan/addons/v3/plan.json id
  [ ! -e "$panel/v3/plan.json" ] || die 'the panel has a plan again'
  no_way_back
}

# same_v3 [WORDS]: an update that failed has left the panel of v3 and its addons as they were.
same_v3() {
  done_after_stop
  of_v3 >"$tmp/v3-now"
  diff "$tmp/v3-before" "$tmp/v3-now" >&2 || die 'what addons v3 run on is not that of before'
  runs_panel "$NEW"
  runs_command "$NEXT"
  told failed "$1"
  no_move
}

# went_on: the server is of the next release, with the addons it had.
went_on() {
  runs_panel "$NEXT"
  runs_command "$NEXT"
  told ok
  no_move
}

for asks in 'mikan update' press_update nightly_update; do
  say "$asks"
  moved_server
  policy true beta
  $asks || die 'the update failed'
  went_on
done

moved_server
while read -r pattern; do
  say "it fails: $pattern"
  keep_v3
  after_stop "$pattern" 'exit 1'
  if mikan update; then die 'the update must fail'; fi
  same_v3 'runs again'
done <<'STEPS'
 stop panel$
 panel database backup
^nft -s -t list ruleset$
^systemctl enable --now mikan-addon
^docker .* up -d --wait .* postgres$
 panel database migrate$
STEPS
forget_trace
mikan update || die 'the update failed'
went_on

# The server has got a firewall of its own since, which lets no addon in.
shut_out() { printf 'table ip filter {\n\tchain INPUT {\n\t\ttype filter hook input priority filter; policy drop;\n\t}\n}\n' >"$tmp/nft/ruleset"; }

say 'the firewall shuts the addons out: the panel does not stop for an update that would go back'
moved_server
shut_out
if mikan update; then die 'the update must fail'; fi
never ' stop panel$'
runs_panel "$NEW"
told failed 'nothing was changed'

say 'the same on a server that has no addon'
old_server
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0
mikan update || die 'the move failed'
publish "$NEXT"
shut_out
forget_trace
mikan update || die 'the update failed'
runs_panel "$NEXT"
is on /opt/mikan/config.json MIKAN_ADDONS_V3

say 'the egress proxy stands until the panel is there: what it has noted is on a disk they hold together'
moved_server
mikan update || die 'the update failed'
in_order ' up -d panel$' ' up -d$'
never ' up -d --no-deps egress$'

say 'killed, and once more'
moved_server
after_stop ' panel database migrate$' 'kill -9 "$MIKAN_PID"'
if mikan update; then die 'it is not killed'; fi
done_after_stop
mikan update || die 'the next one does not end it'
went_on

say 'the move of one addon is not over'
moved_server 'yookassa failed no_source'
after_stop ' panel database migrate$' 'exit 1'
if mikan update; then die 'the update must fail'; fi
same_v3 'runs again'
forget_trace
mikan update || die 'the update failed'
runs_panel "$NEXT"
is "$plan_id" /opt/mikan/addons/v3/plan.json id
[ ! -e "$panel/v3/plan.json" ] || die 'the panel has a plan again'
