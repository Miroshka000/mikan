#!/bin/sh
# Prints the fuzz targets of every module here, one a line, as run.sh takes them: the package's
# directory and the name, internal/egress/FuzzPolicy. fuzz.yml makes its matrix of them, so a new
# target is run without being added anywhere. The targets named below read what strangers write:
# without one of them, renamed or deleted, the script fails.
#   sh scripts/fuzz/list.sh
set -eu
cd "$(dirname "$0")/../.."

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Only the packages with a target are built: the tests of all take minutes, and web/dist.
git grep -lE '^func Fuzz' -- '*_test.go' | sed 's|/[^/]*$||' | sort -u >"$work/dirs"
while read -r dir; do
	module=$dir
	while [ ! -f "$module/go.mod" ]; do module=$(dirname "$module"); done
	echo "$module ./${dir#"$module"/}"
done <"$work/dirs" >"$work/packages"

for module in $(cut -d' ' -f1 "$work/packages" | sort -u); do
	path=$(cd "$module" && go list -m)
	awk -v module="$module" '$1 == module { print $2 }' "$work/packages" >"$work/own"
	# go test names the package after its targets.
	if ! (cd "$module" && xargs go test -vet=off -list '^Fuzz' <"$work/own") >"$work/out"; then
		cat "$work/out" >&2
		exit 1
	fi
	awk -v path="$path" -v prefix="$([ "$module" = . ] || echo "$module/")" '
		/^Fuzz/ { names[n++] = $1 }
		$1 == "ok" {
			for (i = 0; i < n; i++) print prefix substr($2, length(path) + 2) "/" names[i]
			n = 0
		}' "$work/out" >>"$work/targets"
done
sort "$work/targets" >"$work/found"

# In this order: strict JSON, manifests and hosts, signed documents, the tar of a bundle; the
# egress proxy, its policy, the ClientHello; secrets put into requests and cut out of answers and
# of the store; the bot's texts, links, placeholders and calls.
sort >"$work/required" <<'EOF'
sdk/addon-go/addontrust/FuzzDecodeStrict
sdk/addon-go/manifest/FuzzParse
sdk/addon-go/manifest/FuzzHost
internal/panel/addons/spec/FuzzCheckManifest
internal/panel/addons/v3trust/FuzzVerifyRoot
internal/panel/addons/v3trust/FuzzVerifyDocument
sdk/addon-go/uibundle/FuzzRead
internal/egress/proxy/FuzzConnect
internal/egress/FuzzHostMatch
internal/egress/FuzzPolicy
internal/egress/FuzzSpool
internal/egress/hello/FuzzAgainstCryptoTLS
internal/egress/hello/FuzzExtensions
internal/egress/hello/FuzzTunnel
internal/egress/hello/FuzzAnswer
internal/panel/addons/netfetch/FuzzInject
internal/panel/addons/netfetch/FuzzRedact
internal/panel/addons/credscan/FuzzRedact
internal/panel/addons/credscan/FuzzRedactKey
internal/tgtext/FuzzParseHTML
internal/tgtext/FuzzParseMarkdownV2
internal/tgtext/FuzzParseMarkdown
internal/tgtext/FuzzRoundTrip
internal/tgtext/FuzzSplice
internal/tgtext/FuzzAutolink
internal/panel/addons/bot/links/FuzzURL
internal/panel/addons/bot/values/FuzzExpand
internal/panel/addons/bot/echo/FuzzRedact
internal/panel/addons/bot/proxy/FuzzCall
EOF
missing=$(comm -13 "$work/found" "$work/required")
if [ -n "$missing" ]; then
	echo "Fuzz targets that must be here and are not. One that moved is renamed in scripts/fuzz/list.sh too:" >&2
	echo "$missing" >&2
	exit 1
fi
cat "$work/found"
