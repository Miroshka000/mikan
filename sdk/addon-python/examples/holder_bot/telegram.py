"""The Bot API through the panel, which checks every call. A framework for Telegram takes the same address
and token; the example has none, to stay without dependencies."""

import asyncio
import re
from typing import Any

import httpx2

CALL_TIMEOUT_S = 40  # over a poll, with room for the answer
SHORT_WAIT_MAX_S = 10  # a longer wait after a 429 is left to the caller

# The panel's code at the start of a description, as in "chat_denied: …". The descriptions of Telegram
# start with a capital.
_CODE = re.compile(r"([a-z][a-z0-9_]*):")


class TelegramError(Exception):
    """A refusal in the form of the Bot API, of Telegram or of the panel."""

    def __init__(self, method: str, status: int, answer: dict[str, Any]) -> None:
        description = answer.get("description") or ""
        super().__init__(f"{method}: {status} {description}")
        self.status = status
        code = _CODE.match(description)
        self.code = code[1] if code else ""  # "" for a refusal of Telegram itself
        self.retry_after: int = (answer.get("parameters") or {}).get("retry_after") or 0

    @property
    def final(self) -> bool:
        """The same call would be refused again."""
        return self.status != 429 and self.status < 500


class Telegram:
    def __init__(self, base: str, token: str) -> None:
        """Takes what bot_api() of the addon gives: both are "" when the addon does not hold the bot."""
        self.held = token != ""
        self._base = f"{base}/bot{token}/"  # the token is in it: it goes into no journal
        # The panel is reached directly: the proxy of the environment leads outside.
        self._http = httpx2.AsyncClient(trust_env=False, timeout=CALL_TIMEOUT_S)

    async def call(self, method: str, params: dict[str, Any]) -> Any:
        answer = await self._http.post(self._base + method, json=params)
        body = answer.json()
        if not body.get("ok"):
            raise TelegramError(method, answer.status_code, body)
        return body.get("result")

    async def send(self, chat: int, screen: dict[str, Any], topic: int | None = None) -> None:
        """Tries once more after a short 429: the message has not gone out then. After any other failure it
        may have, and a repeat would show it twice."""
        message = {"chat_id": chat, **screen, **({"message_thread_id": topic} if topic else {})}
        try:
            await self.call("sendMessage", message)
        except TelegramError as err:
            if err.status != 429 or err.retry_after > SHORT_WAIT_MAX_S:
                raise
            await asyncio.sleep(err.retry_after)
            await self.call("sendMessage", message)
