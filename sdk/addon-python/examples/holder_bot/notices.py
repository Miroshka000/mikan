"""bot.notice items: texts from the variables the panel computes (bot:notices, see the addons-v3/bot docs)."""

import logging

import screens
import texts
from bot_api import BotApiError

log = logging.getLogger("notices")


class NoticeSender:
    def __init__(self, bot, staff, settings, menu):
        self._bot = bot
        self._staff = staff
        self._settings = settings
        self._menu = menu

    def handle(self, notice: dict) -> None:
        """Raises only on transient failures, so the item is delivered again."""
        template = texts.NOTICES.get(notice.get("type"))
        if template is None:
            # A newer panel may add types; ignoring them is the compatible answer (see the addons-v3/examples docs).
            return
        variables = texts.NoticeVars(notice.get("vars") or {})
        self._tell_subscriber(notice, template.format_map(variables))
        if notice.get("type") != "payment.paid":
            return
        if self._settings.get("staff_posts"):
            self._staff.post(texts.STAFF_PAYMENT.format_map(variables))
        # A notice about the subscriber's own action carries account and interaction for
        # 10 minutes: the bot shows the fresh menu right away, as the official bot does.
        if notice.get("account") and notice.get("interaction"):
            self._menu.show_after_notice(notice)

    def _tell_subscriber(self, notice: dict, text: str) -> None:
        text += _suffix(notice)
        message = {"chat_id": notice["tg_id"], "text": text, "reply_markup": screens.menu_button()}
        try:
            self._bot.call("sendMessage", message)
        except BotApiError as error:
            if error.status == 429 or error.status >= 500:
                raise
            # The subscriber blocked the bot, or the proxy refused: a retry changes nothing.
            log.warning("notice %s not sent: %s", notice.get("type"), error.description)


def _suffix(notice: dict) -> str:
    # vars.kind "new": the payment made a new subscription (see the addons-v3/bot docs).
    created = (notice.get("vars") or {}).get("kind") == "new"
    if created and notice.get("user"):
        # A payment that made a new subscription: welcome it with its link (see the addons-v3/bot docs).
        return texts.NOTICE_CREATED_SUFFIX.format(user=notice["user"])
    if notice.get("package_offers"):
        return texts.NOTICE_OFFERS_HINT
    return ""
