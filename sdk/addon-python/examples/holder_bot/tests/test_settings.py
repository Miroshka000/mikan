"""Settings follow the save, not the proposal: configure only checks the values, and
settings.changed reads the saved ones again (see the addons-v3/runtime docs). The handshake
names the add-on as its manifest does. The example's own classes run against a stand-in
panel, so nothing goes over the network.

Run from the example's folder: python -m unittest discover -s tests
"""

import json
import tempfile
import threading
import unittest
from pathlib import Path

import config
from control import ControlHandler
from credentials import Secret
from inbox import Inbox
from panel import PanelClient
from settings_store import SettingsStore
from transport import Response

API = "http://panel.test"


class StandInPanel:
    """Answers the handshake, the settings and the inbox, and keeps every request it got."""

    def __init__(self, saved: dict, polls: list[list[dict]] | None = None):
        self.saved = saved
        self.requests = []
        self._polls = list(polls or [])
        self._settings_reads = 0

    def send(self, request) -> Response:
        self.requests.append(request)
        path = request.url.removeprefix(API)
        if path == "/api/v1/addon/session":
            return _json({"token": "mat_test", "expires_in": 900})
        if path == "/api/v1/addon/settings":
            self._settings_reads += 1
            return _json({"values": self.saved, "secrets": {}, "rev": self._settings_reads, "verified": "ok"})
        if path == "/api/v1/addon/inbox/poll":
            return _json({"items": self._polls.pop(0) if self._polls else []})
        if path.startswith("/api/v1/addon/inbox/"):
            return Response(204, b"")
        return Response(404, b"")

    def sent(self, method: str, path: str) -> list:
        return [r for r in self.requests if r.method == method and r.url == API + path]


def _json(payload: dict) -> Response:
    return Response(200, json.dumps(payload, ensure_ascii=False).encode())


class SettingsTest(unittest.TestCase):
    def setUp(self):
        self.stopping = threading.Event()

    def _connect(self, stand_in: StandInPanel) -> tuple[PanelClient, SettingsStore, ControlHandler]:
        panel = PanelClient(stand_in, API, Secret("mab_test"), self.stopping)
        panel.handshake()
        store = SettingsStore(panel)
        store.reload()
        return panel, store, ControlHandler(panel, stand_in, store, None, self.stopping)

    def test_configure_checks_the_values_and_keeps_the_saved_ones(self):
        _, store, control = self._connect(StandInPanel({"welcome": "saved"}))

        verdict = control.configure({"settings": {"welcome": "proposed"}, "secrets_set": []})

        self.assertEqual(verdict, {"ok": True, "problems": []})
        self.assertEqual(store.get("welcome"), "saved")

    def test_settings_changed_reads_the_saved_values_again(self):
        item = {"id": "set_2", "lease": "l_set2", "lane": "control", "kind": "settings.changed", "body": {"rev": 2}}
        stand_in = StandInPanel({"welcome": "old"}, polls=[[item]])
        panel, store, control = self._connect(stand_in)
        stand_in.saved = {"welcome": "forced"}

        Inbox(panel, None, control, self.stopping).run_once()

        self.assertEqual(len(stand_in.sent("GET", "/api/v1/addon/settings")), 2)
        self.assertEqual(store.get("welcome"), "forced")
        (answer,) = stand_in.sent("POST", "/api/v1/addon/inbox/l_set2")
        self.assertEqual(json.loads(answer.body), {"ok": True, "result": {}})


class IdentityTest(unittest.TestCase):
    def test_ref_and_version_come_from_the_manifest(self):
        with tempfile.TemporaryDirectory() as folder:
            manifest = Path(folder) / "mikan.addon.json"
            manifest.write_text(json.dumps({"manifest": 3, "ref": "local/holder-bot", "version": "0.2.0"}),
                                encoding="utf-8")
            self.assertEqual(config.read_identity(manifest), config.Identity("local/holder-bot", "0.2.0"))

    def test_handshake_sends_the_manifest_identity(self):
        stand_in = StandInPanel({})
        PanelClient(stand_in, API, Secret("mab_test"), threading.Event()).handshake()

        body = json.loads(stand_in.requests[0].body)
        identity = config.read_identity()
        self.assertEqual((body["ref"], body["version"]), (identity.ref, identity.version))
