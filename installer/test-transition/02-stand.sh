#!/bin/sh
# The stand itself: what it swaps in an installer it finds once or the build ends, and its GitHub gives
# out the files it has and reaches nothing else.

say 'a swap that does not find what it looks for once'
copy=$tmp/copy
# swap_fails WHY FILE EXPRESSION: sed changes the file of a copy first.
swap_fails() {
  rm -rf "$copy"
  mkdir -p "$copy/src"
  cp "$here/Cargo.toml" "$here/Cargo.lock" "$copy"
  cp "$here/src/release.rs" "$copy/src"
  cp -R "$here/test-transition/roots" "$copy/stand-roots"
  [ $# = 1 ] || sed -i "$3" "$copy/$2"
  if python3 "$here/test-transition/swap.py" "$copy" "$stand/keys" >"$tmp/output" 2>&1; then return 1; fi
  grep -qF -- "$1" "$tmp/output" || die "swap.py does not say: $1"
}
if swap_fails 'nothing is wrong'; then die 'the tree itself does not take the keys of the stand'; fi
swap_fails 'RELEASE_KEYS: found 0 times' src/release.rs 's/^pub const RELEASE_KEYS:/pub static RELEASE_KEYS:/' || die 'no RELEASE_KEYS, and it builds'
swap_fails 'CATALOG_KEY: found 2 times' src/release.rs '/^pub const CATALOG_KEY:/p' || die 'two CATALOG_KEY, and it builds'
swap_fails 'a key nothing is swapped for' src/release.rs \
  '$a const SPARE: \&str = "J4DbLqhnFdx8ncEiF4BQOW1aucukNCCgMhcZ18pCWFw=";' || die 'a key of another name, and it builds'
swap_fails 'webpki-roots in Cargo.lock: found 0 times' Cargo.lock 's/^name = "webpki-roots"/name = "webpki-root-certs"/' || die 'no roots, and it builds'

say 'a command nobody expected'
old_server
fakes_run docker nonsense 2>/dev/null || true
if (fakes_reset) 2>/dev/null; then die 'the server after it knows nothing of it'; fi
rm "$tmp/unexpected"

say 'the GitHub of the stand'
old_server
publish "$NEW"
# get URL: the answer goes to a file, and the status is printed; 000 when the proxy lets nobody through.
get() {
  curl -s --path-as-is --noproxy '' --proxy "http://127.0.0.1:$www_port" --cacert "$stand/keys/root.crt" -o "$tmp/got" -w '%{http_code}' "$1" || true
}
releases=https://github.com/Miroshka000/mikan/releases
[ "$(get "$releases/download/v$NEW/manifest.json")" = 200 ] || die 'the release is not there'
is "$NEW" "$tmp/got" version
[ "$(get "$releases/download/v0.0.1/manifest.json")" = 404 ] || die 'a release nobody made is there'
[ "$(get "https://github.com/%2e%2e/%2e%2e/www.port")" = 404 ] || die 'a file from outside is given out'
[ "$(get https://example.com/)" = 000 ] || die 'another host is reached'
[ "$(get "http://github.com/Miroshka000/mikan/releases/download/v$NEW/manifest.json")" = 404 ] || die 'it answers without TLS'
