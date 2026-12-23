"""The calls of the addon's pages (ui.rpc) for a web framework: an HTTP request of a call, an ASGI
application called with it, and its answer as the answer to the item (spec §8.6, §12.6).

The page is in the browser of an admin, so its path is not to be trusted: it must not reach what the
relay serves under /mikan/, however it is spelled."""

from __future__ import annotations

import asyncio
import re
from collections.abc import Awaitable, Callable, Mapping, MutableMapping
from dataclasses import dataclass, field
from typing import Any
from urllib.parse import unquote_to_bytes

from . import jsontext
from .client import is_json
from .errors import AddonError, Fail
from .gen import contract
from .transport import CODES, passes

AsgiApp = Callable[[MutableMapping[str, Any], Callable[[], Awaitable[Any]], Callable[[Any], Awaitable[None]]], Awaitable[None]]

# Starts the work of the application, which may outlive the call.
Start = Callable[[Callable[[], Awaitable[None]]], "asyncio.Task[None]"]

# Where the application finds the Ctx of the call: request.scope["mikan"] in Starlette and FastAPI.
SCOPE_KEY = "mikan"

# The method of a call that is a request itself: panel.fetch() sends it.
_METHOD_HTTP = "http"
_PATH_MAX = 1024
# The first segment of the relay's own paths.
_RESERVED = "mikan"

_CALL_NAMES = re.compile(r"[A-Za-z0-9_.-]{1,64}")
_HTTP_METHODS = frozenset({"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"})
_VISIBLE = re.compile(r"[!-~]+")
# One router decodes them before it routes, and another does not.
_AMBIGUOUS = re.compile(r"%(?:2f|5c|2e|3b|25)", re.IGNORECASE)
_BAD_ESCAPE = re.compile(r"%(?![0-9A-Fa-f]{2})")


@dataclass(frozen=True, slots=True, kw_only=True)
class Caller:
    """The admin, or an operator of the support, who has a page of the addon open."""

    page: str  # by its id in the manifest
    admin_ref: str  # his handle in this installation
    role: str  # owner or support today
    lang: str  # of the admin panel, ru or en


@dataclass(frozen=True, slots=True, kw_only=True)
class PageRequest:
    """The request of a call. target is the path with its query."""

    method: str
    target: str
    body: bytes


def caller_of(ctx: Mapping[str, Any]) -> Caller:
    """Who calls, by the panel's word."""
    said = jsontext.fields(ctx.get("caller"))
    return Caller(
        page=jsontext.text(ctx.get("page")),
        admin_ref=jsontext.text(said.get("admin_ref")),
        role=jsontext.text(said.get("role")),
        lang=jsontext.text(said.get("lang")),
    )


def request_of(body: Any) -> PageRequest:
    """The request the call spells out when its method is http, or else POST /<method> with the params
    as its body."""
    call = jsontext.fields(body)
    name, params = jsontext.text(call.get("method")), call.get("params")
    if not _CALL_NAMES.fullmatch(name):
        raise _refused("the call is not a method with its params")
    method, target, sent, there = "POST", f"/{name}", params, "params" in call
    if name == _METHOD_HTTP:
        asked = jsontext.fields(params)
        method, target = jsontext.text(asked.get("method")), jsontext.text(asked.get("path"))
        sent, there = asked.get("body"), "body" in asked
    if method not in _HTTP_METHODS:
        raise _refused("the HTTP method is not one a page may use")
    if not _safe(target):
        raise _refused("the path is not one a page may ask for")
    return PageRequest(method=method, target=target, body=jsontext.write(sent) if there else b"")


def _refused(reason: str) -> Fail:
    return Fail("bad_request", reason=f"ui.rpc: {reason}")


def _safe(target: str) -> bool:
    """Whether every router reads the path the same: visible ASCII from one slash, with no dot segments,
    no parameters of a segment (;x=1), which Java's servers cut off before they route, no escaped slash,
    backslash, dot, semicolon or percent, and not the relay's own. A query may follow it."""
    if len(target) > _PATH_MAX or not _VISIBLE.fullmatch(target) or "\\" in target or "#" in target:
        return False
    path = target.partition("?")[0]
    if not path.startswith("/") or path.startswith("//") or ";" in path or _AMBIGUOUS.search(path) or _BAD_ESCAPE.search(path):
        return False
    decoded = unquote_to_bytes(path)
    if any(byte < 0x20 or byte == 0x7F for byte in decoded):
        return False
    segments = decoded[1:].decode(errors="replace").split("/")
    # Some routers fold the case of a path.
    return "." not in segments and ".." not in segments and segments[0].strip().casefold() != _RESERVED


async def call_app(app: AsgiApp, request: PageRequest, caller: Caller, ctx: Any, start: Start) -> Any:
    """Has the application serve the request, and gives the result of the call as soon as its answer is
    whole. What the application does after that, such as a BackgroundTask of Starlette, goes on by
    itself. It gets no lifespan: what the application opens there is to be opened before the addon
    runs."""
    answer = _Answer()
    exchange = _Exchange(request.body, answer)
    serving = start(lambda: app(_scope(request, caller, ctx), exchange.receive, exchange.send))
    over = asyncio.ensure_future(exchange.over.wait())
    try:
        await asyncio.wait({serving, over}, return_when=asyncio.FIRST_COMPLETED)
    finally:
        over.cancel()
        if exchange.over.is_set():
            serving.add_done_callback(lambda ended: _tell_failure(ended, ctx))
        elif not serving.done():  # the time of the call is over
            serving.cancel()
            await asyncio.wait({serving})
    if not exchange.over.is_set():
        await serving  # it has ended: its error is the call's
    if not answer.status:
        raise AddonError("the application of the pages has not answered")
    return _result(answer)


def _tell_failure(ended: asyncio.Task[None], ctx: Any) -> None:
    if not ended.cancelled() and (err := ended.exception()) is not None:
        ctx.log.error("the application of the pages failed after its answer", exc_info=err)


def _scope(request: PageRequest, caller: Caller, ctx: Any) -> dict[str, Any]:
    path, _, query = request.target.partition("?")
    # The context goes by headers a page cannot set.
    headers = {"Mikan-Page": caller.page, "Mikan-Admin-Ref": caller.admin_ref, "Mikan-Role": caller.role, "Accept-Language": caller.lang}
    if request.body:
        headers["Content-Type"] = "application/json"
        headers["Content-Length"] = str(len(request.body))
    return {
        "type": "http",
        "asgi": {"version": "3.0", "spec_version": "2.3"},
        "http_version": "1.1",
        "method": request.method,
        "scheme": "http",
        "path": unquote_to_bytes(path).decode(errors="replace"),
        "raw_path": path.encode(),
        "query_string": query.encode(),
        "root_path": "",
        "headers": [(name.lower().encode(), value.encode()) for name, value in headers.items() if value],
        "client": None,
        "server": None,
        SCOPE_KEY: ctx,
    }


@dataclass(slots=True)
class _Answer:
    status: int = 0
    kind: str = ""  # the media type without its parameters
    body: bytearray = field(default_factory=bytearray)


class _Exchange:
    """The two ends of ASGI for one request."""

    def __init__(self, body: bytes, answer: _Answer) -> None:
        self._body: bytes | None = body
        self._answer = answer
        self.over = asyncio.Event()  # the answer is whole

    async def receive(self) -> dict[str, Any]:
        if self._body is None:
            # A framework that streams its answer stops at the first word of a client gone.
            await self.over.wait()
            return {"type": "http.disconnect"}
        body, self._body = self._body, None
        return {"type": "http.request", "body": body, "more_body": False}

    async def send(self, message: Mapping[str, Any]) -> None:
        if message["type"] == "http.response.start":
            self._answer.status = message["status"]
            for name, value in message.get("headers", ()):
                if bytes(name).lower() == b"content-type":
                    self._answer.kind = bytes(value).decode("latin-1").partition(";")[0].strip().lower()
        elif message["type"] == "http.response.body":
            self._answer.body += message.get("body", b"")
            if len(self._answer.body) > contract.ANSWER_BODY_MAX:
                raise Fail("result_too_large", reason="the answer of the pages' application is over the limit of the panel")
            if not message.get("more_body", False):
                self.over.set()


def _result(answer: _Answer) -> Any:
    """A 2xx is the result: its body when that is JSON, or else as a string, {} without one. Any other
    status is a Fail with the code of the body."""
    if not 200 <= answer.status < 300:
        raise _failure(answer)
    if not answer.body:
        return {}
    says = is_json(answer.kind)
    if says or not answer.kind:
        try:
            return jsontext.read(bytes(answer.body))
        except ValueError:
            pass
    if not says:
        try:
            return answer.body.decode()
        except UnicodeDecodeError:
            pass
    raise Fail("bad_result", reason=f"the application answered {answer.status} with a body that is neither JSON nor text")


def _failure(answer: _Answer) -> Fail:
    """Reads {code, retry}, {error: {code, retry}} or a problem of RFC 9457 with a code for its detail,
    as the panel's own refusals are. A body without a code gives http_<status>."""
    try:
        said = jsontext.fields(jsontext.read(bytes(answer.body)))
    except ValueError:  # a page of HTML has no code either
        said = {}
    inner = jsontext.fields(said.get("error"))
    given = (jsontext.text(one) for one in (said.get("code"), inner.get("code"), said.get("detail")))
    code = next((one for one in given if CODES.fullmatch(one)), "")
    retry = next((one for one in (said.get("retry"), inner.get("retry")) if isinstance(one, bool)), passes(answer.status, code))
    return Fail(code or f"http_{answer.status}", retry=retry, reason=f"the application answered {answer.status}")
