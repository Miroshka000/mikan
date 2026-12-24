#!/bin/sh
# Runs one fuzz target, a line of list.sh, for a time in the form of go test -fuzztime.
#   sh scripts/fuzz/run.sh internal/egress/FuzzPolicy 5m
# What fails it go test writes to testdata/fuzz/<target>/ of the package, where every go test
# runs it from then on: commit the file with the fix.
set -eu
usage="usage: run.sh <package directory>/<target> <time>"
target=${1:?$usage}
time=${2:?$usage}
name=${target##*/}
cd "$(dirname "$0")/../../${target%/*}"

# go test passes when -fuzz matches nothing.
if ! grep -qs "^func $name(" ./*_test.go; then
	echo "no fuzz target $target: sh scripts/fuzz/list.sh prints them" >&2
	exit 2
fi
# By default each input with new coverage is made smaller for up to a minute: on a signed document
# or a whole tunnel that took all of the time.
go test -run '^$' -fuzz "^$name\$" -fuzztime "$time" -fuzzminimizetime 1s .
