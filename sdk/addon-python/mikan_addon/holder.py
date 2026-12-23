"""The bot for the addon that holds it: the address of the Bot API for a framework, and the updates of
Telegram as the panel passes them on (spec §11)."""

from __future__ import annotations

import logging
import os
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from . import jsontext
from .credentials import read_bot_token
from .errors import AddonError
from .log import Journal, redact_records

# The clients of the Telegram frameworks write the address of each request into their journal, and the
# token is in it.
_TELLTALES = ("httpx", "httpx2")


@dataclass(frozen=True, slots=True, kw_only=True)
class Link:
    """What became of a code or a subscription address the subscriber sent: the panel has linked it
    before the bot gets the update."""

    result: str  # linked, already, expired, invalid and others; a later panel may have more
    user: int | None = None  # the subscription, None when the result names none


@dataclass(frozen=True, slots=True, kw_only=True)
class Subject:
    """A subscriber who has turned to the bot."""

    account: str  # the handle of the account, for ctx.api.accounts and as the key of the addon's data
    link: Link | None = None  # what the panel linked by this update


@dataclass(frozen=True, slots=True, kw_only=True)
class Update:
    """What the SDK reads of an update: the field mikan the panel puts into those of a private chat."""

    id: int
    interaction: str = ""
    subject: Subject | None = None


def bot_address(panel: str, bootstrap: str, log: Journal) -> tuple[str, str]:
    """The address of the Bot API and the token, both "" when the addon is not the holder of the bot."""
    base = (os.environ.get("MIKAN_BOT_API") or panel).strip().rstrip("/")
    try:
        token = read_bot_token(bootstrap)
        if not base:
            raise AddonError("MIKAN_BOT_API is not set")
    except AddonError as err:
        log.error("the addon has no bot: the manifest asks for bot:holder and the admin chooses the holder: %s", err)
        return "", ""
    for name in _TELLTALES:
        redact_records(logging.getLogger(name))
    return (base if "://" in base else f"http://{base}"), token.reveal()


def read_update(update: Any) -> Update:
    """Reads an update of getUpdates: a dict, or the object of a framework that keeps the fields it does
    not know, model_extra of aiogram or api_kwargs of python-telegram-bot."""
    if isinstance(update, Mapping):
        id, said = update.get("update_id"), update.get("mikan")
    else:
        id = getattr(update, "update_id", None)
        extra = getattr(update, "model_extra", None) or getattr(update, "api_kwargs", None) or {}
        said = extra.get("mikan")
    if not isinstance(id, int):
        raise AddonError("this is no update of Telegram: it has no update_id")
    said = jsontext.fields(said)
    account, link = jsontext.text(said.get("account")), said.get("link")
    return Update(
        id=id,
        interaction=jsontext.text(said.get("interaction")),
        subject=Subject(account=account, link=_link(link)) if account else None,
    )


def _link(said: Any) -> Link | None:
    if not isinstance(said, Mapping):
        return None
    return Link(result=jsontext.text(said.get("result")), user=jsontext.whole(said.get("user")) or None)
