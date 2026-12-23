"""The addon has a page in the admin panel with an overview of the subscriptions."""

import json

from mikan_addon import Addon, AddonError

addon = Addon()  # reads mikan.addon.json beside the program


async def app(scope, receive, send):
    """The routes of the page. Any ASGI framework fits here, such as FastAPI."""
    if (scope["method"], scope["path"]) == ("GET", "/overview"):
        status, body = await overview(scope["mikan"])
    else:
        status, body = 404, {"code": "not_found"}
    await send({"type": "http.response.start", "status": status, "headers": [(b"content-type", b"application/json")]})
    await send({"type": "http.response.body", "body": json.dumps(body).encode()})


async def overview(ctx) -> tuple[int, dict]:
    """Answers panel.fetch("/overview") of ui/app.js."""
    try:
        stats = await ctx.api.stats.stats_overview()
    except AddonError as err:
        ctx.log.error("the panel gives no statistics: %s", err)
        return 502, {"code": "no_stats"}
    return 200, {"total": stats.users_total, "active": stats.users_active, "online": stats.online}


addon.page_rpc(app)

if __name__ == "__main__":
    addon.run()
