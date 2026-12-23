"""What the last handshake said of the installation."""

from __future__ import annotations

import re
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from .errors import BadAnswer
from .gen import contract
from .jsontext import fields, text, whole
from .limiter import Limits
from .secret import Secret

# The panel gives 15 minutes.
_TOKEN_LIFE_MAX = 24 * 3600


@dataclass(frozen=True, slots=True)
class State:
    """It is never changed in place."""

    token: Secret
    token_life: float  # seconds
    addon_api: str  # the newest minor both sides speak
    iid: str
    epoch: int
    features: frozenset[str]
    grant_rev: int
    scopes: tuple[tuple[str, str], ...]  # approved and on: the scope and its objects, "" for none
    limits: Limits
    lanes: tuple[str, ...]
    poll_wait_ms: int
    wants_bundle: bool  # the panel asks for the bundle of the pages
    deprecations: tuple[tuple[str, str], ...]  # what goes, and after which day

    def grants(self, scope: str) -> bool:
        return any(name == scope for name, _ in self.scopes)

    def by_event(self, scope: str) -> bool:
        """Whether the scope is approved with the selector event."""
        return (scope, "event") in self.scopes

    def speaks(self, since: str) -> bool:
        """Whether the panel has what came with the minor since."""
        if not since:
            return True
        asked, have = _version(since), _version(self.addon_api)
        return asked is not None and have is not None and asked[0] == have[0] and asked[1] <= have[1]


def read_state(answer: Any) -> State:
    """The state of an answer to the handshake. One without a token is no handshake: something between
    the addon and the panel answered."""
    said = fields(answer)
    token, life = text(said.get("token")), whole(said.get("expires_in"))
    if not token or life <= 0:
        raise BadAnswer("the answer to the handshake has no token in it")
    addon, grant, limits, inbox = (fields(said.get(name)) for name in ("addon", "grant", "limits", "inbox"))
    bundle = said.get("ui_bundle")
    return State(
        token=Secret(token),
        token_life=min(life, _TOKEN_LIFE_MAX),
        addon_api=text(said.get("addon_api")),
        iid=text(addon.get("iid")),
        epoch=whole(addon.get("epoch")),
        features=frozenset(_words(said.get("features"))),
        grant_rev=whole(grant.get("rev")),
        scopes=_scopes(grant),
        limits=Limits(rps=whole(limits.get("rps")), mutations=whole(limits.get("mutations"))),
        lanes=tuple(_words(inbox.get("lanes"))),
        poll_wait_ms=_poll_wait(whole(inbox.get("max_wait_ms"))),
        wants_bundle=isinstance(bundle, dict) and not bundle.get("have"),
        deprecations=tuple((text(one.get("what")), text(one.get("sunset"))) for one in _objects(said.get("deprecations"))),
    )


def _scopes(grant: Mapping[str, Any]) -> tuple[tuple[str, str], ...]:
    off = {text(one.get("scope")) for one in _objects(grant.get("inactive"))}
    named = ((text(one.get("scope")), text(one.get("objects"))) for one in _objects(grant.get("scopes")))
    return tuple((scope, objects) for scope, objects in named if scope not in off)


def _poll_wait(longest: int) -> int:
    return longest if 0 < longest <= contract.POLL_WAIT_MAX_MS else contract.POLL_WAIT_MAX_MS


def _version(value: str) -> tuple[int, int] | None:
    found = re.fullmatch(r"([0-9]{1,6})\.([0-9]{1,6})", value)
    return (int(found[1]), int(found[2])) if found else None


def _objects(value: Any) -> list[dict[str, Any]]:
    return [one for one in value if isinstance(one, dict)] if isinstance(value, list) else []


def _words(value: Any) -> list[str]:
    return [one for one in value if isinstance(one, str)] if isinstance(value, list) else []
