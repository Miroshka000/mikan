#!/bin/sh
# C3: addons stop when the admin of the server says so, at a terminal or with --stop-addons, and at no other
# word. Until then the panel from before runs on.

lists='nothing was changed: 2 addons would stop (shop-bot, own image; crm, own process); move to v3 on their own: yookassa 1.4.0 → 3.0.0; the bot: the official bot holds it meanwhile. To go on, run mikan update on the server and confirm, or mikan update --stop-addons'

# server: two of its addons stop, one of them has the bot, and one goes over.
server() {
  old_server yookassa shop-bot crm
  publish "$NEW"
  publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
  printf '{"schema":%s,"settings":{"tg_enabled":"true","addons.bot":"\\"shop-bot\\"","addons.bot_auto":"true"},"versions":{},"repos":{},"sourced":[]}\n' \
    "$old_schema" >"$tmp/facts"
}

# waits: the server after the first try, whose command is the one of v3.
waits() {
  server
  install -m 755 "$stand/installers/$NEW/mikan" "$command"
}

said() { grep -qF -- "$1" "$tmp/output" || die "mikan did not say: $1"; }
unsaid() { ! grep -qF -- "$1" "$tmp/output" || die "mikan said: $1"; }

# shown: mikan has said what becomes of each addon and of the bot, and has asked nothing before.
shown() {
  for line in '  yookassa 1.4.0 → 3.0.0' '  shop-bot: an image of your own' '  crm: a process of your own' \
    'The bot: shop-bot has it and stops; the official bot holds it meanwhile.'; do
    sed '/\[y\/N\]/q' "$tmp/output" | grep -qF -- "$line" || die "mikan did not say in time: $line"
  done
}

# refused COMMAND...: it fails, and the panel has the lists on its card.
refused() {
  keep_server
  if "$@"; then die "$*: it must fail"; fi
  same_server "$lists"
  [ "$(field "$data/update/status.json" error | head -n 1)" = "$lists" ] || die 'the card shows something else'
  never ' panel database backup '
}

# untouched COMMAND...: whatever it ends with, the server is what it was, and its panel is told nothing.
untouched() {
  keep_server
  "$@" || true
  same_files
  runs_panel "$OLD"
  [ ! -e "$data/update/status.json" ] || die 'the panel is told something'
  never '^docker pull '
}

# went HOLDER: the server is of v3, as confirmed, and the admin has seen what stops.
went() {
  runs_panel "$NEW"
  told ok
  shown
  said "Confirmed: 2 addons will stop; the bot: $1 holds it meanwhile."
}

say 'the first mikan update is of the command of before, and does not ask'
server
refused mikan update
unsaid 'run mikan update once more'
server
refused at_terminal '' update
said 'The mikan command is of v3 now: run mikan update once more'

say 'the button, the timer and the installer confirm nothing'
refused press_update "$NEW"
refused mikan install --yes
refused mikan update --image "$(reference "$NEW")"
policy true beta
keep_server
nightly_update || die 'a night that is left out is no failure'
same_server "$lists"
said 'No update tonight: nothing was changed: 2 addons would stop'

say 'an operator of a support terminal does not confirm'
(
  export MIKAN_SUPPORT_GRANT=7
  refused at_terminal '' update
  keep_server
  if at_terminal '' update --stop-addons; then die 'an operator stops the addons'; fi
  same_server 'only the admin confirms that addons stop, in a terminal of their own'
)

say 'a look at what would happen'
every_file() { find /opt/mikan -type f -exec sha256sum {} + | sort -k 2; }
keep_server
every_file >"$tmp/every-before"
untouched mikan update --check
every_file | diff "$tmp/every-before" - >&2 || die 'a look writes a file'
shown
never ' up '

say 'the admin does not go on'
waits
untouched at_terminal 'n n' update
shown
said 'Nothing was changed.'
untouched at_terminal 'y eof' update
untouched at_terminal interrupt update
untouched at_terminal n update --bot none
said 'As --bot has it, nobody holds it meanwhile.'

say 'the admin goes on'
at_terminal 'n y' update || die 'the update failed'
went 'the official bot'

say 'the answer goes along to a newer command, which does not ask again'
waits
printf ' ' >>"$command"
at_terminal 'y y' update || die 'the update failed'
asked "^/usr/local/bin/mikan update --image $(reference "$NEW") --stop-addons --bot none \$"
went nobody

say 'a script confirms with a flag'
server
if mikan update; then die 'nothing confirms the first try'; fi
mikan update --stop-addons || die 'the update failed'
went 'the official bot'
waits
mikan install --yes --stop-addons --bot none || die 'the update failed'
went nobody

say 'an update that stops nothing asks nobody'
old_server yookassa telegram
publish "$NEW"
publish_catalog getmikan/yookassa=3.0.0 getmikan/telegram=3.0.0
press_update "$NEW" || die 'the update failed'
runs_panel "$NEW"
told ok
unsaid Confirmed

say 'a server that waits goes to nothing before v3'
waits
keep_server
if mikan update --image "$(reference "$OLD")"; then die 'a release of before v3 is installed'; fi
same_server 'installs releases of v3 alone'
told failed "/releases/download/v$OLD/install.sh | sudo bash -s -- --release $OLD"
policy true beta
mikan update --auto --image "$(reference "$OLD")" || die 'a night that is left out is no failure'
told failed 'installs releases of v3 alone'
