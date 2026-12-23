"""A lease kept alive while its items are handled."""

from __future__ import annotations

import asyncio
from collections.abc import Callable

from .errors import AddonError
from .inbox import Inbox
from .log import Journal


class Lease:
    """Extends a lease that ends at ends each time half of it has passed, until release() or until
    longest from now, past which the panel extends nothing. lost is called when an extension fails, and
    the lease is to be given up."""

    def __init__(self, inbox: Inbox, id: str, ends: float, longest: float, log: Journal, lost: Callable[[], None] = lambda: None) -> None:
        self._inbox = inbox
        self._id = id
        self._ends = ends
        self._log = log
        self._lost = lost
        self._keeping = asyncio.create_task(self._keep(asyncio.get_running_loop().time() + longest))

    async def _keep(self, until: float) -> None:
        now = asyncio.get_running_loop().time
        whole = self._ends - now()
        try:
            async with asyncio.timeout_at(until):
                left = whole
                while left > whole / 2:  # or the lease has lived as long as the lane lets it
                    await asyncio.sleep(max(self._ends - now(), 0) / 2)
                    left = await self._inbox.extend(self._id, whole)
                    if left > 0:
                        self._ends = now() + left
        except TimeoutError:
            pass
        except AddonError as err:
            self._log.warning("a lease is not extended: %s", err)
            self._lost()

    def release(self) -> float:
        """Stops the extensions and gives when the lease ends by itself."""
        self._keeping.cancel()
        return self._ends
