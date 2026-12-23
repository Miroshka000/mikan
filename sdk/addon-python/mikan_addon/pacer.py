"""The polls of a lane, kept going with a growing pause while they fail."""

from __future__ import annotations

import asyncio

from .errors import AddonError, ApiError, Stopped
from .inbox import Inbox, Item
from .log import Journal
from .scope import Scope
from .session import Session
from .transport import Backoff

# The bound of the pause after a failed poll of a lane nobody waits for.
PAUSE_MAX = 30.0
# An empty answer that did not wait: a panel about to stop lets its polls go, and without a pause they
# would all come back at once.
_HASTY = 0.5


class Pacer:
    def __init__(self, inbox: Inbox, session: Session, lane: str, intake: Scope, longest: float, log: Journal) -> None:
        self._inbox = inbox
        self._session = session
        self._lane = lane
        self._intake = intake
        self._pauses = Backoff(longest)
        self._log = log

    async def poll(self, most: int) -> list[Item]:
        """The items of one poll, none after a failure and its pause or once intake has ended."""
        now = asyncio.get_running_loop().time
        began = now()
        try:
            async with self._intake.within():
                items = await self._inbox.poll(self._lane, most)
        except Stopped:
            return []
        except AddonError as err:
            await self.failed(err)
            return []
        self._pauses.reset()
        if not items and now() - began < _HASTY:
            await self._intake.sleep(_HASTY)
        return items

    async def failed(self, err: AddonError) -> None:
        """Waits after a failure of the lane."""
        pause = self._pauses.next()
        if isinstance(err, ApiError):
            pause = min(max(pause, err.retry_after), self._pauses.longest)
        if self._session.ended is None:  # or else the run ends with the session
            self._log.warning("the lane %s is not served: %s; again in %.1f s", self._lane, err, pause)
        await self._intake.sleep(pause)
