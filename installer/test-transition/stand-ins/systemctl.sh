#!/bin/sh
# systemctl for the units mikan has besides those of addons v3 (test-lib/fakes.sh).
. "$TEST_STATE/common"
case "$*" in
  'try-restart '* | 'stop --no-block '*) trace "systemctl $*" ;;
  *) exec "$TEST_STATE/systemctl-v3" "$@" ;;
esac
