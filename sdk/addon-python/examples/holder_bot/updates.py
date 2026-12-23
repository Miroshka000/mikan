"""The updates of Telegram: the commands and the buttons."""

import asyncio
from typing import Any

from mikan_addon import Addon, ApiError, Ctx

import menu
import screens
from telegram import Telegram, TelegramError

POLL_S = 25
RETRY_PAUSE_MAX_S = 30
CONFIRM_TIMEOUT_S = 3


class Updates:
    """The loop of getUpdates. An update is confirmed by the next request once it is handled, so one the
    addon has not got to comes again after a restart."""

    def __init__(self, addon: Addon, telegram: Telegram, ctx: Ctx) -> None:
        self._addon = addon
        self._telegram = telegram
        self._ctx = ctx
        self._offset = 0

    async def run(self) -> None:
        if not self._telegram.held:
            return  # the bot is another addon's; the SDK has written what is missing
        failures = 0
        try:
            while True:
                try:
                    await self._poll()
                    failures = 0
                except Exception as err:
                    self._ctx.log.warning("the updates do not come: %r", err)
                    asked = err.retry_after if isinstance(err, TelegramError) else 0
                    await asyncio.sleep(max(min(2**failures, RETRY_PAUSE_MAX_S), asked))
                    failures = min(failures + 1, RETRY_PAUSE_MAX_S)
        finally:  # the SDK cancels the loop when the addon is to stop
            await self._confirm()

    async def _poll(self) -> None:
        wanted = {"offset": self._offset, "timeout": POLL_S, "allowed_updates": ["message", "callback_query"]}
        for update in await self._telegram.call("getUpdates", wanted):
            handling = asyncio.create_task(self._handle(update))
            try:
                await asyncio.shield(handling)
            except asyncio.CancelledError:
                await handling  # an update at hand is brought to its end
                raise

    async def _handle(self, update: dict[str, Any]) -> None:
        await take(self._telegram, update, await self._addon.from_update(update))
        self._offset = update["update_id"] + 1

    async def _confirm(self) -> None:
        """Tells of what is handled when the addon stops, as no request comes after it: these updates would
        come once more."""
        if self._offset == 0:
            return
        try:
            async with asyncio.timeout(CONFIRM_TIMEOUT_S):
                await self._telegram.call("getUpdates", {"offset": self._offset, "timeout": 0, "limit": 1})
        except Exception as err:
            self._ctx.log.warning("the last updates may come again: %r", err)


async def take(telegram: Telegram, update: dict[str, Any], ctx: Ctx) -> None:
    """Handles an update. What goes wrong with one subscriber is told to him and is no error: the others wait
    for theirs."""
    message, query = update.get("message"), update.get("callback_query")
    if ctx.subject is None or not (message or query):
        return
    chat = query["from"]["id"] if query else message["chat"]["id"]  # a bot's chat with someone has his id
    turn = menu.Turn(telegram, ctx, chat, ctx.subject.account)
    try:
        if query:
            await _pressed(turn, query)
        else:
            await _said(turn, message.get("text", ""))
    except Exception as err:
        ctx.log.warning("an update failed: %r", err)
        code = err.code if isinstance(err, ApiError | TelegramError) else ""
        try:
            await turn.show(screens.failure(code))
        except Exception as unsaid:
            ctx.log.warning("the subscriber is not told of the failure: %r", unsaid)


async def _said(turn: menu.Turn, text: str) -> None:
    # The panel takes a code or a subscription address itself, and the update is a plain /start.
    link = turn.ctx.subject.link
    if link:
        await turn.show(screens.link_outcome(link.result))
    if link or text.split(maxsplit=1)[:1] in (["/start"], ["/menu"]):
        await menu.show_menu(turn)
    else:
        await turn.show({"text": "Не понял. Откройте меню: /menu"})


async def _pressed(turn: menu.Turn, query: dict[str, Any]) -> None:
    # Answered first: the button shows a spinner until then.
    try:
        await turn.telegram.call("answerCallbackQuery", {"callback_query_id": query["id"]})
    except Exception as err:
        turn.ctx.log.warning("a button is not answered: %r", err)
    match query.get("data", "").split(":", 3):
        case ["link", user] if user.isdecimal():
            await menu.send_link(turn, int(user))
        case ["buy", user, offer] if user.isdecimal():
            await menu.choose(turn, int(user), offer)
        case ["pay", user, offer, method] if user.isdecimal():
            await menu.pay(turn, int(user), offer, method)
        case _:  # the menu, or a button of an older version of the bot
            await menu.show_menu(turn)
