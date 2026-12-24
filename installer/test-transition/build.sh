#!/bin/sh
# Builds an installer that takes the stand for GitHub: signed with the keys of the stand, reached over
# TLS that ends in its root. The code is the tree's own, of today or of any release:
#
#   git archive v0.5.3.1 | tar -xC old
#   python3 publish.py keys STAND
#   STAND=STAND sh build.sh old 0.5.3.1     the command is STAND/installers/0.5.3.1/mikan then
#
# The keys and the roots are swapped in a copy (swap.py): nothing in the tree changes, and its target,
# where the installer the other tests run lies, is not built into.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tree=$(cd "${1:?the tree}" && pwd)
version=${2:?the version}
stand=$(cd "${STAND:?the directory of the stand}" && pwd)
target=${CARGO_TARGET_DIR:-$tree/installer/target}/transition

copy=$stand/trees/$version
rm -rf "$copy"
mkdir -p "$copy" "$stand/installers/$version"
# As of now: cargo names the installers of all these trees the same and goes by the time of the files.
tar -C "$tree/installer" --exclude=./target -cf - . | tar -C "$copy" -xmf -
rm -rf "$copy/stand-roots"
cp -R "$here/roots" "$copy/stand-roots"
python3 "$here/swap.py" "$copy" "$stand/keys"

cd "$copy"
CARGO_TARGET_DIR=$target CARGO_PROFILE_DEV_DEBUG=0 MIKAN_VERSION=$version cargo build --locked
# mikan downloads no installer of over 64 MiB.
strip -o "$stand/installers/$version/mikan" "$target/debug/mikan"
