"""The events lane: the feed in its order, each batch acked once it is handled (spec §12.3)."""

from __future__ import annotations

import asyncio
from collections.abc import Sequence
from dataclasses import dataclass

from .control import Handle
from .errors import AddonError, ApiError, Chain, Fail, NamedKeyError, ScopeError, Stopped, UnsupportedError, Unseen, chains, first_of, found_in
from .gen import contract
from .inbox import EVENTS, GAP, Inbox, Item
from .lease import Lease
from .log import Journal
from .pacer import Pacer
from .scope import Scope
from .session import Session
from .status import Status

# An event that fails again and again holds up all after it, so it is passed over after so many
# deliveries or so long.
_TRIES = 10
_AGE = 3600.0
# The longest the lane waits for a spent budget before it looks again.
_BUDGET_PAUSE_MAX = 900.0

_SKIPPED = "event_skipped"
_BUDGET = "budget_exhausted"
_WAITING = "events_waiting"

# What the admin reads on the card of the addon.
_SKIPPED_MESSAGE = {
    "ru": "Аддон не смог обработать событие и пропустил его. Причина — в журнале аддона",
    "en": "The addon could not handle an event and passed it over. The reason is in its journal",
}
_BUDGET_MESSAGE = {
    "ru": "Бюджет прав исчерпан: события ждут, пока он откроется снова",
    "en": "A budget of the grant is used up: the events wait until it opens again",
}


@dataclass(slots=True)
class _Failing:
    """The event at the head that failed. The count is of the process: a restart begins anew."""

    seq: int = 0
    tries: int = 0
    since: float = 0.0  # its first failure, later by the time it waited since then


class Feed:
    def __init__(self, inbox: Inbox, session: Session, status: Status, handling: Scope, handle: Handle, kinds: frozenset[str], log: Journal) -> None:
        self._inbox = inbox
        self._session = session
        self._status = status
        self._handling = handling
        self._handle = handle
        self._kinds = kinds  # those with a handler
        self._log = log
        self._handled = 0  # the last event handled and not acked yet, 0 for none
        self._failing = _Failing()
        self._waits: float | None = None  # since when the event at the head waits

    async def serve(self, pacer: Pacer, intake: Scope) -> None:
        """Takes the events until intake ends."""
        while not intake.closed:
            # An ack that failed goes before the next poll: the panel would give what was handled again.
            if self._handled:
                try:
                    await self._ack()
                except AddonError as err:
                    await pacer.failed(err)
                    continue
            items = await pacer.poll(contract.LANES[EVENTS].in_flight)
            if not items:
                continue
            again = await self._take_batch(items, intake)
            try:
                await self._ack()  # past the end of intake too: a stop waits for it
            except AddonError as err:
                self._log.warning("the events up to %d are not acked yet: %s", self._handled, err)
            await intake.sleep(again - asyncio.get_running_loop().time())

    async def _ack(self) -> None:
        if self._handled:
            await self._inbox.ack(self._handled)
            self._handled = 0

    async def _take_batch(self, items: Sequence[Item], intake: Scope) -> float:
        """Handles the items of one lease in order, up to the first that is to come again, and gives when
        to poll next, by the loop's clock."""
        now = asyncio.get_running_loop().time
        longest = contract.LANES[EVENTS].extend_max_ms / 1000
        until = now() + longest
        lease = Lease(self._inbox, items[0].lease, items[0].deadline, longest, self._log)
        try:
            for i, item in enumerate(items):
                if intake.closed:
                    break
                pause = await self._take(item, until)
                if pause is not None:
                    # Nothing comes before the lease of the batch ends.
                    return max(now() + pause, lease.release())
                # An event and its notice have one id, and one ack is of both.
                if i + 1 == len(items) or items[i + 1].seq != item.seq:
                    self._handled = item.seq
        finally:
            lease.release()
        return 0.0

    async def _take(self, item: Item, until: float) -> float | None:
        """None for an event that is done with, or else the pause before it may come again."""
        if item.kind not in self._kinds:
            if item.kind == GAP:
                self._log.warning("events are gone before the addon took them, and it does not handle the gap %s", item.id)
            return None
        _, err = await self._handle(item, until, self._handling)
        if err is None:
            self._status.clear(_BUDGET)
            self._status.clear(_WAITING)
            return None
        if self._handling.closed or self._session.ended is not None or isinstance(err, Stopped):
            return 0.0  # the addon stops: the event is for its next start
        reason = str(err) or type(err).__name__
        unseen = found_in(err, Unseen)
        if unseen is not None:
            self._log.warning("%s %s waits for its handler: %s", item.kind, item.id, reason)
            self._status.report(_WAITING, unseen.message)
            self._wait()
            return 0.0
        self._status.clear(_WAITING)
        spent = [one for chain in chains(err) if (one := first_of(chain, ApiError)) is not None and one.code == _BUDGET]
        opens = max((one.retry_after for one in spent if one.status == 429), default=0)
        if opens <= 0:
            self._status.clear(_BUDGET)
        if not _comes_again(err):
            self._log.error("%s %s is refused for good and passed over: %s", item.kind, item.id, reason)
            if spent:  # the admin alone changes it
                self._status.report(_SKIPPED, _SKIPPED_MESSAGE)
            return None
        if opens > 0:
            self._log.warning("%s %s waits for a spent budget: %s", item.kind, item.id, reason)
            self._status.report(_BUDGET, _BUDGET_MESSAGE)
            self._wait()
            return min(opens, _BUDGET_PAUSE_MAX)
        return self._count(item, reason)

    def _wait(self) -> None:
        """Has the time until the next failure count for nothing."""
        if self._waits is None:
            self._waits = asyncio.get_running_loop().time()

    def _count(self, item: Item, reason: str) -> float | None:
        """Counts a failure that may pass."""
        now = asyncio.get_running_loop().time()
        if self._failing.seq != item.seq:
            self._failing = _Failing(seq=item.seq, since=now)
        elif self._waits is not None:
            self._failing.since += now - self._waits
        self._waits = None
        self._failing.tries += 1
        tries = self._failing.tries
        if tries < _TRIES and now - self._failing.since < _AGE:
            self._log.warning("%s %s failed and comes again, try %d: %s", item.kind, item.id, tries, reason)
            return 0.0
        self._log.error("%s %s fails again and again and is passed over after %d tries: %s", item.kind, item.id, tries, reason)
        self._status.report(_SKIPPED, _SKIPPED_MESSAGE)
        return None


def _comes_again(err: Exception) -> bool:
    """Whether another delivery of the event may not meet the failure. Of several at once one that may
    pass is enough."""
    return any(_may_pass(chain) for chain in chains(err))


def _may_pass(chain: Chain) -> bool:
    said = first_of(chain, Fail)
    if said is not None:
        return said.retry
    refused = first_of(chain, ApiError)
    if refused is not None:
        return refused.temporary
    return all(first_of(chain, unsent) is None for unsent in (ScopeError, UnsupportedError, NamedKeyError))
