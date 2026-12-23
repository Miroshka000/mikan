"""The addon as its author writes it: the handlers, and then run()."""

from __future__ import annotations

import asyncio
import inspect
import logging
import os
import signal
import sys
import threading
from collections.abc import Awaitable, Callable, Mapping, Sequence
from typing import Any, TypeVar

from . import credentials, jsontext
from .asgi import AsgiApp, call_app, caller_of, request_of
from .bundle import Manifest, beside_program, read_bundle, read_manifest
from .context import Ctx
from .control import tried_again
from .egress import has_proxy
from .errors import AddonError, ManifestError
from .events import decoded, event_type, read_event
from .gen import contract
from .gen.events import Gap, Notice
from .holder import Subject, bot_address, read_update
from .inbox import CHECK, CONFIGURE, EVENT, GAP, GRANT_CHANGED, MIGRATE, NOTICE, PAGE_CALL, SETTINGS_CHANGED, STOP, Item
from .log import journal, write_to_stderr
from .run import Run
from .secret import redact
from .settings import CheckResult, Problem

F = TypeVar("F", bound=Callable[..., Awaitable[Any]])

_Handler = Callable[[Item, Ctx], Awaitable[Any]]


class Addon:
    """An addon: its handlers, and then its run(). The handlers are async functions, given before run(),
    and one kind of work has one. They run in one event loop side by side, but for the events and the
    notices, which come one by one in their order. A handler that blocks, such as one with requests or
    time.sleep in it, stops them all, and the panel's queue too: run such code by asyncio.to_thread.

    manifest is mikan.addon.json itself, as a dict or its text; without it the file beside the program or
    in the working folder is read. panel is the address of the panel for addons, host:port or a URL, and
    bootstrap_file the file with the bootstrap: the host gives both by itself. logger is the journal, the
    logger mikan_addon without one; the credentials of the addon are cut out of it."""

    def __init__(
        self,
        manifest: Mapping[str, Any] | bytes | str | None = None,
        *,
        panel: str | None = None,
        bootstrap_file: str | None = None,
        logger: logging.Logger | None = None,
    ) -> None:
        self._given = manifest
        self._panel = panel or credentials.panel_address()
        self._bootstrap = bootstrap_file or credentials.bootstrap_file()
        self._log = journal(logger)
        self._dirs = beside_program()
        self._network: Any = None  # the way to the panel, None for the real one
        self._handlers: dict[str, _Handler] = {}
        self._events: dict[str, _Handler] = {}  # of the kind event, by the event's type
        self._loops: list[Callable[[Ctx], Awaitable[None]]] = []
        self._run: Run | None = None

    # What the author gives.

    def on(self, type: str) -> Callable[[F], F]:
        """Takes the events of a type the manifest subscribes to: handler(event, ctx). They come one by
        one, in the order of the feed, together with the notices and the gaps.

        A refusal of the panel that no repeat lifts, and Fail without retry, pass the event over. After
        any other exception it comes again in a minute, ten times or an hour in all, and holds up those
        behind it meanwhile."""

        def given(handler: F) -> F:
            async def take(item: Item, ctx: Ctx) -> None:
                await handler(decoded(read_event, item.body), ctx)

            _add(self._events, type, handler, take)
            return handler

        return given

    def notice(self, handler: F) -> F:
        """Takes the notices for subscribers, which the holder of the bot writes out and sends:
        handler(notice, ctx). They come as the events do."""

        async def take(item: Item, ctx: Ctx) -> None:
            notice = decoded(Notice.from_json, item.body)
            if notice.interaction and notice.account:
                ctx.subject = Subject(account=notice.account)
            await handler(notice, ctx)

        return self._kind(NOTICE, handler, take)

    def gap(self, handler: F) -> F:
        """Tells that the addon was away for longer than the feed keeps the events, a week: those between
        are gone, and lists catch up with what they said. handler(gap, ctx)."""

        async def take(item: Item, ctx: Ctx) -> None:
            await handler(decoded(Gap.from_json, item.body), ctx)

        return self._kind(GAP, handler, take)

    def settings_check(self, handler: F) -> F:
        """Checks what the admin is about to save, after the panel has checked it by the manifest:
        handler(values, ctx) gives a list of Problem, or None. Without problems the values are saved; with
        them the admin sees each at its field, and may save all the same.

        values is a dict of what is only proposed: ctx.settings has it once it is saved. fetch() and
        verify() of ctx.secrets take the secrets from the same form already."""

        async def take(item: Item, ctx: Ctx) -> Any:
            problems = list(await handler(jsontext.fields(jsontext.fields(item.body).get("settings")), ctx) or ())
            return {"ok": False, "problems": problems} if problems else {"ok": True}

        return self._kind(CONFIGURE, handler, take)

    def check(self, handler: F) -> F:
        """Answers the button Check on the addon's card: handler(ctx) gives a list of Problem, None when
        all is well, or a CheckResult to say warn."""

        async def take(item: Item, ctx: Ctx) -> CheckResult:
            found: CheckResult | Sequence[Problem] | None = await handler(ctx)
            if isinstance(found, CheckResult):
                return found
            return CheckResult(status="fail" if found else "ok", problems=found or ())

        return self._kind(CHECK, handler, take)

    def settings_changed(self, handler: F) -> F:
        """Tells that the admin has saved the settings: ctx.settings has them. handler(ctx)."""
        return self._kind(SETTINGS_CHANGED, handler, _told(handler))

    def grant_changed(self, handler: F) -> F:
        """Tells that the admin has changed the grant or the chats of the bot: can() and the calls go by
        the new one already. Any exception but a Fail without retry brings it again, three times in all.
        handler(ctx)."""
        return self._kind(GRANT_CHANGED, handler, _retried(_told(handler)))

    def migrate(self, handler: F) -> F:
        """Brings the addon's data to this version after an update or a rollback: handler(version, ctx),
        with the version they are of. It comes before anything else of the lane and may take 10 minutes.
        After an exception it comes again, three times in all, so it has to go on from where it stopped.
        Fail without retry, and the third failure, leave the addon degraded until the next update."""

        async def take(item: Item, ctx: Ctx) -> None:
            await handler(jsontext.text(jsontext.fields(item.body).get("from")), ctx)

        return self._kind(MIGRATE, handler, _retried(take))

    def background(self, handler: F) -> F:
        """Runs handler(ctx) beside the items for as long as the addon works: the loop of getUpdates, a
        timetable. It starts once the addon has a session. When the addon is to stop, it is cancelled and
        has 8 seconds to clean up. An exception stops the addon; a return ends the handler alone.

        ctx.settings are always those in force."""
        _asynchronous(handler)
        self._loops.append(handler)
        return handler

    def handle(self, kind: str) -> Callable[[F], F]:
        """Takes the items of a kind as they come: handler(item, ctx) gives the result of the answer. Fail
        says its code, and any other exception is a failure that may be tried again. The kinds that have a
        method here are easier by it, and stop the SDK answers itself."""
        if kind not in contract.KINDS or kind == STOP:
            raise AddonError(f"handle: {kind!r} is no kind of the queue an addon takes")

        def given(handler: F) -> F:
            return self._kind(kind, handler, lambda item, ctx: handler(item, ctx))

        return given

    def page_rpc(self, app: AsgiApp) -> None:
        """Serves the calls of the addon's pages by an ASGI application, such as one of FastAPI. It is
        called without a server, and gets no lifespan. A call panel.fetch() comes as the request it is, any
        other as POST /<method> with the params for its body. The Ctx is in request.scope["mikan"], and
        who calls is in its caller and in the headers Mikan-Page, Mikan-Admin-Ref, Mikan-Role and
        Accept-Language, which the page cannot set.

        An answer 2xx is the result of the call, up to a mebibyte. Any other is an error with the code of
        {"code": …} in its body, or http_<status>. What the application does after its answer, such as a
        BackgroundTask, goes on without the page waiting for it."""

        async def take(item: Item, ctx: Ctx) -> Any:
            assert self._run is not None  # the item came to it
            ctx.caller = caller_of(item.ctx)
            return await call_app(app, request_of(item.body), ctx.caller, ctx, self._run.runner.start)

        _add(self._handlers, PAGE_CALL, take, take)

    def _kind(self, kind: str, handler: F, take: _Handler) -> F:
        _add(self._handlers, kind, handler, take)
        return handler

    # The holder of the bot.

    def bot_api(self) -> tuple[str, str]:
        """The address of the Bot API and the token, for any framework that takes both: the requests go to
        <base>/bot<token>/<method>. They are the panel's, and it passes the calls on to Telegram. The token
        is a credential and lives as long as the container.

        Both are "" when the addon is not the holder of the bot; the journal says what is missing."""
        return bot_address(self._panel, self._bootstrap, self._log)

    async def from_update(self, update: Any) -> Ctx:
        """The Ctx to handle an update of Telegram with: the dict of getUpdates, or the Update of aiogram
        or python-telegram-bot. By its interaction the calls reach the subscriber's account; the keys of
        the changes are made of update_id, so an update that is handled again changes nothing twice.

        subject is None for an update of a group, which the panel says nothing of. Before run() has a
        session there is no Ctx."""
        if self._run is None or not self._run.live:
            raise AddonError("from_update: the addon does not run yet")
        return await self._run.update_context(read_update(update))

    # The run.

    def run(self) -> None:
        """Works until the process gets SIGTERM or an interrupt, or the panel asks the addon to stop. It
        takes no new work then and gives the handlers 8 seconds to finish.

        When the addon cannot work, for a mistake in it, a refusal of the panel only the admin or the
        author can lift, or the failure of a background handler, it writes why to stderr, where the admin
        finds it, and exits with 1."""
        write_to_stderr(self._log)
        leaving = _Leaving()
        try:
            code = asyncio.run(self._run_to_the_end(leaving))
        finally:
            leaving.cancel()
        if code:
            sys.exit(code)

    async def _run_to_the_end(self, leaving: _Leaving) -> int:
        """Gives the code to exit with once the reason is on stderr: the end of the loop, which waits for the
        threads of asyncio.to_thread, may never come."""
        code = 1
        try:
            await self._run_with_signals()
            code = 0
        except AddonError as err:
            reason = redact(str(err))
            print(reason if reason.startswith("mikan: ") else f"mikan: {reason}", file=sys.stderr)
        except Exception as err:
            self._log.error("the addon failed", exc_info=err)
            print(f"mikan: {redact(str(err)) or type(err).__name__}", file=sys.stderr)
        leaving.start(code)
        return code

    async def _run_with_signals(self) -> None:
        run = self._assemble()
        loop = asyncio.get_running_loop()
        for number in (signal.SIGTERM, signal.SIGINT):
            try:
                loop.add_signal_handler(number, run.runner.stop)
            except NotImplementedError:  # Windows
                signal.signal(number, lambda *_: loop.call_soon_threadsafe(run.runner.stop))
        await run.serve()

    async def serve(self) -> None:
        """run() for a program with an event loop of its own: it leaves the signals to the program, and
        raises why the addon cannot work, a Refused for a refusal of the panel. It ends when the panel asks
        the addon to stop, or when its task is cancelled: the handlers have 8 seconds to finish then."""
        await self._assemble().serve()

    def _assemble(self) -> Run:
        if self._run is not None:
            raise AddonError("an Addon runs once")
        manifest = read_manifest(self._given, self._dirs)
        self._refuse_misplaced(manifest)
        bundle = read_bundle(manifest, self._dirs)
        contained = credentials.contained(self._bootstrap)
        if contained and manifest.opens_hosts and not has_proxy():
            self._log.warning("HTTPS_PROXY is not set: the addon has no way out of its container to the hosts of egress")
        handlers = dict(self._handlers)
        if self._events:
            handlers[EVENT] = self._take_event
        self._run = Run(
            manifest=manifest,
            bundle=bundle,
            panel=self._panel,
            bootstrap=self._bootstrap,
            contained=contained,
            network=self._network,
            handlers=handlers,
            loops=self._loops,
            log=self._log,
        )
        return self._run

    async def _take_event(self, item: Item, ctx: Ctx) -> None:
        """Hands an event to the handler of its type. One without a handler is passed over."""
        handler = self._events.get(event_type(item.body))
        if handler is not None:
            await handler(item, ctx)

    def _refuse_misplaced(self, manifest: Manifest) -> None:
        """Refuses the handlers of what the manifest does not ask for: nothing would ever come to them."""
        faults = [
            f"there is a handler of {kind}, and the manifest has no settings"
            for kind in (CONFIGURE, CHECK, SETTINGS_CHANGED)
            if kind in self._handlers and not manifest.has_settings
        ]
        if PAGE_CALL in self._handlers and not manifest.has_pages:
            faults.append("there is a handler of the pages' calls, and the manifest has no contributes.ui")
        if EVENT in self._handlers and self._events:
            faults.append("the events have a handler by handle, which takes all of them, and others by on")
        faults += [
            f"there is a handler of {name}, and contributes.events.subscribe of the manifest does not have it"
            for name in sorted(self._events.keys() - manifest.events)
        ]
        if faults:
            raise ManifestError("; ".join(faults))


class _Leaving:
    """The end of the process though a thread of asyncio.to_thread goes on: the handlers had their time,
    and the host stops the container soon after it."""

    _AFTER = 0.5

    def __init__(self) -> None:
        self._timer: threading.Timer | None = None

    def start(self, code: int) -> None:
        self._timer = threading.Timer(self._AFTER, self._leave, (code,))
        self._timer.daemon = True
        self._timer.start()

    def cancel(self) -> None:
        if self._timer is not None:
            self._timer.cancel()

    @staticmethod
    def _leave(code: int) -> None:
        logging.shutdown()
        sys.stdout.flush()
        sys.stderr.flush()
        os._exit(code)


def _told(handler: Callable[[Ctx], Awaitable[Any]]) -> _Handler:
    """A handler that only takes note: the answer has nothing in it."""

    async def take(item: Item, ctx: Ctx) -> None:
        await handler(ctx)

    return take


def _retried(handler: _Handler) -> _Handler:
    """Has the item come again after any error but Fail, which says itself whether."""

    async def take(item: Item, ctx: Ctx) -> Any:
        try:
            return await handler(item, ctx)
        except Exception as err:
            raise tried_again(err) from err

    return take


def _add(handlers: dict[str, _Handler], name: str, given: Any, take: _Handler) -> None:
    _asynchronous(given)
    if name in handlers:
        raise AddonError(f"{name} has two handlers")
    handlers[name] = take


def _asynchronous(handler: Any) -> None:
    if not inspect.iscoroutinefunction(handler) and not inspect.iscoroutinefunction(getattr(handler, "__call__", None)):
        raise AddonError(f"{getattr(handler, '__name__', handler)!r} is no async function: a handler is one, and asyncio.to_thread runs code that blocks")
