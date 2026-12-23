"""The scenarios of the page of the examples, each against a stub of the panel. From the folder of the example:

python -m unittest discover -s tests
"""

import logging
import unittest
import warnings
from pathlib import Path

from panel import Panel, running

ACCOUNT = "GET /api/v1/accounts/acc_1"
INVOICES = "POST /api/v1/accounts/acc_1/invoices"
CHATS = "GET /api/v1/bot/chats"
SETTINGS = "GET /api/v1/addon/settings"


def rub(minor):
    return {"minor": minor, "currency": "RUB", "exp": 2}


STARS = {"method": "stars", "title": "Stars", "amount": {"minor": 150, "currency": "XTR", "exp": 0}}
CARD = {"method": "yookassa", "title": "Карта", "amount": rub(19900)}
OFFER = {"id": "t_3_30", "title": "Месяц", "summary": "30 дней"}
SUBSCRIPTION = {
    "user": 1042,
    "tariff": "Месяц",
    "tariff_id": 3,
    "state": "active",
    "expires_at": "2027-01-16T19:40:07Z",
    "device_count": 0,
    "device_limit": None,
    "device_mode": "bound",
    "traffic": {"used": 0, "limit": None, "left": None, "packages": 0, "resets_at": None},
    "vars": {"until": "16 января 2027"},
}
# The offers are of one id, and only the subscription tells them apart.
ACCOUNT_VIEW = {
    "account": "acc_1",
    "current": 1042,
    "lang": "ru",
    "menu_message_id": None,
    "balance": {"enabled": True, "amount": rub(5)},
    "subscriptions": [SUBSCRIPTION],
    "offers": [
        {**OFFER, "kind": "renew", "user": 1042, "prices": [STARS, CARD]},
        {**OFFER, "kind": "renew", "user": 1043, "prices": []},
        {**OFFER, "kind": "new", "prices": [STARS]},
    ],
}
PAID = {
    "type": "payment.paid",
    "user": 1042,
    "created": True,
    "account": "acc_1",
    "interaction": "itx_n",
    "state": "active",
    "vars": {"name": "Телефон", "title": "Месяц", "until": "16 января 2027", "amount": rub(19900)},
}


def said(number, text, link=None):
    mikan = {"account": "acc_1", "interaction": f"itx_{number}", **({"link": link} if link else {})}
    return {"update_id": number, "message": {"message_id": 1, "chat": {"id": 555, "type": "private"}, "text": text}, "mikan": mikan}


def pressed(number, data):
    query = {"id": "q", "from": {"id": 555}, "data": data}
    return {"update_id": number, "callback_query": query, "mikan": {"account": "acc_1", "interaction": "itx_same"}}


def notice_item(number, body):
    return {"id": number, "lease": f"l_{number}", "kind": "bot.notice", "deadline_ms": 60000, "body": {"tg_id": 555, **body}}


def buttons(message):
    """By their text, each as its callback_data, url or copy_text."""
    rows = message.get("reply_markup", {}).get("inline_keyboard", [])
    return {b["text"]: b.get("callback_data") or b.get("url") or b["copy_text"]["text"] for row in rows for b in row}


class BotTest(unittest.IsolatedAsyncioTestCase):
    maxDiff = None

    def setUp(self):
        logging.getLogger("mikan_addon").addHandler(logging.NullHandler())
        logging.getLogger("mikan_addon").propagate = False
        # The client of the Bot API lives as long as the process.
        warnings.simplefilter("ignore", ResourceWarning)

    async def test_menu(self):
        panel = Panel({ACCOUNT: ACCOUNT_VIEW, SETTINGS: {"values": {"welcome": "Привет!", "status_url": "https://status.example.com"}, "secrets": {}}})
        async with running(panel):
            panel.give("bot", said(1, "/start"))
            [menu] = await panel.sent(1)
            self.assertEqual(menu["text"], "Привет!\n\n• №1042: Месяц, до 16 января 2027\nБаланс: 0.05 RUB")
            want = {
                "Ссылка: №1042": "link:1042",
                "Продлить №1042: Месяц, 30 дней": "buy:1042:t_3_30",
                "Продлить №1043: Месяц, 30 дней": "buy:1043:t_3_30",
                "Месяц, 30 дней": "buy:0:t_3_30",
                "Статус сервиса": "https://status.example.com",
            }
            self.assertEqual(buttons(menu), want)
            read = await panel.wait(ACCOUNT, 1)  # one request draws it all
            self.assertEqual([headers["Mikan-Interaction"] for headers, _ in read], ["itx_1"])

    async def test_link_outcome(self):
        panel = Panel({ACCOUNT: ACCOUNT_VIEW})
        async with running(panel):
            panel.give("bot", said(1, "/start", {"result": "linked", "user": 1042}))
            panel.give("bot", said(2, "/start", {"result": "expired"}))
            sent = await panel.sent(4)  # each with the menu after it
            self.assertEqual(sent[0]["text"], "Подписка привязана.")
            self.assertIn("истёк", sent[2]["text"])

    async def test_subscription_link(self):
        panel = Panel()
        async with running(panel):
            panel.give("bot", pressed(1, "link:1042"))
            [message] = await panel.sent(1)
            self.assertTrue(message["text"].endswith("\n{{mikan:sub_link:1042}}"), message["text"])
            self.assertEqual(buttons(message), {"Скопировать": "{{mikan:sub_link:1042}}", "Подключить в Happ": "{{mikan:import:happ:1042}}"})

    async def test_purchase(self):
        made = {"payment": 7, "title": "Месяц", "status": "pending", "pay_url": "https://pay.example.com/7", "amount": rub(19900)}
        panel = Panel({ACCOUNT: ACCOUNT_VIEW, INVOICES: made})
        async with running(panel):
            panel.give("bot", pressed(1, "buy:1042:t_3_30"))
            self.assertEqual(buttons((await panel.sent(1))[0]), {"Stars: 150 XTR": "pay:1042:t_3_30:stars", "Карта: 199.00 RUB": "pay:1042:t_3_30:yookassa"})
            panel.give("bot", pressed(2, "pay:1042:t_3_30:yookassa"))
            panel.give("bot", pressed(3, "pay:0:t_3_30:stars"))
            self.assertEqual(buttons((await panel.sent(3))[1]), {"Оплатить 199.00 RUB": made["pay_url"]})
            want = [
                ("upd:2:0", {"kind": "renew", "offer": "t_3_30", "user": 1042, "method": "yookassa"}),
                ("upd:3:0", {"kind": "new", "offer": "t_3_30", "method": "stars"}),
            ]
            self.assertEqual([(headers["Idempotency-Key"], body) for headers, body in await panel.wait(INVOICES, 2)], want)
            panel.give("bot", pressed(4, "buy:1042:t_9_9"))
            self.assertIn("недоступно", (await panel.sent(4))[3]["text"])

    async def test_purchase_from_balance(self):
        for status, want in (("confirmation_pending", "Подтвердите"), ("paid", "Оплачено")):
            with self.subTest(status):
                panel = Panel({ACCOUNT: ACCOUNT_VIEW, INVOICES: {"title": "Месяц", "status": status, "amount": rub(19900)}})
                async with running(panel):
                    panel.give("bot", pressed(1, "pay:1042:t_3_30:balance"))
                    [message] = await panel.sent(1)
                    self.assertTrue(message["text"].startswith(want), message["text"])
                    self.assertEqual(buttons(message), {})

    async def test_stop(self):
        """An update begun when the addon is told to stop is brought to its end and confirmed."""
        panel = Panel()
        async with running(panel) as task:
            loop = task.get_loop()
            panel.on_call = lambda method: method == "answerCallbackQuery" and loop.call_soon_threadsafe(task.cancel)
            panel.give("bot", pressed(1, "link:1042"))
            await panel.sent(1)
        last = (await panel.wait("getUpdates", 1))[-1][1]
        self.assertEqual((last["offset"], last["timeout"]), (2, 0))

    async def test_payment_and_staff_post(self):
        chat = {"id": -100, "type": "supergroup", "title": "Заказы", "thread_id": 12, "granted_at": "2026-12-10T09:00:00Z"}
        panel = Panel({ACCOUNT: ACCOUNT_VIEW, CHATS: {"items": [chat]}})
        async with running(panel):
            panel.give("events", notice_item(80, PAID))
            told, staff, menu = await panel.sent(3)
            want = "Оплата 199.00 RUB прошла: Месяц. Подписка «Телефон» действует до 16 января 2027.\n\nСсылка подписки:\n{{mikan:sub_link:1042}}"
            self.assertEqual(told["text"], want)
            self.assertEqual(staff, {"chat_id": -100, "message_thread_id": 12, "text": "Оплата 199.00 RUB: Месяц."})
            self.assertEqual(menu["chat_id"], 555)
            self.assertEqual((await panel.wait(ACCOUNT, 1))[0][0]["Mikan-Interaction"], "itx_n")
            self.assertEqual((await panel.wait("POST /api/v1/addon/inbox/ack", 1))[0][1]["upto"], 80)

    async def test_no_staff_post(self):
        """The stub fails the test on a call for the chats."""
        for name, panel in {
            "no scope": Panel({ACCOUNT: ACCOUNT_VIEW}, scopes=("bot:holder", "bot:notices", "accounts:read")),
            "off": Panel({ACCOUNT: ACCOUNT_VIEW, SETTINGS: {"values": {"staff_posts": False}, "secrets": {}}}),
        }.items():
            with self.subTest(name):
                async with running(panel):
                    panel.give("events", notice_item(80, PAID))
                    self.assertEqual((await panel.sent(2))[1]["chat_id"], 555)

    async def test_notice_texts(self):
        name = {"name": "А"}
        notices = [
            ({"type": "user.expired", "vars": name}, "Подписка «А» закончилась."),  # refused, and passed over
            ({"type": "account.transfer.confirmed", "state": "active", "vars": name}, "Подписка «А» теперь ваша."),
            ({"type": "account.transfer.confirmed", "vars": name}, "Подписка «А» отвязана."),
            ({"type": "account.transfer.declined", "state": "active", "vars": name}, "Подписка «А» осталась у вас."),
            ({"type": "of.a_later_panel", "vars": {}}, None),
            ({"type": "balance.topup", "vars": {"status": "rejected", "reason": "Нет чека", "amount": rub(100)}}, "Пополнение на 1.00 RUB отклонено. Нет чека"),
        ]
        panel = Panel(refuse={"sendMessage": (403, "Forbidden: bot was blocked by the user")})
        async with running(panel):
            for number, (body, _) in enumerate(notices, 80):
                panel.give("events", notice_item(number, body))
            want = [text for _, text in notices if text]
            self.assertEqual([message["text"] for message in await panel.sent(len(want))], want)

    async def test_settings(self):
        panel = Panel({CHATS: {"items": []}})
        async with running(panel):
            for name, kind, body, want in (
                ("good", "configure", {"settings": {"welcome": "Привет", "status_url": "https://status.example.com"}}, []),
                ("bad", "configure", {"settings": {"welcome": "я" * 1001, "status_url": "http://status.example.com"}}, ["welcome/too_long", "status_url/not_https"]),
                ("check", "check", {}, ["staff_posts/no_chat"]),
            ):
                panel.give("control", {"id": name, "lease": f"l_{name}", "kind": kind, "deadline_ms": 30000, "body": body})
                [(_, answer)] = await panel.wait(f"POST /api/v1/addon/inbox/l_{name}", 1)
                self.assertEqual([f"{p['field']}/{p['code']}" for p in answer["result"].get("problems", ())], want, name)

    def test_no_key_by_hand(self):
        """The keys of the changes are the SDK's: one made by hand would be of an interaction, and two presses in
        it would make one invoice."""
        for source in Path(__file__).parent.parent.glob("*.py"):
            self.assertNotIn("idempotency-key", source.read_text("utf-8").lower(), source.name)


if __name__ == "__main__":
    unittest.main()
