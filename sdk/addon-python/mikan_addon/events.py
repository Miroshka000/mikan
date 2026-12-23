"""The items of the events lane as the author's handlers take them."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime
from typing import Any, TypeVar

from . import jsontext
from .errors import Fail
from .gen.events import EVENTS

T = TypeVar("T")


@dataclass(frozen=True, slots=True, kw_only=True)
class EventSubject:
    """The subscriber an event is about: None for what the event does not name. An event of a node has
    none, and tg_id comes only where the grant has pii in fields."""

    user: int | None = None  # the subscription
    account: str | None = None  # the handle of the account in this installation
    tg_id: int | None = None


@dataclass(frozen=True, slots=True, kw_only=True)
class Event:
    """One event of the feed. Its id grows in the order the panel sends events in, and a redelivery has
    the same one."""

    id: int
    type: str
    v: int  # the version of the form of data
    at: datetime
    subject: EventSubject
    data: Any  # of the class of mikan_addon.gen.events for the type, a dict for a type the SDK does not know


def event_type(body: Any) -> str:
    return jsontext.text(jsontext.fields(body).get("type"))


def read_event(body: Any) -> Event:
    said = jsontext.fields(body)
    subject = jsontext.fields(said.get("subject"))
    kind = event_type(body)
    known = EVENTS.get(kind)
    return Event(
        id=said["id"],
        type=kind,
        v=jsontext.whole(said.get("v")),
        at=datetime.fromisoformat(said["at"]),
        # No id is 0 or empty.
        subject=EventSubject(user=subject.get("user") or None, account=subject.get("account") or None, tg_id=subject.get("tg_id") or None),
        data=known.from_json(said.get("data")) if known else said.get("data"),
    )


def decoded(read: Callable[[Any], T], body: Any) -> T:
    """The body of an item read by its kind. One that is not of its kind would come the same again. The
    error does not quote it: the bodies are about people."""
    try:
        return read(body)
    except (ValueError, TypeError, KeyError, AttributeError) as err:
        reason = type(err).__name__
    raise Fail("bad_item", reason=f"the item is not of its kind: {reason}")
