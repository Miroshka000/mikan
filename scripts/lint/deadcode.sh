#!/bin/sh
# Fails on functions nothing reaches, tests counted, that the tree has and the base did
# not. deadcode reads the whole program, so the base's own report is taken away from the
# tree's; a dead function moved to another file counts as new, as it should be deleted.
#   sh scripts/lint/deadcode.sh <base commit>
set -eu

base=${1:?usage: deadcode.sh <base commit>}
deadcode=golang.org/x/tools/cmd/deadcode@v0.53.0
# The checks of the addons' network are built under a tag of their own, and call what nothing else does.
tags=addonsnet

# dead adds to the report what a module of a tree has dead, by the files' paths from the tree's
# root and without line numbers, which move.
dead() { # tree module
	[ -f "$1/$2/go.mod" ] || return 0
	(cd "$1/$2" && go run "$deadcode" -test -tags "$tags" ./...) >"$work/dead"
	sed -E "s|^|$2/|; s|^\./||; s/:[0-9]+:[0-9]+:/:/" "$work/dead" >>"$work/report"
}

# report writes what both modules of a tree have dead. The addon SDK is a module of its own, where
# ./... of the root stops: a function of it counts as called when the SDK or a test there calls it,
# so one that only the panel calls needs a test there.
report() { # tree file
	# web/embed.go embeds web/dist, which only the web build makes.
	mkdir -p "$1/web/dist"
	[ -e "$1/web/dist/index.html" ] || : >"$1/web/dist/index.html"
	: >"$work/report"
	dead "$1" .
	dead "$1" sdk/addon-go
	sort -u "$work/report" >"$2"
}

work=$(mktemp -d)
trap 'git worktree remove --force "$work/base" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
git worktree add --detach --quiet "$work/base" "$base"

report "$work/base" "$work/before"
report . "$work/after"
added=$(comm -13 "$work/before" "$work/after")
if [ -n "$added" ]; then
	echo "Functions nothing calls, tests counted: delete them, or call them."
	echo "$added"
	exit 1
fi
