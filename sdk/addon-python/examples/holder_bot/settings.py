"""The settings of the admin: the form is in mikan.addon.json. A field he left empty has no value: the defaults
are the addon's."""

from typing import Any

import httpx2
from mikan_addon import CheckResult, Ctx, Problem
from mikan_addon.gen.api import AddonBotChat

DEFAULT_WELCOME = "Здравствуйте! Это бот сервиса."
WELCOME_MAX = 1000
STATUS_TIMEOUT_S = 8


def welcome_of(ctx: Ctx) -> str:
    return ctx.settings.get("welcome", DEFAULT_WELCOME)


async def granted_chats(ctx: Ctx) -> list[AddonBotChat]:
    """The chats the admin has granted on the addon's page, none without the optional permission."""
    return (await ctx.api.bot.list_bot_chats()).items if ctx.can("bot:chats") else []


def check_form(values: dict[str, Any]) -> list[Problem]:
    """Looks at what the admin is about to save, after the panel has checked it by the manifest."""
    problems = []
    if len(values.get("welcome") or "") > WELCOME_MAX:
        message = {"ru": f"Не длиннее {WELCOME_MAX} знаков", "en": f"At most {WELCOME_MAX} characters"}
        problems.append(Problem(field="welcome", code="too_long", message=message))
    status_url = values.get("status_url")
    if status_url and not status_url.startswith("https://"):
        message = {"ru": "Нужен адрес https://", "en": "An https:// address is needed"}
        problems.append(Problem(field="status_url", code="not_https", message=message))
    return problems


async def check_bot(ctx: Ctx) -> CheckResult | None:
    """Answers the button Check: the status page opens, and there is a chat to post to."""
    problems = []
    if ctx.settings.status_url and not await _opens(ctx, ctx.settings.status_url):
        message = {"ru": "Страница статуса не открылась", "en": "The status page does not open"}
        problems.append(Problem(field="status_url", code="unreachable", message=message))
    if ctx.settings.get("staff_posts", True) and ctx.can("bot:chats") and not await granted_chats(ctx):
        message = {"ru": "Выдайте аддону чат персонала на его странице", "en": "Grant the addon a staff chat on its page"}
        problems.append(Problem(field="staff_posts", code="no_chat", message=message))
    return CheckResult(status="warn", problems=problems) if problems else None  # the bot works all the same


async def _opens(ctx: Ctx, page: str) -> bool:
    """ctx.net goes through the proxy of the container."""
    try:
        async with ctx.net.stream("GET", page, timeout=STATUS_TIMEOUT_S, follow_redirects=True) as answer:
            answer.raise_for_status()
    except httpx2.HTTPError as err:
        ctx.log.warning("the status page does not open: %r", err)
        return False
    return True
