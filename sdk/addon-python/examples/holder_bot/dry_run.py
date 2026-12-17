"""--dry-run: the real code against a stand-in panel that answers from the spec's examples.

Every request is printed instead of sent, so an author sees the whole plan of one session:
handshake, settings, granted chats, one round of updates and one round of the inbox.
"""

import json
import re
import threading

from app import App
from credentials import Secret
from transport import Response

API = "http://172.30.0.1:8081"
BOT_API = "http://172.30.0.1:8081"
ACCOUNT = "acc_Q5TZ2M4K7W3C9R1B6N0D"
INTERACTION = "itx_7QmDRYRUN"
PRINT_BODY_CHARS = 400


def run() -> int:
    transport = StandInPanel()
    app = App(transport, API, BOT_API, Secret("mab_dry-run"), Secret("7:mbt_dry-run"), threading.Event())
    _say("session and settings")
    app.panel.handshake()
    app.prepare()
    _say("one round of getUpdates: /start after binding, buy, pay, link")
    app.updates.run_once()
    _say("three rounds of the inbox: configure with a payment notice, check, then settings.changed")
    app.inbox.run_once()
    app.inbox.run_once()
    app.inbox.run_once()
    _say(f"done: {transport.count} requests, none sent")
    return 0


def _say(text: str) -> None:
    print(f"\n== {text}")


class StandInPanel:
    """Matches a request to a canned answer; the first matching rule wins."""

    def __init__(self):
        self.count = 0
        self._served: dict[str, int] = {}
        self._rules = [
            ("POST", r"/api/v1/addon/session$", _session),
            ("GET", r"/api/v1/addon/settings$", lambda _: _settings()),
            ("GET", r"/api/v1/bot/chats$", lambda _: _chats()),
            ("GET", r"/api/v1/accounts/[^/?]+\?", lambda _: _account()),
            ("POST", r"/api/v1/accounts/[^/]+/invoices$", lambda _: _invoice()),
            ("POST", r"/api/v1/addon/inbox/poll$", self._in_turn("poll", _inbox_rounds(), {"items": []})),
            ("POST", r"/api/v1/addon/inbox/", lambda _: {}),
            ("POST", r"/getUpdates$", self._in_turn("updates", [_telegram(_updates())], _telegram([]))),
            ("POST", r"/bot[^/]+/sendMessage$", lambda _: _telegram({"message_id": 100 + self.count})),
            ("POST", r"/bot[^/]+/\w+$", lambda _: _telegram(True)),
            ("GET", r"^https://status\.example\.com/", lambda _: None),
        ]

    def send(self, request) -> Response:
        self.count += 1
        _print_request(request)
        for method, pattern, answer in self._rules:
            if method == request.method and re.search(pattern, request.url):
                payload = answer(request)
                return Response(200, b"" if payload is None else json.dumps(payload, ensure_ascii=False).encode())
        raise AssertionError(f"no stand-in answer for {request.method} {request.url}")

    def _in_turn(self, name: str, answers: list, after):
        """Gives the answers one per request, then `after` for every later one."""
        def answer(_request):
            served = self._served.get(name, 0)
            self._served[name] = served + 1
            return answers[served] if served < len(answers) else after
        return answer


def _print_request(request) -> None:
    url = re.sub(r"/bot[^/]+/", "/bot<n>:mbt_***/", request.url)
    via = "  (через egress-прокси)" if request.via_egress else ""
    marks = [name for name in ("Mikan-Interaction", "Idempotency-Key") if name in request.headers]
    extra = "".join(f"\n     {name}: {request.headers[name]}" for name in marks)
    if "Authorization" in request.headers:
        # Only the scheme: Bootstrap for the handshake, Bearer mat_ for everything else.
        scheme = request.headers["Authorization"].split(" ", 1)[0]
        extra = f"\n     Authorization: {scheme} ***" + extra
    print(f"-> {request.method} {url}{via}{extra}")
    if request.body:
        body = request.body.decode()
        print("     " + (body if len(body) <= PRINT_BODY_CHARS else body[:PRINT_BODY_CHARS] + "…"))


def _telegram(result) -> dict:
    return {"ok": True, "result": result}


def _session(_request) -> dict:
    # The shape shown in the addons-v3/runtime docs.
    scopes = ["bot:holder", "bot:notices", "bot:chats", "accounts:read", "billing:invoice"]
    return {"token": "mat_dry-run", "expires_in": 900, "addon_api": "3.0",
            "addon": {"iid": "holder-bot-py", "ref": "example/holder-bot-py", "version": "0.1.0", "epoch": 1},
            "features": ["bot.holder"],
            "grant": {"rev": 1, "state": "active", "scopes": [{"scope": s} for s in scopes]},
            "limits": {"rps": 20, "mutations": 5},
            "inbox": {"lanes": ["interactive", "events", "jobs", "control"], "max_wait_ms": 25000}}


def _settings() -> dict:
    return {"values": {"welcome": "Здравствуйте! Это бот сервиса.", "staff_posts": True,
                       "status_url": "https://status.example.com/"}}


def _chats() -> dict:
    return {"items": [{"id": -1001234567890, "type": "supergroup", "title": "Персонал",
                       "thread_id": 7, "granted_at": "2026-12-15T10:00:00Z"}]}


def _account() -> dict:
    month = {"minor": 19900, "currency": "RUB", "exp": 2}
    return {"account": ACCOUNT, "current": 1042,
            "subscriptions": [{"user": 1042, "name": "Телефон", "tariff": "Месяц", "until": "2026-12-20"}],
            "balance": {"minor": 5000, "currency": "RUB", "exp": 2},
            "offers": [{"id": "t_month", "kind": "renew", "user": 1042, "title": "Месяц", "price": month,
                        "methods": [{"id": "yookassa", "title": "Картой"}, {"id": "stars", "title": "Stars"}]}]}


def _invoice() -> dict:
    return {"id": "inv_1", "amount": {"minor": 19900, "currency": "RUB", "exp": 2},
            "pay_url": "https://yoomoney.ru/checkout/payments/v2/contract?orderId=dry-run"}


def _private_chat() -> dict:
    return {"id": 5550123, "type": "private"}


def _updates() -> list[dict]:
    mikan = {"account": ACCOUNT, "interaction": INTERACTION}
    sender = {"id": 5550123, "is_bot": False, "first_name": "Подписчик"}
    message = {"message_id": 90, "chat": _private_chat(), "from": sender}

    def press(update_id: int, data: str) -> dict:
        return {"update_id": update_id, "mikan": mikan,
                "callback_query": {"id": f"cb{update_id}", "from": sender, "message": message, "data": data}}

    return [
        # The panel bound the subscription by code and replaced the text with a bare /start.
        {"update_id": 501, "mikan": {**mikan, "link": {"result": "linked", "user": 1042}},
         "message": {**message, "message_id": 91, "text": "/start"}},
        press(502, "buy:t_month"),
        press(503, "pay:renew:1042:t_month:yookassa"),
        press(504, "link:1042"),
    ]


def _inbox_rounds() -> list[dict]:
    # The control lane has one item in flight (see the addons-v3/runtime docs), so check and
    # settings.changed come in the next polls; the latter makes the holder read the settings again.
    notice = {"type": "payment.paid", "tg_id": 5550123, "user": 1042,
              "account": "acc_Q5TZ2M4K7W3C9R1B6N0D", "interaction": "itx_9Zx",
              "tariff_id": 3, "state": "active", "expires_at": "2027-01-20T19:40:07Z",
              "vars": {"name": "Телефон", "tariff": "Месяц", "until": "2027-01-20",
                       "amount": {"minor": 19900, "currency": "RUB", "exp": 2}, "kind": "renew"}}
    configure = {"id": "cfg_1", "lease": "l_c1", "lane": "control", "kind": "configure", "deadline_ms": 30000,
                 "body": {"settings": {"welcome": "Привет!", "staff_posts": True,
                                       "status_url": "http://insecure.example"},
                          "secrets_set": []}}
    check = {"id": "chk_1", "lease": "l_c2", "lane": "control", "kind": "check", "deadline_ms": 30000, "body": {}}
    changed = {"id": "set_2", "lease": "l_c3", "lane": "control", "kind": "settings.changed", "deadline_ms": 30000,
               "body": {"rev": 2}}
    event = {"id": 81240, "lease": "l_e1", "lane": "events", "kind": "bot.notice", "body": notice}
    return [{"items": [configure, event]}, {"items": [check]}, {"items": [changed]}]
