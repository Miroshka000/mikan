"""What an item of the inbox, or an update of the bot's holder, lends the calls made while it is
handled: the family of their idempotency keys, the interaction and the id the panel knows the item by
(spec §6.7)."""

from __future__ import annotations

import re
import secrets

# The panel's limit on an Idempotency-Key.
_KEY_MAX = 255

# Keeps a key's tail apart from the numbers, one of which opens the object of an event.
_NAMES = re.compile(r"[A-Za-z_][A-Za-z0-9_.-]{0,63}")

_VISIBLE = re.compile(r"[!-~]+")

# The families the panel tells apart, or the SDK.
_EVENT = "evt"
_OUTSIDE = "run"


class ItemCall:
    """One delivery of an item. A redelivery gets an ItemCall of its own, so its calls get the same
    keys again and the panel answers them with what it did the first time."""

    def __init__(self, family: str, id: str, *, header: str = "", interaction: str = "", first: int = 0) -> None:
        self.header = header  # Mikan-Item; "" for what is no item of the inbox
        self.interaction = interaction
        self.of_event = family == _EVENT
        self._prefix = f"{family}:{id}:"
        # Nothing brings a call outside of an item again but the author, by the same name.
        self._named = f"{_OUTSIDE}:" if family == _OUTSIDE else self._prefix
        self._next = first
        self._event_action = not self.of_event  # the number 0 of an event has been taken

    @classmethod
    def event(cls, seq: int, interaction: str) -> ItemCall:
        """An item of the events lane by its id in the feed."""
        return cls(_EVENT, str(seq), header=str(seq), interaction=interaction, first=1)

    @classmethod
    def item(cls, id: str, interaction: str) -> ItemCall:
        """An item of any other lane."""
        return cls("item", id, header=id, interaction=interaction)

    @classmethod
    def update(cls, id: int, interaction: str) -> ItemCall:
        """An update of Telegram. Its key names the update and not the interaction, which goes on from
        update to update for half an hour: two taps would share a key."""
        return cls("upd", str(id), interaction=interaction)

    @classmethod
    def outside(cls) -> ItemCall:
        """A call no item asked for. Its id is its own, as nothing brings it again. A name the author
        chose is of the whole installation: the same name is the same key."""
        return cls(_OUTSIDE, secrets.token_hex(16))

    def key(self, *, by_event: bool, name: str | None = None) -> str:
        """The key of the next call that needs one, or the one with a tail the author chose, which
        takes no number. by_event: the operation's scope takes the selector event, and the panel opens
        the event's object to the number 0 alone. So 0 waits for the first such call, and the others
        count from 1 whatever comes first."""
        key = self._prefix + self._number(by_event) if name is None else self._named + _name(name)
        if len(key) > _KEY_MAX or not _VISIBLE.fullmatch(key):
            raise ValueError("the id of the item makes no Idempotency-Key")
        return key

    def _number(self, by_event: bool) -> str:
        if by_event and not self._event_action:
            self._event_action = True
            return "0"
        self._next += 1
        return str(self._next - 1)


def _name(name: str) -> str:
    if not _NAMES.fullmatch(name):
        raise ValueError("a key is a letter or _ and up to 63 of A-Z a-z 0-9 _ . -")
    return name
