"""What ends work under way in asyncio: a scope for the work that ends together, and a signal for
whoever waits for a change."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager

from .errors import Stopped


class Scope:
    """Work that ends together: close() interrupts what is inside of within(), which raises Stopped
    then, and nothing begins after it. A scope closes with its parent."""

    def __init__(self, parent: Scope | None = None) -> None:
        self.closed = parent is not None and parent.closed
        self._parent = parent
        self._children: set[Scope] = set()
        self._limits: set[asyncio.Timeout] = set()
        if parent is not None:
            parent._children.add(self)

    def close(self) -> None:
        self.closed = True
        if self._parent is not None:
            self._parent._children.discard(self)
        for child in list(self._children):
            child.close()
        now = asyncio.get_running_loop().time()
        for limit in self._limits:
            if not limit.expired():
                limit.reschedule(now)

    @asynccontextmanager
    async def within(self, until: float | None = None) -> AsyncIterator[None]:
        """Work of the scope, until the time of the loop's clock given: TimeoutError then."""
        if self.closed:
            raise Stopped
        limit = asyncio.timeout_at(until)
        try:
            async with limit:
                self._limits.add(limit)
                try:
                    yield
                finally:
                    self._limits.discard(limit)
        except TimeoutError:
            if self.closed and limit.expired():
                raise Stopped from None
            raise

    async def sleep(self, seconds: float) -> None:
        """Waits, or less when the scope closes."""
        try:
            async with self.within():
                await asyncio.sleep(max(seconds, 0))
        except Stopped:
            pass


class News:
    """Wakes everyone who waits whenever something has changed; each looks for himself at what."""

    def __init__(self) -> None:
        self._next: asyncio.Future[None] | None = None

    def tell(self) -> None:
        told, self._next = self._next, None
        if told is not None and not told.done():
            told.set_result(None)

    async def wait(self) -> None:
        if self._next is None:
            self._next = asyncio.get_running_loop().create_future()
        await asyncio.shield(self._next)

    async def until(self, true: Callable[[], bool], timeout: float | None = None) -> bool:
        """Waits until true gives True; False when the time was over before."""
        try:
            async with asyncio.timeout(timeout):
                while not true():
                    await self.wait()
        except TimeoutError:
            return true()
        return True
