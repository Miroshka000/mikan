"""One run of an addon: the polls of its lanes, the handlers, the author's loops and the stop (spec §12.3,
§12.5)."""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable, Coroutine, Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from .bundle import Bundle, Uploads
from .control import LANE as CONTROL
from .control import ANSWER_TIME, Control, Outcome, handler_deadline, unhandled
from .errors import AddonError, Fail
from .feed import Feed
from .gen import contract
from .inbox import EVENTS, STOP, Inbox, Item
from .log import Journal
from .pacer import PAUSE_MAX, Pacer
from .scope import Scope
from .session import Session
from .status import Status
from .transport import Transport

# The lanes the SDK serves. Their polls together are 6 of the 8 the panel lets wait.
_SERVED = (CONTROL, "interactive", "payments", EVENTS)

# How many polls of a synchronous lane wait at once: while one brings an item, the other takes the next.
_SYNC_POLLS = 2
# Past 5 seconds without a poll of a synchronous lane the panel counts the addon as unavailable (§12.4).
_SYNC_PAUSE_MAX = 3.0
# How many times the lane's limit of handlers may run. The panel gives no more items than the limit, so
# past it are only handlers that outlive their deadline.
_CROWD = 2

# What the handlers get to finish: docker stop -t 10 kills after ten seconds.
_STOP_GRACE = 8.0
# What is left for the last answers once the handlers were told to end.
_STOP_REST = 1.0
# How long a container that was asked to stop waits for its SIGTERM. Were it to exit by itself, Docker
# would start it again before the host stops it.
_KILL_WAIT = 30.0

# How often the loop is looked at, and how long a standstill is worth a word.
_WATCH_EVERY = 1.0
_STANDSTILL = 5.0

Handler = Callable[[Item, float], Awaitable[Any]]  # with the time it has to be done by, of the loop's clock
Loop = Callable[[Scope], Awaitable[None]]


@dataclass(frozen=True, slots=True, kw_only=True)
class RunnerOptions:
    bundle: Bundle | None = None  # the addon's pages
    contained: bool = False  # the process is a container of the host
    # Called once there is a session, before any item and any loop.
    started: Callable[[], None] = lambda: None
    # The author's own work beside the items. Its scope closes when the addon takes no more work, and a
    # stop waits for it as it does for the handlers. An error of one before that ends the run with it.
    loops: Sequence[Loop] = ()


@dataclass(slots=True)
class _Service:
    """The polls of one lane."""

    intake: Scope
    task: asyncio.Task[None]


class Runner:
    """It works once. handling is the scope of the handlers and of their calls: on a stop it lives on
    until they had their time to finish."""

    def __init__(self, session: Session, transport: Transport, handlers: Mapping[str, Handler], options: RunnerOptions, log: Journal) -> None:
        for kind in handlers:
            if kind not in contract.KINDS:
                raise AddonError(f"a handler for {kind!r}, which is no kind of the queue")
        self.handling = Scope()
        self.status = Status(transport, session, log)
        self._session = session
        self._handlers = handlers
        self._options = options
        self._log = log
        self._inbox = Inbox(transport, session, log)
        self._control = Control(self._inbox, session, self.handling, self._handle, log)
        self._feed = Feed(self._inbox, session, self.status, self.handling, self._handle, frozenset(handlers), log)
        self._uploads = Uploads(options.bundle, transport, session, self.status, log)
        self._intake = Scope()
        self._served: dict[str, _Service] = {}
        self._life: set[asyncio.Task[Any]] = set()  # the session and what goes on until the very end
        self._working: set[asyncio.Task[Any]] = set()  # the polls, the handlers and the loops
        self._stopping = False  # SIGTERM
        self._asked: Item | None = None  # the item stop, not answered yet
        self._failure: BaseException | None = None  # of a loop, or a fault of the SDK
        self._ending: BaseException | None = None  # why the run ends, None when it was to stop
        self._running: set[str] = set()  # the items being handled
        self._seen: set[str] = set()  # and those since the last look at the loop

    def stop(self) -> None:
        """Has the run take no new work, finish what is at hand and end."""
        self._stopping = True
        self._session.news.tell()

    def start(self, work: Callable[[], Awaitable[None]]) -> asyncio.Task[None]:
        """Starts work that may outlive the handler it is of. A stop waits for it as for the handlers, and
        its error is for whoever started it."""

        async def alive() -> None:
            async with self.handling.within():
                await work()

        task = asyncio.get_running_loop().create_task(alive())
        self._working.add(task)
        task.add_done_callback(self._working.discard)
        return task

    async def run(self) -> None:
        """Works until stop(), the panel asks the addon to stop or the session ends for good, and raises
        Refused then. When it is cancelled, the items at hand are finished first."""
        try:
            await self._run()
        finally:
            self._intake.close()
            self.handling.close()
            left = self._life | self._working
            for task in left:
                task.cancel()
            if left:
                await asyncio.wait(left, timeout=_STOP_REST)

    async def _run(self) -> None:
        self._spawn(self._session.run(), self._life)
        await self._session.news.until(lambda: self._session.state is not None or self._over())
        if self._session.state is not None and not self._over():
            self._spawn(self.status.run(), self._life)
            self._spawn(self._uploads.run(), self._life)
            self._spawn(self._watch(), self._life)
            self._options.started()
            for loop in self._options.loops:
                self._spawn(loop(self._intake), self._working)
            try:
                await self._serve()
            except asyncio.CancelledError:
                await self._finish()
                raise
        else:
            self._ending = self._session.ended or self._failure
        if self._ending is not None:
            raise self._session.ended or self._ending  # a loop may have failed for the end of the session

    def _over(self) -> bool:
        return self._stopping or self._asked is not None or self._failure is not None or self._session.ended is not None

    async def _serve(self) -> None:
        """Polls the lanes of the grant, whatever they come to be, until the run is over."""
        while not self._over():
            assert self._session.state is not None
            self._serve_lanes(self._session.state.lanes)
            await self._session.news.wait()
        self._ending = self._session.ended or self._failure  # what comes while it stops is of no matter
        asked = self._asked is not None
        await self._finish()
        if asked and self._ending is None and self._options.contained:
            await self._session.news.until(lambda: self._stopping, _KILL_WAIT)

    async def _finish(self) -> None:
        """Lets the work at hand end, and answers the item stop only then, or as late as its deadline lets:
        with the answer the panel ends the tokens, and no ack or answer of the handlers would get
        through."""
        if self._session.ended is not None:
            await self._drain(0)  # no call of the handlers would get an answer
            return
        stop, grace = self._asked, _STOP_GRACE
        if stop is not None:
            grace = min(grace, stop.deadline - asyncio.get_running_loop().time() - _STOP_REST - ANSWER_TIME)
        await self._drain(grace)
        if stop is not None:
            await self._inbox.answer(stop, {}, None)
            self._asked = None

    async def _drain(self, grace: float) -> None:
        """Waits for the handlers and their answers: for grace as they are, then a moment more with their
        scope closed."""
        self._intake.close()
        now = asyncio.get_running_loop().time
        for step in (grace, _STOP_REST):
            if step == _STOP_REST:
                self.handling.close()
            until = now() + step
            while self._working and now() < until:
                await asyncio.wait(self._working, timeout=until - now())
            if not self._working:
                return
        self._log.warning("some handlers did not end in time")

    def _spawn(self, work: Coroutine[Any, Any, Any], group: set[asyncio.Task[Any]]) -> asyncio.Task[Any]:
        task = asyncio.get_running_loop().create_task(work)
        group.add(task)

        def ended(task: asyncio.Task[Any]) -> None:
            group.discard(task)
            if not task.cancelled() and (err := task.exception()) is not None and self._failure is None:
                self._failure = err
                self._session.news.tell()

        task.add_done_callback(ended)
        return task

    def _serve_lanes(self, given: Sequence[str]) -> None:
        """Starts the polls of the lanes given that have none and ends those of the others."""
        for lane in _SERVED:
            now = self._served.get(lane)
            if lane not in given:
                if now is not None:
                    now.intake.close()
            elif now is None or now.intake.closed:
                intake = Scope(self._intake)
                self._served[lane] = _Service(intake, self._spawn(self._serve_lane(lane, intake, now), self._working))

    async def _serve_lane(self, lane: str, intake: Scope, before: _Service | None) -> None:
        """Polls the lane once the polls of before have ended: two loops of the events lane would break
        its order."""
        if before is not None:
            await asyncio.wait({before.task})
        if lane == CONTROL:
            await self._serve_control(self._pacer(lane, intake, PAUSE_MAX), intake)
        elif lane == EVENTS:
            await self._feed.serve(self._pacer(lane, intake, PAUSE_MAX), intake)
        else:
            running: set[asyncio.Task[Any]] = set()
            await asyncio.gather(*(self._serve_sync(self._pacer(lane, intake, _SYNC_PAUSE_MAX), lane, intake, running) for _ in range(_SYNC_POLLS)))

    def _pacer(self, lane: str, intake: Scope, longest: float) -> Pacer:
        return Pacer(self._inbox, self._session, lane, intake, longest, self._log)

    async def _serve_control(self, pacer: Pacer, intake: Scope) -> None:
        while not intake.closed:
            for item in await pacer.poll(1):
                if item.kind == STOP:
                    self._asked = item  # _finish answers it
                    self._session.news.tell()
                    return
                await self._control.take(item)

    async def _serve_sync(self, pacer: Pacer, lane: str, intake: Scope, running: set[asyncio.Task[Any]]) -> None:
        """Takes the items of a synchronous lane, which are handled in parallel."""
        limit = contract.LANES[lane].in_flight
        while not intake.closed:
            # With no room a poll still waits, or the panel would take the addon for a silent one.
            for item in await pacer.poll(max(limit - len(running), 1)):
                if len(running) >= _CROWD * limit:
                    await self._inbox.answer(item, None, Fail("busy", retry=True))
                    continue
                task = self._spawn(self._take(item), self._working)
                running.add(task)
                task.add_done_callback(running.discard)

    async def _take(self, item: Item) -> None:
        await self._inbox.answer(item, *await self._handle(item, handler_deadline(item), self.handling))

    async def _handle(self, item: Item, until: float, scope: Scope) -> Outcome:
        """Has the author's handler take the item, or answers for a kind without one."""
        handler = self._handlers.get(item.kind)
        if handler is None:
            return unhandled(item)
        name = f"{item.kind} {item.id}"
        self._running.add(name)
        self._seen.add(name)
        try:
            async with scope.within(until):
                return await handler(item, until), None
        except asyncio.CancelledError:
            task = asyncio.current_task()
            if task is not None and task.cancelling():
                raise
            return None, AddonError("something the handler waited for was cancelled")
        except (AddonError, TimeoutError) as err:
            return None, err
        except Exception as err:
            self._log.error("the handler of %s raised", name, exc_info=err)
            return None, err
        finally:
            self._running.discard(name)

    async def _watch(self) -> None:
        """Tells the author of a handler that blocks: the polls stand still with the loop, and the panel
        takes the addon for unavailable."""
        now = asyncio.get_running_loop().time
        while True:
            began = now()
            await asyncio.sleep(_WATCH_EVERY)
            passed = now() - began
            if passed > _STANDSTILL:
                at_work = ", ".join(sorted(self._seen)) or "no item"
                self._log.warning(
                    "the event loop stood still for about %.0f s and no lane was polled: have what blocks run in asyncio.to_thread. At work: %s",
                    passed,
                    at_work,
                )
            self._seen = set(self._running)
