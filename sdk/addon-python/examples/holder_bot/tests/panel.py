"""A stub with what the example asks of the real panel. It answers the operations by answers and keeps the
calls."""

import asyncio
import json
import tempfile
import threading
import time
from collections import defaultdict
from contextlib import asynccontextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest import mock

from holder import holder

TOKEN = "1:mbt_test"
WAIT_S = 10
POLL_S = 0.05  # of the stub, for a poll with nothing to give
SCOPES = ("bot:holder", "bot:notices", "bot:chats", "accounts:read", "billing:invoice")


class Panel:
    def __init__(self, answers=None, scopes=SCOPES, refuse=None):
        self.answers = answers or {}  # by "METHOD path"
        self.scopes = scopes
        self.refuse = refuse or {}  # by the method of the Bot API, its first call: (status, description)
        self.on_call = lambda method: None  # of the Bot API, before its answer
        self.calls = []  # (path, headers, body); of the Bot API path is the method alone
        self.strays = []
        self._queue = defaultdict(list)

    def give(self, lane, item):
        """Puts an item into a lane, or an update into the lane bot."""
        self._queue[lane].append({"lane": lane, **item})

    async def wait(self, path, count):
        """The calls of path, once there are count: their headers and bodies."""
        until = time.monotonic() + WAIT_S
        while len(found := [(headers, body) for called, headers, body in self.calls if called == path]) < count:
            if time.monotonic() > until:
                raise AssertionError(f"no {count} calls of {path}: {[(c[0], c[2]) for c in self.calls]}")
            await asyncio.sleep(0.002)
        return found

    async def sent(self, count):
        return [body for _, body in await self.wait("sendMessage", count)]

    def answer(self, path, headers, body):
        of_bot = f"POST /bot{TOKEN}/"
        if path.startswith(of_bot):
            return self._answer_bot(path.removeprefix(of_bot), headers, body)
        self.calls.append((path, headers, body))
        if path == "POST /api/v1/addon/session":
            return 200, self._session()
        if path == "POST /api/v1/addon/inbox/poll":
            return 200, {"items": self._take(body["lanes"][0])}
        if path in self.answers:
            return 200, self.answers[path]
        if path == "GET /api/v1/addon/settings":
            return 200, {"values": {}, "secrets": {}}
        if path.startswith("POST /api/v1/addon/"):  # ack, an answer to an item, the status
            return 200, {}
        self.strays.append(path)
        return 404, {"detail": "not_found"}

    def _answer_bot(self, method, headers, body):
        self.calls.append((method, headers, body))
        if method == "getUpdates":
            return 200, {"ok": True, "result": self._take("bot")}
        self.on_call(method)
        if method in self.refuse:
            status, description = self.refuse.pop(method)
            return status, {"ok": False, "error_code": status, "description": description}
        return 200, {"ok": True, "result": {"message_id": 1}}

    def _take(self, lane):
        """What is in a lane, after a while when it is empty."""
        until = time.monotonic() + POLL_S
        while not self._queue[lane] and time.monotonic() < until:
            time.sleep(0.002)
        items, self._queue[lane] = self._queue[lane], []
        return items

    def _session(self):
        return {
            "token": "mat_test",
            "expires_in": 900,
            "addon_api": "3.0",
            "features": [],
            "addon": {"iid": "holder-bot-py", "ref": "example/holder-bot-py", "version": "0.1.0", "epoch": 1},
            "grant": {"rev": 1, "state": "active", "scopes": [{"scope": one} for one in self.scopes], "denied_optional": [], "inactive": []},
            "limits": {"rps": 200, "mutations": 5},
            "inbox": {"lanes": ["control", "events"], "max_wait_ms": 25000},
        }


@asynccontextmanager
async def running(panel):
    """The example at work against the stub; gives its task, which a test may cancel as a stop does."""

    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def _serve(self):
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            path = f"{self.command} {self.path.split('?')[0]}"
            status, body = panel.answer(path, self.headers, json.loads(raw) if raw else {})
            out = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(out)))
            self.end_headers()
            self.wfile.write(out)

        do_GET = do_POST = _serve

        def log_message(self, *_):
            pass

        def handle(self):
            try:
                super().handle()
            except ConnectionError:  # the addon has gone
                pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True).start()
    address = f"127.0.0.1:{server.server_port}"
    with tempfile.TemporaryDirectory() as folder, mock.patch.dict("os.environ", MIKAN_BOT_API=address, MIKAN_BOT_TOKEN_FILE=""):
        Path(folder, "bootstrap").write_text("mab_test")
        Path(folder, "bot_token").write_text(TOKEN)
        task = asyncio.create_task(holder(panel=address, bootstrap_file=str(Path(folder, "bootstrap"))).serve())
        try:
            yield task
        finally:
            if not task.cancelling():  # a second one would not let the addon finish
                task.cancel()
            await asyncio.wait([task])
            server.shutdown()
            server.server_close()
    if not task.cancelled() and task.exception():
        raise task.exception()
    if panel.strays:
        raise AssertionError(f"the example calls {panel.strays}")
