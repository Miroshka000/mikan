"""The control lane: configure, check, settings.changed, grant.changed, stop (see the addons-v3/runtime docs)."""

import logging
from urllib.parse import urlsplit

import egress
import texts

log = logging.getLogger("control")

WELCOME_MAX_CHARS = 1000


class ControlHandler:
    def __init__(self, panel, transport, settings, staff, stopping):
        self._panel = panel
        self._transport = transport
        self._settings = settings
        self._staff = staff
        self._stopping = stopping

    def configure(self, body: dict) -> dict:
        """Checks the values the admin is saving; they are not saved yet (see the addons-v3/runtime docs)."""
        values = body.get("settings", {})
        problems = _welcome_problems(values.get("welcome", "")) + _status_url_problems(values.get("status_url", ""))
        return {"ok": not problems, "problems": problems}

    def check(self, _body: dict) -> dict:
        """The admin's Check button: the status page through egress and the staff chat."""
        problems, status = [], "ok"
        url = self._settings.get("status_url")
        reason = egress.probe_status_page(self._transport, url) if url else ""
        if reason:
            problems.append(_problem("status_url", "unreachable", texts.CHECK_STATUS_DOWN.format(reason=reason)))
            status = "fail"
        if self._settings.get("staff_posts") and not self._staff.has_chats():
            problems.append(_problem("staff_posts", "no_chat", texts.CHECK_NO_CHATS))
            status = "warn" if status == "ok" else status
        return {"status": status, "problems": problems}

    def settings_changed(self, _body: dict) -> dict:
        # Every save comes here, forced and unchecked ones too: work with what the panel saved.
        self._settings.reload()
        return {}

    def grant_changed(self, _body: dict) -> dict:
        # A chat was granted or revoked, or a scope changed: re-read what the grant opens.
        self._panel.handshake()
        self._staff.reload()
        self._settings.reload()
        return {}

    def migrate(self, _body: dict) -> dict:
        # KV of this example has no schema to move between versions.
        return {}

    def stop(self, _body: dict) -> dict:
        log.info("the panel asked to stop")
        self._stopping.set()
        return {}


def _welcome_problems(welcome: str) -> list[dict]:
    if len(welcome) <= WELCOME_MAX_CHARS:
        return []
    return [_problem("welcome", "too_long", texts.CONFIGURE_TOO_LONG.format(limit=WELCOME_MAX_CHARS))]


def _status_url_problems(url: str) -> list[dict]:
    if not url or urlsplit(url).scheme == "https":
        return []
    return [_problem("status_url", "not_https", texts.CONFIGURE_NOT_HTTPS)]


def _problem(field: str, code: str, text: str) -> dict:
    return {"field": field, "code": code, "message": {"ru": text}}
