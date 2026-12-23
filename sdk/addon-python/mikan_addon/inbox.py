"""The items of the inbox and the requests about them."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass
from typing import Any
from urllib.parse import quote

from . import jsontext
from .errors import AddonError, ApiError, BadAnswer, Chain, Fail, chains, first_of
from .gen import contract
from .keys import ItemCall
from .log import Journal
from .session import Session
from .transport import CODES, JSON, RATE_PROTOCOL, UNTIL_DEADLINE, Request, Transport

EVENTS = "events"

EVENT = "event"
NOTICE = "bot.notice"
GAP = "gap"
PAGE_CALL = "ui.rpc"
CONFIGURE = "configure"
CHECK = "check"
SETTINGS_CHANGED = "settings.changed"
GRANT_CHANGED = "grant.changed"
MIGRATE = "lifecycle.migrate"
STOP = "stop"

FAILED = "failed"

_PATH = "/api/v1/addon/inbox"
# How much longer than its wait a poll may take on the way.
_POLL_SLACK = 10.0
_DEADLINE_MAX_MS = 24 * 3600 * 1000


@dataclass(slots=True, kw_only=True)
class Item:
    """An item of the queue."""

    id: str  # the same in every delivery
    seq: int  # its place in the feed for an item of the events lane, 0 in the other lanes
    lane: str
    kind: str
    ctx: dict[str, Any]  # what the panel says of the item
    body: Any  # the item itself, by the kind's entry in the reference of the queue
    lease: str  # of this delivery
    deadline: float  # by the loop's clock: when the panel stops waiting, or the lease of the batch ends

    def call(self) -> ItemCall:
        """What this delivery lends the calls of its handler."""
        # The body of any kind but a notice comes from whoever called, and is not asked.
        interaction = jsontext.text(jsontext.fields(self.body if self.kind == NOTICE else self.ctx).get("interaction"))
        return ItemCall.event(self.seq, interaction) if self.lane == EVENTS else ItemCall.item(self.id, interaction)


def protocol_request(op: str, path: str, body: bytes, **more: Any) -> Request:
    """A POST of the protocol itself, which is harmless to repeat."""
    return Request(op=op, method="POST", path=path, body=body, content_type=JSON, rate=RATE_PROTOCOL, repeat=True, **more)


class Inbox:
    """The lanes of an installation as the panel serves them."""

    def __init__(self, transport: Transport, session: Session, log: Journal) -> None:
        self._transport = transport
        self._session = session
        self._log = log

    async def poll(self, lane: str, most: int) -> list[Item]:
        """Waits for items of the lane, up to most of them. It goes once: the lane itself decides when
        to poll again."""
        wait = self._session.state.poll_wait_ms if self._session.state else contract.POLL_WAIT_MAX_MS
        body = jsontext.write({"lanes": [lane], "max": min(most, contract.POLL_MAX_ITEMS), "wait_ms": wait})
        answer = await self._transport.send(
            protocol_request("poll-addon-inbox", f"{_PATH}/poll", body, attempts=1, timeout=wait / 1000 + _POLL_SLACK)
        )
        items = _said(answer.body).get("items")
        if not isinstance(items, list):
            raise BadAnswer("the answer to a poll is not one of the inbox")
        now = asyncio.get_running_loop().time()
        return [_item(lane, jsontext.fields(one), now) for one in items]

    async def ack(self, upto: int) -> None:
        """Counts the events up to upto as handled."""
        await self._transport.send(protocol_request("ack-addon-inbox", f"{_PATH}/ack", jsontext.write({"lane": EVENTS, "upto": upto})))

    async def extend(self, lease: str, seconds: float) -> float:
        """Asks for a lease to live for so long from now and gives how long it does."""
        body = jsontext.write({"ms": round(seconds * 1000)})
        answer = await self._transport.send(protocol_request("extend-addon-inbox", f"{_PATH}/{quote(lease, safe='')}/extend", body))
        return min(jsontext.whole(_said(answer.body).get("deadline_ms")), _DEADLINE_MAX_MS) / 1000

    async def answer(self, item: Item, result: Any, failure: Exception | None) -> None:
        """Sends the answer to the item until the panel has it or stops waiting for it. The answer the
        panel would not take, too large or with problems over the limits, gives way to a failure:
        whoever waits for the item learns of it at once and not at the deadline."""
        try:
            try:
                await self._send(item, self._answer_of(item, result, failure))
            except ApiError as err:
                if err.status != 422:
                    raise
                self._log.error("the panel does not take the answer to %s %s: %s at %s", item.kind, item.id, err.code, [one.location for one in err.errors])
                await self._send(item, _refusal("problems_invalid"))
        except (AddonError, TimeoutError) as err:
            self._log.warning("%s %s is not answered: %s", item.kind, item.id, err or "its time is over")

    def _answer_of(self, item: Item, result: Any, failure: Exception | None) -> bytes:
        if failure is not None:
            code, retry = _code_of(failure)
            self._log.warning("%s %s failed with %s: %s", item.kind, item.id, code, failure or type(failure).__name__)
            return _refusal(code, retry)
        try:
            raw = jsontext.write({"ok": True, "result": {} if result is None else result})
        except Exception as err:  # a list of the author's in place of Problem fails as it likes
            self._log.error("the result of the handler of %s %s is no answer: %s", item.kind, item.id, err)
            return _refusal("bad_result")
        if len(raw) > contract.ANSWER_BODY_MAX:
            self._log.error("the result of the handler of %s %s is over the limit: %d bytes", item.kind, item.id, len(raw))
            return _refusal("result_too_large")
        return raw

    async def _send(self, item: Item, raw: bytes) -> None:
        request = protocol_request("answer-addon-inbox", f"{_PATH}/{quote(item.lease, safe='')}", raw, attempts=UNTIL_DEADLINE)
        try:
            async with asyncio.timeout_at(item.deadline):
                await self._transport.send(request, item.deadline)
        except ApiError as err:
            # A lease unknown on a repeat was answered by the attempt whose own answer got lost.
            if err.code != "lease_unknown" or err.attempt == 1:
                raise


def _said(raw: bytes) -> dict[str, Any]:
    try:
        return jsontext.fields(jsontext.read(raw))
    except ValueError:
        return {}


def _item(lane: str, said: dict[str, Any], now: float) -> Item:
    seq = jsontext.whole(said.get("id")) if lane == EVENTS else 0
    id = str(seq) if seq > 0 else jsontext.text(said.get("id"))
    if (lane == EVENTS and seq <= 0) or not id:
        raise BadAnswer(f"an item of the {lane} lane has no id of its lane")
    return Item(
        id=id,
        seq=seq,
        lane=lane,
        kind=jsontext.text(said.get("kind")),
        ctx=jsontext.fields(said.get("ctx")),
        body=said.get("body"),
        lease=jsontext.text(said.get("lease")),
        deadline=now + min(jsontext.whole(said.get("deadline_ms")), _DEADLINE_MAX_MS) / 1000,
    )


def _refusal(code: str, retry: bool = False) -> bytes:
    return jsontext.write({"ok": False, "error": {"code": code, "retry": retry}})


def _code_of(failure: Exception) -> tuple[str, bool]:
    """The code and retry of the answer to an item whose handler failed; the reason goes to the journal
    alone. Of several failures at once one that may pass goes first."""
    _, code, retry = min((_said_by(chain) for chain in chains(failure)), key=lambda said: (not said[2], said[0]))
    # The author may have given Fail a number, and nothing checks the types of his code.
    return (code if isinstance(code, str) and CODES.fullmatch(code) else FAILED), retry


def _said_by(chain: Chain) -> tuple[int, str, bool]:
    """The code and retry of one failure after its rank: the lower says more of it."""
    said, refused = first_of(chain, Fail), first_of(chain, ApiError)
    if said is not None:
        return 0, said.code, bool(said.retry)
    if refused is not None and refused.code:
        return 1, refused.code, refused.temporary
    if first_of(chain, TimeoutError) is not None:
        return 2, "timeout", True
    return 3, FAILED, True
