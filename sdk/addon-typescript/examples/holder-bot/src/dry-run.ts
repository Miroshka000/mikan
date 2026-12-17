import type { BotContext } from "./context.ts";
import type { HttpRequest, HttpResponse, Transport } from "./http.ts";
import type { TgUpdate } from "./types.ts";
import { buildContext, startUp } from "./app.ts";
import { loadConfig } from "./config.ts";
import { handleUpdate } from "./handlers/updates.ts";
import { InboxWorker } from "./inbox.ts";
import { UpdatesWorker } from "./updates-worker.ts";

// --dry-run: the real handlers run against canned panel answers, and every request they
// would send is printed instead. No token file is read and no socket is opened, so it works on
// any machine and shows the order of calls an author should expect from the panel.

const API = "$MIKAN_API";
const BOT_API = "$MIKAN_BOT_API";
const ACCOUNT = "acc_Q5TZ2M4K7W3C9R1B6N0D";
const INTERACTION = "itx_7QmDemo";
const SUBSCRIBER = 5550123;
const BODY_PRINT_LIMIT = 240;

export async function dryRun(): Promise<void> {
  const env = { MIKAN_API: API, MIKAN_BOT_API: BOT_API, HTTPS_PROXY: "http://egress", NODE_USE_ENV_PROXY: "1" };
  const ctx = buildContext({
    config: loadConfig(env),
    env,
    transport: printingTransport,
    readBootstrap: () => "mab_DRYRUN",
    botToken: "0:mbt_DRYRUN",
    onStop: (reason) => console.log(`  (stop requested: ${reason})`),
  });
  for (const [title, step] of scenario(ctx)) {
    console.log(`\n# ${title}`);
    await step();
  }
  ctx.session.stop();
  console.log("\ndry run done: no network was used");
}

function scenario(ctx: BotContext): [string, () => Promise<void>][] {
  const never = new AbortController().signal;
  return [
    ["Start: bootstrap → mat_, settings, granted chats", () => startUp(ctx)],
    ["getUpdates: /start after a link by code (update.mikan.link) → menu in one request", () => new UpdatesWorker(ctx).pollOnce(never)],
    ["Button «buy» → payment method choice", () => handleUpdate(ctx, callback(2, "buy:month"))],
    ["Method chosen → invoice via billing:invoice and a pay_url button", () => handleUpdate(ctx, callback(3, "pay:month:yookassa"))],
    ["Button «my link» → {{mikan:sub_link:<user>}} placeholder", () => handleUpdate(ctx, callback(4, "link:1042"))],
    ["inbox: bot.notice payment.paid → subscriber, staff chat and a fresh menu; configure; check; settings.changed → settings read again", () => new InboxWorker(ctx).pollOnce(never)],
  ];
}

function callback(updateId: number, data: string): TgUpdate {
  return {
    update_id: updateId,
    callback_query: { id: `cb${updateId}`, from: { id: SUBSCRIBER }, data },
    mikan: { account: ACCOUNT, interaction: INTERACTION },
  };
}

const printingTransport: Transport = async (req) => {
  console.log(describe(req));
  return answer(200, cannedAnswer(req));
};

function describe(req: HttpRequest): string {
  const url = req.url.replace(/\/bot[^/]+\//, "/bot<n>:mbt_…/");
  const where = req.url.startsWith(API) || req.url.startsWith(BOT_API) ? "" : " [egress proxy]";
  const headers = Object.entries(req.headers).map(([k, v]) => `${k}: ${redact(k, v)}`);
  const body = req.body === undefined ? "" : ` ${JSON.stringify(req.body).slice(0, BODY_PRINT_LIMIT)}`;
  return `→ ${req.method} ${url}${where}${headers.length ? ` {${headers.join("; ")}}` : ""}${body}`;
}

// Tokens are shown by kind only, as the real logs would.
function redact(header: string, value: string): string {
  if (header === "Authorization") return `${value.split(" ")[0]} ${value.split(" ")[1]?.slice(0, 4)}…`;
  if (header === "Mikan-Interaction") return "itx_…";
  return value;
}

function answer(status: number, json: unknown): HttpResponse {
  return { status, header: () => null, json };
}

function cannedAnswer(req: HttpRequest): unknown {
  const path = req.url.replace(API, "").replace(/\?.*$/, "");
  const botMethod = /\/bot[^/]+\/(\w+)$/.exec(req.url)?.[1];
  if (botMethod) return botAnswer(botMethod);
  if (path === "/api/v1/addon/session") return HANDSHAKE;
  if (path === "/api/v1/addon/settings") return { values: { welcome_text: "Здравствуйте!", post_payments: true, status_url: "https://status.example.com" }, secrets: {}, rev: 1, verified: "ok" };
  if (path === "/api/v1/bot/chats") return { items: [{ id: -1001234567890, type: "supergroup", title: "Персонал", thread_id: 12 }], next_cursor: null };
  if (path.endsWith("/invoices")) return { id: "inv_1", pay_url: "https://yoomoney.ru/checkout/payments/v2/contract?orderId=demo" };
  if (path.startsWith("/api/v1/accounts/")) return ACCOUNT_VIEW;
  if (path === "/api/v1/addon/inbox/poll") return { items: INBOX_ITEMS };
  return {};
}

function botAnswer(method: string): unknown {
  if (method === "getUpdates") return { ok: true, result: [LINKED_START] };
  if (method === "answerCallbackQuery") return { ok: true, result: true };
  return { ok: true, result: { message_id: 100 } };
}

const HANDSHAKE = {
  token: "mat_DRYRUN",
  expires_in: 900,
  addon_api: "3.0",
  addon: { iid: "holder-bot", ref: "example/holder-bot", version: "0.1.0", epoch: 1 },
  grant: {
    rev: 1,
    state: "active",
    scopes: ["bot:holder", "bot:notices", "accounts:read", "billing:invoice", "bot:chats"].map((scope) => ({ scope })),
  },
};

const LINKED_START: TgUpdate = {
  update_id: 1,
  message: { message_id: 1, chat: { id: SUBSCRIBER, type: "private" }, from: { id: SUBSCRIBER }, text: "/start" },
  mikan: { account: ACCOUNT, interaction: INTERACTION, link: { result: "linked", user: 1042 } },
};

const ACCOUNT_VIEW = {
  account: ACCOUNT,
  current: 1042,
  subscriptions: [{ id: 1042, name: "Телефон", tariff: "Месяц", until: "2026-12-20", state: "active" }],
  offers: [
    {
      id: "month",
      kind: "renew",
      title: "Продлить на месяц",
      price: { minor: 19900, currency: "RUB", exp: 2 },
      user: 1042,
      methods: [{ id: "yookassa", title: "Картой" }, { id: "stars", title: "Звёздами" }],
    },
  ],
  balance: { minor: 0, currency: "RUB", exp: 2 },
};

const INBOX_ITEMS = [
  {
    id: 81240,
    lease: "l_ev1",
    lane: "events",
    kind: "bot.notice",
    body: {
      type: "payment.paid",
      tg_id: SUBSCRIBER,
      user: 1042,
      account: ACCOUNT,
      interaction: INTERACTION,
      tariff_id: 3,
      state: "active",
      expires_at: "2027-01-20T19:40:07Z",
      vars: { name: "Телефон", tariff: "Месяц", until: "2027-01-20", amount: { minor: 19900, currency: "RUB", exp: 2 }, kind: "renew" },
    },
  },
  { id: "ctl_1", lease: "l_ctl1", lane: "control", kind: "configure", body: { settings: { welcome_text: "Привет!", staff_chat: 42 } } },
  { id: "ctl_2", lease: "l_ctl2", lane: "control", kind: "check", body: {} },
  { id: "ctl_3", lease: "l_ctl3", lane: "control", kind: "settings.changed", body: { rev: 2 } },
];
