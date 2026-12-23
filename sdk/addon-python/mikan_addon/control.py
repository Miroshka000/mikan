"""The control lane: the items by which the panel asks the addon about its settings, tells of a new grant,
has its data migrated and asks it to stop. They come one at a time."""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable
from typing import Any

from . import jsontext
from .errors import AddonError, ApiError, Fail, found_in
from .gen import contract
from .inbox import CHECK, CONFIGURE, FAILED, GRANT_CHANGED, MIGRATE, SETTINGS_CHANGED, Inbox, Item
from .lease import Lease
from .log import Journal
from .scope import Scope
from .session import Session

# What a handler leaves of the deadline for its answer to arrive.
ANSWER_TIME = 0.5

LANE = "control"

Outcome = tuple[Any, Exception | None]
Handle = Callable[[Item, float, Scope], Awaitable[Outcome]]


def handler_deadline(item: Item) -> float:
    """When the handler of an item has to be done, by the loop's clock."""
    left = item.deadline - asyncio.get_running_loop().time()
    return item.deadline - min(ANSWER_TIME, left / 4)


def unhandled(item: Item) -> Outcome:
    """The answer to a kind the author does not handle: what the panel may take for nothing to do, and a
    refusal for a call somebody waits a result of."""
    if item.kind == CONFIGURE:
        return {"ok": True}, None
    if item.kind == CHECK:
        return {"status": "ok"}, None
    if item.kind in (SETTINGS_CHANGED, GRANT_CHANGED, MIGRATE):
        return {}, None
    return None, Fail("unsupported_kind")


def tried_again(err: Exception) -> Exception:
    """The failure of an item that comes again after any error but Fail, which says itself whether."""
    if found_in(err, Fail) is not None:
        return err
    refused = found_in(err, ApiError)
    fail = Fail(refused.code if refused is not None and refused.code else FAILED, retry=True, reason=str(err) or type(err).__name__)
    fail.__cause__ = err
    return fail


class Control:
    """Takes the items of the lane but stop, which is of the run."""

    def __init__(self, inbox: Inbox, session: Session, handling: Scope, handle: Handle, log: Journal) -> None:
        self._inbox = inbox
        self._session = session
        self._handling = handling
        self._handle = handle
        self._log = log

    async def take(self, item: Item) -> None:
        if item.kind == MIGRATE:
            await self._migrate(item)
            return
        try:
            if item.kind == GRANT_CHANGED:
                await self._take_grant(item)
        except (AddonError, TimeoutError) as err:
            outcome: Outcome = (None, err)
        else:
            outcome = await self._handle(item, handler_deadline(item), self._handling)
        await self._inbox.answer(item, *outcome)

    async def _take_grant(self, item: Item) -> None:
        """Has the new grant in force before the author's handler looks at it."""
        async with self._handling.within(handler_deadline(item)):
            await self._session.refresh(jsontext.whole(jsontext.fields(item.body).get("rev")))

    async def _migrate(self, item: Item) -> None:
        """Gives the author's migration as long as the lane lets a lease live."""
        longest = contract.LANES[LANE].extend_max_ms / 1000
        until = asyncio.get_running_loop().time() + longest - ANSWER_TIME
        mine = Scope(self._handling)
        lease = Lease(self._inbox, item.lease, item.deadline, longest, self._log, mine.close)  # without it the migration comes again
        try:
            outcome = await self._handle(item, until, mine)
        finally:
            item.deadline = lease.release()
            mine.close()
        await self._inbox.answer(item, *outcome)
