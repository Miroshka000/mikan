#!/bin/sh
# Checks the packages for the authors of addons (sdk/addon-*) and builds them for a release.
#
#   sh sdk/addon-build.sh check [go|node|python|templates|docs]...   their tests, all without a name
#   sh sdk/addon-build.sh version <tag>                         the version of sdk/addon-go/v1.0.0
#   sh sdk/addon-build.sh npm|pypi|cli <version>                the packages, into sdk/dist/addon
#   sh sdk/addon-build.sh try <version>                         what those three made, as an author has it
#
# One version goes on all of them: that of the tag sdk/addon-go/v<version>, by which Go takes
# the module. Nothing here publishes: addon-sdk.yml does that from the files in sdk/dist/addon.
#
# It needs a Linux with Go of sdk/addon-go/go.mod and a C compiler (the race detector), Node 22.18
# or later with pnpm, and Python 3.11 or later. templates and docs run with what node and python leave.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(dirname "$here")
build="$here/.build/addon"
dist="$here/dist/addon"
venv="$build/venv"

platforms="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"

fail() {
  echo "addon-build: $1" >&2
  exit 1
}

usage() {
  sed -n '4,7s/^# \{0,3\}//p' "$0" >&2
  exit 2
}

# The one check of a version. Go takes the tags of a module by semver alone, and those of v2 from
# another path; a pre-release is an rc, which npm and pip give only to whoever asks for it.
check_version() {
  case "$1" in
    *[!0-9a-z.-]*) ;; # grep judges by lines, so none of these may be a line break
    *)
      if printf '%s\n' "$1" | grep -Eqx '1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.(0|[1-9][0-9]*))?'; then
        return
      fi
      ;;
  esac
  fail "$1 is no version of the packages, such as 1.0.0 or 1.0.0-rc.1"
}

# PyPI writes 1.0.0-rc.1 as 1.0.0rc1.
python_version() {
  echo "$1" | sed 's/-rc\./rc/'
}

check_go() {
  cd "$here/addon-go"
  unformatted=$(gofmt -l .)
  [ -z "$unformatted" ] || fail "gofmt has something to say of $unformatted"
  go vet ./...
  # The key stores and the paths of the CLI are of their system each.
  GOOS=darwin go vet ./...
  GOOS=windows go vet ./...
  go test -race ./...
  cd examples/holder-bot
  go vet ./...
  go test -race ./...
  # The clients of the three languages, kept in git, are what the contract makes.
  cd "$root"
  go test ./spec/addons/...
}

# node_package leaves the package in dist of its folder.
node_package() {
  cd "$here/$1"
  rm -rf dist
  pnpm install --frozen-lockfile
  pnpm run build
  pnpm test
}

check_node() {
  node --test "$here/addon-build.test.mjs"
  node_package addon-ui
  node_package addon-typescript
  # The example has the SDK of this folder, and the TypeScript of its lock file.
  mkdir -p node_modules/@getmikan
  ln -sfn ../.. node_modules/@getmikan/addon-sdk
  cd examples/holder-bot
  npm run typecheck
  npm test
}

# python_tools is a venv of the pinned packages: what builds the SDK and what its tests run with.
python_tools() {
  python3 -m venv --clear "$venv"
  # shellcheck disable=SC1091 # made just above
  . "$venv/bin/activate"
  pip install --quiet --disable-pip-version-check --require-hashes -r "$here/addon-python/requirements.txt"
}

check_python() {
  python_tools
  cd "$here/addon-python"
  python -W error -m unittest tests.test_scenarios tests.test_addon
  cd examples/holder_bot
  PYTHONPATH=../.. python -m unittest discover -s tests
}

# built_sdks has a part work with what check node and check python have left.
built_sdks() {
  [ -d "$here/addon-typescript/dist" ] || fail "$1 needs check node first"
  [ -d "$venv" ] || fail "$1 needs check python first"
  # shellcheck disable=SC1091 # made by check_python
  . "$venv/bin/activate"
}

# What mikan-addon init writes: the projects in TypeScript and Python against the SDKs here.
check_templates() {
  built_sdks templates
  cd "$here/addon-go"
  MIKAN_TEMPLATE_TOOLS=1 go test -count=1 -run '^TestInit' ./internal/cli
}

# The programs of the documentation's pages, which authors copy, against the SDKs here.
check_docs() {
  built_sdks docs
  projects="$build/docs"
  rm -rf "$projects"
  node "$here/addon-docs.mjs" "$projects"

  cd "$projects/sdk/go"
  cp "$here/addon-go/go.mod" .
  go mod edit -module=docs -require=github.com/Miroshka000/mikan/sdk/addon-go@v0.0.0 \
    -replace=github.com/Miroshka000/mikan/sdk/addon-go="$here/addon-go"
  unformatted=$(gofmt -l .)
  [ -z "$unformatted" ] || fail "gofmt has something to say of $unformatted in the documentation"
  GOWORK=off go vet .
  # It prints nothing for a manifest that is none.
  GOWORK=off go run . --mikan-self-check | grep -q '"ref"' || fail "the manifest in the documentation is not valid"

  cd "$projects/sdk/ts"
  echo '{ "type": "module" }' >package.json
  cat >tsconfig.json <<JSON
{
  "extends": "$here/addon-go/internal/cli/templates/ts/common/tsconfig.json",
  "compilerOptions": {
    "typeRoots": ["$here/addon-typescript/node_modules/@types"],
    "paths": { "@getmikan/addon-sdk": ["$here/addon-typescript/dist/index.d.ts"] }
  },
  "include": ["*.ts"]
}
JSON
  node "$here/addon-typescript/node_modules/typescript/bin/tsc" -p .

  cd "$projects/sdk/python"
  PYTHONPATH="$here/addon-python" python -W error -c "import main; assert main.addon"
  cd "$projects/relay/python"
  python -W error -c "import app"
}

check() {
  [ $# -gt 0 ] || set -- go node python templates docs
  for part in "$@"; do
    case "$part" in
      go | node | python | templates | docs) ;;
      *) usage ;;
    esac
  done
  for part in "$@"; do
    "check_$part"
  done
}

# staged makes a copy of a package for its release, with what a registry shows beside the code.
staged() {
  stage="$build/$1"
  rm -rf "$stage"
  mkdir -p "$stage"
  cp "$here/$1/README.md" "$root/LICENSE" "$root/NOTICE.md" "$stage/"
}

build_npm() {
  for package in addon-ui addon-typescript; do
    node_package "$package"
    staged "$package"
    cp -R dist "$stage/dist"
    node -e '
      const { readFileSync, writeFileSync } = require("node:fs");
      const [version, stage] = process.argv.slice(1);
      const pkg = JSON.parse(readFileSync("package.json", "utf8"));
      writeFileSync(stage + "/package.json", JSON.stringify({ ...pkg, version }, null, 2) + "\n");
    ' "$1" "$stage"
    (cd "$stage" && npm pack --ignore-scripts --pack-destination "$out")
  done
}

build_pypi() {
  python_tools
  version=$(python_version "$1")
  staged addon-python
  cp -R "$here/addon-python/mikan_addon" "$stage/"
  sed "s/^version = \"0\.0\.0\"\$/version = \"$version\"/" "$here/addon-python/pyproject.toml" >"$stage/pyproject.toml"
  grep -qx "version = \"$version\"" "$stage/pyproject.toml" || fail "pyproject.toml has no version = \"0.0.0\" to replace"
  python -m build --no-isolation --outdir "$out" "$stage"
}

# binaries builds the CLI of the module in $1 into $2, for each of the platforms.
binaries() {
  for platform in $platforms; do
    os=${platform%/*}
    ext=""
    [ "$os" != windows ] || ext=.exe
    (
      cd "$1"
      CGO_ENABLED=0 GOOS=$os GOARCH=${platform#*/} GOFLAGS="" go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X main.version=$3" -o "$2/mikan-addon-$os-${platform#*/}$ext" ./cmd/mikan-addon
    )
  done
}

build_cli() {
  binaries "$here/addon-go" "$out" "$1"
  # Whoever builds the tag has to get the bytes of the release: the same from another folder.
  rm -rf "$build/again"
  mkdir -p "$build/again/out"
  cp -R "$here/addon-go" "$build/again/addon-go"
  binaries "$build/again/addon-go" "$build/again/out" "$1"
  for file in "$out"/*; do
    cmp "$file" "$build/again/out/${file##*/}"
  done
  cd "$out"
  sha256sum mikan-addon-* >SHA256SUMS
  cp "$root/LICENSE" "$root/NOTICE.md" "$out/"
  # And the license of Go's own library, which is in every binary.
  cd "$root"
  go run ./scripts/notices -C "$here/addon-go" -platforms "$platforms" -cgo 0 -name mikan-addon \
    -o "$out/THIRD-PARTY-NOTICES-mikan-addon.txt" ./cmd/mikan-addon
}

try_npm() {
  mkdir -p "$1/npm"
  cd "$1/npm"
  echo '{ "private": true, "type": "module" }' >package.json
  npm install --ignore-scripts --no-audit --no-fund "$dist"/npm/*.tgz
  cat >try.js <<'JS'
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { defineAddon } from "@getmikan/addon-sdk";

const versionOf = (name) => JSON.parse(readFileSync(`node_modules/@getmikan/${name}/package.json`, "utf8")).version;
assert.deepEqual([versionOf("addon-sdk"), versionOf("addon-ui")], [process.argv[2], process.argv[2]]);
assert.equal(typeof defineAddon, "function");
for (const file of ["addon-ui.js", "addon-ui.css", "index.d.ts"]) assert.ok(existsSync(`node_modules/@getmikan/addon-ui/dist/${file}`), file);
JS
  node try.js "$2"
}

# The wheel has only what it declares beside it, so that a requirement it misses shows here.
try_pypi() {
  python3 -m venv "$1/venv"
  "$1/venv/bin/pip" install --quiet --disable-pip-version-check "$dist"/pypi/*.whl
  "$1/venv/bin/python" -I -c 'import importlib, pkgutil, sys
import mikan_addon
from mikan_addon import credentials

for module in pkgutil.walk_packages(mikan_addon.__path__, "mikan_addon."):
    importlib.import_module(module.name)
assert credentials.sdk_name() == "py/" + sys.argv[1], credentials.sdk_name()' "$(python_version "$2")"
}

try_cli() {
  cd "$dist/cli"
  sha256sum --check --strict SHA256SUMS
  # An artifact of a workflow has lost the mode of its files.
  cp "mikan-addon-linux-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')" "$1/mikan-addon"
  chmod +x "$1/mikan-addon"
  told=$("$1/mikan-addon" version)
  [ "$told" = "$2" ] || fail "mikan-addon calls itself $told, not $2"
}

try() {
  place=$(mktemp -d)
  trap 'rm -rf "$place"' EXIT
  try_npm "$place" "$1"
  try_pypi "$place" "$1"
  try_cli "$place" "$1"
  echo "npm, PyPI and the CLI are of $1"
}

command="${1:-}"
[ $# -eq 0 ] || shift
case "$command" in
  check) check "$@" ;;
  version)
    [ $# -eq 1 ] || usage
    version="${1#sdk/addon-go/v}"
    [ "$version" != "$1" ] || fail "$1 is no tag of the packages, such as sdk/addon-go/v1.0.0"
    check_version "$version"
    echo "$version"
    ;;
  npm | pypi | cli)
    [ $# -eq 1 ] || usage
    check_version "$1"
    out="$dist/$command"
    rm -rf "$out"
    mkdir -p "$out" "$build"
    "build_$command" "$1"
    ;;
  try)
    [ $# -eq 1 ] || usage
    check_version "$1"
    try "$1"
    ;;
  *) usage ;;
esac
