"""The addon with its handlers."""

from pathlib import Path
from typing import Any

from mikan_addon import Addon, CheckResult, Ctx, Notice, Problem

from notices import tell_notice
from settings import check_bot, check_form
from telegram import Telegram
from updates import Updates

MANIFEST = Path(__file__).with_name("mikan.addon.json")


def holder(**options: Any) -> Addon:
    """options are those of Addon."""
    addon = Addon(MANIFEST.read_text("utf-8"), **options)
    telegram = Telegram(*addon.bot_api())

    @addon.background
    async def updates(ctx: Ctx) -> None:
        await Updates(addon, telegram, ctx).run()

    @addon.notice
    async def notice(said: Notice, ctx: Ctx) -> None:
        await tell_notice(telegram, said, ctx)

    @addon.settings_check
    async def form(values: dict[str, Any], ctx: Ctx) -> list[Problem]:
        return check_form(values)

    @addon.check
    async def check(ctx: Ctx) -> CheckResult | None:
        return await check_bot(ctx)

    return addon
