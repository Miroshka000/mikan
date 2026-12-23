"""Plays the scenarios of testdata/addons-v3/sdk, which the SDKs of all languages share."""

from __future__ import annotations

import asyncio
import hashlib
import io
import json
import logging
import re
import tempfile
import unittest
from pathlib import Path
from typing import Any

from mikan_addon import Addon
from mikan_addon.bundle import Bundle
from mikan_addon.client import Calls
from mikan_addon.client import Panel as Shared
from mikan_addon.errors import Refused
from mikan_addon.inbox import Item
from mikan_addon.log import Journal, journal
from mikan_addon.runner import Runner, RunnerOptions
from mikan_addon.scope import News
from mikan_addon.session import Session, SessionConfig
from mikan_addon.transport import Http, Transport

from .author import Author
from .clock import play
from .panel import ADDRESS, ROOT, Panel, cases

_CASE_LIMIT = 24 * 3600
_ARCHIVE = b"the archive of the pages"
# The credentials, the panel's address and the text all bodies of the scenarios have: a journal must have
# none of them.
LEAKS = re.compile(r"m(ab|at|bt)_|10\.77\.0\.1|sekret")


def manifest(over: dict[str, Any], *, pages: bool = False) -> dict[str, Any]:
    base = json.loads((ROOT / "testdata/addons-v3/manifests/valid/referrals.json").read_text("utf-8"))
    if pages:
        base["contributes"]["ui"]["bundle"] = "sha256:" + hashlib.sha256(_ARCHIVE).hexdigest()
    else:
        del base["contributes"]["ui"]
    return {**base, **over}


def recorded() -> tuple[logging.Logger, io.StringIO]:
    text = io.StringIO()
    logger = logging.Logger("test")
    logger.addHandler(logging.StreamHandler(text))
    return logger, text


def runtime(case: dict[str, Any], panel: Panel, bootstrap: Path, author: Author, log: Journal) -> Runner:
    """The runtime alone, as Run assembles it."""
    http = Http(ADDRESS, panel)
    bundle = Bundle(sha256="sha256:test", content=case["bundle"].encode()) if "bundle" in case else None
    # The scenario of the handshake has the name of the SDK of Go in it.
    config = SessionConfig(sdk="go/1.0.0", ref="acme/referrals", version="1.4.0", bootstrap_file=str(bootstrap), ui_bundle=bundle.sha256 if bundle else "")
    session = Session(http, config, log, News())
    transport = Transport(http, session)
    shared = Shared(transport, session, log)

    async def handle(item: Item, until: float) -> Any:
        return await author.act(Calls(shared, runner.handling, item.call()), item.kind)

    options = RunnerOptions(bundle=bundle, contained=not case.get("external"))
    runner = Runner(session, transport, dict.fromkeys(case.get("handlers", {}), handle), options, log)
    return runner


def whole(case: dict[str, Any], panel: Panel, bootstrap: Path, author: Author, logger: logging.Logger) -> Addon:
    pages = "ui.rpc" in case["handlers"]
    addon = Addon(manifest(case["manifest"], pages=pages), panel=ADDRESS, bootstrap_file=str(bootstrap), logger=logger)
    addon._network, addon._dirs = panel, [bootstrap.parent]
    if pages:
        (bootstrap.parent / "ui.tar.gz").write_bytes(_ARCHIVE)
    author.register(addon)
    return addon


async def perform(case: dict[str, Any], folder: Path) -> list[str]:
    """Plays a case and gives what went otherwise than it says."""
    bootstrap = folder / "bootstrap"
    panel, author = Panel(case, bootstrap), Author(case)
    logger, text = recorded()
    want = case.get("want", {})
    if "manifest" in case:
        addon = whole(case, panel, bootstrap, author, logger)
        run = addon._assemble()
        runner, work = run.runner, run.serve()
    else:
        runner = runtime(case, panel, bootstrap, author, journal(logger))
        work = runner.run()

    async def terminate() -> None:
        if "stop_at_ms" in case:
            await asyncio.sleep(case["stop_at_ms"] / 1000)
        else:
            await panel.done()
            await asyncio.sleep(1)
        if not want.get("exit"):
            runner.stop()

    term = asyncio.create_task(terminate())
    exit = ""
    try:
        async with asyncio.timeout(_CASE_LIMIT):
            await work
    except Refused as err:
        exit = err.code
        logger.warning("%s", err)
    except TimeoutError:
        exit = "the end of the case"
    end = asyncio.get_running_loop().time() * 1000
    term.cancel()
    await asyncio.wait({term})
    faults = panel.faults() + author.faults
    if exit != want.get("exit", ""):
        faults.append(f"it ended with {exit!r}")
    if "end_ms" in want and not want["end_ms"][0] - 1 <= end <= want["end_ms"][1] + 1:
        faults.append(f"it ended after {end:.0f} ms, want {want['end_ms']}")
    faults += [f"{kind} handled {author.handled[kind]} times, want {times}" for kind, times in want.get("handled", {}).items() if author.handled[kind] != times]
    if leak := LEAKS.search(text.getvalue()):
        faults.append(f"the journal has {leak[0]} in it")
    if left := asyncio.all_tasks() - {asyncio.current_task()}:
        faults.append(f"tasks are left: {left}")
    return [*faults, text.getvalue()] if faults else []


class Scenarios(unittest.TestCase):
    def test_all(self) -> None:
        found = cases()
        self.assertTrue(found)
        for name, case in found:
            with self.subTest(name), tempfile.TemporaryDirectory() as folder:
                if faults := play(perform(case, Path(folder))):
                    self.fail("\n".join(faults))


if __name__ == "__main__":
    unittest.main()
