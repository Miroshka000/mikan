#!/usr/bin/env python3
"""Swaps the keys and the TLS roots in a copy of installer/ for those of the stand (build.sh).

    swap.py COPY KEYS

Each swap has to find what it looks for once. An installer that still had a real key, or a real root,
would run the scenarios against the real GitHub or fail them for a reason nobody could see.
"""

import re
import sys
from pathlib import Path

# The constants of release.rs, and the first line of the file in KEYS that has the stand's.
KEYS = {
    "RELEASE_KEYS": ("release.pub", r'\[&str; \d+\] = \[[^\]]*\]', '[&str; 1] = ["{}"]'),
    "CATALOG_KEY": ("catalog.pub", r'&str = "[^"]*"', '&str = "{}"'),
    "COMMUNITY_KEY": ("registry.pub", r'&str = "[^"]*"', '&str = "{}"'),
    "GETMIKAN_KEY": ("getmikan.spki", r'&str = "[^"]*"', '&str = "{}"'),
}
# Those a release of before addons v3 does not have.
SINCE_V3 = {"COMMUNITY_KEY", "GETMIKAN_KEY"}
A_KEY = re.compile(r'"(?:ed25519:)?([A-Za-z0-9+/]{43}=|[A-Za-z0-9+/]{59}=)"')


def swap(text, pattern, new, what):
    text, found = re.subn(pattern, lambda _: new, text, flags=re.MULTILINE)
    if found != 1:
        sys.exit(f"swap.py: {what}: found {found} times, not once")
    return text


def swap_keys(text, keys):
    ours = set()
    for name, (file, value, form) in KEYS.items():
        key = (keys / file).read_text().strip()
        ours.add(key.removeprefix("ed25519:"))
        if name in SINCE_V3 and name not in text:
            continue
        text = swap(text, rf"^pub const {name}: {value};$", f"pub const {name}: {form.format(key)};", name)
    if left := set(A_KEY.findall(text)) - ours:
        sys.exit(f"swap.py: release.rs has a key nothing is swapped for: {', '.join(sorted(left))}")
    return text


def swap_roots(copy, keys):
    lock = copy / "Cargo.lock"
    package = r'^name = "webpki-roots"\nversion = "([^"]+)"\nsource = "[^"]+"\nchecksum = "[^"]+"$'
    found = re.search(package, lock.read_text(), flags=re.MULTILINE)
    version = found[1] if found else ""
    ours = f'name = "webpki-roots"\nversion = "{version}"'
    lock.write_text(swap(lock.read_text(), package, ours, "webpki-roots in Cargo.lock"))
    manifest = copy / "stand-roots/Cargo.toml"
    manifest.write_text(swap(manifest.read_text(), r'^version = "0\.0\.0"$', f'version = "{version}"', "the version of the roots"))
    for part in ("subject.der", "spki.der"):
        (copy / "stand-roots" / part).write_bytes((keys / part).read_bytes())
    manifest = copy / "Cargo.toml"
    if "[patch." in (text := manifest.read_text()):
        sys.exit("swap.py: Cargo.toml has a [patch] of its own")
    manifest.write_text(text + '\n[patch.crates-io]\nwebpki-roots = { path = "stand-roots" }\n')


def main():
    copy, keys = Path(sys.argv[1]), Path(sys.argv[2])
    release = copy / "src/release.rs"
    release.write_text(swap_keys(release.read_text(), keys))
    swap_roots(copy, keys)


if __name__ == "__main__":
    main()
