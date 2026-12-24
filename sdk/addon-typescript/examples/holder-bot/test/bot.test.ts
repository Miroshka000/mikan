import assert from "node:assert/strict";
import { readdir, readFile } from "node:fs/promises";
import { test } from "node:test";
import { buttonsOf, Panel } from "./panel.ts";

// The scenarios of the page of the examples, each against a stub of the panel.

const ACCOUNT = "GET /api/v1/accounts/acc_1";
const INVOICES = "POST /api/v1/accounts/acc_1/invoices";
const CHATS = "GET /api/v1/bot/chats";
const SETTINGS = "GET /api/v1/addon/settings";

const stars = { method: "stars", title: "Stars", amount: { minor: 150, currency: "XTR", exp: 0 } };
const rub = (minor: number) => ({ minor, currency: "RUB", exp: 2 });
const offer = { id: "t_3_30", title: "Месяц", summary: "30 дней" };

/** Two subscriptions with offers of one id, which only the subscription tells apart. */
const account = {
  account: "acc_1",
  current: 1042,
  lang: "ru",
  menu_message_id: null,
  balance: { enabled: true, amount: rub(5) },
  subscriptions: [{ user: 1042, tariff: "Месяц", state: "active", vars: { until: "16 января 2027" } }],
  offers: [
    { ...offer, kind: "renew", user: 1042, prices: [stars, { method: "yookassa", title: "Карта", amount: rub(19900) }] },
    { ...offer, kind: "renew", user: 1043, prices: [] },
    { ...offer, kind: "new", prices: [stars] },
  ],
};

const said = (id: number, text: string, link?: object) => ({
  update_id: id,
  message: { message_id: 1, chat: { id: 555, type: "private" }, text },
  mikan: { account: "acc_1", interaction: `itx_${id}`, ...(link && { link }) },
});

const pressed = (id: number, data: string) => ({
  update_id: id,
  callback_query: { id: "q", from: { id: 555 }, data },
  mikan: { account: "acc_1", interaction: "itx_same" },
});

const noticeItem = (id: number, body: object) => ({ id, lease: `l_${id}`, kind: "bot.notice", deadline_ms: 60_000, body: { tg_id: 555, ...body } });

const paid = {
  type: "payment.paid",
  user: 1042,
  created: true,
  account: "acc_1",
  interaction: "itx_n",
  state: "active",
  vars: { name: "Телефон", title: "Месяц", until: "16 января 2027", amount: rub(19900) },
};

test("the menu is one request", async (t) => {
  const panel = await Panel.start(t, { answers: { [ACCOUNT]: account, [SETTINGS]: { values: { welcome_text: "Привет!" }, secrets: {} } } });
  panel.give("bot", said(1, "/start"));
  const [menu] = await panel.sent(1);
  assert.equal(menu?.text, "Привет!\n\n• №1042: Месяц, до 16 января 2027\nБаланс: 0.05 RUB");
  assert.deepEqual(buttonsOf(menu), {
    "Ссылка: №1042": "link:1042",
    "Продлить №1042: Месяц, 30 дней": "buy:1042:t_3_30",
    "Продлить №1043: Месяц, 30 дней": "buy:1043:t_3_30",
    "Месяц, 30 дней": "buy:0:t_3_30",
  });
  const read = await panel.wait(ACCOUNT, 1);
  assert.deepEqual(read.map(({ headers }) => headers["mikan-interaction"]), ["itx_1"]);
});

test("the outcome of a link is told", async (t) => {
  const panel = await Panel.start(t, { answers: { [ACCOUNT]: account } });
  panel.give("bot", said(1, "/start", { result: "linked", user: 1042 }));
  panel.give("bot", said(2, "/start", { result: "expired" }));
  const sent = await panel.sent(4); // each with the menu after it
  assert.equal(sent[0]?.text, "Подписка привязана.");
  assert.match(sent[2]?.text ?? "", /истёк/);
});

test("the link of a subscription goes as a placeholder", async (t) => {
  const panel = await Panel.start(t);
  panel.give("bot", pressed(1, "link:1042"));
  const [message] = await panel.sent(1);
  assert.ok(message?.text.endsWith("\n{{mikan:sub_link:1042}}"), message?.text);
  assert.deepEqual(buttonsOf(message), { "Скопировать": "{{mikan:sub_link:1042}}", "Подключить в Happ": "{{mikan:import:happ:1042}}" });
});

test("a purchase", async (t) => {
  const invoice = { payment: 7, title: "Месяц", status: "pending", pay_url: "https://pay.example.com/7", amount: rub(19900) };
  const panel = await Panel.start(t, { answers: { [ACCOUNT]: account, [INVOICES]: invoice } });
  panel.give("bot", pressed(1, "buy:1042:t_3_30"));
  assert.deepEqual(buttonsOf((await panel.sent(1))[0]), { "Stars: 150 XTR": "pay:1042:t_3_30:stars", "Карта: 199.00 RUB": "pay:1042:t_3_30:yookassa" });
  panel.give("bot", pressed(2, "pay:1042:t_3_30:yookassa"));
  panel.give("bot", pressed(3, "pay:0:t_3_30:stars"));
  assert.deepEqual(buttonsOf((await panel.sent(3))[1]), { "Оплатить 199.00 RUB": invoice.pay_url });
  const made = await panel.wait(INVOICES, 2);
  assert.deepEqual(
    made.map(({ headers, body }) => [headers["idempotency-key"], body]),
    [
      ["upd:2:0", { kind: "renew", offer: "t_3_30", user: 1042, method: "yookassa" }],
      ["upd:3:0", { kind: "new", offer: "t_3_30", method: "stars" }],
    ],
  );
  panel.give("bot", pressed(4, "buy:1042:t_9_9"));
  assert.match((await panel.sent(4))[3]?.text ?? "", /недоступно/);
  // A way to pay that is gone since the button was drawn: the others are shown, and no invoice is made.
  panel.give("bot", pressed(5, "pay:0:t_3_30:yookassa"));
  assert.deepEqual(buttonsOf((await panel.sent(5))[4]), { "Stars: 150 XTR": "pay:0:t_3_30:stars" });
});

for (const [status, want] of [["confirmation_pending", /^Подтвердите/], ["paid", /^Оплачено/]] as const) {
  test(`a purchase from the balance: ${status}`, async (t) => {
    const prices = [{ method: "balance", title: "Баланс", amount: rub(19900) }];
    const answers = { [ACCOUNT]: { ...account, offers: [{ ...offer, kind: "renew", user: 1042, prices }] }, [INVOICES]: { title: "Месяц", status, amount: rub(19900) } };
    const panel = await Panel.start(t, { answers });
    panel.give("bot", pressed(1, "pay:1042:t_3_30:balance"));
    const [message] = await panel.sent(1);
    assert.match(message?.text ?? "", want);
    assert.deepEqual(buttonsOf(message), {});
  });
}

test("a payment is told to the subscriber and to the staff, and the menu comes after it", async (t) => {
  const items = [
    { id: -100, type: "channel", title: "Новости", granted_at: "2026-12-11T09:00:00Z" },
    { id: -200, type: "supergroup", title: "Заказы", thread_id: 12, granted_at: "2026-12-10T09:00:00Z" },
  ];
  const panel = await Panel.start(t, { answers: { [ACCOUNT]: account, [CHATS]: { items }, [SETTINGS]: { values: { staff_chat: -200 }, secrets: {} } } });
  panel.give("events", noticeItem(80, paid));
  const sent = await panel.sent(3);
  assert.equal(sent[0]?.text, "Оплата 199.00 RUB прошла: Месяц. Подписка «Телефон» действует до 16 января 2027.\n\nСсылка подписки:\n{{mikan:sub_link:1042}}");
  assert.deepEqual(sent[1], { chat_id: -200, message_thread_id: 12, text: "Оплата 199.00 RUB: Месяц." });
  assert.equal(sent[2]?.chat_id, 555);
  assert.equal((await panel.wait(ACCOUNT, 1))[0]?.headers["mikan-interaction"], "itx_n");
  assert.equal((await panel.wait("POST /api/v1/addon/inbox/ack", 1))[0]?.body["upto"], 80);
});

// The stub fails the test on a call for the chats.
for (const [name, given] of [
  ["without the optional scope", { scopes: ["bot:holder", "bot:notices", "accounts:read"], answers: { [ACCOUNT]: account } }],
  ["with the posts off", { answers: { [ACCOUNT]: account, [SETTINGS]: { values: { post_payments: false }, secrets: {} } } }],
] as const) {
  test(`${name} the staff is not told`, async (t) => {
    const panel = await Panel.start(t, { ...given, scopes: "scopes" in given ? [...given.scopes] : undefined });
    panel.give("events", noticeItem(80, paid));
    assert.equal((await panel.sent(2))[1]?.chat_id, 555);
  });
}

test("the texts of the notices", async (t) => {
  const panel = await Panel.start(t, { refuse: { sendMessage: { error_code: 403, description: "Forbidden: bot was blocked by the user" } } });
  const notices: [object, string?][] = [
    [{ type: "user.expired", vars: { name: "А" } }, "Подписка «А» закончилась."], // refused, and passed over
    [{ type: "account.transfer.confirmed", state: "active", vars: { name: "А" } }, "Подписка «А» теперь ваша."],
    [{ type: "account.transfer.confirmed", vars: { name: "А" } }, "Подписка «А» отвязана."],
    [{ type: "account.transfer.declined", state: "active", vars: { name: "А" } }, "Подписка «А» осталась у вас."],
    [{ type: "of.a_later_panel", vars: {} }],
    [{ type: "balance.topup", vars: { status: "rejected", reason: "Нет чека", amount: rub(100) } }, "Пополнение на 1.00 RUB отклонено. Нет чека"],
  ];
  notices.forEach(([body], i) => panel.give("events", noticeItem(80 + i, body)));
  const want = notices.flatMap(([, text]) => text ?? []);
  assert.deepEqual((await panel.sent(want.length)).map(({ text }) => text), want);
});

test("the settings and the button Check", async (t) => {
  const panel = await Panel.start(t, { answers: { [CHATS]: { items: [] } } });
  for (const [id, kind, body, want] of [
    ["good", "configure", { settings: { welcome_text: "Привет", status_url: "https://status.example.com" } }, ""],
    ["bad", "configure", { settings: { welcome_text: "я".repeat(1001), status_url: "http://status.example.com" } }, "welcome_text/too_long status_url/not_https"],
    ["check", "check", {}, "post_payments/no_chat"],
  ] as const) {
    panel.give("control", { id, lease: `l_${id}`, kind, deadline_ms: 30_000, body });
    const [answer] = await panel.wait(`POST /api/v1/addon/inbox/l_${id}`, 1);
    const { problems = [] } = answer?.body["result"] as { problems?: { field: string; code: string }[] };
    assert.equal(problems.map(({ field, code }) => `${field}/${code}`).join(" "), want, id);
  }
});

// The keys of the changes are the SDK's: one made by hand would be of an interaction, and two
// presses in it would make one invoice.
test("no key is made by hand", async () => {
  const src = new URL("../src/", import.meta.url);
  for (const name of await readdir(src)) assert.doesNotMatch(await readFile(new URL(name, src), "utf8"), /Idempotency-Key/i, name);
});
