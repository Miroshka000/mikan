"""What the shared scenarios do not reach: the parts that are of Python alone."""

from __future__ import annotations

import asyncio
import contextlib
import copy
import importlib
import io
import json
import logging
import os
import pickle
import pkgutil
import signal
import tempfile
import threading
import traceback
import unittest
from collections.abc import Awaitable, Callable
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from unittest import mock

import httpx2

import mikan_addon
from mikan_addon import Addon, AddonError, ApiError, BadAnswer, Ctx, Event, Fail, Gap, Item, ManifestError, Notice, ScopeError, Secret
from mikan_addon.addon import _Leaving
from mikan_addon.asgi import AsgiApp, Caller, call_app, request_of
from mikan_addon.client import Calls
from mikan_addon.client import Panel as Shared
from mikan_addon.egress import outside
from mikan_addon.feed import _comes_again
from mikan_addon.gen.api import ExtendInputBody, Operation
from mikan_addon.gen.events import PaymentPaidData
from mikan_addon.holder import Link, Subject, read_update
from mikan_addon.inbox import _code_of
from mikan_addon.keys import ItemCall
from mikan_addon.kv import _body
from mikan_addon.limiter import Limiter, Limits
from mikan_addon.log import journal
from mikan_addon.scope import Scope
from mikan_addon.settings import Saved, Settings
from mikan_addon.state import read_state
from mikan_addon.transport import Http, Request, Response

from .clock import ClockLoop, play
from .panel import ADDRESS, Panel
from .test_scenarios import ARCHIVE, CASE_LIMIT, LEAKS, manifest, recorded

EVENT = {
    "id": 81,
    "type": "payment.paid",
    "v": 1,
    "at": "2026-12-23T10:00:00Z",
    "subject": {"user": 1042, "account": "acc_1"},
    "data": {"payment_id": 5, "kind": "of a later panel", "new_field": 1},
}
BATCH = [
    {"id": 81, "lease": "l_e", "kind": "event", "deadline_ms": 60000, "body": EVENT},
    {"id": 82, "lease": "l_e", "kind": "event", "deadline_ms": 60000, "body": {**EVENT, "id": 82, "at": "not a time"}},
    {"id": 83, "lease": "l_e", "kind": "gap", "deadline_ms": 60000, "body": {"after": 83, "resume": 90}},
    {"id": 84, "lease": "l_e", "kind": "bot.notice", "deadline_ms": 60000, "body": {"type": "of a later panel", "tg_id": 7, "vars": {}}},
]
LANES = {"inbox": {"lanes": ["control", "events"], "max_wait_ms": 25000}}


def polled(lane: str, items: list[dict[str, Any]]) -> dict[str, Any]:
    return {"expect": {"method": "POST", "path": "/api/v1/addon/inbox/poll", "body": {"lanes": [lane]}}, "reply": {"body": {"items": items}}}


def answered(lease: str, body: dict[str, Any], **step: Any) -> dict[str, Any]:
    return {"expect": {"method": "POST", "path": f"/api/v1/addon/inbox/{lease}", "body": body}, "reply": {"status": 204}, **step}


def acked(upto: int) -> dict[str, Any]:
    return {"expect": {"method": "POST", "path": "/api/v1/addon/inbox/ack", "body": {"upto": upto}}, "reply": {"body": {"upto": upto}}}


class Stand:
    """An addon with a panel that plays steps."""

    def __init__(self, folder: str, steps: list[dict[str, Any]], *, pages: bool = False, **session: Any) -> None:
        bootstrap = Path(folder) / "bootstrap"
        self.panel = Panel({"steps": steps, "session": session}, bootstrap)
        self.logger, self.text = recorded()
        self.addon = Addon(manifest({}, pages=pages), panel=ADDRESS, bootstrap_file=str(bootstrap), logger=self.logger)
        self.addon._network, self.addon._dirs = self.panel, [bootstrap.parent]
        if pages:
            (bootstrap.parent / "ui.tar.gz").write_bytes(ARCHIVE)

    async def play(self) -> None:
        """Until every step is served, or the addon fails before."""
        serving, done = asyncio.create_task(self.addon.serve()), asyncio.create_task(self.panel.done())
        await asyncio.wait({serving, done}, timeout=CASE_LIMIT, return_when=asyncio.FIRST_COMPLETED)
        done.cancel()
        if not serving.done():
            await asyncio.sleep(1)
        serving.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await serving


class AddonTest(unittest.TestCase):
    def setUp(self) -> None:
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = folder.name

    def test_every_module_imports(self) -> None:
        for module in pkgutil.walk_packages(mikan_addon.__path__, "mikan_addon."):
            importlib.import_module(module.name)

    def test_a_change_by_the_event_alone_has_no_answer(self) -> None:
        def step(method: str, path: str) -> dict[str, Any]:
            return {"expect": {"method": method, "path": path}, "reply": {"status": 204}}

        grant = {"rev": 7, "scopes": [{"scope": "users:grant", "objects": "event"}, {"scope": "users:read", "objects": "all"}]}
        steps = [polled("events", BATCH[:1]), step("POST", "/api/v1/users/1042/extend"), step("GET", "/api/v1/users/1042"), acked(81)]
        stand = Stand(self.folder, steps, grant=grant, **LANES)
        came: list[Any] = []

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            came.append(await ctx.api.users.extend_user(event.subject.user, ExtendInputBody(days=3)))
            with self.assertRaises(BadAnswer):
                await ctx.api.users.get_user(event.subject.user)

        play(stand.play())
        self.assertEqual(came, [None])
        self.assertEqual(stand.panel.faults(), [])

    def test_events_are_typed(self) -> None:
        stand = Stand(self.folder, [polled("events", BATCH), acked(84)], **LANES)
        came: list[Any] = []

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            came.append(event)

        @stand.addon.gap
        async def gap(gap: Gap, ctx: Ctx) -> None:
            came.append(gap)

        @stand.addon.notice
        async def notice(notice: Notice, ctx: Ctx) -> None:
            came.append(notice.type)

        play(stand.play())
        self.assertEqual(stand.panel.faults(), [])
        event = came[0]
        self.assertIsInstance(event.data, PaymentPaidData)
        self.assertEqual((event.subject.user, event.subject.account, event.subject.tg_id, event.at.year), (1042, "acc_1", None, 2026))
        # The event of 82 is not one, and goes by without its handler.
        self.assertEqual(came[1:], [Gap(after=83, resume=90), "of a later panel"])

    def test_serve_is_cancelled_cleanly(self) -> None:
        stand = Stand(self.folder, [polled("events", BATCH[:1]), acked(81)], **LANES)
        done: list[str] = []

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            await asyncio.sleep(5)
            done.append("event")

        @stand.addon.background
        async def loop(ctx: Ctx) -> None:
            try:
                await asyncio.Event().wait()
            finally:
                done.append("loop")

        async def scenario() -> float:
            serving = asyncio.create_task(stand.addon.serve())
            await asyncio.sleep(1)
            serving.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await serving
            self.assertEqual(asyncio.all_tasks(), {asyncio.current_task()})
            return asyncio.get_running_loop().time()

        self.assertAlmostEqual(play(scenario()), 5, delta=0.1)
        self.assertEqual(done, ["loop", "event"])
        self.assertEqual(stand.panel.faults(), [])

    def test_run_ends_by_sigterm(self) -> None:
        stand = Stand(self.folder, [])
        self.addCleanup(signal.signal, signal.SIGTERM, signal.getsignal(signal.SIGTERM))
        self.addCleanup(signal.signal, signal.SIGINT, signal.getsignal(signal.SIGINT))

        @stand.addon.background
        async def terminate(ctx: Ctx) -> None:
            signal.raise_signal(signal.SIGTERM)

        stand.addon.run()
        with self.assertRaisesRegex(AddonError, "once"):
            asyncio.run(stand.addon.serve())

    def test_run_tells_why_it_ends(self) -> None:
        refusal = {"expect": {"method": "POST", "path": "/api/v1/addon/session"}, "reply": {"status": 403, "body": {"detail": "not_approved", "hint": "wait"}}}
        for steps, fails, want in (([refusal], False, "mikan: not_approved: wait\n"), ([], True, "mikan: http://***@proxy\n")):
            stand = Stand(self.folder, steps)

            async def loop(ctx: Ctx, fails: bool = fails) -> None:
                if fails:
                    raise RuntimeError("http://mbt_x@proxy")

            stand.addon.background(loop)
            with self.subTest(want), mock.patch("sys.stderr", io.StringIO()) as stderr, self.assertRaises(SystemExit) as end:
                stand.addon.run()
            self.assertEqual((end.exception.code, stderr.getvalue()), (1, want))

    def test_a_thread_that_goes_on_does_not_keep_the_process(self) -> None:
        for cancelled in (False, True):
            left = threading.Event()
            with self.subTest(cancelled=cancelled), mock.patch("os._exit", side_effect=lambda code, left=left: left.set()) as leave, mock.patch.object(_Leaving, "_AFTER", 0.01):
                leaving = _Leaving()
                leaving.start(1)
                if cancelled:
                    leaving.cancel()
                self.assertEqual(left.wait(0.2 if cancelled else 5), not cancelled)
                self.assertEqual(leave.call_args_list, [] if cancelled else [mock.call(1)])

    def test_a_handler_that_blocks_is_told_of(self) -> None:
        stand = Stand(self.folder, [polled("events", BATCH[:1]), acked(81)], **LANES)

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            loop = asyncio.get_running_loop()
            assert isinstance(loop, ClockLoop)
            loop.stand_still(6)

        play(stand.play())
        self.assertRegex(stand.text.getvalue(), "stood still for about 6 s .*asyncio.to_thread.*event 81")

    def test_the_time_of_a_fetch_is_of_the_batch(self) -> None:
        fetch = {
            "expect": {"method": "POST", "path": "/api/v1/addon/net/fetch", "headers": {"Mikan-Item": "81"}, "body": {"timeout_ms": 30000, "body": '{"a":1}'}},
            "reply": {"body": {"status": 200, "headers": {"X-A": ["1"]}, "body_base64": "/w=="}},
        }
        extended = {"expect": {"method": "POST", "path": "/api/v1/addon/inbox/l_e/extend"}, "reply": {"body": {"deadline_ms": 60000}}, "times": 2}
        stand = Stand(self.folder, [polled("events", BATCH[:1]), extended, fetch, acked(81)], **LANES)

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            await asyncio.sleep(70)  # past the first lease
            answer = await ctx.secrets.fetch("POST", "https://api.acme.dev/", json={"a": 1})
            self.assertEqual((answer.body, answer.headers["x-a"]), (b"\xff", ["1"]))

        play(stand.play())
        self.assertEqual(stand.panel.faults(), [])

    def test_a_mistake_in_an_answer_is_of_its_item_alone(self) -> None:
        checks = [{"id": f"ctl_{lease}", "lease": lease, "kind": "check", "deadline_ms": 15000, "body": {}} for lease in ("l_a", "l_b", "l_c")]
        steps = [
            polled("control", checks),
            answered("l_a", {"ok": False, "error": {"code": "bad_result", "retry": False}}),
            answered("l_b", {"ok": False, "error": {"code": "failed", "retry": False}}),
            answered("l_c", {"ok": True}),
        ]
        stand = Stand(self.folder, steps)
        came: list[int] = []

        @stand.addon.check
        async def check(ctx: Ctx) -> Any:
            came.append(1)
            if len(came) == 1:
                return [{"field": "", "code": "partner_down"}]  # a Problem is meant
            if len(came) == 2:
                raise Fail(404)  # type: ignore[arg-type]
            return None

        play(stand.play())
        self.assertEqual(stand.panel.faults(), [])

    def test_a_spent_budget_in_a_group_is_waited_for(self) -> None:
        tries = 12  # more than a failure gets
        told = {"status": "degraded", "code": "budget_exhausted"}
        report = {"expect": {"method": "POST", "path": "/api/v1/addon/status", "body": told}, "reply": {"status": 204}}
        stand = Stand(self.folder, [{**polled("events", BATCH[:1]), "times": tries}, report, acked(81)], **LANES)
        came: list[int] = []

        async def grant() -> None:
            if len(came) < tries:
                raise ApiError(status=429, code="budget_exhausted", retry_after=36000, temporary=True)

        @stand.addon.on("payment.paid")
        async def paid(event: Event, ctx: Ctx) -> None:
            came.append(1)
            async with asyncio.TaskGroup() as calls:
                calls.create_task(grant())

        play(stand.play())
        self.assertEqual((stand.panel.faults(), len(came)), ([], tries))

    def test_a_page_is_answered_before_the_work_behind_it(self) -> None:
        call = {
            "id": "ui_1",
            "lease": "l_u",
            "kind": "ui.rpc",
            "deadline_ms": 10000,
            "ctx": {"page": "stats", "caller": {"admin_ref": "adm_1", "role": "owner", "lang": "ru"}},
            "body": {"method": "send", "params": {}},
        }
        steps = [polled("interactive", [call]), answered("l_u", {"ok": True, "result": "sent"}, at_ms=[0, 0])]
        stand = Stand(self.folder, steps, pages=True, inbox={"lanes": ["control", "interactive"], "max_wait_ms": 25000})
        done: list[float] = []

        async def app(scope: Any, receive: Any, send: Any) -> None:
            await send({"type": "http.response.start", "status": 200})
            await send({"type": "http.response.body", "body": b"sent"})
            await asyncio.sleep(5)  # a BackgroundTask of Starlette
            done.append(asyncio.get_running_loop().time())
            raise RuntimeError("the mail is not sent")

        stand.addon.page_rpc(app)
        play(stand.play())  # it stops after a second, and the work has its 8
        self.assertEqual((stand.panel.faults(), done), ([], [5]))
        self.assertIn("the mail is not sent", stand.text.getvalue())

    def test_mistakes(self) -> None:
        async def handler(*_: Any) -> None: ...

        def blocks(*_: Any) -> None: ...

        given: dict[str, tuple[type[AddonError], str, Callable[[Addon], Any]]] = {
            "not async": (AddonError, "no async function", lambda addon: addon.on("payment.paid")(blocks)),
            "twice": (AddonError, "two handlers", lambda addon: (addon.gap(handler), addon.gap(handler))),
            "no kind": (AddonError, "no kind", lambda addon: addon.handle("evnet")),
            "stop": (AddonError, "no kind", lambda addon: addon.handle("stop")),
            "not subscribed": (ManifestError, "does not have it", lambda addon: (addon.on("node.down")(handler), addon._assemble())),
            "no pages": (ManifestError, "no contributes.ui", lambda addon: (addon.page_rpc(handler), addon._assemble())),
            "both": (ManifestError, "others by on", lambda addon: (addon.handle("event")(handler), addon.on("payment.paid")(handler), addon._assemble())),
        }
        for name, (kind, said, make) in given.items():
            with self.subTest(name), self.assertRaisesRegex(kind, said):
                make(Addon(manifest({}), panel=ADDRESS))
        with self.assertRaisesRegex(ManifestError, "no settings"):
            addon = Addon({"manifest": 3, "ref": "acme/a", "version": "1.0.0"}, panel=ADDRESS)
            addon.check(handler)
            addon._assemble()

    def test_manifest_and_pages_beside_the_program(self) -> None:
        addon = Addon(panel=ADDRESS)
        addon._dirs = [Path(self.folder) / "none", Path(self.folder)]
        with self.assertRaisesRegex(ManifestError, "not beside the program"):
            addon._assemble()
        text = json.dumps(manifest({}, pages=True))
        (Path(self.folder) / "mikan.addon.json").write_text(text, "utf-8")
        (Path(self.folder) / "ui.tar.gz").write_bytes(b"another archive")
        with self.assertRaisesRegex(ManifestError, "run mikan-addon pack"):
            addon._assemble()
        with self.assertRaisesRegex(ManifestError, "no JSON"):
            Addon('{"manifest": 3', panel=ADDRESS)._assemble()

    def test_no_way_out_of_a_container(self) -> None:
        for proxy, warned in (("", True), ("http://10.0.0.1:3128", False)):
            logger, text = recorded()
            with self.subTest(proxy), mock.patch.dict(os.environ, {"HTTPS_PROXY": proxy, "https_proxy": proxy}):
                addon = Addon(manifest({}), panel=ADDRESS, bootstrap_file="/run/mikan/bootstrap", logger=logger)
                addon._assemble()
                self.assertEqual("HTTPS_PROXY" in text.getvalue(), warned)

    def test_bot_api(self) -> None:
        bootstrap = Path(self.folder) / "bootstrap"
        logger, text = recorded()
        addon = Addon(manifest({}), panel=ADDRESS, bootstrap_file=str(bootstrap), logger=logger)
        self.assertEqual(addon.bot_api(), ("", ""))
        self.assertIn("bot:holder", text.getvalue())
        (Path(self.folder) / "bot_token").write_text("1:mbt_x\n")
        self.assertEqual(addon.bot_api(), (f"http://{ADDRESS}", "1:mbt_x"))
        with self.assertLogs("httpx", logging.INFO) as told:
            logging.getLogger("httpx").info("HTTP Request: POST http://panel/bot1:mbt_x/getUpdates")
        self.assertNotRegex(told.output[0], LEAKS)

    def test_updates_of_the_frameworks(self) -> None:
        mikan = {"account": "acc_1", "interaction": "itx_1", "link": {"result": "expired"}}
        for update in (
            {"update_id": 7, "mikan": mikan},
            SimpleNamespace(update_id=7, model_extra={"mikan": mikan}),
            SimpleNamespace(update_id=7, api_kwargs={"mikan": mikan}),
        ):
            read = read_update(update)
            self.assertEqual((read.id, read.interaction, read.subject), (7, "itx_1", Subject(account="acc_1", link=Link(result="expired"))))
        self.assertIsNone(read_update(SimpleNamespace(update_id=7, model_extra=None)).subject)
        for wrong in ({}, "text", {"update_id": "7"}):
            with self.assertRaises(AddonError):
                read_update(wrong)


class Parts(unittest.TestCase):
    def test_a_flood_of_the_protocol_stops_no_call(self) -> None:
        async def flooded() -> float:
            limiter, limits = Limiter(), Limits(rps=10)
            async with asyncio.TaskGroup() as flood:
                for _ in range(60):
                    flood.create_task(limiter.wait(limits, protocol=True, mutates=False))
                await asyncio.sleep(0)
                await limiter.wait(limits, protocol=False, mutates=False)
                return asyncio.get_running_loop().time()

        self.assertLessEqual(play(flooded()), 1)

    def test_a_secret_is_not_printed(self) -> None:
        secret = Secret("sekret")
        try:
            raise ValueError(secret)
        except ValueError as err:
            printed = "".join(traceback.TracebackException.from_exception(err, capture_locals=True).format())
        logger, text = recorded()
        logger.warning("%s %r", secret, [secret])
        for shown in (str(secret), repr(secret), f"{secret:>9}", f"{secret}", repr({"a": secret}), printed, text.getvalue()):
            self.assertNotIn("sekret", shown)
        for write in (json.dumps, pickle.dumps):
            with self.assertRaises(TypeError):
                write(secret)
        self.assertEqual((secret.reveal(), secret == Secret("sekret"), secret == Secret("другой")), ("sekret", True, False))

    def test_the_journal_has_no_credentials(self) -> None:
        logger, text = recorded()
        log = journal(logger)
        try:
            raise RuntimeError("http://mbt_x@proxy")
        except RuntimeError as err:
            log.about(item="100%s").error("%s", Secret("a"), exc_info=err)
        log.warning("%d", "mat_x")
        self.assertIn("RuntimeError", text.getvalue())
        self.assertNotRegex(text.getvalue(), LEAKS)

    def test_settings(self) -> None:
        form = {"days": {"type": "integer"}, "gift": {"type": "integer"}, "get": {"type": "string"}}
        settings = Settings(form, lambda: Saved({"days": 7.0, "get": "a"}, {"token": {"set": True}}))
        self.assertEqual((settings.days, settings["get"], settings.gift, settings.get("gift", 3)), (7, "a", None, 3))
        self.assertIsInstance(settings.days, int)
        self.assertEqual((settings.secret_set("token"), settings.secret_set("other")), (True, False))
        self.assertEqual(copy.copy(settings).days, 7)
        with self.assertRaises(AttributeError):
            _ = settings.dyas
        with self.assertRaises(KeyError):
            _ = settings["dyas"]

    def test_the_scopes_of_a_body(self) -> None:
        op = Operation(id="op", method="POST", path="/op/{id}", scope="users:write", body_scopes={"tag": "users.tags:write"}, since="3.0")
        for granted, body, sent in (
            ("users.tags:write", {"tag": 1}, True),
            ("users.tags:write", {"tag": 1, "name": "a"}, False),
            ("users.tags:write", {}, False),
            ("users:write", {"tag": 1}, False),
            ("users:write", {"name": "a"}, True),
        ):
            with self.subTest(granted=granted, body=body):
                asked = play(_asked(op, granted, path=["a/b"], body=body))
                self.assertEqual(asked.path if asked else None, "/op/a%2Fb" if sent else None)
        for path in ([], [""], [".."], ["a", "b"]):
            with self.subTest(path=path), self.assertRaises(AddonError):
                play(_asked(op, "users:write", path=path))

    def test_a_name_of_a_key(self) -> None:
        op = Operation(id="op", method="POST", path="/op", scope="users:grant", idempotency=True, event=True, since="3.0")
        for item, want in ((None, "run:daily"), (ItemCall.item("pay_1", ""), "item:pay_1:daily"), (ItemCall.update(7, ""), "upd:7:daily")):
            with self.subTest(want):
                for _ in range(2):  # the author repeats a call without an answer
                    asked = play(_asked(op, "users:grant", item, key="daily"))
                    self.assertEqual(asked.headers["Idempotency-Key"] if asked else None, want)

    def test_what_becomes_of_the_failures_of_a_group(self) -> None:
        def group(*failures: Exception) -> Exception:
            return ExceptionGroup("of a TaskGroup", failures)

        def after(err: Exception, cause: Exception) -> Exception:
            err.__cause__ = cause
            return err

        refused, busy = ApiError(status=404, code="not_found"), ApiError(status=503, code="busy", temporary=True)
        scope, final, again = ScopeError(), Fail("no", retry=False), Fail("later", retry=True)
        for name, err, comes, answer in (
            ("scope", group(scope), False, ("failed", True)),
            ("a refusal for good", group(refused), False, ("not_found", False)),
            ("a refusal that passes", group(busy), True, ("busy", True)),
            ("within another", group(group(refused)), False, ("not_found", False)),
            ("a cause", after(ValueError(), group(refused)), False, ("not_found", False)),
            ("Fail goes before the group it is of", after(final, group(busy)), False, ("no", False)),
            ("one that passes among others", group(final, refused, busy), True, ("busy", True)),
            ("both pass", group(busy, again), True, ("later", True)),
            ("both do not", group(refused, final), False, ("no", False)),
            ("an unknown one", group(refused, ValueError()), True, ("failed", True)),
            ("the same twice", group(refused, refused), False, ("not_found", False)),
        ):
            with self.subTest(name):
                self.assertEqual((_comes_again(err), _code_of(err)), (comes, answer))

    def test_the_store_takes_no_number_for_bytes(self) -> None:
        self.assertEqual([_body("ю"), _body(b"a"), _body(bytearray(b"b")), _body(memoryview(b"c"))], ["ю".encode(), b"a", b"b", b"c"])
        for value in (3, [1, 2], None, {"a": 1}):
            with self.subTest(value), self.assertRaises(TypeError):
                _body(value)  # type: ignore[arg-type]

    def test_paths_a_page_may_not_ask_for(self) -> None:
        denied = ["", "users", "/mikan/v3/event", "//mikan/v3/event", "/x/../mikan/v3/event", "/./mikan/v3/event", "/%6dikan/v3/event"]
        denied += ["/MIKAN/v3/event", "/mikan", "/mikan?x=1", "/%20mikan/v3/event", "/mi%E2%84%AAan/v3/event", "/..%2fmikan", "/%2e%2e/mikan", "/x%5c..", "/x%252e", "/x\\..\\mikan"]
        denied += ["/mikan;x=1/v3/event", "/x/..;/mikan/v3/event", "/;/mikan/v3/event", "/mikan%3bx/v3/event", "/%3B/mikan"]
        denied += ["/a\nb", "/a%0ab", "/a%00", "/a b", "/имя", "/a#b", "/%zz", "/%2", "http://panel/x", "/" + "a" * 1024, "/a\n"]
        for path in denied:
            with self.subTest(path), self.assertRaises(Fail):
                request_of({"method": "http", "params": {"method": "GET", "path": path}})
        for path in ("/", "/api/orders?from=1;2&q=a%20b", "/a/%D0%B8", "/mikan-stats", "/x/mikan/", "/" + "a" * 1023):
            self.assertEqual(request_of({"method": "http", "params": {"method": "GET", "path": path}}).target, path)
        for call in ({"method": ".."}, {"method": "a/b"}, {"method": "a\n"}, {"method": "http"}, {"method": "http", "params": {"method": "get", "path": "/"}}, None):
            with self.subTest(call), self.assertRaises(Fail):
                request_of(call)

    def test_an_application_that_streams(self) -> None:
        async def streams(scope: Any, receive: Any, send: Any) -> None:
            gone = asyncio.create_task(_until_gone(receive))
            await send({"type": "http.response.start", "status": 200, "headers": []})
            for part in (b'{"a"', b":1}"):
                await asyncio.sleep(1)
                self.assertFalse(gone.done())
                await send({"type": "http.response.body", "body": part, "more_body": True})
            await send({"type": "http.response.body"})
            await gone

        async def floods(scope: Any, receive: Any, send: Any) -> None:
            await send({"type": "http.response.start", "status": 200})
            while True:
                await send({"type": "http.response.body", "body": b" " * 65536, "more_body": True})

        async def silent(scope: Any, receive: Any, send: Any) -> None: ...

        request = request_of({"method": "summary", "params": {}})
        caller = Caller(page="stats", admin_ref="adm_1", role="owner", lang="ru")

        async def called(app: AsgiApp) -> Any:
            return await call_app(app, request, caller, None, lambda work: asyncio.ensure_future(work()))

        self.assertEqual(play(called(streams)), {"a": 1})
        with self.assertRaisesRegex(Fail, "result_too_large"):
            play(called(floods))
        with self.assertRaises(AddonError):
            play(called(silent))


async def _until_gone(receive: Callable[[], Awaitable[Any]]) -> None:
    while (await receive())["type"] != "http.disconnect":
        pass


async def _asked(op: Operation, granted: str, item: ItemCall | None = None, **given: Any) -> Request | None:
    """The request a call comes to, None for one the grant does not open."""
    state = read_state({"token": "mat_x", "expires_in": 900, "addon_api": "3.0", "grant": {"scopes": [{"scope": granted}]}})
    sent: list[Request] = []

    class Sink:
        async def token(self) -> None: ...

        async def send(self, request: Request) -> Response:
            sent.append(request)
            return Response(204, {}, b"")

    session: Any = Sink()
    session.state = state
    shared = Shared(session, session, journal(recorded()[0]))
    try:
        await Calls(shared, Scope(), item).request(op, **given)
    except ScopeError:
        return None
    return sent[0]


class Egress(unittest.IsolatedAsyncioTestCase):
    async def test_the_proxy_is_for_the_hosts_alone(self) -> None:
        heard: dict[str, list[str]] = {"proxy": [], "panel": []}

        async def server(name: str) -> tuple[asyncio.Server, str]:
            async def serve(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
                heard[name].append((await reader.readline()).decode())
                length = 0
                while (line := await reader.readline()) not in (b"\r\n", b""):
                    if line.lower().startswith(b"content-length:"):
                        length = int(line.split(b":")[1])
                body = await reader.readexactly(length)
                answer = b"200 OK" if name == "panel" else b"403 Forbidden"
                writer.write(b"HTTP/1.1 %b\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%b" % (answer, length, body))
                await writer.drain()
                writer.close()

            listening = await asyncio.start_server(serve, "127.0.0.1", 0)
            return listening, "127.0.0.1:%d" % listening.sockets[0].getsockname()[1]

        proxy, proxy_at = await server("proxy")
        panel, panel_at = await server("panel")
        way_out = dict.fromkeys(("HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy"), f"http://{proxy_at}")
        async with proxy, panel:
            with mock.patch.dict(os.environ, {**way_out, "NO_PROXY": "", "no_proxy": ""}):
                async with outside() as net:
                    with self.assertRaises(httpx2.ProxyError):
                        await net.get("https://api.acme.dev/")
                http = Http(panel_at)
                answer = await http.send(Request(op="ack-addon-inbox", method="POST", path="/api/v1/addon/inbox/ack", body=b"{}"), "Bearer", Secret("mat_x"))
                await http.close()
        self.assertEqual(heard, {"proxy": ["CONNECT api.acme.dev:443 HTTP/1.1\r\n"], "panel": ["POST /api/v1/addon/inbox/ack HTTP/1.1\r\n"]})
        self.assertEqual((answer.status, answer.body), (200, b"{}"))


if __name__ == "__main__":
    unittest.main()
