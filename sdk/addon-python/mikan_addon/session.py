"""An addon's session with the panel: the handshake that changes the bootstrap mab_ for a token mat_,
its renewal before the token ends, and what the panel said of the installation meanwhile (spec §5.2,
§12.2).

run() makes every handshake, one at a time, so that ten requests refused at once cost one. The others
ask it through renew() and refresh() and wait. A refusal only the admin or the author can lift ends the
session, and the process of the addon with it."""

from __future__ import annotations

import asyncio
from collections import deque
from collections.abc import Sequence
from dataclasses import dataclass
from http import HTTPStatus

from . import jsontext
from .credentials import read_bootstrap
from .errors import AddonError, ApiError, NoAnswer, Refused
from .gen import contract
from .limiter import Limits
from .log import Journal
from .scope import News
from .secret import Secret
from .state import State, read_state
from .transport import BOOTSTRAP, JSON, Backoff, Http, Request

_PATH = "/api/v1/addon/session"
_HANDSHAKE_TIMEOUT = 15.0
# The panel's limit; one more gets 429.
_HANDSHAKES_PER_MINUTE = 6
# The least between a session and the next handshake.
_HANDSHAKE_GAP = 10.0
# The host waits a minute for the first handshake of a container.
_HANDSHAKE_PAUSE_MAX = 10.0
# How long a call waits for a new token before it gives up.
_RENEW_WAIT = 30.0
# The first handshake of a refresh may have begun before the change.
_REFRESH_TRIES = 2

# The pauses after bootstrap_invalid. The panel reads what the host started a moment later than the
# container runs, so the first refusals mean nothing yet.
_LATE_BOOTSTRAP = (1.0, 3.0, 6.0, 10.0, 15.0)

# The refusals nothing but the admin or the author lifts.
_FINAL = frozenset({"not_approved", "grant_suspended", "grant_digest", "api_unsupported", "protocol_removed", "wrong_listener"})


@dataclass(frozen=True, slots=True, kw_only=True)
class SessionConfig:
    """What the addon says of itself in the handshake, and where its bootstrap is."""

    sdk: str
    ref: str
    version: str
    bootstrap_file: str
    ui_bundle: str = ""  # contributes.ui.bundle, "" without pages
    features: Sequence[str] = contract.PANEL_FEATURES


class Session:
    """It works while run() does. news tells of each session and of the end."""

    def __init__(self, http: Http, config: SessionConfig, log: Journal, news: News) -> None:
        self.state: State | None = None  # None before the first handshake
        self.count = 0  # the sessions so far
        self.ended: Refused | None = None  # why there will be no other
        self.news = news
        self._http = http
        self._config = config
        self._log = log
        self._token: Secret | None = None
        self._stale: Secret | None = None  # the token renew() asked to replace
        self._renew_at = 0.0
        self._not_before = 0.0
        self._sent: deque[float] = deque(maxlen=_HANDSHAKES_PER_MINUTE)  # those the panel may have counted
        self._warned: set[str] = set()  # deprecations in the journal already

    @property
    def limits(self) -> Limits:
        return self.state.limits if self.state is not None else Limits()

    async def run(self) -> None:
        """Keeps the session until the panel refuses it for good."""
        loop = asyncio.get_running_loop()
        while await self._connect():
            # Two thirds of the token's life, unless the panel takes it for stale before.
            await self.news.until(lambda: self._stale is self._token or self.ended is not None, self._renew_at - loop.time())
            if self.ended is not None:
                return

    async def _connect(self) -> bool:
        """Makes handshakes until one succeeds, for as long as the panel is silent or the refusal may
        pass; False when it does not."""
        refusals = _Refusals()
        while self.ended is None:
            await self._pace()
            try:
                self._accept(await self._handshake())
                return True
            except Refused as err:
                self._end(err)
                return False
            except AddonError as err:
                pause = refusals.pause_after(err)
                if pause is None:
                    self._end(_final(err))
                    return False
                self._log.warning("the handshake failed: %s; again in %.1f s", err, pause)
            await asyncio.sleep(pause)
        return False

    async def _handshake(self) -> State:
        """One handshake with the bootstrap as the file has it now."""
        try:
            bootstrap = read_bootstrap(self._config.bootstrap_file)
        except AddonError as err:
            if self.state is not None:
                raise  # the file is being written anew
            raise Refused("bootstrap_invalid", str(err)) from None  # the addon is started wrong
        config = self._config
        said = {"sdk": config.sdk, "addon_api": list(contract.ADDON_API_VERSIONS), "ref": config.ref, "version": config.version, "features": list(config.features)}
        if config.ui_bundle:
            said["ui_bundle"] = config.ui_bundle
        request = Request(op="create-addon-session", method="POST", path=_PATH, body=jsontext.write(said), content_type=JSON, timeout=_HANDSHAKE_TIMEOUT)
        counted = True
        try:
            answer = await self._http.send(request, BOOTSTRAP, bootstrap)
        except NoAnswer as err:
            counted = not err.unsent
            raise
        finally:
            if counted:
                self._sent.append(asyncio.get_running_loop().time())
        try:
            said_back = jsontext.read(answer.body)
        except ValueError:
            said_back = None
        return read_state(said_back)

    async def _pace(self) -> None:
        """Waits until the panel takes one more handshake: not sooner than the gap after a session, nor
        the seventh of a minute."""
        at = self._not_before
        if len(self._sent) == _HANDSHAKES_PER_MINUTE:
            at = max(at, self._sent[0] + 60)
        await asyncio.sleep(max(at - asyncio.get_running_loop().time(), 0))

    def _accept(self, state: State) -> None:
        """Takes the session into use. The token before it lives on for the requests on their way: the
        panel keeps two."""
        now = asyncio.get_running_loop().time()
        renew_in = state.token_life * 2 / 3
        self.state, self._token = state, state.token
        self._renew_at, self._not_before = now + renew_in, now + min(_HANDSHAKE_GAP, renew_in)
        self.count += 1
        self._log.debug("session: addon %s epoch %d grant %d addon-api %s", state.iid, state.epoch, state.grant_rev, state.addon_api)
        for what, sunset in state.deprecations:
            if what not in self._warned:
                self._warned.add(what)
                self._log.warning("the addon uses %s, which the panel is going to drop after %s", what, sunset)
        self.news.tell()

    def _end(self, why: Refused) -> None:
        if self.ended is None:
            self.ended = why
            self.news.tell()

    def refused(self, refusal: ApiError) -> None:
        if refusal.code in _FINAL:
            self._end(_final(refusal))

    async def token(self) -> Secret:
        """The token in force, or the first one once it comes."""
        if self._token is None or self.ended is not None:
            await self._another()
        assert self._token is not None
        return self._token

    async def renew(self, used: Secret) -> None:
        """Whoever comes with a token that is not in force any more has the next one already: two
        sessions in a row put out a token under a waiting poll."""
        if self.ended is None and used is not self._token:
            return
        self._stale = used
        self.news.tell()
        await self._another()

    async def _another(self) -> None:
        """Waits for the next session, but not for a panel that is gone."""
        before = self.count
        came = await self.news.until(lambda: self.count != before or self.ended is not None, _RENEW_WAIT)
        if self.ended is not None:
            raise Refused(self.ended.code, self.ended.hint)
        if not came:
            raise NoAnswer("no session with the panel", unsent=True)

    async def refresh(self, rev: int) -> None:
        """Has the grant of the revision rev or a later one in state."""
        for _ in range(_REFRESH_TRIES):
            if self._token is None or self.state is None or self.state.grant_rev >= rev:
                return
            await self.renew(self._token)


class _Refusals:
    """What one connect has seen of failed handshakes."""

    def __init__(self) -> None:
        self._pauses = Backoff(_HANDSHAKE_PAUSE_MAX)
        self._late = iter(_LATE_BOOTSTRAP)
        self._stale = False  # the panel called the bootstrap stale once

    def pause_after(self, err: AddonError) -> float | None:
        """How long to wait before the next handshake, None when there is none."""
        if not isinstance(err, ApiError):
            return self._pauses.next()
        if err.code in _FINAL:
            return None
        if err.code == "epoch_stale":
            # mikan addon rotate writes the bootstrap of the new epoch into the same file.
            again, self._stale = not self._stale, True
            return _LATE_BOOTSTRAP[0] if again else None
        if err.temporary:
            return max(self._pauses.next(), err.retry_after)
        return next(self._late, None)


def _final(err: AddonError) -> Refused:
    if not isinstance(err, ApiError):
        return Refused("failed", str(err))
    try:
        return Refused(err.code or HTTPStatus(err.status).phrase, err.hint)
    except ValueError:
        return Refused(str(err.status), err.hint)
