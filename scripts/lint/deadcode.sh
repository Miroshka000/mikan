#!/bin/sh
# Fails on functions nothing reaches, tests counted, that the tree has and the base did
# not. deadcode reads the whole program, so the base's own report is taken away from the
# tree's; a dead function moved to another file counts as new, as it should be deleted.
#   sh scripts/lint/deadcode.sh <base commit>
set -eu

base=${1:?usage: deadcode.sh <base commit>}
deadcode=golang.org/x/tools/cmd/deadcode@v0.53.0

report() {
	# web/embed.go embeds web/dist, which only the web build makes.
	mkdir -p "$1/web/dist"
	[ -e "$1/web/dist/index.html" ] || : >"$1/web/dist/index.html"
	(cd "$1" && go run "$deadcode" -test ./...) | sed -E 's/:[0-9]+:[0-9]+:/:/' | sort -u
}

work=$(mktemp -d)
trap 'git worktree remove --force "$work/base" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
git worktree add --detach --quiet "$work/base" "$base"

report "$work/base" >"$work/before"
report . >"$work/after"
added=$(comm -13 "$work/before" "$work/after")
if [ -n "$added" ]; then
	echo "Functions nothing calls, tests counted: delete them, or call them."
	echo "$added"
	exit 1
fi
