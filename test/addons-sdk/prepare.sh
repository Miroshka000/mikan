#!/usr/bin/env sh
# Makes what the stand of the SDKs (run.sh) takes besides the programs of the network stand, with the
# internet and without root:
#
#   prepare.sh go|ts|py|other DIR
#
# go, ts and py have the example of that language and the addon of the checks of the contract
# (contractapp), with the SDK of this checkout in them; other has the application behind the relay, the
# example as its author signs it, and the bots of own-bot.mdx.
#
# DIR is made anew. The packages for ts and py are those sh sdk/addon-build.sh npm|pypi has left in
# sdk/dist/addon. It takes Go, Docker and jq, for ts Node 24 with npm, for py Python 3.13, for other these and openssl.
# The image of the fake Telegram is fakes-telegram, in this machine's Docker.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
page="$root/site/src/content/docs/addons-v3/own-bot.mdx"

fail() {
  echo "prepare.sh: $1" >&2
  exit 1
}

# The one file a pattern has, by its name.
only() {
  if [ $# -ne 1 ] || [ ! -f "$1" ]; then fail "want one package, and there is: $*"; fi
  echo "$1"
}

# example FROM: the example as an admin installs it on his own server, from examples.mdx: without a
# publisher, under a name of local/. Its Dockerfile takes the SDK from beside it, and the certificate
# of the stand's internet, which run.sh puts there.
example() {
  mkdir -p "$out/holder"
  cp -R "$root/$1/." "$out/holder/"
  jq 'del(.publisher) | .ref = "local/holder-bot"' "$root/$1/mikan.addon.json" >"$out/holder/mikan.addon.json"
}

with_sdk() {
  grep -q '^ARG SDK=' "$out/holder/Dockerfile" || fail 'the Dockerfile of the example has no ARG SDK'
  sed "s|^ARG SDK=.*|ARG SDK=$1|" "$out/holder/Dockerfile" >"$out/holder/Dockerfile.stand"
  cat >>"$out/holder/Dockerfile.stand" <<'EOF'
COPY stand-ca.pem /stand-ca.pem
ENV SSL_CERT_FILE=/stand-ca.pem NODE_EXTRA_CA_CERTS=/stand-ca.pem
EOF
  mv "$out/holder/Dockerfile.stand" "$out/holder/Dockerfile"
}

holder() {
  case "$1" in
    go)
      example sdk/addon-go/examples/holder-bot
      mkdir "$out/holder/sdk"
      tar -C "$root/sdk/addon-go" --exclude ./examples -cf - . | tar -C "$out/holder/sdk" -xf -
      with_sdk ./sdk ;;
    ts)
      example sdk/addon-typescript/examples/holder-bot
      cp "$(only "$root"/sdk/dist/addon/npm/getmikan-addon-sdk-*.tgz)" "$out/holder/addon-sdk.tgz"
      with_sdk ./addon-sdk.tgz ;;
    py)
      example sdk/addon-python/examples/holder_bot
      wheel=$(only "$root"/sdk/dist/addon/pypi/mikan_addon_sdk-*.whl)
      cp "$wheel" "$out/holder/"
      with_sdk "./${wheel##*/}" ;;
  esac
}

# The addon of the checks of the contract, a process of the admin's: a check starts it anew for each scenario.
contract() {
  mkdir "$out/contract"
  cp "$here/contractapp/mikan.addon.json" "$out/contract/"
  case "$1" in
    go) (cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$out/contract/app" ./test/addons-sdk/contractapp/go) ;;
    ts)
      cp "$here/contractapp/ts/app.ts" "$here/contractapp/ts/package.json" "$out/contract/"
      npm install --prefix "$out/contract" --ignore-scripts --no-audit --no-fund "$out/holder/addon-sdk.tgz" ;;
    py)
      cp "$here/contractapp/py/app.py" "$out/contract/"
      python3 -m venv "$out/contract/venv"
      "$out/contract/venv/bin/pip" install --quiet --disable-pip-version-check "$(only "$out"/holder/mikan_addon_sdk-*.whl)" ;;
  esac
}

relay() {
  mkdir "$out/relayapp"
  cp "$here/relayapp/Dockerfile" "$here/relayapp/mikan.addon.json" "$out/relayapp/"
  (cd "$root/sdk/addon-go" && CGO_ENABLED=0 go build -trimpath -o "$out/relayapp/relay" ./cmd/addon-relay)
  (cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$out/relayapp/app" ./test/addons-sdk/relayapp)
}

# The example as somebody else publishes it: a key made here and now, the manifest signed by it, and the
# program built with that manifest. It runs as a process of the admin's, so no registry has to have it.
signed() {
  mkdir "$out/signed"
  cp -R "$root/sdk/addon-go/examples/holder-bot/." "$out/signed/"
  (cd "$root/sdk/addon-go" && CGO_ENABLED=0 go build -trimpath -o "$out/mikan-addon" ./cmd/mikan-addon)
  (umask 077 && openssl genpkey -algorithm ed25519 -out "$out/publisher.pem")
  "$out/mikan-addon" key show --key-file "$out/publisher.pem" stand >"$out/publisher.txt"
  jq --arg key "$(sed -n 's/^publisher.key: //p' "$out/publisher.txt")" \
    '.ref = "stand/holder-bot" | .publisher = {ns: "stand", key: $key} | .runtime = {type: "external"}' \
    "$root/sdk/addon-go/examples/holder-bot/mikan.addon.json" >"$out/signed/mikan.addon.json"
  "$out/mikan-addon" sign --dir "$out/signed" --key-file "$out/publisher.pem"
  "$out/mikan-addon" sign --dir "$out/signed" --check
  (
    cd "$out/signed"
    go mod edit -replace="github.com/Miroshka000/mikan/sdk/addon-go=$root/sdk/addon-go"
    CGO_ENABLED=0 go build -trimpath -o holder-bot .
  )
}

# snippet LINE FILE: the program of own-bot.mdx that begins with this line, to the letter.
snippet() {
  awk -v first="$1" '/^```/ { if (on) exit; next } $0 == first { on = 1 } on' "$page" >"$2"
  [ -s "$2" ] || fail "own-bot.mdx has no program that begins with $1"
}

frameworks() {
  mkdir "$out/own-bot"
  # The manifest the form of the panel writes, which stands in a step of the page.
  awk '/^   ```json$/ { on = 1; next } on && /^   ```$/ { exit } on' "$page" >"$out/own-bot/mikan.addon.json"
  jq -e '.ref == "local/own-bot"' "$out/own-bot/mikan.addon.json" >/dev/null || fail 'own-bot.mdx has no manifest of local/own-bot'
  snippet '# aiogram 3' "$out/own-bot/aiogram_bot.py"
  snippet '# python-telegram-bot 21' "$out/own-bot/ptb_bot.py"
  snippet '// grammY' "$out/own-bot/grammy_bot.ts"
  python3 -m venv "$out/own-bot/venv"
  "$out/own-bot/venv/bin/pip" install --quiet --disable-pip-version-check aiogram==3.34.0 python-telegram-bot==22.8
  echo '{ "private": true, "type": "module" }' >"$out/own-bot/package.json"
  npm install --prefix "$out/own-bot" --ignore-scripts --no-audit --no-fund grammy@1.48.0
}

[ $# -eq 2 ] || fail 'prepare.sh go|ts|py|other DIR'
rm -rf "$2"
mkdir -p "$2"
out=$(cd "$2" && pwd)
case "$1" in
  go | ts | py)
    holder "$1"
    contract "$1" ;;
  other)
    relay
    signed
    frameworks ;;
  *) fail "$1 is none of go, ts, py and other" ;;
esac
(
  cd "$root"
  go vet -tags addonssdk ./test/addons-sdk/driver # the only place it is built
  CGO_ENABLED=0 go test -c -tags addonssdk -o "$out/driver" ./test/addons-sdk/driver
)
docker build -f "$root/test/fakes/Dockerfile" -t fakes-telegram "$root"
