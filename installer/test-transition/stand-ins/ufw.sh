#!/bin/sh
# ufw: off until a scenario puts TEST_STATE/ufw/active there. The rules are in ufw/rules.
. "$TEST_STATE/common"
trace "ufw $*"
rules="$TEST_STATE/ufw/rules"
mkdir -p "$TEST_STATE/ufw"
touch "$rules"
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
    rule=${*#prepend }
    { echo "${rule% comment *}"; cat "$rules"; } >"$rules.new"
    mv "$rules.new" "$rules" ;;
  '--force delete allow '* | 'delete allow '*)
    rule=$*
    rule="allow ${rule#*delete allow }"
    grep -vxF -- "$rule" "$rules" >"$rules.left" || true
    mv "$rules.left" "$rules" ;;
  *) unexpected "ufw $*" ;;
esac
