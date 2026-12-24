#!/bin/sh
# C1: the command of before hands the update over to the one of v3, whoever asked for it, and what that
# one tells the panel stands.

# handed_over ARGUMENTS: the command of v3 ran with them, and so did the update to its end.
handed_over() {
  asked "^/usr/local/bin/mikan update --image $(reference "$NEW")$1 \$"
  runs_command "$NEW"
}

say 'the admin updates from the shell'
old_server
publish "$NEW"
mikan update || die 'the update failed'
handed_over ''
runs_panel "$NEW"
told ok

say 'the button of the panel'
old_server
publish "$NEW"
press_update "$NEW" || die 'the update failed'
[ ! -e "$data/update/request" ] || die 'the request is there still'
handed_over ''
runs_panel "$NEW"
told ok

say 'the timer'
old_server
publish "$NEW"
policy true beta
nightly_update || die 'the update failed'
handed_over ' --auto'
runs_panel "$NEW"
told ok

say 'the command of v3 fails, and the one of before does not speak over it'
for asks in press_update nightly_update; do
  old_server
  publish "$NEW"
  policy true beta
  keep_server
  echo '^docker .* panel database migrate$' >"$tmp/fail-on"
  if "$asks"; then die "$asks: the update must fail"; fi
  told failed 'could not migrate the database'
  if field "$data/update/status.json" error | grep -q 'the upgraded installer could not finish'; then die "$asks: the parent has written over it"; fi
  same_files
  runs_panel "$OLD"
  runs_command "$NEW"
  nothing_of_v3
  rm "$tmp/fail-on"
  mikan update || die "$asks: the update failed once more"
  runs_panel "$NEW"
done

say 'an installer that is not the one of the manifest'
old_server
publish "$NEW"
echo more >>"$tmp/www/github.com/Miroshka000/mikan/releases/download/v$NEW/mikan-x86_64"
keep_server
if mikan update; then die 'the update must fail'; fi
told failed "this release requires installer $NEW"
same_files
runs_panel "$OLD"
runs_command "$OLD"
