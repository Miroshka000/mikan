"""Run by TestSDKPyRuns next to the files addongen writes from the contract."""

import asyncio

from .api import OPERATIONS, Areas, Call, ExtendInputBody
from .contract import CODES, KINDS, LANES
from .events import EVENTS, Money, Notice

paid = EVENTS["payment.paid"].from_json({"amount": {"minor": 100, "currency": "RUB", "exp": 2}, "later": [1]})
assert paid.amount == Money(minor=100, currency="RUB", exp=2)
assert paid.method is None  # absent, and not an empty value

notice = Notice.from_json({"type": "later", "tg_id": 5, "vars": {"a": "x", "b": {"minor": 1, "currency": "USD", "exp": 2}, "c": [1]}})
assert notice.vars == {"a": "x", "b": Money(minor=1, currency="USD", exp=2), "c": "[1]"}

assert all(lane in LANES for lane in KINDS.values())
assert CODES["rate_limited"] and not CODES["scope_denied"]


class Silent:
    """A panel that makes the change and tells nothing of the object."""

    async def json(self, call: Call) -> None:
        assert call.op.silent


assert asyncio.run(Areas(Silent()).users.extend_user(7, ExtendInputBody(days=3))) is None
assert OPERATIONS["update-user"].silent and not OPERATIONS["create-user"].silent and not OPERATIONS["get-user"].silent
assert OPERATIONS["reissue-user"].silent and not OPERATIONS["reissue-user"].event  # repeated under its key
assert OPERATIONS["extend-user"].event and OPERATIONS["get-addon-kv"].id == "get-addon-kv"
