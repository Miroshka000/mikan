"""What the host gives an addon: the address of the panel, the bootstrap and the token of the bot."""

from __future__ import annotations

import os
from importlib import metadata
from pathlib import Path, PurePosixPath

from .errors import AddonError
from .secret import Secret

_PACKAGE = "mikan-addon-sdk"

# Where the host puts the files of an installation into its container.
_HOST_DIR = PurePosixPath("/run/mikan")
_BOOTSTRAP_MARK = "mab_"
# Beside the bootstrap wherever the host writes the two.
_BOT_TOKEN_FILE = "bot_token"
_BOT_TOKEN_MARK = ":mbt_"  # after the number a framework wants before the colon
# Far over the length of a credential.
_CREDENTIAL_FILE_MAX = 4 << 10


def panel_address() -> str:
    """The address of the addon listener."""
    return os.environ.get("MIKAN_API", "")


def bootstrap_file() -> str:
    """The file with the bootstrap: the host's, or the one of MIKAN_BOOTSTRAP_FILE, where a process
    outside a container has it from mikan addon credentials."""
    return os.environ.get("MIKAN_BOOTSTRAP_FILE") or str(_HOST_DIR / "bootstrap")


def contained(bootstrap: str) -> bool:
    """Whether the file is the host's, and so the process one of its containers, which Docker starts
    again when it exits by itself."""
    return PurePosixPath(bootstrap.replace("\\", "/")).parent == _HOST_DIR


def sdk_name() -> str:
    """What this package says of itself in the handshake, such as py/1.0.0."""
    try:
        return "py/" + metadata.version(_PACKAGE)
    except metadata.PackageNotFoundError:
        return "py/devel"


def read_bootstrap(file: str) -> Secret:
    """Reads the bootstrap anew for each handshake: mikan addon rotate writes another one into the file
    of a running process. The errors name the file and never what is in it."""
    value = _read(file, "the bootstrap file")
    if not value.startswith(_BOOTSTRAP_MARK):
        raise AddonError(f"the bootstrap file {file} has no {_BOOTSTRAP_MARK}… in it")
    return Secret(value)


def read_bot_token(bootstrap: str) -> Secret:
    """The token of the bot's holder, which the host writes beside the bootstrap; MIKAN_BOT_TOKEN_FILE
    names another place."""
    file = os.environ.get("MIKAN_BOT_TOKEN_FILE") or str(Path(bootstrap).parent / _BOT_TOKEN_FILE)
    value = _read(file, "the bot token file")
    if _BOT_TOKEN_MARK not in value:
        raise AddonError(f"the bot token file {file} has no <n>{_BOT_TOKEN_MARK}… in it")
    return Secret(value)


def _read(file: str, what: str) -> str:
    """The one word in the file."""
    try:
        with open(file, "rb") as opened:
            words = opened.read(_CREDENTIAL_FILE_MAX).decode("ascii", "replace").split()
    except OSError as err:
        raise AddonError(f"{what} {file}: {err.strerror}") from None
    if len(words) > 1:
        raise AddonError(f"{what} {file}: it has more than one word in it")
    return words[0] if words else ""
