"""What an addon carries beside its program: its manifest and the archive with its pages (spec §8.6)."""

from __future__ import annotations

import asyncio
import hashlib
import sys
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from . import jsontext
from .errors import AddonError, ApiError, ManifestError
from .log import Journal
from .session import Session
from .status import Status
from .transport import BYTES, Backoff, Request, Transport

# The files, as mikan-addon pack writes them.
MANIFEST_FILE = "mikan.addon.json"
ARCHIVE_FILE = "ui.tar.gz"

# Over what the panel takes for a manifest, and the most it takes for an archive.
_MANIFEST_MAX = 1 << 20
_ARCHIVE_MAX = 16 << 20

_UPLOAD_TIMEOUT = 300.0
# The bound of the pause after a failed upload; the panel's own pauses are up to this.
_UPLOAD_PAUSE_MAX = 600.0

_STATUS = "ui_bundle"
_MESSAGE = {
    "ru": "Страницы аддона не открываются: панель не приняла их файлы. Причина — в журнале аддона",
    "en": "The addon's pages do not open: the panel did not take their files. The reason is in its journal",
}


@dataclass(frozen=True, slots=True, kw_only=True)
class Bundle:
    """The archive with the pages. sha256 is its name for the panel, as contributes.ui.bundle has it."""

    sha256: str
    content: bytes


class Manifest:
    """The parts of a manifest the SDK works by. Its rules are checked by mikan-addon pack and by the
    panel."""

    def __init__(self, raw: Mapping[str, Any]) -> None:
        self.ref = jsontext.text(raw.get("ref"))
        self.version = jsontext.text(raw.get("version"))
        if raw.get("manifest") != 3 or not self.ref or not self.version:
            raise ManifestError(f"{MANIFEST_FILE} is no manifest of an addon: it needs manifest 3, a ref and a version")
        contributes = jsontext.fields(raw.get("contributes"))
        subscribed = jsontext.fields(contributes.get("events")).get("subscribe")
        self.events = frozenset(subscribed if isinstance(subscribed, list) else ())
        self.has_pages = isinstance(contributes.get("ui"), dict)
        self.bundle = jsontext.text(jsontext.fields(contributes.get("ui")).get("bundle"))
        form = jsontext.fields(raw.get("settings"))
        self.form = {name: jsontext.fields(one) for name, one in jsontext.fields(form.get("properties")).items()}
        self.has_settings = bool(form) or bool(raw.get("secrets"))
        self.opens_hosts = bool(raw.get("egress")) or any(one.get("x-mikan-egress") for one in self.form.values())


def beside_program() -> list[Path]:
    """The folder of the program and the working one, which python -m has it in."""
    program = getattr(sys.modules.get("__main__"), "__file__", None)
    dirs = [Path(program).resolve().parent] if program else []
    return [*dirs, Path.cwd()]


def read_manifest(given: Mapping[str, Any] | bytes | str | None, dirs: Sequence[Path]) -> Manifest:
    """The manifest given, or the file in the first of dirs that has it."""
    if isinstance(given, Mapping):
        return Manifest(given)
    try:
        return Manifest(jsontext.fields(jsontext.read(_file(dirs, MANIFEST_FILE, _MANIFEST_MAX) if given is None else given)))
    except ValueError:
        pass
    raise ManifestError(f"{MANIFEST_FILE} is no JSON")


def read_bundle(manifest: Manifest, dirs: Sequence[Path]) -> Bundle | None:
    """The archive with the pages the manifest names, None for an addon without pages. An archive the
    manifest does not name is refused here: the panel would refuse it after each start."""
    if not manifest.has_pages:
        return None
    content = _file(dirs, ARCHIVE_FILE, _ARCHIVE_MAX)
    sha256 = "sha256:" + hashlib.sha256(content).hexdigest()
    if sha256 != manifest.bundle:
        raise ManifestError(f"{ARCHIVE_FILE} is {sha256} and {MANIFEST_FILE} names {manifest.bundle}: run mikan-addon pack after a change of the pages")
    return Bundle(sha256=sha256, content=content)


def _file(dirs: Sequence[Path], name: str, limit: int) -> bytes:
    for folder in dirs:
        try:
            with open(folder / name, "rb") as opened:
                content = opened.read(limit + 1)
        except FileNotFoundError:
            continue
        except OSError as err:
            raise ManifestError(f"{name}: {err.strerror}") from None
        if len(content) > limit:
            raise ManifestError(f"{name} is over {limit} bytes")
        return content
    raise ManifestError(f"{name} is not beside the program")


class Uploads:
    """Gives the panel the bundle of the pages."""

    def __init__(self, bundle: Bundle | None, transport: Transport, session: Session, status: Status, log: Journal) -> None:
        self._bundle = bundle
        self._transport = transport
        self._session = session
        self._status = status
        self._log = log

    async def run(self) -> None:
        """Uploads the bundle whenever a session says the panel has none, beside the polls. A bundle the
        panel refuses is not sent again: it would refuse it again."""
        while True:
            seen, state = self._session.count, self._session.state
            if state is not None and state.wants_bundle and not await self._upload():
                self._status.report(_STATUS, _MESSAGE)
                return
            await self._session.news.until(lambda seen=seen: self._session.count != seen)

    async def _upload(self) -> bool:
        """False when the panel does not get the bundle, whatever the SDK does."""
        if self._bundle is None:
            self._log.error("the panel asks for the bundle of the pages, and the addon carries none: run mikan-addon pack")
            return False
        request = Request(
            op="put-addon-ui-bundle",
            method="PUT",
            path="/api/v1/addon/ui/bundle",
            body=self._bundle.content,
            content_type=BYTES,
            repeat=True,
            attempts=1,
            timeout=_UPLOAD_TIMEOUT,
        )
        pauses = Backoff(_UPLOAD_PAUSE_MAX)
        while True:
            try:
                await self._transport.send(request)
            except AddonError as err:
                pause = pauses.next()
                if isinstance(err, ApiError):
                    if err.status in (413, 422) or err.code == "bundle_invalid":
                        self._log.error("the panel refuses the bundle of the pages: %s", err)
                        return False
                    pause = max(pause, err.retry_after)
                self._log.warning("the bundle of the pages is not uploaded yet: %s; again in %.1f s", err, pause)
                await asyncio.sleep(pause)
            else:
                self._status.clear(_STATUS)
                return True
