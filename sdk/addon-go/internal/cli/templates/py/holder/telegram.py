"""The Bot API as the panel passes it on."""

from typing import Any

# How long getUpdates waits for an update, in seconds; a call has more time than that.
POLL = 25
CALL_TIMEOUT = 40


class Telegram:
    def __init__(self, http, base: str, token: str) -> None:
        self._http = http
        self._address = f"{base}/bot{token}"  # has the token in it: never write it into the journal

    async def updates(self, after: int) -> list[dict]:
        return await self._call("getUpdates", offset=after, timeout=POLL, allowed_updates=["message"])

    async def send(self, chat: int, text: str) -> None:
        await self._call("sendMessage", chat_id=chat, text=text)

    async def _call(self, method: str, **params: Any) -> Any:
        response = await self._http.post(f"{self._address}/{method}", json=params, timeout=CALL_TIMEOUT)
        answer = response.json()
        if not answer["ok"]:
            raise RuntimeError(f"{method}: status {response.status_code}: {answer.get('description')}")
        return answer["result"]
