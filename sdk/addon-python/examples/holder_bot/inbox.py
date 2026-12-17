"""The inbox queue: poll, answer control items, ack events (see the addons-v3/runtime docs).

The holder in phase 1 gets bot updates through getUpdates, not through the interactive
lane, so it polls only `events` (bot.notice, gap) and `control`.
"""

import logging

from bot_api import BotApiError
from problems import ApiError, TransportError

log = logging.getLogger("inbox")

LANES = ["events", "control"]
POLL_MAX_ITEMS = 32
TRANSIENT = (ApiError, BotApiError, TransportError)


class Inbox:
    def __init__(self, panel, notices, control, stopping):
        self._panel = panel
        self._notices = notices
        self._control_handlers = {
            "configure": control.configure,
            "check": control.check,
            "settings.changed": control.settings_changed,
            "grant.changed": control.grant_changed,
            "lifecycle.migrate": control.migrate,
            "stop": control.stop,
        }
        self._stopping = stopping

    def run(self) -> None:
        while not self._stopping.is_set():
            self.run_once()

    def run_once(self) -> None:
        try:
            items = self._poll()
            self._handle_events([i for i in items if i.get("lane") == "events"])
            for item in (i for i in items if i.get("lane") == "control"):
                self._handle_control(item)
        except TRANSIENT as error:
            # Unacked events and unanswered control items come again when their lease ends.
            log.warning("inbox round failed, retrying in 5 s: %s", error)
            self._stopping.wait(5)

    def _poll(self) -> list[dict]:
        body = {"lanes": LANES, "max": POLL_MAX_ITEMS, "wait_ms": self._panel.inbox_wait_ms}
        # A poll changes nothing but leases, so it goes without an Idempotency-Key.
        reply = self._panel.call("POST", "/api/v1/addon/inbox/poll", body,
                                 timeout=self._panel.inbox_wait_ms / 1000 + 10)
        return reply.data.get("items", [])

    # --- events: at-least-once, in id order, ack moves the cursor ------------------

    def _handle_events(self, items: list[dict]) -> None:
        done_upto = None
        for item in sorted(items, key=lambda i: i["id"]):
            try:
                self._handle_event(item)
            except TRANSIENT as error:
                # Stop here: the rest comes again after the 60 s lease, in the same order.
                log.warning("event %s will be delivered again: %s", item["id"], error)
                break
            done_upto = item["id"]
        if done_upto is not None:
            self._panel.call("POST", "/api/v1/addon/inbox/ack", {"lane": "events", "upto": done_upto},
                             idempotency_key=f"ack:events:{done_upto}")

    def _handle_event(self, item: dict) -> None:
        kind = item.get("kind")
        if kind == "bot.notice":
            self._notices.handle(item.get("body", {}))
        elif kind == "gap":
            # Notices older than 7 days are gone; this holder keeps no state to rebuild.
            log.warning("feed gap: %s", item.get("body"))

    # --- control: one at a time, each answered by its lease -------------------------

    def _handle_control(self, item: dict) -> None:
        handler = self._control_handlers.get(item.get("kind"))
        if handler is None:
            answer = {"ok": False, "error": {"code": "unsupported_kind", "retry": False}}
        else:
            answer = self._run_control(handler, item)
        self._panel.call("POST", f"/api/v1/addon/inbox/{item['lease']}", answer,
                         idempotency_key=f"lease:{item['lease']}")

    def _run_control(self, handler, item: dict) -> dict:
        try:
            return {"ok": True, "result": handler(item.get("body", {}))}
        except TRANSIENT as error:
            log.warning("%s failed: %s", item.get("kind"), error)
            return {"ok": False, "error": {"code": "temporary_failure", "retry": True}}
