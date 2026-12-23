"""The addon remembers when each node last stopped answering, and for how long."""

import json
from datetime import datetime

from mikan_addon import Addon

# How long an outage is remembered, in seconds.
KEPT = 90 * 24 * 3600

addon = Addon()  # reads mikan.addon.json beside the program


@addon.on("node.down")
async def down(event, ctx):
    ctx.log.warning("the node %s is down", event.data.name)
    await remember(ctx, event.data.node, event.data.name, event.data.since, None)


@addon.on("node.up")
async def up(event, ctx):
    ctx.log.info("the node %s is up again after %s", event.data.name, event.at - event.data.down_since)
    await remember(ctx, event.data.node, event.data.name, event.data.down_since, event.at)


async def remember(ctx, node: int, name: str, since: datetime, until: datetime | None) -> None:
    """May be called twice for one event, which may come again: the second write is the same."""
    outage = {"node": name, "since": since.isoformat(), "until": until and until.isoformat()}
    await ctx.kv.put(f"outage:{node}", json.dumps(outage), ttl=KEPT)


if __name__ == "__main__":
    addon.run()
