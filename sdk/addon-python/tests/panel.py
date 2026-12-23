"""The panel of a scenario of testdata/addons-v3/sdk, as the network of the SDK: no socket is opened, so a
case runs on the clock of the test. README.md beside the scenarios says how to read one, and
sdk/addon-go/internal/sdktest what each field is."""

from __future__ import annotations

import asyncio
import json
from pathlib import Path
from typing import Any

import httpx2

from mikan_addon.gen import contract
from mikan_addon.scope import News

ROOT = Path(__file__).resolve().parents[3]
SCENARIOS = ROOT / "testdata" / "addons-v3" / "sdk"
ADDRESS = "10.77.0.1:9443"

_SESSION = "/api/v1/addon/session"
_POLL = "/api/v1/addon/inbox/poll"
_STATUS = "/api/v1/addon/status"
# Asked by an SDK before the first handler, whatever the case is about.
_SETTINGS = "/api/v1/addon/settings"


def cases() -> list[tuple[str, dict[str, Any]]]:
    return [(f"{file.stem}/{case['name']}", case) for file in sorted(SCENARIOS.glob("*.json")) for case in json.loads(file.read_text("utf-8"))["cases"]]


class Asked:
    """A request the SDK, or the application of the pages, got."""

    def __init__(self, method: str, path: str, headers: httpx2.Headers, raw: bytes) -> None:
        self.method, self.path, self.headers, self.raw = method, path, headers, raw
        try:
            self.body = json.loads(raw)
        except ValueError:  # an archive is no JSON
            self.body = None

    def fits(self, want: dict[str, Any]) -> bool:
        if (self.method, self.path) != (want["method"], want["path"]):
            return False
        for name, value in want.get("headers", {}).items():
            got = self.headers.get(name)
            if value is None or got is None:
                if got is not value:
                    return False
            elif not (got.startswith(value[:-1]) if value.endswith("*") else got == value):
                return False
        body = want.get("body")
        return self.raw.decode() == body if isinstance(body, str) else body is None or _includes(self.body, body)


def _includes(got: Any, want: Any) -> bool:
    """Whether got has everything of want: the fields of objects, lists and values as they are."""
    if not isinstance(want, dict):
        return type(got) is type(want) and got == want
    return isinstance(got, dict) and all(name in got and _includes(got[name], value) for name, value in want.items())


class Panel(httpx2.AsyncBaseTransport):
    def __init__(self, case: dict[str, Any], bootstrap: Path) -> None:
        self._case = case
        self._steps = case.get("steps", [])
        self._bootstrap = bootstrap
        self._served = [0] * len(self._steps)
        self._ids: set[str] = set()  # steps served whole
        self._moved = News()
        self._faults: list[str] = []
        self._pending = self.sessions = self._rotated = 0
        self._revoked = False  # a step with revokes is served
        self._rotate()

    def _rotate(self) -> None:
        self._rotated += 1
        self._bootstrap.write_text(f"mab_test_{self._rotated}\n")

    def _left(self) -> list[str]:
        return [
            f"step {i + 1} {step['expect']['method']} {step['expect']['path']}"
            for i, step in enumerate(self._steps)
            if self._served[i] < step.get("times", 1)
        ]

    async def done(self) -> None:
        """Waits until every step is served."""
        await self._moved.until(lambda: not self._left())

    def faults(self) -> list[str]:
        """What went otherwise than the case says."""
        faults = self._faults + [f"never asked: {step}" for step in self._left()]
        want = self._case.get("want", {}).get("sessions", 0)
        if want and self.sessions != want:
            faults.append(f"{self.sessions} handshakes, want {want}")
        return faults

    async def handle_async_request(self, request: httpx2.Request) -> httpx2.Response:
        asked = Asked(request.method, request.url.raw_path.decode(), request.headers, await request.aread())
        if str(request.url.netloc.decode()) != ADDRESS:
            self._faults.append(f"a request to {request.url}")
        reply = await self._answer(asked)
        if reply.get("broken"):
            raise httpx2.RemoteProtocolError("cut", request=request)
        body = reply.get("body")
        headers = dict(reply.get("headers", {}))
        if body is None:
            raw = b""
        elif isinstance(body, str):  # as it is, JSON or not
            raw = body.encode()
        else:
            raw = json.dumps(body).encode()
            headers = {"Content-Type": "application/json", **headers}
        return httpx2.Response(reply.get("status") or 200, headers=headers, stream=httpx2.ByteStream(raw))

    async def _answer(self, asked: Asked) -> dict[str, Any]:
        if self._revoked:
            return {"status": 401, "body": {"status": 401, "detail": "unauthorized"}}
        if asked.path == _POLL:
            return await self._poll(asked)
        if asked.path == _SESSION:
            self.sessions += 1
        at = self._match(asked)
        if at is not None:
            self._served[at] += 1
            return await self._serve(at, asked)
        if asked.path == _SESSION:
            return self._session({})
        if asked.path == _STATUS and asked.body["status"] == "ok":
            return {"status": 204}
        if asked.path == _SETTINGS:
            return {"body": {"values": {}, "secrets": {}, "rev": 0, "verified": "unchecked"}}
        self._faults.append(f"unexpected {asked.method} {asked.path} {asked.headers} {asked.raw!r}")
        return {"status": 418}

    async def _poll(self, asked: Asked) -> dict[str, Any]:
        """Holds a poll until a step has something for it or its wait is over."""
        self._pending += 1
        if self._pending > contract.PENDING_POLLS_MAX:
            self._faults.append("more polls wait than the panel lets")
        try:
            return await self._held(asked, _now() + asked.body["wait_ms"] / 1000)
        finally:
            self._pending -= 1

    async def _held(self, asked: Asked, over: float) -> dict[str, Any]:
        while True:
            at, until = self._match(asked), over
            if at is not None:
                step = self._steps[at]
                early = step.get("at_ms", [0])[0] / 1000
                if early <= _now() and step.get("after", "") in self._ids | {""}:
                    # Counted before anything waits: two polls at once must not both get the step.
                    self._served[at] += 1
                    return await self._serve(at, asked)
                if early > _now():
                    until = min(over, early)
            if not await self._woken(until) and until == over:
                return {"body": {"items": []}}

    async def _woken(self, until: float) -> bool:
        try:
            async with asyncio.timeout_at(until):
                await self._moved.wait()
        except TimeoutError:
            return False
        return True

    def _match(self, asked: Asked) -> int | None:
        """The first step not served yet that the request is."""
        return next((i for i, step in enumerate(self._steps) if self._served[i] < step.get("times", 1) and asked.fits(step["expect"])), None)

    async def _serve(self, at: int, asked: Asked) -> dict[str, Any]:
        step = self._steps[at]
        after, bounds = step.get("after"), step.get("at_ms")
        if after and after not in self._ids:
            self._faults.append(f"step {at + 1} came before {after}")
        if bounds and not bounds[0] - 1 <= _now() * 1000 <= bounds[1] + 1:
            self._faults.append(f"step {at + 1} came at {_now():.3f} s, want {bounds} ms")
        await asyncio.sleep(step.get("after_ms", 0) / 1000)
        if step.get("rotate"):
            self._rotate()
        self._revoked = self._revoked or step.get("revokes", False)
        if self._served[at] == step.get("times", 1) and "id" in step:
            self._ids.add(step["id"])
        self._moved.tell()
        reply = step.get("reply", {})
        if asked.path == _SESSION and not reply.get("status") and not reply.get("broken"):
            return self._session(reply)
        return reply

    def _session(self, reply: dict[str, Any]) -> dict[str, Any]:
        """The usual answer to a handshake with the case's own fields over it and those of the step over
        both."""
        body = {
            "token": f"mat_test_{self.sessions}",
            "expires_in": 900,
            "addon_api": "3.0",
            "addon": {"iid": "referrals", "ref": "acme/referrals", "version": "1.4.0", "epoch": 7},
            "features": ["inbox.batch"],
            "grant": {"rev": 7, "state": "active", "scopes": [], "contacts": {"window_days": 180}, "denied_optional": [], "inactive": []},
            "limits": {"rps": 20, "mutations": 5},
            "inbox": {"lanes": ["control"], "max_wait_ms": 25000},
            "deprecations": [],
        }
        return {"status": 200, "body": {**body, **self._case.get("session", {}), **(reply.get("body") or {})}}


def _now() -> float:
    return asyncio.get_running_loop().time()
