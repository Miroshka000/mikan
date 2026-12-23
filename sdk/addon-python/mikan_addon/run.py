"""What an addon is made of for its run: the session, the client, the settings and the way out, and a Ctx of
them for each handler."""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable, Mapping, Sequence
from typing import Any

import httpx2

from .bundle import Bundle, Manifest
from .client import Calls, Panel
from .context import Ctx
from .control import tried_again
from .credentials import sdk_name
from .egress import outside
from .errors import AddonError, Unseen
from .gen.api import Areas
from .holder import Update
from .inbox import SETTINGS_CHANGED, Item
from .keys import ItemCall
from .kv import Store
from .log import Journal
from .runner import Handler, Loop, Runner, RunnerOptions
from .scope import News, Scope
from .secrets import Secrets
from .session import Session, SessionConfig
from .settings import Settings, SettingsStore
from .transport import Backoff, Http, Transport

# The bound of the pause before a loop is started again without the settings.
_LOOP_PAUSE_MAX = 30.0
# What the admin reads while the events wait for the settings.
_NO_SETTINGS_MESSAGE = {
    "ru": "Аддон не может прочитать свои настройки: события ждут, пока это не пройдёт",
    "en": "The addon cannot read its settings: the events wait until it can",
}


class Run:
    """One run of an Addon."""

    def __init__(
        self,
        *,
        manifest: Manifest,
        bundle: Bundle | None,
        panel: str,
        bootstrap: str,
        contained: bool,
        network: httpx2.AsyncBaseTransport | None,
        handlers: Mapping[str, Callable[[Item, Ctx], Awaitable[Any]]],
        loops: Sequence[Callable[[Ctx], Awaitable[None]]],
        log: Journal,
    ) -> None:
        self.live = False  # there is a session, and updates may be handled
        self._log = log
        self._http = Http(panel, network)
        config = SessionConfig(sdk=sdk_name(), ref=manifest.ref, version=manifest.version, bootstrap_file=bootstrap, ui_bundle=manifest.bundle)
        self._session = Session(self._http, config, log, News())
        transport = Transport(self._http, self._session)
        self._panel = Panel(transport, self._session, log)
        self._settings = SettingsStore(manifest.form, needed=manifest.has_settings)
        self._net = outside()
        taken: dict[str, Handler] = {kind: self._handler(handler) for kind, handler in handlers.items()}
        if manifest.has_settings:
            taken[SETTINGS_CHANGED] = self._settings_changed(taken.get(SETTINGS_CHANGED))
        options = RunnerOptions(bundle=bundle, contained=contained, started=self._started, loops=[self._loop(one) for one in loops])
        self.runner = Runner(self._session, transport, taken, options, log)

    async def serve(self) -> None:
        try:
            await self.runner.run()
        finally:
            self.live = False
            await self._net.aclose()
            await self._http.close()

    def _started(self) -> None:
        self.live = True

    def _context(self, life: Scope, settings: Settings, log: Journal, item: ItemCall | None = None, deadline: float | None = None) -> Ctx:
        calls = Calls(self._panel, life, item)
        return Ctx(
            api=Areas(calls),
            kv=Store(calls),
            secrets=Secrets(calls, deadline),
            net=self._net,
            settings=settings,
            log=log,
            _session=self._session,
            _status=self.runner.status,
        )

    async def update_context(self, update: Update) -> Ctx:
        """The Ctx of an update of Telegram. It lives on while the addon stops, for the time a handler
        has."""
        life = self.runner.handling
        settings = await self._settings.load(Calls(self._panel, life))
        ctx = self._context(life, settings, self._log.about(update=update.id), ItemCall.update(update.id, update.interaction))
        ctx.subject = update.subject
        return ctx

    def _handler(self, handler: Callable[[Item, Ctx], Awaitable[Any]]) -> Handler:
        async def take(item: Item, until: float) -> Any:
            life = self.runner.handling
            try:
                settings = await self._settings.load(Calls(self._panel, life))
            except AddonError as err:
                failed = tried_again(err)
                raise Unseen(_NO_SETTINGS_MESSAGE, failed) from failed
            log = self._log.about(kind=item.kind, item=item.id)
            return await handler(item, self._context(life, settings, log, item.call(), until))

        return take

    def _settings_changed(self, handler: Handler | None) -> Handler:
        """The change is always taken, so that the handlers after it have the new settings."""

        async def take(item: Item, until: float) -> Any:
            self._settings.forget()
            if handler is not None:
                return await handler(item, until)
            await self._settings.load(Calls(self._panel, self.runner.handling))
            return None

        return take

    def _loop(self, handler: Callable[[Ctx], Awaitable[None]]) -> Loop:
        name = getattr(handler, "__name__", "background")

        async def run(intake: Scope) -> None:
            log = self._log.about(loop=name)
            try:
                async with intake.within():
                    await self._await_settings(Calls(self._panel, intake), log)
                    await handler(self._context(intake, self._settings.current(), log))
            except asyncio.CancelledError:
                task = asyncio.current_task()
                if intake.closed or (task is not None and task.cancelling()):
                    raise
                raise AddonError(f"{name}: something it waited for was cancelled") from None
            except Exception as err:
                if intake.closed:
                    return
                if self._session.ended is None:
                    log.error("the background handler failed, and the addon stops", exc_info=err)
                raise

        return run

    async def _await_settings(self, calls: Calls, log: Journal) -> None:
        """Waits for the settings for as long as the panel does not give them: nothing is wrong with the
        addon then."""
        pauses = Backoff(_LOOP_PAUSE_MAX)
        while True:
            try:
                await self._settings.load(calls)
                return
            except AddonError as err:
                pause = pauses.next()
                log.warning("it waits for the settings: %s; again in %.1f s", err, pause)
            await asyncio.sleep(pause)
