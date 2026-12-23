"""Writes the third-party notices of the installer, which the release publishes next to it.

The installer is one static binary: the crates of Cargo.lock that its two targets build
(cargo about, with about.toml and about.hbs), the Rust standard library, and musl libc and
Zig's runtime, which cargo zigbuild links in. Their licenses want their notices to go with
every copy. Run it in installer/ with the toolchain of the release build, cargo-about and
zig on the PATH:

    python3 notices.py <output file>
"""

import html.parser
import pathlib
import re
import shutil
import subprocess
import sys

RULE = "=" * 80


class _Text(html.parser.HTMLParser):
    """The text of an HTML page: blocks on lines of their own, <pre> as it is."""

    BLOCKS = {"p", "div", "h1", "h2", "h3", "h4", "li", "pre", "tr", "table", "ul", "ol", "details", "summary", "br"}

    def __init__(self):
        super().__init__()
        self.parts, self.pre, self.skip = [], 0, 0

    def handle_starttag(self, tag, attrs):
        if tag in ("head", "style", "script"):
            self.skip += 1
        if tag == "pre":
            self.pre += 1
        if tag in self.BLOCKS:
            self.parts.append("\n\n" if tag in ("p", "h1", "h2", "h3", "h4", "pre", "table") else "\n")
        if tag == "li":
            self.parts.append("- ")

    def handle_endtag(self, tag):
        if tag in ("head", "style", "script"):
            self.skip -= 1
        if tag == "pre":
            self.pre -= 1
        if tag in self.BLOCKS:
            self.parts.append("\n")

    def handle_data(self, data):
        if self.skip:
            return
        if not self.pre:
            data = re.sub(r"\s+", " ", data)
            if not self.parts or self.parts[-1].endswith("\n"):
                data = data.lstrip()
        self.parts.append(data)

    def text(self):
        lines = [line.rstrip() for line in "".join(self.parts).split("\n")]
        return re.sub(r"\n{3,}", "\n\n", "\n".join(lines)).strip()


def html_text(page):
    parser = _Text()
    parser.feed(page)
    parser.close()
    return parser.text()


def section(title, text):
    return f"\n\n{RULE}\n{title}\n{RULE}\n\n{text.strip()}\n"


def run(*args):
    return subprocess.run(args, check=True, capture_output=True, text=True).stdout


def main(out):
    notices = run("cargo", "about", "generate", "--locked", "--fail", "-c", "about.toml", "about.hbs").rstrip("\n") + "\n"
    sysroot = pathlib.Path(run("rustc", "--print", "sysroot").strip())
    std = (sysroot / "share/doc/rust/COPYRIGHT-library.html").read_text(encoding="utf-8")
    notices += section("The Rust standard library", html_text(std))
    zig = shutil.which("zig")
    if zig is None:
        sys.exit("notices.py: zig is not on the PATH")
    zig_dir = pathlib.Path(zig).resolve().parent
    notices += section("musl libc", (zig_dir / "lib/libc/musl/COPYRIGHT").read_text(encoding="utf-8"))
    notices += section("Zig's runtime (compiler_rt)", (zig_dir / "LICENSE").read_text(encoding="utf-8"))
    pathlib.Path(out).write_text(notices, encoding="utf-8")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: python3 notices.py <output file>")
    main(sys.argv[1])
