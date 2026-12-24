#!/bin/sh
# Tests of the one-line install (install.sh): the release index, and the latest release
# when the index cannot be had or believed. Run ONLY inside a disposable Linux container
# or CI runner: it writes /usr/local/bin/mikan. curl is replaced by a stand-in that serves
# files from a directory, and the script's release key by a key made here.
set -eu
[ "${MIKAN_INSTALLER_TEST:-}" = 1 ] || { echo 'Set MIKAN_INSTALLER_TEST=1 inside a disposable container' >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo 'Run as root: install.sh installs to /usr/local/bin' >&2; exit 1; }
[ ! -e /usr/local/bin/mikan ] || { echo '/usr/local/bin/mikan already exists; refusing to touch it' >&2; exit 1; }
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp" /usr/local/bin/mikan' EXIT INT TERM
mkdir -p "$tmp/bin" "$tmp/www"
export TEST_STATE="$tmp"
export PATH="$tmp/bin:$PATH"
case "$(uname -m)" in
  x86_64 | amd64) arch=x86_64 ;;
  aarch64 | arm64) arch=aarch64 ;;
esac

# The stand-in: https://HOST/PATH is $tmp/www/HOST/PATH, a missing file is an HTTP error.
cat >"$tmp/bin/curl" <<'CURL'
#!/bin/sh
out='' url=''
while [ $# -gt 0 ]; do
  case "$1" in
    --help) exit 0 ;;
    -o) out=$2; shift ;;
    https://*) url=$1 ;;
  esac
  shift
done
printf '%s\n' "$url" >>"$TEST_STATE/urls"
file="$TEST_STATE/www/${url#https://}"
[ -f "$file" ] || exit 22
cp "$file" "$out"
CURL
chmod +x "$tmp/bin/curl"

# The release key of this test, in the script in place of the real one. PUBKEYS is one line
# while the release keys are one: a spare key on a line of its own stops the check below until
# this line replaces both.
openssl genpkey -algorithm ed25519 -out "$tmp/key.pem" 2>/dev/null
pub=$(openssl pkey -in "$tmp/key.pem" -pubout | sed -n 2p)
sed -e "s|^PUBKEYS='[A-Za-z0-9+/=]*'\$|PUBKEYS='$pub'|" "$here/install.sh" >"$tmp/install.sh"
grep -q "^PUBKEYS='$pub'\$" "$tmp/install.sh"

releases="$tmp/www/github.com/Miroshka000/mikan/releases"
sign() { openssl pkeyutl -sign -inkey "$tmp/key.pem" -rawin -in "$1" | base64 | tr -d '\n' >"$1.sig"; }
# release VERSION [MANIFEST-VERSION]: the installer and its signed manifest under vVERSION.
release() {
  d="$releases/download/v$1"
  mkdir -p "$d"
  printf '#!/bin/sh\nif [ "${1:-}" = sub ] && [ "${2:-}" = --help ]; then exit %s; fi\necho "mikan %s $*" >"$TEST_STATE/ran"\nif [ -n "${READ_STDIN:-}" ]; then cat >"$TEST_STATE/stdin"; fi\n' "${3:-0}" "$1" >"$d/mikan-$arch"
  sum=$(sha256sum "$d/mikan-$arch" | cut -d' ' -f1)
  printf '{\n  "version": "%s",\n  "installer": {\n    "%s": {\n      "url": "https://github.com/Miroshka000/mikan/releases/download/v%s/mikan-%s",\n      "sha256": "%s"\n    }\n  }\n}\n' \
    "${2:-$1}" "$arch" "$1" "$arch" "$sum" >"$d/manifest.json"
  sign "$d/manifest.json"
}
latest() {
  mkdir -p "$releases/latest/download"
  cp "$releases/download/v$1/manifest.json" "$releases/download/v$1/manifest.json.sig" "$releases/latest/download/"
}
index() {
  mkdir -p "$releases/download/updates"
  printf '%s\n' "$1" >"$releases/download/updates/index.json"
  sign "$releases/download/updates/index.json"
}

# run WANT: install.sh installs and starts mikan WANT.
run() {
  rm -f /usr/local/bin/mikan "$tmp/ran" "$tmp/urls"
  if ! sh "$tmp/install.sh" --join KEY >"$tmp/output" 2>&1; then
    cat "$tmp/output" >&2
    echo "install.sh failed, want mikan $1" >&2
    exit 1
  fi
  [ "$(cat "$tmp/ran")" = "mikan $1 install --join KEY" ] || { cat "$tmp/output" >&2; echo "ran $(cat "$tmp/ran"), want mikan $1" >&2; exit 1; }
}

for v in 0.4.5 0.4.9 0.4.10 0.5.0.0 0.5.0.1 0.5.0.9 0.5.0.10 0.5.0.2-rc.1; do release "$v"; done
latest 0.5.0.0
entry() { printf '{"version":"%s","channel":"%s","from":"0.4.5","manifest":"https://x/m.json"}' "$1" "$2"; }

# The newest stable release of the index; pre-releases and what it cannot read are skipped.
index "{\"schema\":1,\"x\":{\"y\":1},\"releases\":[$(entry 0.4.5 stable),$(entry 0.5.0.1 stable),$(entry 0.5.0.2-rc.1 beta),$(entry 0.9.0 nightly),$(entry 0.9.1-rc.1 stable),{\"version\":5}]}"
run 0.5.0.1
grep -q 'the newest stable release' "$tmp/output"
if grep -q 'latest/download' "$tmp/urls"; then echo 'the latest release was read' >&2; exit 1; fi
# --sub can use a signed beta even when the stable installer lacks the sub command.
before=$(sha256sum /usr/local/bin/mikan)
release 0.5.0.1 0.5.0.1 2
: >"$tmp/urls"
sh "$tmp/install.sh" --sub --release 0.5.0.2-rc.1 --domain sub.example.com >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
[ "$(cat "$tmp/ran")" = 'mikan 0.5.0.2-rc.1 sub --release 0.5.0.2-rc.1 --domain sub.example.com' ]
[ "$(sha256sum /usr/local/bin/mikan)" = "$before" ]
if grep -Eq 'updates/index|latest/download' "$tmp/urls"; then echo '--sub --release used the default release' >&2; exit 1; fi

# A refused sub install never reaches the host command or replaces it.
sub_fails() {
  want=$1
  shift
  rm -f "$tmp/ran"
  if sh "$tmp/install.sh" --sub "$@" --domain sub.example.com >"$tmp/output" 2>&1; then
    echo "--sub should fail with: $want" >&2
    exit 1
  fi
  grep -qF "$want" "$tmp/output"
  [ ! -e "$tmp/ran" ]
  [ "$(sha256sum /usr/local/bin/mikan)" = "$before" ]
}
sub_fails "does not support 'mikan sub' yet"
release 0.5.0.1
release 0.5.0.2-rc.1 0.5.0.1
sub_fails 'the manifest is for another release' --release=0.5.0.2-rc.1
release 0.5.0.2-rc.1
printf '\n# changed after signing\n' >>"$releases/download/v0.5.0.2-rc.1/mikan-$arch"
sub_fails 'the installer does not match the signed release manifest' --release 0.5.0.2-rc.1
release 0.5.0.2-rc.1

# Versions are numbers, part by part.
index "{\"releases\":[$(entry 0.4.9 stable),$(entry 0.4.10 stable)]}"
run 0.4.10
index "{\"releases\":[$(entry 0.5.0.9 stable),$(entry 0.5.0.10 stable),$(entry 0.4.10 stable)]}"
run 0.5.0.10
index "$(printf '{\n  "releases": [\n    %s,\n    %s\n  ]\n}' "$(entry 0.5.0.1 stable)" "$(entry 0.5.0.0 stable)")"
run 0.5.0.1

# Whatever is wrong with the index, the latest release.
index "{\"releases\":[$(entry 0.5.0.1 stable)]}"
openssl genpkey -algorithm ed25519 -out "$tmp/other.pem" 2>/dev/null
openssl pkeyutl -sign -inkey "$tmp/other.pem" -rawin -in "$releases/download/updates/index.json" | base64 | tr -d '\n' >"$releases/download/updates/index.json.sig"
run 0.5.0.0
grep -q 'the release index is unavailable' "$tmp/output"
index "{\"releases\":[$(entry 0.5.0.2-rc.1 beta)]}"
run 0.5.0.0
grep -q 'lists no stable release' "$tmp/output"
index "{\"releases\":[$(entry 0.6.0 stable)]}"
run 0.5.0.0
grep -q 'the manifest of mikan 0.6.0 is unavailable' "$tmp/output"
release 0.6.0 0.6.1
run 0.5.0.0
grep -q 'the manifest of mikan 0.6.0 is unavailable' "$tmp/output"
rm -rf "$releases/download/updates"
run 0.5.0.0
grep -q 'the release index is unavailable' "$tmp/output"

# The latest release is checked as before: a bad signature installs nothing.
latest 0.4.5
cp "$releases/download/v0.5.0.0/manifest.json.sig" "$releases/latest/download/manifest.json.sig"
rm -f /usr/local/bin/mikan "$tmp/ran"
if sh "$tmp/install.sh" >"$tmp/output" 2>&1; then echo 'a bad signature must fail' >&2; exit 1; fi
grep -q 'nothing is installed' "$tmp/output"
[ ! -e /usr/local/bin/mikan ] && [ ! -e "$tmp/ran" ]

# A release key signs other texts too, each after a line that says what it is. One of them that
# holds a whole index or manifest further down is still neither.
other_text() {
  { printf 'mikan addon spec 3.0\n' && cat "$1"; } >"$tmp/text"
  mv "$tmp/text" "$1"
  sign "$1"
}
latest 0.5.0.0
index "{\"releases\":[$(entry 0.5.0.1 stable)]}"
other_text "$releases/download/updates/index.json"
run 0.5.0.0
grep -q 'the release index is unavailable' "$tmp/output"
index "{\"releases\":[$(entry 0.5.0.1 stable)]}"
other_text "$releases/download/v0.5.0.1/manifest.json"
run 0.5.0.0
grep -q 'the manifest of mikan 0.5.0.1 is unavailable' "$tmp/output"
release 0.5.0.1
rm -rf "$releases/download/updates"
# Blanks before the object are JSON's.
{ printf ' \r\n\t' && cat "$releases/download/v0.5.0.0/manifest.json"; } >"$releases/latest/download/manifest.json"
sign "$releases/latest/download/manifest.json"
run 0.5.0.0

# A panel's join command names its own release: that release's installer runs, beta or not,
# without the index, and `mikan install` gets the other arguments in their order, without
# --release.
pinned_run() {
  want=$1
  shift
  rm -f /usr/local/bin/mikan "$tmp/ran"
  : >"$tmp/urls"
  sh "$tmp/install.sh" "$@" >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; echo "install.sh $* failed" >&2; exit 1; }
  [ "$(cat "$tmp/ran")" = "$want" ] || { echo "install.sh $*: ran $(cat "$tmp/ran"), want $want" >&2; exit 1; }
  if grep -Eq 'updates/index|latest/download' "$tmp/urls"; then echo "install.sh $*: the release asked for was not the one taken" >&2; exit 1; fi
}
pinned_run 'mikan 0.5.0.2-rc.1 install --join' --release 0.5.0.2-rc.1 --join
pinned_run 'mikan 0.5.0.1 install --join --yes' --join --release=0.5.0.1 --yes
pinned_run 'mikan 0.5.0.1 install --join KEY' --join KEY --release 0.5.0.1
pinned_run 'mikan 0.5.0.1 install --yes -- --release 0.4.5' --release 0.5.0.1 --yes -- --release 0.4.5
# The answers to what an update to addons v3 asks go through to the installer as they are.
pinned_run 'mikan 0.5.0.1 install --stop-addons --bot none' --release 0.5.0.1 --stop-addons --bot none
# The panel alone, as the docs give it and as mikan move installs one.
pinned_run 'mikan 0.5.0.1 install --panel-only --yes --mode manual' --release 0.5.0.1 --panel-only --yes --mode manual
# Piped to bash as the one-line command is, with no terminal (CI has none): the installer reads
# nothing of the rest of the script, which would be the join key it asks for.
if ! (exec </dev/tty) 2>/dev/null; then
  rm -f /usr/local/bin/mikan "$tmp/ran" "$tmp/stdin"
  cat "$tmp/install.sh" | READ_STDIN=1 bash -s -- --release 0.5.0.1 --join >"$tmp/output" 2>&1 || { cat "$tmp/output" >&2; exit 1; }
  [ "$(cat "$tmp/ran")" = 'mikan 0.5.0.1 install --join' ]
  if [ ! -e "$tmp/stdin" ] || [ -s "$tmp/stdin" ]; then
    echo "the installer was given the rest of the script on stdin: $(cat "$tmp/stdin" 2>/dev/null)" >&2
    exit 1
  fi
fi
# A refused install installs and starts nothing.
install_fails() {
  want=$1
  shift
  rm -f /usr/local/bin/mikan "$tmp/ran"
  : >"$tmp/urls"
  if sh "$tmp/install.sh" "$@" >"$tmp/output" 2>&1; then
    echo "install.sh $* should fail with: $want" >&2
    exit 1
  fi
  grep -qF "$want" "$tmp/output" || { cat "$tmp/output" >&2; exit 1; }
  [ ! -e /usr/local/bin/mikan ] && [ ! -e "$tmp/ran" ]
}
latest 0.5.0.0
other_text "$releases/latest/download/manifest.json"
install_fails 'nothing is installed' --join KEY
# The installer is a file of a release of this project, whatever the signed manifest says.
good=$(cat "$releases/download/v0.5.0.0/manifest.json")
for path in 'v0.5.0.0/../../x' 'v../../../../x/y/releases/download/v0.5.0.0' 'v..' 'v' 'v0.5.0.0/x' 'v0.5.0.0%2f..' '0.5.0.0'; do
  printf '%s\n' "$good" | sed "s|/download/v0.5.0.0/|/download/$path/|" >"$releases/latest/download/manifest.json"
  grep -qF "/download/$path/mikan-" "$releases/latest/download/manifest.json"
  sign "$releases/latest/download/manifest.json"
  install_fails "outside this project's releases" --join KEY
  if grep -q '/mikan-' "$tmp/urls"; then echo "the installer was downloaded from $path" >&2; exit 1; fi
done
latest 0.4.5
# What is not one release is refused before anything is downloaded.
args_refused() {
  install_fails "$@"
  [ ! -s "$tmp/urls" ] || { echo "install.sh $*: downloaded before it refused its arguments" >&2; exit 1; }
}
args_refused 'pass --release once' --release 0.5.0.1 --join --release 0.5.0.1
args_refused 'invalid --release' --release v0.5.0.1 --join
args_refused 'invalid --release' --release '0.5.0.1;id' --join
args_refused 'invalid --release' --join --release
args_refused 'invalid --release' --release= --join
# Past 64 characters, as the panel and the installer refuse a version, though the shape
# would take it.
args_refused 'invalid --release' --release "0.5.0.1-$(printf '%060d' 0)" --join
# The manifest must be of the release asked for.
release 0.5.0.9 0.5.0.10
install_fails 'the manifest is for another release' --release 0.5.0.9 --join
# The release versions the panel and the installer read (testdata/versions.json, which both
# run): --release takes every valid one, asks for that release's manifest, and refuses every
# invalid one before it downloads. A shell sees a version's shape, not its numbers: one past
# 2^64-1 has the shape, names no release, and its download fails.
versions() {
  python3 -c 'import base64, json, sys
for v in json.load(open(sys.argv[1]))[sys.argv[2]]:
    print(base64.b64encode(v.encode()).decode())' "$here/../testdata/versions.json" "$1"
}
versions valid >"$tmp/valid"
versions invalid >"$tmp/invalid"
[ -s "$tmp/valid" ]
[ -s "$tmp/invalid" ]
# decode LINE: v is the version a line of versions stands for (x keeps a line break at its end).
decode() {
  v=$(printf '%s' "$1" | base64 -d && echo x)
  v=${v%x}
}
# The release whose manifest the last run asked for.
asked() {
  sed -n 's|^https://github.com/Miroshka000/mikan/releases/download/v\(.*\)/manifest.json$|\1|p' "$tmp/urls"
}
past_u64() {
  printf '%s' "$1" | grep -Eq '[0-9]{20}'
}
while read -r line; do
  decode "$line"
  : >"$tmp/urls"
  sh "$tmp/install.sh" --release "$v" --join </dev/null >"$tmp/output" 2>&1 || true
  [ "$(asked)" = "$v" ] || { cat "$tmp/output" >&2; echo "install.sh --release $v did not ask for the manifest of $v" >&2; exit 1; }
done <"$tmp/valid"
while read -r line; do
  decode "$line"
  if past_u64 "$v"; then
    install_fails 'cannot download the release manifest' --release "$v" --join </dev/null
  else
    args_refused 'invalid --release' --release "$v" --join </dev/null
  fi
done <"$tmp/invalid"
# The release index hands on no version the table refuses: each one of the table alone in a
# signed index, as a stable release, is passed over or is the release whose manifest is asked
# for, and then a valid one (or one past 2^64-1, as above).
stable_index() {
  python3 -c 'import json, sys
print(json.dumps({"releases": [{"version": sys.argv[1], "channel": "stable", "from": "0.4.5", "manifest": "https://x/m.json"}]}))' "$1"
}
for list in valid invalid; do
  while read -r line; do
    decode "$line"
    index "$(stable_index "$v")"
    : >"$tmp/urls"
    sh "$tmp/install.sh" --join KEY </dev/null >"$tmp/output" 2>&1 || true
    got=$(asked)
    if [ -n "$got" ] && { [ "$got" != "$v" ] || { [ "$list" = invalid ] && ! past_u64 "$v"; }; }; then
      echo "the release index's $list version $v was taken as release $got" >&2
      exit 1
    fi
  done <"$tmp/$list"
done
echo 'install.sh: ok'
