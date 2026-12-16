"""Wires the parts together; the real run and --dry-run share it, so the plan shows real calls."""

import threading

from bot_api import BotApi
from control import ControlHandler
from credentials import Secret
from holder import UpdateHandler, UpdateLoop
from inbox import Inbox
from notices import NoticeSender
from panel import PanelClient
from settings_store import SettingsStore
from staff import StaffChats

BOT_COMMANDS = [{"command": "start", "description": "Меню подписки"}]


class App:
    def __init__(self, transport, api_base: str, bot_api_base: str,
                 bootstrap: Secret, bot_token: Secret, stopping: threading.Event):
        self.stopping = stopping
        self.panel = PanelClient(transport, api_base, bootstrap, stopping)
        self.bot = BotApi(transport, bot_api_base, bot_token, stopping)
        self.settings = SettingsStore(self.panel)
        self.staff = StaffChats(self.panel, self.bot)
        control = ControlHandler(self.panel, transport, self.settings, self.staff, stopping)
        handler = UpdateHandler(self.panel, self.bot, self.settings)
        notices = NoticeSender(self.bot, self.staff, self.settings, handler)
        self.inbox = Inbox(self.panel, notices, control, stopping)
        self.updates = UpdateLoop(self.bot, handler, stopping)

    def prepare(self) -> None:
        """Runs after the handshake, before the loops."""
        self.settings.reload()
        self.staff.reload()
        # In phase 1 the holder sets its own commands; the panel merges them with core's (see the addons-v3/bot docs).
        self.bot.call("setMyCommands", {"commands": BOT_COMMANDS})
