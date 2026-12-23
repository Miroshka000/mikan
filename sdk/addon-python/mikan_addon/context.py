"""What a handler works with."""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass

import httpx2

from .asgi import Caller
from .gen.api import Areas
from .holder import Subject
from .kv import Store
from .log import Journal
from .secrets import Secrets
from .session import Session
from .settings import Settings
from .status import Status
from .transport import CODES


@dataclass(slots=True, kw_only=True)
class Ctx:
    """The calls made by it carry the key and the interaction of what is being handled."""

    api: Areas  # the operations of the panel; one outside the grant raises ScopeError without a request
    kv: Store
    secrets: Secrets
    net: httpx2.AsyncClient  # to the hosts of the manifest's egress, through the proxy of the container
    # Those the admin saved. In settings_check they are still the ones before.
    settings: Settings
    log: Journal  # the credentials of the addon are cut out of it, the partners' are not
    subject: Subject | None = None  # who the interaction is with
    caller: Caller | None = None  # who opened the page, None outside of the pages' calls
    _session: Session
    _status: Status

    def can(self, scope: str, *objects: str) -> bool:
        """Whether the admin has granted scope and the panel has it on. Of objects, such as contacts, all
        are to be in the grant: "all" of the grant covers any, and so does a scope without objects. One
        call may be refused for its object all the same."""
        state = self._session.state
        granted = [of for name, of in state.scopes if name == scope] if state is not None else []
        return any(of in ("", "all") or all(one == of for one in objects) for of in granted)

    def has(self, feature: str) -> bool:
        """Whether the panel has a capability, such as kv.batch."""
        return self._session.state is not None and feature in self._session.state.features

    def degraded(self, code: str, message: Mapping[str, str]) -> None:
        """Shows the admin on the addon's card that something is wrong which it cannot mend itself, until
        recovered() with the same code. code is the addon's own, such as partner_api_down: a-z, 0-9, _
        and ., up to 64 characters; message is a plain text up to 500 characters by language, ru and en.
        Of several troubles the card shows the latest. The panel hears of them no more than once in 10
        seconds, and again after the addon has started anew."""
        if not CODES.fullmatch(code):
            self.log.error("degraded: %r is not a code the panel takes", code)
            return
        self._status.report(code, message)

    def recovered(self, code: str) -> None:
        """Ends a trouble of degraded()."""
        self._status.clear(code)
