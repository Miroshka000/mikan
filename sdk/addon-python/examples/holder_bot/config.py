"""Where the holder finds the panel, its credentials and its proxies (see the addons-v3/runtime and addons-v3/migrate-v2 docs)."""

import json
import os
from dataclasses import dataclass
from pathlib import Path

from credentials import Secret

SDK_NAME = "python-example/0.1.0"
ADDON_API = ["3.0"]
MANIFEST_FILE = Path(__file__).with_name("mikan.addon.json")

DEFAULT_BOOTSTRAP_FILE = "/run/mikan/bootstrap"
DEFAULT_BOT_TOKEN_FILE = "/run/mikan/bot_token"


@dataclass(frozen=True)
class Identity:
    ref: str
    version: str


def read_identity(manifest: Path = MANIFEST_FILE) -> Identity:
    """The ref and version the handshake sends. The panel compares them with the installation
    (see the addons-v3/runtime docs), so they come from the manifest itself and cannot drift from it."""
    with open(manifest, encoding="utf-8") as handle:
        fields = json.load(handle)
    return Identity(fields["ref"], fields["version"])


@dataclass(frozen=True)
class Config:
    api_base: str
    bot_api_base: str
    iid: str
    bootstrap: Secret
    bot_token: Secret
    egress_proxy: str


def load_config() -> Config:
    """Reads the environment the host gives the container.

    The two *_FILE overrides exist for a local process started with
    `mikan addon credentials <iid> --owner <uid>`, which writes the files elsewhere.
    """
    return Config(
        api_base=_required_env("MIKAN_API").rstrip("/"),
        bot_api_base=_required_env("MIKAN_BOT_API").rstrip("/"),
        iid=os.environ.get("MIKAN_IID", ""),
        bootstrap=_read_secret_file(os.environ.get("MIKAN_BOOTSTRAP_FILE", DEFAULT_BOOTSTRAP_FILE)),
        bot_token=_read_secret_file(os.environ.get("MIKAN_BOT_TOKEN_FILE", DEFAULT_BOT_TOKEN_FILE)),
        egress_proxy=os.environ.get("HTTPS_PROXY") or os.environ.get("https_proxy") or "",
    )


def _required_env(name: str) -> str:
    value = os.environ.get(name, "").strip()
    if not value:
        raise SystemExit(f"{name} is not set: the host sets it for an add-on container (see the addons-v3/runtime docs)")
    return value


def _read_secret_file(path: str) -> Secret:
    # Tokens live only in files, never in env, so they do not leak into `docker inspect` (see the addons-v3/runtime docs).
    try:
        with open(path, encoding="ascii") as handle:
            value = handle.read().strip()
    except OSError as error:
        raise SystemExit(f"cannot read {path}: {error.strerror}") from None
    if not value:
        raise SystemExit(f"{path} is empty")
    return Secret(value)
