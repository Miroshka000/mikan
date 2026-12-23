"""What the addon tells the panel of its troubles (§12.4)."""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from typing import Any

from . import jsontext
from .errors import AddonError, ApiError
from .inbox import protocol_request
from .log import Journal
from .session import Session
from .transport import Transport

# The least between two reports; the panel refuses one that comes sooner.
_EVERY = 10.0

_OK: tuple[str, Mapping[str, str]] = ("", {})


class Status:
    """The panel keeps one report of an installation, so of several troubles it hears the latest, and
    ok once none is left."""

    def __init__(self, transport: Transport, session: Session, log: Journal) -> None:
        self._transport = transport
        self._session = session
        self._log = log
        self._troubles: dict[str, Mapping[str, str]] = {}  # the message by the code, the latest last

    def report(self, code: str, message: Mapping[str, str]) -> None:
        """Adds a trouble by the addon's own code, or puts its message anew. The message is what the
        admin reads, in ru and en."""
        self._troubles.pop(code, None)
        self._troubles[code] = dict(message)
        self._session.news.tell()

    def clear(self, code: str) -> None:
        """Ends a trouble."""
        if self._troubles.pop(code, None) is not None:
            self._session.news.tell()

    def _current(self) -> tuple[str, Mapping[str, str]]:
        return next(reversed(self._troubles.items()), _OK)

    async def run(self) -> None:
        """Sends the reports. The first goes out even when all is well: a container that starts again
        is in the same epoch, and what it said before it ended is still on the card. The panel forgets
        a report with its epoch, so a trouble that goes on is told again in the next one."""
        told: tuple[str, Mapping[str, str]] | None = None
        epoch = self._epoch()
        while True:
            if (now := self._epoch()) != epoch:
                told, epoch = _OK, now
            if (trouble := self._current()) == told:
                await self._session.news.wait()
                continue
            if await self._send(*trouble):
                told = trouble
            await asyncio.sleep(_EVERY)

    def _epoch(self) -> int:
        return self._session.state.epoch if self._session.state else 0

    async def _send(self, code: str, message: Mapping[str, str]) -> bool:
        """False for a report worth sending again."""
        body: dict[str, Any] = {"status": "degraded", "code": code, "message": message} if code else {"status": "ok"}
        try:
            await self._transport.send(protocol_request("report-addon-status", "/api/v1/addon/status", jsontext.write(body)))
        except ValueError:
            self._log.error("the message of %s is no text by language", code)
            return True
        except AddonError as err:
            self._log.warning("the panel is not told of the addon's status %s: %s", code or "ok", err)
            return isinstance(err, ApiError) and err.status == 422
        return True
