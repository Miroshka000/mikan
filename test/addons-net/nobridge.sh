#!/bin/sh
# nft of a server whose kernel has no tables of the family bridge, as Docker Desktop's has none:
# run.sh --mode dind puts it there under that name. Such a table is a file here, so the installer
# goes on, and everything else is nft's. What that table alone holds is not shown on such a
# server, and the driver says so (NETSTAND_LACKS).
set -eu
nft=/usr/sbin/nft
# The table is there while the file has something in it.
table=/run/netstand/bridge-table
case "$*" in
  '-f -')
    script=$(cat)
    case "$script" in
      'table bridge mikan_probe '*) ;;
      'table bridge '*'chain '*) echo there >"$table" ;;
      'table bridge '*) : >"$table" ;;
      *) printf '%s\n' "$script" | "$nft" -f - ;;
    esac ;;
  'list tables')
    "$nft" list tables
    if [ -s "$table" ]; then echo 'table bridge mikan_addons'; fi ;;
  '-s -t list table bridge '*)
    [ -s "$table" ]
    printf 'table bridge mikan_addons {\n\tchain forward {\n\t\ttype filter hook forward priority -200; policy accept;\n\t\tmeta ibrname "mikan-addons-v3" drop\n\t}\n}\n' ;;
  'flush ruleset')
    : >"$table"
    "$nft" flush ruleset ;;
  *) exec "$nft" "$@" ;;
esac
