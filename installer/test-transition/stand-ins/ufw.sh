#!/bin/sh
# ufw: off until a scenario puts TEST_STATE/ufw/active there. The rules are in ufw/rules.
. "$TEST_STATE/common"
trace "ufw $*"
rules="$TEST_STATE/ufw/rules"
mkdir -p "$TEST_STATE/ufw"
touch "$rules"
# listed RULE: one for the containers of a bridge, as the status has it; nothing for any other.
listed() { echo "$1" | sed -n 's/^allow in on \([^ ]*\) to \([^ ]*\) port \([^ ]*\) proto tcp$/\2 \3\/tcp on \1 ALLOW       Anywhere/p'; }
case "$*" in
  status)
    if [ -e "$TEST_STATE/ufw/active" ]; then
      echo 'Status: active'
      cat "$rules"
    else
      echo 'Status: inactive'
    fi ;;
  'allow '*) echo "$*" >>"$rules" ;;
  # ufw matches a rule without its comment.
  'prepend allow '*)
    rule=$*
    rule=${rule#prepend }
    rule=${rule% comment *}
    { listed "$rule" | grep . || echo "$rule"; cat "$rules"; } >"$rules.new"
    mv "$rules.new" "$rules" ;;
  '--force delete allow '* | 'delete allow '*)
    rule=$*
    rule="allow ${rule#*delete allow }"
    line=$(listed "$rule")
    awk -v rule="$rule" -v line="$line" '$0 != rule && !(line != "" && index($0, line) == 1)' "$rules" >"$rules.left"
    mv "$rules.left" "$rules" ;;
  *) unexpected "ufw $*" ;;
esac
