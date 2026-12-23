"""The credentials of an addon and the secrets its admin entered, kept out of what gets printed."""

from __future__ import annotations

import hmac
import re
from typing import Any, NoReturn

MASK = "***"

# The credentials the panel and the host give an addon: mab_, mat_ and mbt_.
_TOKENS = re.compile(r"m(?:ab|at|bt)_[A-Za-z0-9_-]+")


class Secret:
    """A secret. Whatever prints it, a traceback with the values of variables among them, prints ***;
    reveal() is the value."""

    __slots__ = ("_value",)

    def __init__(self, value: str) -> None:
        object.__setattr__(self, "_value", value)

    def reveal(self) -> str:
        return self._value

    def __repr__(self) -> str:
        return MASK

    __str__ = __repr__

    def __format__(self, spec: str) -> str:
        return MASK

    def __bool__(self) -> bool:
        return bool(self._value)

    def __eq__(self, other: object) -> bool:
        if not isinstance(other, Secret):
            return NotImplemented
        return hmac.compare_digest(self._value.encode(), other._value.encode())

    def __hash__(self) -> int:
        return hash(self._value)

    def __setattr__(self, name: str, value: Any) -> NoReturn:
        raise AttributeError("a Secret does not change")

    def __copy__(self) -> Secret:
        return self

    def __deepcopy__(self, memo: Any) -> Secret:
        return self

    def __reduce__(self) -> NoReturn:
        raise TypeError("a Secret is not pickled")


def redact(text: str) -> str:
    """The text without the credentials of the addon in it."""
    return _TOKENS.sub(MASK, text)
