"""The runtime of an addon of the mikan panel: it keeps the session, takes the work from the panel's queue
and answers it, and gives the handlers the panel's API, the store, the settings and the secrets by what the
admin has approved.

    from mikan_addon import Addon
    from mikan_addon.gen.api import ExtendInputBody

    addon = Addon()

    @addon.on("payment.paid")
    async def paid(event, ctx):
        days = ExtendInputBody(days=ctx.settings.bonus_days)
        await ctx.api.users.extend_user(event.subject.user, days)

    if __name__ == "__main__":
        addon.run()

An event may come more than once. The changes made by the ctx of its handler carry a key made of the event's
id, so a repeat of the handler changes nothing twice, as long as it makes the same calls in the same order;
key= names a call whose place may vary, such as one of several made at once.

The types of the API are in mikan_addon.gen.api, those of the events and the notices in
mikan_addon.gen.events, and the operations of a batch in mikan_addon.kv."""

from .addon import Addon
from .asgi import Caller
from .context import Ctx
from .errors import (
    AddonError,
    ApiError,
    BadAnswer,
    Detail,
    Fail,
    KvConflict,
    ManifestError,
    NoAnswer,
    Refused,
    ScopeError,
    Stopped,
    UnsupportedError,
)
from .events import Event, EventSubject
from .gen.events import Gap, Money, Notice
from .holder import Link, Subject
from .inbox import Item
from .secret import Secret
from .settings import CheckResult, Problem

__all__ = [
    "Addon",
    "AddonError",
    "ApiError",
    "BadAnswer",
    "Caller",
    "CheckResult",
    "Ctx",
    "Detail",
    "Event",
    "EventSubject",
    "Fail",
    "Gap",
    "Item",
    "KvConflict",
    "Link",
    "ManifestError",
    "Money",
    "NoAnswer",
    "Notice",
    "Problem",
    "Refused",
    "ScopeError",
    "Secret",
    "Stopped",
    "Subject",
    "UnsupportedError",
]
