import type { Account, AccountInvoice, Money, Notice, Offer } from "@getmikan/addon-sdk";
import type { Button } from "./telegram.ts";

// The texts and the buttons, without a network. No message has a parse_mode, so nothing is escaped.

export interface Screen {
  text: string;
  reply_markup?: { inline_keyboard: Button[][] };
}

/** The most Telegram takes in callback_data. */
const CALLBACK_BYTES = 64;

/** A row with one button, or no row when Telegram would not take its data. Data never starts with ~: those are the panel's own buttons. */
const row = (text: string, ...data: (string | number)[]): Button[][] => {
  const callback_data = data.join(":");
  return Buffer.byteLength(callback_data) <= CALLBACK_BYTES ? [[{ text, callback_data }]] : [];
};

/** Writes an amount out by its digits: a float would round a large one. */
export function moneyText({ minor, currency, exp }: Money): string {
  const digits = String(minor).padStart(exp + 1, "0");
  return `${exp > 0 ? `${digits.slice(0, -exp)}.${digits.slice(-exp)}` : digits} ${currency}`;
}

export function menuScreen(welcome: string, { subscriptions = [], offers = [], balance }: Account): Screen {
  // The name comes only with users:read and pii, which the example does not ask for.
  const subs = subscriptions.map((sub) => ({ ...sub, title: sub.name ?? `№${sub.user}` }));
  const lines = subs.map((sub) => `• ${sub.title}: ${sub.tariff}, до ${sub.vars["until"] ?? "—"}`);
  if (lines.length === 0) lines.push("Подписок пока нет.");
  if (balance?.enabled && balance.amount) lines.push(`Баланс: ${moneyText(balance.amount)}`);
  return {
    text: `${welcome}\n\n${lines.join("\n")}`,
    reply_markup: {
      inline_keyboard: [
        ...subs.flatMap((sub) => row(`Ссылка: ${sub.title}`, "link", sub.user)),
        ...offers.flatMap((offer) => row(offerTitle(offer), "buy", offer.user ?? 0, offer.id)),
      ],
    },
  };
}

const offerTitle = ({ user, title, summary }: Offer): string => `${user === undefined ? "" : `Продлить №${user}: `}${title}, ${summary}`;

export const methodsScreen = (offer: Offer): Screen => ({
  text: `${offer.title}. Чем оплатить?`,
  reply_markup: {
    inline_keyboard: offer.prices.flatMap(({ title, amount, method }) => row(`${title}: ${moneyText(amount)}`, "pay", offer.user ?? 0, offer.id, method)),
  },
});

export function invoiceScreen({ status, title, amount, pay_url }: AccountInvoice): Screen {
  if (status === "confirmation_pending") return { text: "Подтвердите оплату с баланса: кнопка в сообщении рядом." };
  if (status === "paid") return { text: "Оплачено с баланса." };
  if (pay_url === undefined) return { text: `Счёт создан: ${title}` };
  // The proxy passes exactly this address, as the invoice is this addon's.
  return { text: `Счёт: ${title}`, reply_markup: { inline_keyboard: [[{ text: `Оплатить ${moneyText(amount)}`, url: pay_url }]] } };
}

/** Stands apart in a text, and is the whole address of a button. */
const placeholder = (name: string, user: number): string => `{{mikan:${name}:${user}}}`;

/** The link of a subscription, which the addon does not see: the panel puts it in place of the placeholder, and only for the owner of the subscription. */
export function linkScreen(user: number): Screen {
  const link = placeholder("sub_link", user);
  return {
    text: `Ваша ссылка подписки:\n${link}`,
    reply_markup: { inline_keyboard: [[{ text: "Скопировать", copy_text: { text: link } }], [{ text: "Подключить в Happ", url: placeholder("import:happ", user) }]] },
  };
}

const LINK_TEXTS: Readonly<Record<string, string>> = {
  linked: "Подписка привязана.",
  already: "Эта подписка уже ваша.",
  expired: "Код привязки истёк. Попросите новый.",
  invalid: "Код привязки не подошёл.",
  limit: "К аккаунту привязано максимум подписок.",
  asked: "У подписки есть владелец. Мы спросили его, ответ придёт сюда.",
  busy: "Владельца уже спрашивают о другом аккаунте. Попробуйте через час.",
  declined: "Владелец недавно отказал. Попробуйте завтра.",
};

export const linkText = (result: string): string => LINK_TEXTS[result] ?? "Привязать подписку не получилось.";

const FAILURE_TEXTS: Readonly<Record<string, string>> = {
  interaction_expired: "Меню устарело. Откройте его заново: /menu",
  interaction_required: "Меню устарело. Откройте его заново: /menu",
  account_refused: "Сейчас это недоступно. Откройте меню: /menu",
  rate_limited: "Слишком много запросов. Попробуйте через минуту.",
  budget_exhausted: "Слишком много запросов. Попробуйте через минуту.",
};

/** By the code of the panel. */
export const failureText = (code: string): string => FAILURE_TEXTS[code] ?? "Не получилось. Попробуйте чуть позже.";

const NOTICE_TEXTS: Readonly<Record<string, string>> = {
  "payment.paid": "Оплата {amount} прошла: {title}. Подписка «{name}» действует до {until}.",
  "payment.refunded": "Платёж {amount} возвращён.",
  "trial.not_given": "Пробный период выдать не удалось. Деньги вернёт администратор, напишите в поддержку.",
  "user.expiring": "Подписка «{name}» закончится {until}, осталось: {days}.",
  "user.expired": "Подписка «{name}» закончилась.",
  "traffic.90": "Подписка «{name}»: израсходовано {used} из {limit}.",
  "traffic.100": "Подписка «{name}»: трафик закончился. Обновится {reset}.",
  "balance.topup": "Баланс пополнен на {amount}. Сейчас на нём {balance}.",
  "account.transfer.confirmed": "Подписка «{name}» теперь ваша.",
  "account.transfer.declined": "Владелец не отдал подписку «{name}».",
};

/**
 * What the subscriber reads, undefined for a type of a later panel. It goes by the fields where the
 * text depends on what has happened: the variables are words for the text alone. The words of the
 * admin are in ctx.api.bot.getBotConfig, for a bot that wants them.
 */
export function noticeScreen(notice: Notice): Screen | undefined {
  const { type, vars, state, user, created, package_offers } = notice;
  let template = NOTICE_TEXTS[type];
  if (template === undefined) return undefined;
  if (type === "balance.topup" && vars["status"] === "rejected") template = "Пополнение на {amount} отклонено. {reason}";
  // The same two types answer the question about an unlinking. state is there when the subscription
  // is the subscriber's after the answer.
  if (type === "account.transfer.confirmed" && state === undefined) template = "Подписка «{name}» отвязана.";
  if (type === "account.transfer.declined" && state !== undefined) template = "Подписка «{name}» осталась у вас.";
  let text = fill(template, vars);
  if (type === "payment.paid" && created && user !== undefined) text += `\n\nСсылка подписки:\n${placeholder("sub_link", user)}`;
  return { text, reply_markup: { inline_keyboard: row(package_offers ? "Докупить трафик" : "Меню", "menu") } };
}

/** What the staff reads of a payment. Many people read a granted chat, so it has nothing of the subscriber. */
export const staffText = ({ vars }: Notice): string => fill("Оплата {amount}: {title}.", vars);

/** Puts the variables in place of {name}. One the notice does not have leaves nothing. */
const fill = (template: string, vars: Notice["vars"]): string =>
  template
    .replace(/\{([a-z_]+)\}/g, (_, name: string) => {
      const value = vars[name] ?? "";
      return typeof value === "string" ? value : moneyText(value);
    })
    .trim();
