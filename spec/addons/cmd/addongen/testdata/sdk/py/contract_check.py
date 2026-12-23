"""Run by TestSDKPyRuns next to the files addongen writes from the contract."""

from .api import OPERATIONS
from .contract import CODES, KINDS, LANES
from .events import EVENTS, Money, Notice

paid = EVENTS["payment.paid"].from_json({"amount": {"minor": 100, "currency": "RUB", "exp": 2}, "later": [1]})
assert paid.amount == Money(minor=100, currency="RUB", exp=2)
assert paid.method is None  # absent, and not an empty value

notice = Notice.from_json({"type": "later", "tg_id": 5, "vars": {"a": "x", "b": {"minor": 1, "currency": "USD", "exp": 2}, "c": [1]}})
assert notice.vars == {"a": "x", "b": Money(minor=1, currency="USD", exp=2), "c": "[1]"}

assert all(lane in LANES for lane in KINDS.values())
assert CODES["rate_limited"] and not CODES["scope_denied"]
assert OPERATIONS["extend-user"].event and OPERATIONS["get-addon-kv"].id == "get-addon-kv"
