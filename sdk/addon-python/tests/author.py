"""The handlers of a scenario, written as an author writes them."""

from __future__ import annotations

import asyncio
import json
from typing import Any

import httpx2

from mikan_addon import Addon, ApiError, CheckResult, Ctx, Fail, KvConflict, NamedKeyError, NoAnswer, Problem, ScopeError, UnsupportedError, kv
from mikan_addon.gen.api import Operation

from .panel import Asked

_CALLER = ("stats", "adm_1", "owner", "ru")


class Author:
    def __init__(self, case: dict[str, Any]) -> None:
        self._handlers = case.get("handlers", {})
        self._updates = case.get("updates", [])
        self.handled = dict.fromkeys(self._handlers, 0)
        self.faults: list[str] = []

    def register(self, addon: Addon) -> None:
        for kind in self._handlers:
            self._register(addon, kind)

    def _register(self, addon: Addon, kind: str) -> None:
        async def told(ctx: Ctx) -> None:
            await self.act(ctx, kind)

        async def taken(item: Any, ctx: Ctx) -> Any:
            return await self.act(ctx, kind)

        async def problems(values: Any, ctx: Ctx) -> Any:
            return await self._problems(ctx, kind)

        async def check(ctx: Ctx) -> Any:
            found = await self._problems(ctx, kind)
            status = self._last(kind).get("status")
            return CheckResult(status=status, problems=found) if status else found

        async def migrate(version: str, ctx: Ctx) -> None:
            want = self._handlers[kind][min(self.handled[kind], len(self._handlers[kind]) - 1)].get("from", version)
            self._expect(version == want, f"the migration is from {version}, want {want}")
            await self.act(ctx, kind)

        async def updates(ctx: Ctx) -> None:
            for update in self._updates:
                await self.act(await addon.from_update(update), kind)

        if kind == "configure":
            addon.settings_check(problems)
        elif kind == "check":
            addon.check(check)
        elif kind == "lifecycle.migrate":
            addon.migrate(migrate)
        elif kind == "grant.changed":
            addon.grant_changed(told)
        elif kind == "settings.changed":
            addon.settings_changed(told)
        elif kind == "bot.notice":
            addon.notice(taken)
        elif kind == "ui.rpc":
            addon.page_rpc(self._serve)
        elif kind == "update":
            addon.background(updates)
        else:
            addon.handle(kind)(taken)

    def _expect(self, true: bool, otherwise: str) -> None:
        if not true:
            self.faults.append(otherwise)

    def _last(self, kind: str) -> dict[str, Any]:
        """The action the handler of kind did last."""
        actions = self._handlers[kind]
        return actions[min(self.handled[kind], len(actions)) - 1]

    async def act(self, ctx: Any, kind: str) -> Any:
        self.handled[kind] += 1
        do = self._last(kind)
        for use in do.get("do", ()):
            await self._expected(str(use), use.get("error", ""), self._use(ctx, use))
        for call in do.get("calls", ()):
            for _ in range(call.get("times", 1)):
                await self._expected(call["op"]["id"], call.get("error", ""), self._call(ctx, call))
        await asyncio.sleep(do.get("sleep_ms", 0) / 1000)
        if do.get("panic"):
            raise RuntimeError("the proxy http://mbt_test@10.0.0.1")
        if do.get("fail"):
            raise ValueError("the partner does not answer: mat_test_1")
        if "error" in do:
            raise Fail(do["error"]["code"], retry=do["error"].get("retry", False), reason="the author's reason")
        return do.get("result")

    async def _expected(self, what: str, want: str, work: Any) -> None:
        """Lets the error of work fail the handler, unless it is the one the case wants."""
        try:
            await work
            got = "none"
        except Exception as err:
            if not want:
                raise
            got = _code_of(err)
        if want:
            self._expect(got == want, f"{what}: {got}, want {want}")

    @staticmethod
    async def _call(ctx: Any, call: dict[str, Any]) -> None:
        # The operations of the scenarios are not of the contract, so they go below the client's methods.
        calls = ctx if hasattr(ctx, "request") else ctx.kv._calls
        op = Operation(**{"since": "", **call["op"]})
        await calls.request(op, body=call.get("body"), key=call.get("key"))

    async def _problems(self, ctx: Ctx, kind: str) -> list[Problem]:
        await self.act(ctx, kind)
        return [Problem(**one) for one in self._last(kind).get("problems", ())]

    async def _use(self, ctx: Ctx, use: dict[str, Any]) -> None:
        if "settings" in use:
            for name, want in use["settings"].items():
                self._expect(ctx.settings[name] == want, f"the setting {name} is {ctx.settings[name]}")
        elif "can" in use:
            for asked, want in use["can"].items():
                self._expect(ctx.can(*asked.split()) == want, f"can({asked}) is not {want}")
        elif "degraded" in use:
            ctx.degraded(use["degraded"]["code"], use["degraded"].get("message", {}))
        elif "recovered" in use:
            ctx.recovered(use["recovered"])
        elif "subject" in use:
            account = ctx.subject.account if ctx.subject else ""
            linked = (ctx.subject.link.user or 0) if ctx.subject and ctx.subject.link else 0
            self._expect((account, linked) == (use["subject"], use.get("linked", 0)), f"the subject is {account} with {linked}")
        elif "fetch" in use:
            asked = use["fetch"]
            answer = await ctx.secrets.fetch(asked["method"], asked["url"], secrets=asked["secrets"], headers=asked["headers"], body=asked["body"])
            self._expect((answer.status, answer.text()) == (asked["status"], asked["answer"]), f"the host answered {answer}")
        elif "verify" in use:
            asked = use["verify"]
            valid = await ctx.secrets.verify(asked["secret"], asked["alg"], asked["data"], asked["mac"])
            self._expect(valid == asked["valid"], f"the signature by {asked['alg']} is valid: {valid}")
        elif "kv" in use:
            got = await self._store(ctx.kv, use["kv"])
            self._expect(got == use["kv"].get("want", ""), f"kv {use['kv']} gave {got}")

    async def _store(self, store: kv.Store, use: dict[str, Any]) -> str:
        key = use.get("key", "")
        conditions = _conditions(use)
        if use["op"] == "get":
            entry = await store.get(key)
            if entry is None:
                raise LookupError
            self._expect(entry.version == use["version"], f"kv {key} is of the version {entry.version}")
            return entry.text()
        if use["op"] == "put":
            await store.put(key, use["value"], **conditions)
        elif use["op"] == "delete":
            await store.delete(key, **conditions)
        elif use["op"] == "incr":
            total = await store.incr(key, use["by"])
            self._expect(total == use.get("version"), f"kv {key} counts {total}")
        elif use["op"] == "list":
            return " ".join([f"{one.key}={one.text()}" async for one in store.all(key)])
        else:
            results = await store.batch([_operation(one) for one in use["batch"]])
            return " ".join(_shown(one, asked["op"]) for one, asked in zip(results, use["batch"], strict=True))
        return ""

    async def _serve(self, scope: Any, receive: Any, send: Any) -> None:
        """The application behind the pages."""
        ctx = scope["mikan"]
        caller = ctx.caller
        self._expect((caller.page, caller.admin_ref, caller.role, caller.lang) == _CALLER, f"the caller is {caller}")
        await self.act(ctx, "ui.rpc")
        answer = self._last("ui.rpc")["http"]
        path = scope["raw_path"].decode() + ("?" + scope["query_string"].decode() if scope["query_string"] else "")
        asked = Asked(scope["method"], path, httpx2.Headers(scope["headers"]), (await receive())["body"])
        self._expect("want" not in answer or asked.fits(answer["want"]), f"the application got {asked.method} {asked.path} {asked.headers} {asked.raw!r}")
        headers = [(name.encode(), value.encode()) for name, value in answer.get("headers", {}).items()]
        await send({"type": "http.response.start", "status": answer["status"], "headers": headers})
        body = answer.get("body")
        await send({"type": "http.response.body", "body": b"" if body is None else (body if isinstance(body, str) else json.dumps(body)).encode()})


def _conditions(use: dict[str, Any]) -> dict[str, Any]:
    return {name: use[given] for name, given in (("ttl", "ttl_s"), ("if_absent", "if_absent"), ("if_version", "if_version")) if given in use}


def _operation(use: dict[str, Any]) -> kv.Read | kv.Write | kv.Remove:
    if use["op"] == "get":
        return kv.Read(use["key"])
    if use["op"] == "put":
        return kv.Write(use["key"], json.loads(use["value"]), **_conditions(use))
    return kv.Remove(use["key"], **_conditions(use))


def _shown(result: kv.Result, op: str) -> str:
    if result.error is not None:
        return f"{result.key}:{_code_of(result.error)}"
    return f"{result.key}={result.value.decode()}" if op == "get" and result.value is not None else result.key


def _code_of(err: Exception) -> str:
    if isinstance(err, ApiError):
        return err.code
    kinds = {LookupError: "not_found", KvConflict: "conflict", ScopeError: "scope", UnsupportedError: "unsupported", NamedKeyError: "key", NoAnswer: "broken"}
    return next((code for kind, code in kinds.items() if isinstance(err, kind)), repr(err))
