#!/bin/sh
# What the tests of the installer on stand-ins (fakes.sh) look with: at files of JSON, and at the trace
# of what mikan has asked the server for. Sourced, never run; tmp is the TEST_STATE of the stand, and what
# mikan says is in tmp/output.
# shellcheck disable=SC2154 # tmp is of the script that sources this

say() { echo "== $*"; }
die() {
  echo "FAILED: $*" >&2
  echo '-- the last commands:' >&2
  tail -n 25 "$tmp/trace" >&2
  echo '-- what mikan said:' >&2
  tail -n 25 "$tmp/output" >&2
  exit 1
}

now() { date +%s%3N; }

# field FILE KEY...: the value there, none when it is not.
field() {
  python3 -c '
import json, sys
value = json.load(open(sys.argv[1]))
for key in sys.argv[2:]:
    value = value.get(key) if isinstance(value, dict) else None
print("none" if value is None else json.dumps(value) if isinstance(value, (bool, dict, list)) else value)' "$@"
}

# is EXPECTED FILE KEY...: the value there is this one.
is() {
  expected=$1
  shift
  found=$(field "$@") || die "$1 does not read"
  [ "$found" = "$expected" ] || die "$* is $found, not $expected"
}

# first PATTERN, last PATTERN: the line of the trace that has it; the check fails when none does.
first() { grep -n -m 1 -- "$1" "$tmp/trace" | cut -d: -f1 | grep . || die "no command has: $1"; }
last() { grep -n -- "$1" "$tmp/trace" | tail -n 1 | cut -d: -f1 | grep . || die "no command has: $1"; }

# in_order PATTERN PATTERN: every command that has the first came before any that has the second.
in_order() {
  before=$(last "$1")
  after=$(first "$2")
  [ "$before" -lt "$after" ] || die "'$1' (line $before) is to come before '$2' (line $after)"
}

never() { ! grep -q -- "$1" "$tmp/trace" || die "a command has: $1"; }

forget_trace() {
  cat "$tmp/trace" >>"$tmp/trace-before"
  : >"$tmp/trace"
}
