"""The notices of the panel for the subscribers, and the posts to the staff."""

from mikan_addon import Ctx, Fail, Notice

import screens
from menu import Turn, show_menu
from settings import granted_chats
from telegram import Telegram, TelegramError


async def tell_notice(telegram: Telegram, notice: Notice, ctx: Ctx) -> None:
    """Writes out a notice and sends it. An exception brings the notice again, so what follows the message to the
    subscriber raises none: he would get the message twice."""
    screen = screens.notice(notice)
    if screen is None:
        return
    try:
        await telegram.send(notice.tg_id, screen)
    except TelegramError as err:
        if err.final:  # he has blocked the bot, for one
            raise Fail("not_sent", retry=False) from err
        raise
    if notice.type != "payment.paid":
        return
    try:
        await _tell_staff(telegram, notice, ctx)
    except Exception as err:
        ctx.log.warning("the staff is not told of a payment: %r", err)
    if ctx.subject is None:
        return
    try:
        await show_menu(Turn(telegram, ctx, notice.tg_id, ctx.subject.account))
    except Exception as err:
        ctx.log.warning("no menu after a payment: %r", err)


async def _tell_staff(telegram: Telegram, notice: Notice, ctx: Ctx) -> None:
    """Posts a payment to the chats the admin has granted."""
    if not ctx.settings.get("staff_posts", True):
        return
    for chat in await granted_chats(ctx):
        try:
            await telegram.send(chat.id, screens.staff_payment(notice), topic=chat.thread_id)
        except TelegramError as err:  # the other chats get theirs
            ctx.log.warning("a staff chat does not take the post: %r", err)
