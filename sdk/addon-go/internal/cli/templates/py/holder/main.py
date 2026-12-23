"""The addon holds the bot of the service: it shows subscribers their subscriptions."""

import asyncio

from mikan_addon import Addon
from telegram import Telegram

# Between two getUpdates when the first has failed, in seconds.
PAUSE_AFTER_ERROR = 5

addon = Addon()  # reads mikan.addon.json beside the program


@addon.background
async def updates(ctx):
    """Handles what subscribers write until the addon stops. A framework for Telegram does the same:
    give it the address and the token of bot_api, and each update to from_update."""
    base, token = addon.bot_api()
    if not token:
        return  # the journal says why
    bot = Telegram(ctx.net, base, token)
    after = 0
    while True:
        try:
            found = await bot.updates(after)
        except Exception as err:
            ctx.log.warning("no updates: %s", err or type(err).__name__)
            await asyncio.sleep(PAUSE_AFTER_ERROR)
            continue
        for update in found:
            after = update["update_id"] + 1
            try:
                await reply(bot, update)
            except Exception:  # one subscriber's trouble must not stop the bot for the others
                ctx.log.exception("the update %s has no answer", update["update_id"])


async def reply(bot: Telegram, update: dict) -> None:
    if "message" not in update:
        return
    ctx = await addon.from_update(update)
    if ctx.subject is None:
        return
    account = await ctx.api.accounts.get_account(ctx.subject.account, expand="subscriptions")
    await bot.send(update["message"]["chat"]["id"], text_of(account))


def text_of(account) -> str:
    none, until = "You have no subscriptions yet.", "until"
    if account.lang == "ru":
        none, until = "У вас пока нет подписок.", "до"
    lines = [
        f"{s.tariff}: {s.state}" + (f", {until} {s.expires_at:%Y-%m-%d}" if s.expires_at else "")
        for s in account.subscriptions or []
    ]
    return "\n".join(lines) or none


if __name__ == "__main__":
    addon.run()
