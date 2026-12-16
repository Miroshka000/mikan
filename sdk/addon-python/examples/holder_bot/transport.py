"""HTTP with urllib: straight to the panel, through the egress proxy to anything else (see the addons-v3/proxy docs)."""

import urllib.error
import urllib.request
from dataclasses import dataclass, field

from problems import TransportError

# The panel's limit for a body (see the addons-v3/runtime docs); a larger answer is a bug, not data.
MAX_BODY_BYTES = 1 << 20


@dataclass
class Response:
    status: int
    body: bytes
    headers: dict = field(default_factory=dict)


@dataclass
class Request:
    method: str
    url: str
    headers: dict
    body: bytes | None
    timeout: float
    via_egress: bool = False


class HttpTransport:
    def __init__(self, egress_proxy: str):
        # The panel listens on the bridge gateway, and the egress proxy refuses the panel's
        # addresses, so panel calls must never go through it: an empty ProxyHandler turns
        # off urllib's reading of HTTPS_PROXY and NO_PROXY for them.
        self._direct = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        # Outside hosts have no DNS in the container: the proxy resolves them on CONNECT,
        # so without a proxy such a call fails instead of leaking (see the addons-v3/proxy docs).
        proxies = {"https": egress_proxy} if egress_proxy else {}
        self._egress = urllib.request.build_opener(urllib.request.ProxyHandler(proxies))

    def send(self, request: Request) -> Response:
        opener = self._egress if request.via_egress else self._direct
        raw = urllib.request.Request(request.url, data=request.body,
                                     headers=request.headers, method=request.method)
        try:
            with opener.open(raw, timeout=request.timeout) as answer:
                return Response(answer.status, _read_capped(answer), dict(answer.headers))
        except urllib.error.HTTPError as answer:
            with answer:
                return Response(answer.code, _read_capped(answer), dict(answer.headers))
        except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
            raise TransportError(f"{request.method} {_safe_target(request.url)}: {error}") from None


def _read_capped(answer) -> bytes:
    body = answer.read(MAX_BODY_BYTES + 1)
    if len(body) > MAX_BODY_BYTES:
        raise TransportError("answer is larger than 1 MiB")
    return body


def _safe_target(url: str) -> str:
    # The Bot API path carries the bot token: never put it into a message.
    head, marker, _ = url.partition("/bot")
    return head + ("/bot***" if marker else "")
