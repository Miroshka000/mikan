"""The requests of the SDK to the panel over HTTP: straight to the addon listener and never through a
proxy, with a token of the session, within the rate the handshake gave, and again after a break when a
repeat is harmless. No error carries the address of the panel, a credential or a body."""

from __future__ import annotations

import asyncio
import re
from collections.abc import Mapping
from dataclasses import dataclass, field
from typing import Protocol

import httpx2

from . import jsontext
from .errors import AddonError, ApiError, BadAnswer, Detail, NoAnswer
from .gen import contract
from .limiter import Limiter, Limits
from .secret import Secret

# A page of the KV alone carries a mebibyte of values, and a cut answer would be no JSON.
_ANSWER_MAX = 16 << 20
# net/fetch answers in up to 30 seconds.
_ATTEMPT_TIMEOUT = 60.0
_CONNECT_TIMEOUT = 5.0
_KEPT_CONNECTIONS = 16
_KEPT_FOR = 90.0

_BACKOFF_FIRST = 0.5
# Past it the caller decides whether to go again.
_RETRY_WAIT_MAX = 10.0
_RETRY_AFTER_MAX = 7 * 24 * 3600
_ATTEMPTS = 5
UNTIL_DEADLINE = -1

# net/fetch, of which the panel takes contract.NET_FETCH_CONCURRENT at once.
_FETCH = "fetch-addon-net"
_PAYMENT_UNAVAILABLE = "payment_unavailable"

# The token an attempt had, the one that came meanwhile, and the one it asked for itself.
_TOKENS_PER_ATTEMPT = 3

RATE_PROTOCOL = "protocol"  # of the protocol itself: a poll, an answer, an ack
_RATE_READ = "read"  # changes nothing in the panel, such as net/fetch

BOOTSTRAP = "Bootstrap"
_BEARER = "Bearer"

JSON = "application/json"
BYTES = "application/octet-stream"

# The detail of a refusal without a code is a sentence.
CODES = re.compile(contract.CODE_PATTERN)


@dataclass(frozen=True, slots=True, kw_only=True)
class Request:
    """A request to the panel. path is escaped and carries the query."""

    op: str  # operationId
    method: str
    path: str
    headers: Mapping[str, str] = field(default_factory=dict)
    body: bytes = b""
    content_type: str = ""
    rate: str = ""
    repeat: bool = False  # it may go again after a break or a 5xx
    attempts: int = _ATTEMPTS  # UNTIL_DEADLINE without a bound
    timeout: float = _ATTEMPT_TIMEOUT  # of one attempt

    @property
    def mutates(self) -> bool:
        return self.rate not in (RATE_PROTOCOL, _RATE_READ) and self.method not in ("GET", "HEAD")


@dataclass(frozen=True, slots=True)
class Response:
    """A 2xx answer, read whole."""

    status: int
    headers: httpx2.Headers
    body: bytes


class Tokens(Protocol):
    """What a request needs of the session with the panel."""

    async def token(self) -> Secret:
        """The token in force, once there is one."""

    async def renew(self, used: Secret) -> None:
        """Has another token than used in force, or raises why there is none."""

    def refused(self, refusal: ApiError) -> None:
        """Tells of a refusal that may end the session, such as a suspended grant."""

    @property
    def limits(self) -> Limits: ...


def passes(status: int, code: str) -> bool:
    """Whether the same request may be spared a refusal later without a change by the author or the
    admin: what the contract says of the code, and of a refusal without a known one its status. A 403
    never passes: budget_exhausted comes with it for a cap only the admin raises."""
    if status == 403:
        return False
    if code in contract.CODES:
        return contract.CODES[code]
    return status in (408, 425, 429) or status >= 500


class Backoff:
    """A pause that doubles from half a second to longest."""

    def __init__(self, longest: float) -> None:
        self.longest = longest
        self._next = _BACKOFF_FIRST

    def next(self) -> float:
        pause = min(self._next, self.longest)
        self._next = 2 * pause
        return pause

    def reset(self) -> None:
        self._next = _BACKOFF_FIRST


class Http:
    """Sends one request to the addon listener. It goes by the transport of httpx2 and not by its
    client, which would write the address of each request into the journal."""

    def __init__(self, address: str, network: httpx2.AsyncBaseTransport | None = None) -> None:
        base = address.strip().rstrip("/")
        if "://" not in base:
            base = "http://" + base
        try:
            url = httpx2.URL(base)
        except (httpx2.InvalidURL, TypeError):
            url = None
        if url is None or not url.host or url.scheme not in ("http", "https"):
            raise AddonError("the address of the panel (MIKAN_API) is not host:port nor an http URL")
        self._base = base
        self._host = url.netloc.decode()
        limits = httpx2.Limits(max_connections=None, max_keepalive_connections=_KEPT_CONNECTIONS, keepalive_expiry=_KEPT_FOR)
        # No environment: the egress proxy refuses the panel's address.
        self._network = network or httpx2.AsyncHTTPTransport(trust_env=False, limits=limits)

    async def close(self) -> None:
        await self._network.aclose()

    async def send(self, request: Request, scheme: str, credential: Secret) -> Response:
        """One attempt. It raises ApiError, NoAnswer or BadAnswer."""
        try:
            async with asyncio.timeout(request.timeout):
                return await self._send(request, scheme, credential)
        except TimeoutError:
            broken = NoAnswer("timeout")
        except (httpx2.RequestError, OSError) as err:
            broken = _broken(err)
        # Raised here, the error does not lead to that of httpx2, which holds the request.
        raise broken

    async def _send(self, request: Request, scheme: str, credential: Secret) -> Response:
        headers = {"Host": self._host, "Accept": JSON, **request.headers, "Authorization": f"{scheme} {credential.reveal()}"}
        if request.content_type:
            headers["Content-Type"] = request.content_type
        if request.body or request.method not in ("GET", "HEAD", "DELETE"):
            headers["Content-Length"] = str(len(request.body))
        answer = await self._network.handle_async_request(
            httpx2.Request(
                request.method,
                self._base + request.path,
                headers=headers,
                stream=httpx2.ByteStream(request.body),
                extensions={"timeout": {"connect": _CONNECT_TIMEOUT}},
            )
        )
        try:
            body = await _read(answer)
        finally:
            await answer.aclose()
        if not 200 <= answer.status_code < 300:
            raise _refusal(request.op, answer.status_code, answer.headers, body)
        return Response(answer.status_code, answer.headers, body)


async def _read(answer: httpx2.Response) -> bytes:
    body = bytearray()
    async for part in answer.stream:
        body += part
        if len(body) > _ANSWER_MAX:
            raise BadAnswer(f"the panel's answer is over {_ANSWER_MAX >> 20} MiB")
    return bytes(body)


def _broken(err: Exception) -> NoAnswer:
    if isinstance(err, (httpx2.ConnectError, httpx2.ConnectTimeout)):
        return NoAnswer("no connection", unsent=True)
    if isinstance(err, httpx2.TimeoutException):
        return NoAnswer("timeout")
    if isinstance(err, httpx2.RemoteProtocolError):
        return NoAnswer("the answer is cut")
    return NoAnswer("the connection broke")


def _refusal(op: str, status: int, headers: httpx2.Headers, body: bytes) -> ApiError:
    """Reads a refusal, whether or not its body is a problem: something between the addon and the
    panel may have answered."""
    try:
        said = jsontext.fields(jsontext.read(body))
    except ValueError:
        said = {}
    code = jsontext.text(said.get("detail"))
    if not CODES.fullmatch(code):
        code = ""
    listed = said.get("errors")
    return ApiError(
        op=op,
        status=status,
        code=code,
        title=jsontext.text(said.get("title")),
        hint=jsontext.text(said.get("hint")),
        errors=tuple(_detail(one) for one in listed) if isinstance(listed, list) else (),
        retry_after=_retry_after(headers),
        temporary=passes(status, code),
    )


def _detail(value: object) -> Detail:
    said = jsontext.fields(value)
    return Detail(location=jsontext.text(said.get("location")), message=jsontext.text(said.get("message")), value=said.get("value"))


def _retry_after(headers: httpx2.Headers) -> float:
    """The seconds of Retry-After, the only form the panel sends."""
    seconds = headers.get("Retry-After", "")
    if not re.fullmatch(r"[0-9]{1,18}", seconds):
        return 0
    return min(int(seconds), _RETRY_AFTER_MAX)


class Transport:
    """Sends the requests of an addon with the tokens and within the rate of its session."""

    def __init__(self, http: Http, tokens: Tokens) -> None:
        self._http = http
        self._tokens = tokens
        self._limiter = Limiter()
        self._fetches = asyncio.Semaphore(contract.NET_FETCH_CONCURRENT)

    async def send(self, request: Request, until: float | None = None) -> Response:
        """Sends the request and repeats it as it allows, unless the repeat would come after until, a
        time of the loop's clock."""
        if request.op != _FETCH:
            return await self._send(request, until)
        async with self._fetches:
            return await self._send(request, until)

    async def _send(self, request: Request, until: float | None) -> Response:
        pauses = Backoff(_RETRY_WAIT_MAX)
        attempt = 1
        while True:
            try:
                return await self._attempt(request)
            except (ApiError, NoAnswer) as err:
                if isinstance(err, ApiError):
                    err.attempt = attempt
                pause = _pause_before(request, err, attempt, until, pauses)
                if pause is None:
                    raise
            await asyncio.sleep(pause)
            attempt += 1

    async def _attempt(self, request: Request) -> Response:
        """One attempt with a token the panel takes: a refused token means that the request was not
        looked at, so whatever it is, it goes again with the next one."""
        for left in reversed(range(_TOKENS_PER_ATTEMPT)):
            token = await self._tokens.token()
            await self._limiter.wait(self._tokens.limits, protocol=request.rate == RATE_PROTOCOL, mutates=request.mutates)
            try:
                return await self._http.send(request, _BEARER, token)
            except ApiError as refusal:
                if not _stale_token(refusal):
                    self._tokens.refused(refusal)
                    raise
                if not left:
                    raise
            await self._tokens.renew(token)
        raise AssertionError("the last attempt returns or raises")


def _pause_before(request: Request, err: ApiError | NoAnswer, attempt: int, until: float | None, pauses: Backoff) -> float | None:
    """How long to wait before the request goes again after err, None when it does not."""
    if (request.attempts != UNTIL_DEADLINE and attempt >= request.attempts) or not _may_repeat(request, err):
        return None
    pause = pauses.next()
    if isinstance(err, ApiError):
        pause = max(pause, err.retry_after)
    if pause > _RETRY_WAIT_MAX or (until is not None and asyncio.get_running_loop().time() + pause > until):
        return None
    return pause


def _may_repeat(request: Request, err: ApiError | NoAnswer) -> bool:
    """What the panel refused by its rate it has not done, so that goes for every request; after a
    break or a 5xx it may have acted, and only a request harmless to repeat goes again. A payment
    provider that did not answer the panel is not asked again at once: each time would be one more
    payment of the panel and one more invoice of the provider."""
    if isinstance(err, ApiError):
        if err.code == _PAYMENT_UNAVAILABLE:
            return False
        return err.status == 429 or (request.repeat and err.temporary)
    return request.repeat


def _stale_token(refusal: ApiError) -> bool:
    """Whether the panel refused the token rather than the request."""
    if refusal.code in ("unauthorized", "token_expired", "epoch_stale"):
        return True
    return refusal.status == 401 and not refusal.code
