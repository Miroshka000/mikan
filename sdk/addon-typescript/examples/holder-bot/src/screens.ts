import type { AccountView, InlineKeyboard, LinkResult, Money, Notice, Offer, Subscription } from "./types.ts";

// Texts and keyboards. Pure functions: no network, so --dry-run and tests see the same
// screens the subscriber does. Messages go without parse_mode, so nothing needs escaping.

const CURRENCY_SIGNS: Record<string, string> = { RUB: "₽", USD: "$", EUR: "€", XTR: "⭐" };

export const CALLBACK = {
  menu: "menu",
  buy: "buy:",
  pay: "pay:",
  link: "link:",
} as const;

export function formatMoney(m: Money): string {
  const amount = (m.minor / 10 ** m.exp).toFixed(m.exp);
  return `${amount} ${CURRENCY_SIGNS[m.currency] ?? m.currency}`;
}

export function menuText(welcome: string, view: AccountView): string {
  const subs = view.subscriptions ?? [];
  const lines = [welcome, ""];
  if (subs.length === 0) lines.push("Подписок пока нет.");
  for (const sub of subs) lines.push(subscriptionLine(sub, sub.id === view.current));
  if (view.balance) lines.push("", `Баланс: ${formatMoney(view.balance)}`);
  return lines.join("\n");
}

function subscriptionLine(sub: Subscription, current: boolean): string {
  const name = sub.name ?? `Подписка №${sub.id}`;
  const until = sub.until ? `до ${sub.until}` : "бессрочно";
  return `${current ? "▶" : "•"} ${name}: ${sub.tariff ?? "без тарифа"}, ${until}`;
}

export function menuKeyboard(view: AccountView): InlineKeyboard {
  const rows: InlineKeyboard = (view.offers ?? []).map((o) => [
    { text: `${o.title} — ${formatMoney(o.price)}`, callback_data: CALLBACK.buy + o.id },
  ]);
  if (view.current !== undefined) rows.push([{ text: "Моя ссылка", callback_data: CALLBACK.link + view.current }]);
  rows.push([{ text: "Обновить", callback_data: CALLBACK.menu }]);
  return rows;
}

export function methodsKeyboard(offer: Offer): InlineKeyboard {
  return offer.methods.map((m) => [{ text: m.title, callback_data: `${CALLBACK.pay}${offer.id}:${m.id}` }]);
}

export function payKeyboard(payUrl: string): InlineKeyboard {
  // the addons-v3/bot docs: the exact pay_url of an invoice issued to this installation passes the link check.
  return [[{ text: "Оплатить", url: payUrl }], [{ text: "Меню", callback_data: CALLBACK.menu }]];
}

// the addons-v3/bot docs: the bot never sees the link. The panel puts it in place of the placeholder for the
// owner of subscription `user` and echoes the placeholder back in its answer.
export function subLinkMessage(user: number): { text: string; keyboard: InlineKeyboard } {
  const placeholder = `{{mikan:sub_link:${user}}}`;
  return {
    text: `Ваша ссылка: ${placeholder}`,
    keyboard: [[{ text: "Скопировать", copy_text: { text: placeholder } }], [{ text: "Меню", callback_data: CALLBACK.menu }]],
  };
}

const LINK_RESULT_TEXTS: Record<LinkResult, string> = {
  linked: "Подписка привязана.",
  already: "Эта подписка уже ваша.",
  expired: "Код устарел. Попросите новый у поддержки.",
  invalid: "Код не подошёл.",
  limit: "К аккаунту привязано максимум подписок.",
  asked: "Мы спросили владельца подписки. Ответ придёт сюда.",
};

export function linkResultText(result: LinkResult): string {
  return LINK_RESULT_TEXTS[result] ?? "Привязка не прошла.";
}

// the addons-v3/bot docs: the panel computes the variables; the holder only words them. Unknown types
// (a new 3.x minor may add some) get a neutral text instead of silence.
const NOTICE_TEMPLATES: Record<string, string> = {
  "payment.paid": "Оплата {amount} получена. Подписка «{name}» действует до {until}.",
  "payment.refunded": "Платёж {amount} возвращён.",
  "trial.not_given": "Пробный период выдать не удалось. Оплату {amount} вернёт администратор, напишите в поддержку.",
  "user.expiring": "Подписка «{name}» закончится {until}: осталось {days} дн.",
  "user.expired": "Подписка «{name}» закончилась.",
  "traffic.90": "Израсходовано 90% трафика «{name}»: осталось {left}.",
  "traffic.100": "Трафик «{name}» закончился. Обновится {reset}.",
  "balance.topup": "Пополнение {amount}: {status}. Баланс {balance}.",
  "account.transfer.confirmed": "Подписка «{name}» перенесена.",
  "account.transfer.declined": "Владелец отказался переносить подписку «{name}».",
};

export function noticeText(n: Notice): string {
  const template = NOTICE_TEMPLATES[n.type] ?? "Новости по вашей подписке. Откройте меню.";
  return template.replace(/\{(\w+)\}/g, (_, name: string) => varText(n.vars[name]));
}

function varText(v: string | number | Money | undefined): string {
  if (v === undefined) return "—";
  return typeof v === "object" ? formatMoney(v) : String(v);
}

// Staff chat text: payment facts only. No tg_id and no per-subscriber placeholder:
// a granted chat is read by many people, and the panel refuses such placeholders there.
const PAYMENT_KINDS: Record<string, string> = {
  new: "новая подписка",
  renew: "продление",
  package: "пакет трафика",
  device: "устройство",
};

export function staffPaymentText(n: Notice): string {
  const kind = PAYMENT_KINDS[String(n.vars.kind)] ?? varText(n.vars.kind);
  return `Оплата ${varText(n.vars.amount)}: тариф «${varText(n.vars.tariff)}», ${kind}.`;
}
