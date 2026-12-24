#!/bin/sh
# C5: a backup that cannot be made ends the update with nothing changed: the panel has not stopped.

# refused: the update fails for want of a backup.
refused() {
  if mikan update; then die 'there is no backup, and it goes on'; fi
  same_server 'the backup before the update failed; nothing was changed'
  never ' stop panel$'
  phase ready
  no_way_back
}

say 'the database gives no dump'
waiting_server yookassa telegram
echo ' panel database backup ' >"$tmp/fail-on"
refused
rm "$tmp/fail-on"

say 'the archive cannot be written'
keep_server
rm -rf /opt/mikan/backups
: >/opt/mikan/backups
refused
rm /opt/mikan/backups

say 'and then it can'
mikan update || die 'the update failed'
runs_panel "$NEW"
told ok
