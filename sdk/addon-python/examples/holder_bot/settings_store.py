"""The admin's values of the manifest's `settings` (see the addons-v3/manifest and addons-v3/runtime docs)."""

import time

DEFAULTS = {"welcome": "Здравствуйте! Это бот сервиса.", "staff_posts": True, "status_url": ""}
# The panel tells the add-on nothing when the admin saves the form, so the values are
# re-read now and then; one GET a minute is far below the installation's rate limit.
REFRESH_EVERY_S = 60


class SettingsStore:
    def __init__(self, panel):
        self._panel = panel
        self._values = dict(DEFAULTS)
        self._read_at = float("-inf")

    def get(self, name: str):
        if time.monotonic() - self._read_at > REFRESH_EVERY_S:
            self.reload()
        return self._values.get(name, DEFAULTS.get(name))

    def reload(self) -> None:
        reply = self._panel.call("GET", "/api/v1/addon/settings")
        # Secrets never come back here, only whether they are set (see the addons-v3/runtime docs).
        values = reply.data.get("values", reply.data)
        self._values = {**DEFAULTS, **{k: v for k, v in values.items() if k in DEFAULTS}}
        self._read_at = time.monotonic()
