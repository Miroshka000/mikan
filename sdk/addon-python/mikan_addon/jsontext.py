"""JSON on the wire. An error here never quotes the text: the bodies are about people."""

from __future__ import annotations

import json
from typing import Any, NoReturn

from .gen import _codec as codec


def _no_number(name: str) -> NoReturn:
    raise ValueError(f"{name} is no JSON")


def read(raw: bytes | str) -> Any:
    """The value of the text; ValueError when it is none."""
    try:
        return json.loads(raw, parse_constant=_no_number)
    except (ValueError, RecursionError):
        pass
    raise ValueError("the text is cut or is no JSON")


def write(value: Any) -> bytes:
    """The text of a value, of the generated types too; ValueError when it has none."""
    try:
        return json.dumps(codec.dump(value), ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode()
    except (ValueError, TypeError, RecursionError) as err:
        reason = str(err) if isinstance(err, TypeError) else type(err).__name__
    raise ValueError(f"the value is no JSON: {reason}")


def fields(value: Any) -> dict[str, Any]:
    """The value when it is an object, or one without fields."""
    return value if isinstance(value, dict) else {}


def text(value: Any) -> str:
    return value if isinstance(value, str) else ""


def whole(value: Any) -> int:
    return value if isinstance(value, int) and not isinstance(value, bool) else 0
