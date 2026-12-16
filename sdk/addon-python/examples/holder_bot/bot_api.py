"""The panel's Telegram-compatible proxy /bot<n>:mbt_…/<method> (see the addons-v3/bot docs)."""

import json
import logging
import re
import threading

from credentials import Secret
from problems import TransportError
from transport import Request

log = logging.getLogger("bot")

MAX_ATTEMPTS = 3
CALL_TIMEOUT_S = 15


# The panel's code at the start of a proxy refusal, such as "chat_denied: …". Telegram's own
# errors start with a capital ("Forbidden: bot was blocked by the user").
PANEL_CODE = re.compile(r"^([a-z][a-z0-9_]*):")


class BotApiError(Exception):
    """A refusal in the Bot API shape (see the addons-v3/bot docs).

    error_code is the HTTP status. The proxy's own refusals (bot_method_denied, chat_denied,
    link_host_denied, placeholder_denied, message_too_long, …) start `description` with
    their code and a colon; Telegram's own errors do not, and `code` stays empty.
    """

    def __init__(self, status: int, description: str, retry_after: int = 0):
        super().__init__(f"{status} {description}")
        self.status = status
        self.description = description
        self.retry_after = retry_after
        match = PANEL_CODE.match(description)
        self.code = match.group(1) if match else ""


class BotApi:
    def __init__(self, transport, base: str, token: Secret, stopping: threading.Event):
        self._transport = transport
        self._base = base
        self._token = token
        self._stopping = stopping

    def call(self, method: str, params: dict | None = None, *, timeout: float = CALL_TIMEOUT_S):
        for attempt in range(1, MAX_ATTEMPTS + 1):
            try:
                return self._call_once(method, params or {}, timeout)
            except BotApiError as error:
                # Only flood control is worth a retry; other refusals do not change by waiting.
                if error.status != 429 or attempt == MAX_ATTEMPTS:
                    raise
                self._stopping.wait(min(error.retry_after or 1, 30))
        raise AssertionError("unreachable")

    def _call_once(self, method: str, params: dict, timeout: float):
        url = f"{self._base}/bot{self._token.reveal()}/{method}"
        body = json.dumps(params, ensure_ascii=False).encode()
        answer = self._transport.send(Request("POST", url, {"Content-Type": "application/json"},
                                              body, timeout))
        payload = _decode(answer.body)
        if answer.status == 200 and payload.get("ok"):
            return payload.get("result")
        raise _refusal(answer.status, payload)


def _decode(body: bytes) -> dict:
    try:
        payload = json.loads(body) if body else {}
    except ValueError:
        raise TransportError("the bot proxy answered with something other than JSON") from None
    return payload if isinstance(payload, dict) else {}


def _refusal(status: int, payload: dict) -> BotApiError:
    # {ok: false, error_code, description, parameters}: the panel's refusals and Telegram's alike.
    description = payload.get("description") or f"http_{status}"
    retry_after = (payload.get("parameters") or {}).get("retry_after", 0)
    return BotApiError(payload.get("error_code", status), str(description), int(retry_after))
