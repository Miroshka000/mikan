"""The rate of the requests to the panel."""

from __future__ import annotations

import asyncio
from collections import deque
from dataclasses import dataclass

# The panel counts by whole seconds of its clock, and a sliding second here never passes the count of
# any of them, however the clocks differ.
_WINDOW = 1.0

# How many calls of the protocol go in a row while one of the author's waits.
_IN_A_ROW = 4


@dataclass(frozen=True, slots=True)
class Limits:
    """The requests an installation may make in a second: rps in all, mutations of those changing
    something (§6.5). 0 is no limit."""

    rps: int = 0
    mutations: int = 0


class _Waiter:
    __slots__ = ("mutates", "ready")

    def __init__(self, mutates: bool) -> None:
        self.mutates = mutates
        self.ready: asyncio.Future[None] = asyncio.get_running_loop().create_future()


class Limiter:
    """Holds a request back until the rate has room for it, so that the panel has nothing to refuse.
    The calls of the protocol go before those of the author: a poll that waits behind a hundred reads
    leaves the addon silent, and the panel shows it as unavailable. After _IN_A_ROW of them one of the
    author's goes: a flood of items, each with its poll and its answer, stops no handler halfway."""

    def __init__(self) -> None:
        self._limits = Limits()
        self._all: deque[float] = deque()  # when the requests of the last second went
        self._mutations: deque[float] = deque()
        self._protocol: list[_Waiter] = []
        self._ordinary: list[_Waiter] = []
        self._in_a_row = 0  # calls of the protocol since the last of the author's
        self._timer: asyncio.TimerHandle | None = None

    async def wait(self, limits: Limits, *, protocol: bool, mutates: bool) -> None:
        """Returns once the request may go."""
        waiter = _Waiter(mutates)
        queue = self._protocol if protocol else self._ordinary
        queue.append(waiter)
        self._limits = limits
        self._admit()
        try:
            await waiter.ready
        finally:
            if waiter in queue:
                queue.remove(waiter)

    def _admit(self) -> None:
        """Lets go everyone the rate has room for and looks again when the oldest request leaves the
        window."""
        now = asyncio.get_running_loop().time()
        for times in (self._all, self._mutations):
            while times and times[0] + _WINDOW <= now:
                times.popleft()
        while (waiter := self._pick()) is not None:
            self._all.append(now)
            if waiter.mutates:
                self._mutations.append(now)
            if not waiter.ready.done():
                waiter.ready.set_result(None)
        self._look_again()

    def _pick(self) -> _Waiter | None:
        if self._full(self._all, self._limits.rps):
            return None
        full = self._full(self._mutations, self._limits.mutations)
        queues = [self._protocol, self._ordinary]
        if self._in_a_row >= _IN_A_ROW:
            queues.reverse()
        for queue in queues:
            for waiter in queue:
                if not (waiter.mutates and full):
                    queue.remove(waiter)
                    self._in_a_row = self._in_a_row + 1 if queue is self._protocol else 0
                    return waiter
        return None

    @staticmethod
    def _full(times: deque[float], limit: int) -> bool:
        return 0 < limit <= len(times)

    def _look_again(self) -> None:
        if self._timer is not None:
            self._timer.cancel()
            self._timer = None
        if not (self._protocol or self._ordinary):
            return
        # Somebody waits, so one of the two is full.
        times, limit = self._all, self._limits.rps
        if not self._full(times, limit):
            times, limit = self._mutations, self._limits.mutations
        self._timer = asyncio.get_running_loop().call_at(times[len(times) - limit] + _WINDOW, self._admit)
