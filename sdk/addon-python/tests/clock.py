"""An event loop on a clock of its own: when nothing is left to do, it goes on to the next timer at once.
A scenario of an hour takes a moment, and its times are exact."""

from __future__ import annotations

import asyncio
import heapq
from collections.abc import Coroutine
from typing import Any


class ClockLoop(asyncio.SelectorEventLoop):
    def __init__(self) -> None:
        super().__init__()
        self._now = 0.0

    def time(self) -> float:
        return self._now

    def stand_still(self, seconds: float) -> None:
        """What a handler that blocks does to the loop."""
        self._now += seconds

    def _run_once(self) -> None:
        while self._scheduled and self._scheduled[0]._cancelled:
            timer = heapq.heappop(self._scheduled)
            timer._scheduled = False
            self._timer_cancelled_count -= 1
        if not self._ready:
            if not self._scheduled:
                raise RuntimeError("everything waits, and nothing would wake it")
            self._now = max(self._now, self._scheduled[0]._when)
        super()._run_once()


def play(work: Coroutine[Any, Any, Any]) -> Any:
    with asyncio.Runner(loop_factory=ClockLoop) as runner:
        return runner.run(work)
