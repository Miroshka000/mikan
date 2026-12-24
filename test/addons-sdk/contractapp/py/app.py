"""The addon of the checks of the contract (spec §13.6) on the Python SDK: ../go says what the scenarios are
and what they tell."""

import asyncio
import json
import os
import sys
from collections.abc import Awaitable
from pathlib import Path
from typing import Any

from mikan_addon import Addon, Ctx, Event, Gap, ScopeError, UnsupportedError
from mikan_addon.gen.api import OPERATIONS, Call, ExtendInputBody, Operation

CALL_EVERY = 0.2

USER = int(os.environ.get("CONTRACT_USER") or 0)

addon = Addon()


def tell(what: dict[str, Any]) -> None:
    print(json.dumps(what), flush=True)


async def outcome(call: Awaitable[Any]) -> str:
    """What became of a call, by the same word in every language."""
    try:
        await call
    except ScopeError:
        return "scope"
    except UnsupportedError:
        return "unsupported"
    except Exception:
        return "failed"
    return "ok"


async def grant(ctx: Ctx) -> None:
    bootstrap = Path(os.environ["MIKAN_BOOTSTRAP_FILE"]).read_text("utf-8").strip()
    ctx.log.info("the addon starts with %s", bootstrap)
    # No method of ctx makes a call of an operation the contract does not have.
    calls = ctx.kv._calls
    later = Operation(id="of-3-9", method="GET", path="/api/v1/of-3-9", since="3.9")
    tell(
        {
            "can": {"users:grant": ctx.can("users:grant"), "alerts:send": ctx.can("alerts:send")},
            "alert": await outcome(calls.send(Call(op=OPERATIONS["send-addon-alert"], body={"text": "stand"}))),
            "later": await outcome(calls.send(Call(op=later))),
        }
    )


async def keys(ctx: Ctx) -> None:
    def give() -> Awaitable[str]:
        return outcome(ctx.api.users.extend_user(USER, ExtendInputBody(days=1), key=f"stand-{USER}"))

    first = await give()
    tell({"first": first, "again": await give()})


async def calls(ctx: Ctx) -> None:
    while True:
        tell({"call": await outcome(ctx.kv.get("beat"))})
        await asyncio.sleep(CALL_EVERY)


async def created(event: Event, ctx: Ctx) -> None:
    user = event.subject.user
    assert user is not None  # the event is of a subscription
    await ctx.api.users.extend_user(user, ExtendInputBody(days=1))
    tell({"event": event.id, "user": user})
    if user == USER:
        os._exit(3)


async def gone(gap: Gap, ctx: Ctx) -> None:
    tell({"gap": {"after": gap.after, "resume": gap.resume}})


if __name__ == "__main__":
    scenario = os.environ.get("CONTRACT_SCENARIO", "")
    if scenario == "events":
        addon.on("user.created")(created)
        addon.gap(gone)
    elif scenario in ("grant", "keys", "calls"):
        addon.background({"grant": grant, "keys": keys, "calls": calls}[scenario])
    else:
        sys.exit("no such scenario")
    addon.run()
