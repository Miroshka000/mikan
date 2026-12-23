"""The secrets of the manifest as a handler uses them: the panel puts them into a request or compares a
signature with them, and their values stay with it (spec §10)."""

from __future__ import annotations

import asyncio
import base64
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from . import jsontext
from .client import Calls
from .errors import BadAnswer
from .gen.api import OPERATIONS, Call
from .secret import Secret

_FETCH = OPERATIONS["fetch-addon-net"]
_VERIFY = OPERATIONS["verify-addon-secret"]
_HMAC = OPERATIONS["hmac-addon-secret"]
_VALUE = OPERATIONS["get-addon-secret"]

# The longest the panel waits for a host (egress.yaml, net_fetch).
_FETCH_MAX = 30.0
# What a fetch leaves of the handler's time for the panel's answer to arrive.
_WAY_BACK = 0.5

_HEX = re.compile(r"[0-9a-fA-F]+")


@dataclass(frozen=True, slots=True, kw_only=True)
class FetchAnswer:
    """What the host answered, whatever its status."""

    status: int
    headers: Mapping[str, Sequence[str]]  # the names in lower case
    body: bytes

    def text(self) -> str:
        return self.body.decode(errors="replace")

    def json(self) -> Any:
        """The body read as JSON; ValueError when it is none."""
        return jsontext.read(self.body)


class Secrets:
    """The secrets by their names in the manifest. While a handler checks what the admin is about to
    save, fetch() and verify() take the values he has just entered."""

    def __init__(self, calls: Calls, deadline: float | None = None) -> None:
        self._calls = calls
        self._deadline = deadline  # of the handler, by the loop's clock

    async def fetch(
        self,
        method: str,
        url: str,
        *,
        secrets: Sequence[str] = (),
        headers: Mapping[str, str] | None = None,
        json: Any = None,
        body: bytes | str | None = None,
    ) -> FetchAnswer:
        """Has the panel send a request to a host of the manifest's egress with the secrets named, each
        in the place its inject says. A redirect is an answer too: the panel follows none. The values of
        the secrets are cut out of it. An ApiError is of the panel, such as egress_denied, secret_unset
        with the secret's name in errors[0].message, or fetch_timeout.

        The panel waits for the host for as long as the handler has, 30 seconds at most. It never
        repeats a request, and neither does fetch()."""
        sent = dict(headers or {})
        if json is not None:
            if body is not None:
                raise ValueError("a request has a body or json")
            body = jsontext.write(json)
            if not any(name.lower() == "content-type" for name in sent):
                sent["Content-Type"] = "application/json"
        asked: dict[str, Any] = {"method": method, "url": url, **_body(body)}
        if sent:
            asked["headers"] = sent
        if secrets:
            asked["secrets"] = [secrets] if isinstance(secrets, str) else list(secrets)
        if self._deadline is not None:
            left = self._deadline - _WAY_BACK - asyncio.get_running_loop().time()
            asked["timeout_ms"] = max(round(min(left, _FETCH_MAX) * 1000), 1)
        said = jsontext.fields(await self._calls.json(Call(op=_FETCH, body=asked)))
        encoded = said.get("body_base64")
        return FetchAnswer(
            status=jsontext.whole(said.get("status")),
            headers={name.lower(): values for name, values in jsontext.fields(said.get("headers")).items()},
            body=base64.b64decode(encoded) if encoded else jsontext.text(said.get("body")).encode(),
        )

    async def verify(self, name: str, alg: str, data: bytes | str, mac: str = "") -> bool:
        """Checks the signature mac of data by a secret, without its value: a partner's webhook, for
        one. alg is hmac-sha256, hmac-sha1, hmac-sha512 or another the panel knows; mac is in hex or
        base64. The alg equal compares data with the secret itself, and has no mac. After ten signatures
        that did not fit in an hour the panel refuses with rate_limited."""
        body = _signed(alg, data)
        if mac:
            body["mac"] = mac
            # The base64 of a digest ends with =, as no digest is of a multiple of three bytes.
            if not _HEX.fullmatch(mac):
                body["mac_encoding"] = "base64"
        said = await self._calls.json(Call(op=_VERIFY, path=(name,), body=body))
        return jsontext.fields(said).get("valid") is True

    async def sign(self, name: str, alg: str, data: bytes | str) -> str:
        """Signs data by a secret with delivery: value and gives the signature in hex. alg is one of the
        hmac of verify()."""
        said = await self._calls.json(Call(op=_HMAC, path=(name,), body=_signed(alg, data)))
        return _given(said, "mac")

    async def value(self, name: str) -> Secret:
        """Reads a secret with delivery: value, for a protocol the panel cannot put it into. The panel
        writes into its journal that the addon has read it."""
        return Secret(_given(await self._calls.json(Call(op=_VALUE, path=(name,))), "value"))


def _given(said: Any, name: str) -> str:
    value = jsontext.text(jsontext.fields(said).get(name))
    if not value:
        raise BadAnswer(f"the panel's answer has no {name}")
    return value


def _signed(alg: str, data: bytes | str) -> dict[str, Any]:
    raw = data.encode() if isinstance(data, str) else data
    return {"alg": alg, "data_base64": base64.b64encode(raw).decode()}


def _body(body: bytes | str | None) -> dict[str, str]:
    if not body:
        return {}
    if isinstance(body, str):
        return {"body": body}
    try:
        return {"body": body.decode()}
    except UnicodeDecodeError:
        return {"body_base64": base64.b64encode(body).decode()}
