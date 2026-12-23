"""The calls of the addon API: an operation of the contract as a request to the panel (spec §6)."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any
from urllib.parse import quote, urlencode

from . import jsontext
from .errors import AddonError, BadAnswer, NamedKeyError, ScopeError, UnsupportedError
from .gen.api import Call, Operation, Raw
from .keys import ItemCall
from .log import Journal
from .scope import Scope
from .session import Session
from .transport import BYTES, JSON, RATE_PROTOCOL, Request, Response, Transport

_IF_MATCH = "If-Match"
_IF_ABSENT = "if_absent"


class Panel:
    """What the calls of all handlers share."""

    def __init__(self, transport: Transport, session: Session, log: Journal) -> None:
        self.transport = transport
        self.session = session
        self._log = log
        self._warned: set[str] = set()  # deprecated operations in the journal already

    def note_deprecated(self, op: Operation, headers: Mapping[str, str]) -> None:
        """Tells the author once that an operation he calls is going to go."""
        if headers.get("Deprecation") and op.id not in self._warned:
            self._warned.add(op.id)
            self._log.warning("the addon calls %s, which the panel is going to drop after %s", op.id, headers.get("Sunset", "a later release"))


class Calls:
    """The Caller of the generated client for one handler: its calls carry the keys, the interaction
    and the id of its item, and end with life."""

    def __init__(self, panel: Panel, life: Scope, item: ItemCall | None = None) -> None:
        self._panel = panel
        self._life = life
        self._item = item

    async def json(self, call: Call) -> Any:
        """The JSON of the answer; None for a silent operation's success without one. An answer that is
        no JSON is an error and never an empty value."""
        answer = await self._made(call)
        if answer.status == 204 and call.op.silent:
            return None
        kind = answer.headers.get("Content-Type", "").partition(";")[0].strip().lower()
        if answer.status == 204 or not is_json(kind):
            raise BadAnswer(f"{call.op.id}: the panel's answer is not JSON")
        try:
            return jsontext.read(answer.body)
        except ValueError as err:
            raise BadAnswer(f"{call.op.id}: {err}") from None

    async def raw(self, call: Call) -> Raw:
        answer = await self._made(call)
        return Raw(headers=answer.headers, body=answer.body)

    async def send(self, call: Call) -> None:
        await self._made(call)

    async def _made(self, call: Call) -> Response:
        return await self.request(call.op, path=call.path, query=call.query, body=call.body, key=call.key)

    async def request(
        self,
        op: Operation,
        *,
        path: Sequence[str] = (),
        query: Mapping[str, str] | None = None,
        headers: Mapping[str, str] | None = None,
        body: Any = None,
        key: str | None = None,
    ) -> Response:
        """Calls op. ScopeError, UnsupportedError and NamedKeyError mean that it was not sent."""
        try:
            address = _path(op.path, path) + (f"?{urlencode(sorted(query.items()))}" if query else "")
            said = {**(headers or {}), **self._item_headers(op, key)}
            sent, content_type = _body(body)
        except ValueError as err:
            raise AddonError(f"{op.id}: {err}") from None
        async with self._life.within():
            await self._panel.session.token()  # waits for the first session
            said["Mikan-Api"] = self._check(op, body, key)
            answer = await self._panel.transport.send(
                Request(
                    op=op.id,
                    method=op.method,
                    path=address,
                    headers=said,
                    body=sent,
                    content_type=content_type,
                    rate=op.rate,
                    repeat=_repeats(op, query or {}, said),
                )
            )
        self._panel.note_deprecated(op, answer.headers)
        return answer

    def _item_headers(self, op: Operation, name: str | None) -> dict[str, str]:
        headers: dict[str, str] = {}
        item = self._item or ItemCall.outside()
        if item.header:
            headers["Mikan-Item"] = item.header
        # A grant by the selector subject reads it too, though its operation does not ask for one.
        if item.interaction and (op.interaction or op.scope):
            headers["Mikan-Interaction"] = item.interaction
        if op.idempotency:
            headers["Idempotency-Key"] = item.key(by_event=op.event, name=name)
        return headers

    def _check(self, op: Operation, body: Any, name: str | None) -> str:
        """Refuses what the panel would, and gives the version of the addon API the call is of."""
        state = self._panel.session.state
        assert state is not None  # there is a token
        if not state.speaks(op.since):
            raise UnsupportedError(f"{op.id} takes addon-api {op.since}")
        named = op.idempotency and name is not None and self._item is not None and self._item.of_event
        for scope in _scopes(op, body):
            if not state.grants(scope):
                raise ScopeError(f"{op.id} takes {scope}, which the grant does not have")
            if named and state.by_event(scope):
                raise NamedKeyError(f"{op.id}: {scope} is granted by the event, and its call takes no key=")
        return state.addon_api


def is_json(kind: str) -> bool:
    """Whether a media type without its parameters is of JSON."""
    return kind == JSON or kind.endswith("+json")


def _scopes(op: Operation, body: Any) -> list[str]:
    """The scopes a call takes, as the panel decides it."""
    if not op.scope:
        return []
    if not op.body_scopes or not isinstance(body, Mapping) or not body:
        return [op.scope]
    return sorted({op.body_scopes.get(name, op.scope) for name in body})


def _repeats(op: Operation, query: Mapping[str, str], headers: Mapping[str, str]) -> bool:
    """Whether the call may go again when nobody knows whether the panel did it: a read, one with a
    key, one of the protocol, and a write that sets the same value whatever was before. A counter would
    count twice, and a conditional write would refuse what it wrote itself."""
    if op.idempotency or op.rate == RATE_PROTOCOL or op.method in ("GET", "HEAD"):
        return True
    return op.method in ("PUT", "DELETE") and _IF_MATCH not in headers and _IF_ABSENT not in query


def _path(template: str, values: Sequence[str]) -> str:
    """Fills the parameters of an operation's path, each one segment whatever it holds."""
    parts = template.split("/")
    given = iter(values)
    for i, part in enumerate(parts):
        if not part.startswith("{"):
            continue
        value = next(given, "")
        if value in ("", ".", ".."):
            raise ValueError(f"an empty value, . and .. are no part of the path {template}")
        parts[i] = quote(value, safe="")
    if next(given, None) is not None:
        raise ValueError(f"too many values for the path {template}")
    return "/".join(parts)


def _body(body: Any) -> tuple[bytes, str]:
    if body is None:
        return b"", ""
    if isinstance(body, bytes):
        return body, BYTES
    return jsontext.write(body), JSON
