#!/bin/sh
# Prints the commit new code is measured against, so a linter reports only what a change
# brings: a pull request's base, or for a push the commit the branch was at before it. A
# push that made the branch, or one whose earlier commit is gone, is measured against main.
# Outside GitHub Actions the first argument names the base (origin/dev by default).
set -eu

case "${GITHUB_EVENT_NAME:-}" in
pull_request) base=${PR_BASE_SHA:-} ;;
push) base=${PUSH_BEFORE:-} ;;
*) base=${1:-origin/dev} ;;
esac

if [ -z "$base" ] || ! git cat-file -e "$base^{commit}" 2>/dev/null; then
	base=$(git merge-base origin/main HEAD)
fi
git rev-parse "$base"
