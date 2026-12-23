"""The store of the installation: up to a quota of keys with values, which outlive the container and an
update of the addon (spec §8.2)."""

from __future__ import annotations

import base64
import math
from collections.abc import AsyncIterator, Mapping, Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta
from typing import Any

from . import jsontext
from .client import Calls
from .errors import AddonError, ApiError, BadAnswer, KvConflict
from .gen.api import OPERATIONS, Call
from .transport import passes

_GET = OPERATIONS["get-addon-kv"]
_PUT = OPERATIONS["put-addon-kv"]
_DELETE = OPERATIONS["delete-addon-kv"]
_LIST = OPERATIONS["list-addon-kv"]
_INCR = OPERATIONS["incr-addon-kv"]
_BATCH = OPERATIONS["batch-addon-kv"]

_PAGE_KEYS = "1000"
_MISMATCH = "kv_version_mismatch"
_ANSWER_FULL = "kv_answer_full"

Ttl = float | timedelta


@dataclass(frozen=True, slots=True, kw_only=True)
class Entry:
    """A value with its version, which grows with each write of the key."""

    key: str
    value: bytes
    version: int
    expires_at: datetime | None = None  # only all() gives it

    def text(self) -> str:
        return self.value.decode()

    def json(self) -> Any:
        """The value read as JSON; ValueError when it is none."""
        return jsontext.read(self.value)


@dataclass(frozen=True, slots=True)
class Read:
    """get() in a batch."""

    key: str

    def _wire(self) -> dict[str, Any]:
        return {"op": "get", "key": self.key}


@dataclass(frozen=True, slots=True)
class Write:
    """put() in a batch, of any value JSON has: the batch is JSON itself, and bytes go by put()."""

    key: str
    value: Any
    ttl: Ttl | None = None  # seconds
    if_absent: bool = False
    if_version: int | None = None

    def _wire(self) -> dict[str, Any]:
        if isinstance(self.value, bytes):
            raise ValueError("a batch writes JSON alone: put takes any bytes")
        _exclusive(self.if_absent, self.if_version)
        return {
            "op": "put",
            "key": self.key,
            "value": self.value,
            **({"ttl": _seconds(self.ttl)} if self.ttl is not None else {}),
            **({"if_absent": True} if self.if_absent else {}),
            **_if_match(self.if_version),
        }


@dataclass(frozen=True, slots=True)
class Remove:
    """delete() in a batch."""

    key: str
    if_version: int | None = None

    def _wire(self) -> dict[str, Any]:
        return {"op": "delete", "key": self.key, **_if_match(self.if_version)}


@dataclass(frozen=True, slots=True, kw_only=True)
class Result:
    """What one operation of a batch came to: the value of a Read, None for a key without one, the new
    version of a Write, or why it was not done, such as KvConflict."""

    key: str
    value: bytes | None = None
    version: int = 0
    error: AddonError | None = None


class Store:
    """The store. A value is up to 64 KiB, and all together have a quota the admin sees."""

    def __init__(self, calls: Calls) -> None:
        self._calls = calls

    async def get(self, key: str) -> Entry | None:
        """The value of key byte for byte, None without one."""
        try:
            answer = await self._calls.request(_GET, path=[key])
        except ApiError as err:
            if err.status == 404:
                return None
            raise
        version = answer.headers.get("ETag", "").strip('"')
        if not version.isdecimal():
            raise BadAnswer("the panel's answer has no version of the value")
        return Entry(key=key, value=answer.body, version=int(version))

    async def put(self, key: str, value: bytes | str, *, ttl: Ttl | None = None, if_absent: bool = False, if_version: int | None = None) -> None:
        """Writes the value of key. ttl has it go after so many seconds, up to 366 days. if_absent
        writes only a key without a value, if_version only over the version get() gave; KvConflict when
        the key is otherwise."""
        _exclusive(if_absent, if_version)
        query = {**({"ttl": str(_seconds(ttl))} if ttl is not None else {}), **({"if_absent": "1"} if if_absent else {})}
        await self._write(_PUT, key, if_version, query=query, body=_body(value))

    async def delete(self, key: str, *, if_version: int | None = None) -> None:
        """Removes key; a key without a value is no error."""
        await self._write(_DELETE, key, if_version)

    async def _write(self, op: Any, key: str, if_version: int | None, **more: Any) -> None:
        headers = {"If-Match": str(if_version)} if if_version is not None else {}
        try:
            await self._calls.request(op, path=[key], headers=headers, **more)
        except ApiError as err:
            if err.code != _MISMATCH:
                raise
            conflict = KvConflict()
        else:
            return
        # The refusal is left out of the chain: an event whose handler met a conflict is worth another
        # try, and one refused is not.
        raise conflict

    async def incr(self, key: str, by: int = 1, *, ttl: Ttl | None = None) -> int:
        """Adds by, which may be negative, to the whole number under key and gives the sum; a key
        without a value counts from 0. After a break nobody knows whether the panel has counted, so it
        is not repeated."""
        body = {"key": key, "by": by, **({"ttl": _seconds(ttl)} if ttl is not None else {})}
        said = jsontext.fields(await self._calls.json(Call(op=_INCR, body=body)))
        if not isinstance(said.get("value"), int):
            raise BadAnswer("the panel's answer has no sum")
        return said["value"]

    async def all(self, prefix: str = "") -> AsyncIterator[Entry]:
        """Goes over the keys that start with prefix, in their order, a page at a time. A value that is
        JSON comes without the spaces between its parts; get() gives the bytes as they were written."""
        query = {"limit": _PAGE_KEYS, **({"prefix": prefix} if prefix else {})}
        while True:
            page = jsontext.fields(await self._calls.json(Call(op=_LIST, query=query)))
            for one in page.get("items") or []:
                expires = one.get("expires_at")
                yield Entry(key=one["key"], value=_value(one), version=one["version"], expires_at=datetime.fromisoformat(expires) if expires else None)
            cursor = page.get("next_cursor")
            if not cursor:
                return
            query["cursor"] = cursor

    async def batch(self, operations: Sequence[Read | Write | Remove]) -> list[Result]:
        """Does up to 100 operations in their order with one request, each on its own: one refused
        undoes no other. An error raised is of the batch as a whole, of which nothing may be known then;
        it is not repeated after a break.

        An answer carries about a mebibyte of values. What does not fit is read by get(), but for a key
        that a later operation of the batch writes: its result is the panel's refusal kv_answer_full."""
        if not operations:
            return []
        body = {"ops": [one._wire() for one in operations]}
        results = jsontext.fields(await self._calls.json(Call(op=_BATCH, body=body))).get("results")
        if not isinstance(results, list) or len(results) != len(operations):
            raise BadAnswer("the panel answered another number of operations than it got")
        out: list[Result] = []
        for i, (asked, said) in enumerate(zip(operations, results, strict=True)):
            if said.get("code") == _ANSWER_FULL and not _changed(operations[i + 1 :], asked.key):
                found = await self.get(asked.key)
                out.append(Result(key=asked.key, value=found.value, version=found.version) if found else Result(key=asked.key))
            else:
                out.append(_result(asked, said))
        return out


def _changed(operations: Sequence[Read | Write | Remove], key: str) -> bool:
    return any(one.key == key and not isinstance(one, Read) for one in operations)


def _result(asked: Read | Write | Remove, said: Mapping[str, Any]) -> Result:
    status, code = jsontext.whole(said.get("status")), jsontext.text(said.get("code"))
    if 200 <= status < 300:
        value = _value(said) if isinstance(asked, Read) else None
        return Result(key=asked.key, value=value, version=jsontext.whole(said.get("version")))
    if status == 404:
        return Result(key=asked.key)
    if code == _MISMATCH:
        return Result(key=asked.key, error=KvConflict())
    return Result(key=asked.key, error=ApiError(op=_BATCH.id, status=status, code=code, temporary=passes(status, code)))


def _value(said: Mapping[str, Any]) -> bytes:
    """A value in a JSON answer: as it is when it is JSON itself, or else in base64."""
    if "value" in said:
        return jsontext.write(said["value"])
    return base64.b64decode(said.get("value_base64") or "")


def _body(value: bytes | str) -> bytes:
    """bytes() would make as many zeros of a number, and a byte of each number of a list."""
    if isinstance(value, str):
        return value.encode()
    if isinstance(value, bytes | bytearray | memoryview):
        return bytes(value)
    raise TypeError(f"put writes str or bytes, not {type(value).__name__}: give it json.dumps(value)")


def _seconds(ttl: Ttl) -> int:
    seconds = math.ceil(ttl.total_seconds() if isinstance(ttl, timedelta) else ttl)
    if seconds <= 0:
        raise ValueError("a value lives for a second at least")
    return seconds


def _exclusive(if_absent: bool, if_version: int | None) -> None:
    if if_absent and if_version is not None:
        raise ValueError("if_absent and if_version exclude each other")


def _if_match(version: int | None) -> dict[str, int]:
    return {} if version is None else {"if_match": version}
