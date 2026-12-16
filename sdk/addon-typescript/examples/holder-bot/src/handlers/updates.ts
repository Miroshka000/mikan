import type { BotContext } from "../context.ts";
import type { AccountView, MikanUpdateContext, Offer, TgCallbackQuery, TgMessage, TgUpdate } from "../types.ts";
import { IdempotencyKeys } from "../idempotency.ts";
import { ApiError } from "../problem.ts";
import { logWarn } from "../log.ts";
import {
  CALLBACK,
  formatMoney,
  linkResultText,
  menuKeyboard,
  menuText,
  methodsKeyboard,
  payKeyboard,
  subLinkMessage,
} from "../screens.ts";

// Telegram updates from getUpdates. Codes, subscription addresses, Stars payments and the
// panel's own ~ buttons never get here: the panel handles them and puts the outcome of a
// link into update.mikan.link (the addons-v3/bot docs). Everything else about the subscriber is read with
// the interaction from update.mikan, never by tg_id.

// One screen, one request (the addons-v3/bot docs): what the menu shows, nothing more.
const MENU_EXPAND = "subscriptions,offers,balance";

interface Turn {
  ctx: BotContext;
  chatId: number;
  mikan: MikanUpdateContext;
  keys: IdempotencyKeys;
}

export async function handleUpdate(ctx: BotContext, update: TgUpdate): Promise<void> {
  const chatId = update.message?.chat.id ?? update.callback_query?.from.id;
  if (chatId === undefined) return;
  const turn: Turn = { ctx, chatId, mikan: update.mikan ?? {}, keys: new IdempotencyKeys(`upd:${update.update_id}`) };
  try {
    if (update.callback_query) await onCallback(turn, update.callback_query);
    else if (update.message) await onMessage(turn, update.message);
  } catch (err) {
    await tellFailure(turn, err);
  }
}

async function onMessage(turn: Turn, message: TgMessage): Promise<void> {
  const link = turn.mikan.link;
  if (link) {
    // The panel replaced "/start <code>" with "/start"; the outcome is here, not in the text.
    await turn.ctx.bot.sendMessage(turn.chatId, linkResultText(link.result));
    await showMenu(turn);
    return;
  }
  const text = message.text ?? "";
  if (text.startsWith("/start") || text.startsWith("/menu")) {
    await showMenu(turn);
    return;
  }
  await turn.ctx.bot.sendMessage(turn.chatId, "Нажмите /menu, чтобы открыть меню.");
}

async function onCallback(turn: Turn, query: TgCallbackQuery): Promise<void> {
  // Answer first: Telegram shows a spinner on the button until it gets this.
  await turn.ctx.bot.answerCallbackQuery(query.id);
  const data = query.data ?? "";
  if (data === CALLBACK.menu) return showMenu(turn);
  if (data.startsWith(CALLBACK.buy)) return chooseMethod(turn, data.slice(CALLBACK.buy.length));
  if (data.startsWith(CALLBACK.pay)) {
    const [offerId, methodId] = data.slice(CALLBACK.pay.length).split(":");
    return buy(turn, offerId, methodId);
  }
  if (data.startsWith(CALLBACK.link)) return sendSubLink(turn, Number(data.slice(CALLBACK.link.length)));
}

// After a payment notice: its account and interaction open the same menu as an update would.
export function showMenuAfterNotice(ctx: BotContext, chatId: number, mikan: MikanUpdateContext, key: string): Promise<void> {
  return showMenu({ ctx, chatId, mikan, keys: new IdempotencyKeys(key) });
}

async function showMenu(turn: Turn): Promise<void> {
  const view = await loadAccount(turn);
  const welcome = turn.ctx.settings.get().welcomeText;
  await turn.ctx.bot.sendMessage(turn.chatId, menuText(welcome, view), { keyboard: menuKeyboard(view) });
}

function loadAccount(turn: Turn): Promise<AccountView> {
  const { account, interaction } = turn.mikan;
  if (!account || !interaction) throw new ApiError(403, "interaction_required", "", "", 0);
  return turn.ctx.panel.call<AccountView>({
    method: "GET",
    path: `/api/v1/accounts/${encodeURIComponent(account)}?expand=${MENU_EXPAND}`,
    interaction,
  });
}

async function chooseMethod(turn: Turn, offerId: string): Promise<void> {
  const offer = await findOffer(turn, offerId);
  if (!offer) return showMenu(turn);
  if (offer.methods.length === 1) return issueInvoice(turn, offer, offer.methods[0].id);
  await turn.ctx.bot.sendMessage(turn.chatId, `${offer.title}: как оплатить?`, { keyboard: methodsKeyboard(offer) });
}

async function buy(turn: Turn, offerId: string, methodId: string): Promise<void> {
  const offer = await findOffer(turn, offerId);
  if (!offer || !offer.methods.some((m) => m.id === methodId)) return showMenu(turn);
  await issueInvoice(turn, offer, methodId);
}

// Offers are read again rather than trusted from the button: prices may have changed
// since the menu was drawn, and the panel is the source of truth.
async function findOffer(turn: Turn, offerId: string): Promise<Offer | undefined> {
  const view = await loadAccount(turn);
  return view.offers?.find((o) => o.id === offerId);
}

// the addons-v3/migrate-v2 docs: POST /accounts/{account}/invoices {kind, offer, user, method} under billing:invoice.
async function issueInvoice(turn: Turn, offer: Offer, methodId: string): Promise<void> {
  const { account, interaction } = turn.mikan;
  const invoice = await turn.ctx.panel.call<{ pay_url: string }>({
    method: "POST",
    path: `/api/v1/accounts/${encodeURIComponent(account ?? "")}/invoices`,
    body: { kind: offer.kind, offer: offer.id, user: offer.user, method: methodId },
    interaction,
    idempotencyKey: turn.keys.next(),
  });
  const text = `Счёт: ${offer.title}, ${formatMoney(offer.price)}.`;
  await turn.ctx.bot.sendMessage(turn.chatId, text, { keyboard: payKeyboard(invoice.pay_url) });
}

async function sendSubLink(turn: Turn, user: number): Promise<void> {
  if (!Number.isInteger(user)) return showMenu(turn);
  const message = subLinkMessage(user);
  await turn.ctx.bot.sendMessage(turn.chatId, message.text, { keyboard: message.keyboard });
}

const FAILURE_TEXTS: Record<string, string> = {
  interaction_required: "Сессия устарела. Нажмите /menu.",
  interaction_expired: "Сессия устарела. Нажмите /menu.",
  rate_limited: "Слишком много запросов. Попробуйте через минуту.",
  budget_exhausted: "Бот сегодня исчерпал лимит. Попробуйте завтра.",
  placeholder_denied: "Эта подписка не ваша.",
};

async function tellFailure(turn: Turn, err: unknown): Promise<void> {
  const code = err instanceof ApiError ? err.code : "internal";
  logWarn("update failed", { code, hint: err instanceof ApiError ? err.hint : String(err) });
  const text = FAILURE_TEXTS[code] ?? "Не получилось. Попробуйте позже.";
  try {
    await turn.ctx.bot.sendMessage(turn.chatId, text);
  } catch (sendErr) {
    // The subscriber may have blocked the bot; nothing else to tell them.
    logWarn("failure notice not sent", { code: sendErr instanceof ApiError ? sendErr.code : "internal" });
  }
}
