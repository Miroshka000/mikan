"""The admin's values of the manifest's `settings` (see the addons-v3/manifest and addons-v3/runtime docs).

They are read at start and again on every settings.changed: configure only proposes values,
and the admin may still save others by force.
"""

DEFAULTS = {"welcome": "Здравствуйте! Это бот сервиса.", "staff_posts": True, "status_url": ""}


class SettingsStore:
    def __init__(self, panel):
        self._panel = panel
        self._values = dict(DEFAULTS)

    def get(self, name: str):
        return self._values.get(name, DEFAULTS.get(name))

    def reload(self) -> None:
        reply = self._panel.call("GET", "/api/v1/addon/settings")
        # Secrets never come back here, only whether they are set (see the addons-v3/runtime docs).
        values = reply.data.get("values", reply.data)
        self._values = {**DEFAULTS, **{k: v for k, v in values.items() if k in DEFAULTS}}
