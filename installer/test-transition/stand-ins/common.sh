# shellcheck shell=sh
# After test-lib/fakes.sh's own beginning of every stand-in: what a scenario may do to any command.
#
#   fail-on      patterns of grep, one on a line: a command that has one ends with an error
#   on-command   a program run with the command before it is answered, with the pid of the mikan that
#                asks in MIKAN_PID
#
# The first command to come is the one of mikan: a stand-in may call another.
export MIKAN_PID="${MIKAN_PID:-$PPID}"
trace() {
  printf '%s\n' "$*" >>"$TEST_STATE/trace"
  if [ -x "$TEST_STATE/on-command" ]; then "$TEST_STATE/on-command" "$*"; fi
  if [ -s "$TEST_STATE/fail-on" ] && printf '%s\n' "$*" | grep -q -f "$TEST_STATE/fail-on"; then fail "the scenario has this fail: $*"; fi
}
