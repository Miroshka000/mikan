#!/bin/sh
# apt-get: its one package is nftables, which gives back the nft a scenario has taken away
# (without_nft of lib.sh).
. "$TEST_STATE/common"
trace "apt-get $*"
case "$*" in
  update) ;;
  'install -y --no-install-recommends nftables') [ ! -e "$TEST_STATE/nft-taken" ] || mv "$TEST_STATE/nft-taken" "$TEST_STATE/bin/nft" ;;
  *) unexpected "apt-get $*" ;;
esac
