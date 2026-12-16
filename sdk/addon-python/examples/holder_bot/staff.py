"""Posts to the chats the admin granted on the add-on's page (bot:chats, see the addons-v3/bot docs)."""

import logging

from bot_api import BotApiError
from problems import ApiError

log = logging.getLogger("staff")


class StaffChats:
    def __init__(self, panel, bot):
        self._panel = panel
        self._bot = bot
        self._chats: list[dict] = []

    def reload(self) -> None:
        """Called at start and on grant.changed: the admin grants and revokes chats any time."""
        if not self._panel.can("bot:chats"):
            # An optional scope the admin may not give: the bot works without staff posts.
            self._chats = []
            return
        reply = self._panel.call("GET", "/api/v1/bot/chats")
        self._chats = reply.data.get("items", [])

    def has_chats(self) -> bool:
        return bool(self._chats)

    def post(self, text: str) -> None:
        for chat in list(self._chats):
            self._post_one(chat, text)

    def _post_one(self, chat: dict, text: str) -> None:
        params = {"chat_id": chat["id"], "text": text}
        if chat.get("thread_id"):
            # In a granted forum topic message_thread_id is required and must equal it.
            params["message_thread_id"] = chat["thread_id"]
        try:
            self._bot.call("sendMessage", params)
        except BotApiError as error:
            log.warning("staff post to chat %s refused: %s", chat["id"], error.description)
            if error.code == "chat_denied":
                # The grant was revoked between our reload and this post.
                self._reload_quietly()

    def _reload_quietly(self) -> None:
        try:
            self.reload()
        except ApiError as error:
            log.warning("reloading granted chats failed: %s", error.code)
