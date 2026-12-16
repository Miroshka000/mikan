import type { BotContext } from "../context.ts";
import type { InlineKeyboard, Notice } from "../types.ts";
import { ApiError } from "../problem.ts";
import { logWarn } from "../log.ts";
import { CALLBACK, noticeText, staffPaymentText } from "../screens.ts";
import { showMenuAfterNotice } from "./updates.ts";

// bot.notice items (the addons-v3/bot docs): the panel tells the holder what the old bot reacted to and
// computes the texts' variables itself. A notice about the subscriber's own action carries
// account and interaction for 10 minutes: with them the bot shows a fresh menu after a payment.
// Reminders come without them, and their «Меню» button brings a fresh update instead.

const OFFER_TYPES = new Set(["traffic.90", "traffic.100"]);

export async function handleNotice(ctx: BotContext, notice: Notice): Promise<void> {
  await tellSubscriber(ctx, notice);
  if (notice.type !== "payment.paid") return;
  await tellStaff(ctx, notice);
  await freshMenu(ctx, notice);
}

// Best effort, like the staff post: the subscriber already got the notice.
async function freshMenu(ctx: BotContext, notice: Notice): Promise<void> {
  const { account, interaction } = notice;
  if (!account || !interaction) return;
  try {
    await showMenuAfterNotice(ctx, notice.tg_id, { account, interaction }, `ntc:${interaction}`);
  } catch (err) {
    logWarn("menu after payment failed", { code: err instanceof ApiError ? err.code : "internal" });
  }
}

async function tellSubscriber(ctx: BotContext, notice: Notice): Promise<void> {
  const keyboard = noticeKeyboard(notice);
  if (notice.type === "payment.paid" && notice.user !== undefined) {
    // The recipient paid for subscription `user`: the panel puts its link in place of
    // the placeholder. A gift paid for someone else's subscription is refused with
    // placeholder_denied, and the plain text goes instead.
    const withLink = `${noticeText(notice)}\nСсылка: {{mikan:sub_link:${notice.user}}}`;
    try {
      await ctx.bot.sendMessage(notice.tg_id, withLink, { keyboard });
      return;
    } catch (err) {
      if (!(err instanceof ApiError) || err.code !== "placeholder_denied") throw err;
    }
  }
  await ctx.bot.sendMessage(notice.tg_id, noticeText(notice), { keyboard });
}

function noticeKeyboard(notice: Notice): InlineKeyboard {
  const rows: InlineKeyboard = [];
  if (OFFER_TYPES.has(notice.type) && notice.package_offers) {
    rows.push([{ text: "Докупить трафик", callback_data: CALLBACK.menu }]);
  }
  rows.push([{ text: "Меню", callback_data: CALLBACK.menu }]);
  return rows;
}

async function tellStaff(ctx: BotContext, notice: Notice): Promise<void> {
  const settings = ctx.settings.get();
  if (!settings.postPayments) return;
  const chat = ctx.chats.pick(settings.staffChat);
  if (!chat) return;
  try {
    await ctx.chats.post(chat, staffPaymentText(notice));
  } catch (err) {
    // Not rethrown: the subscriber already got the notice, and a redelivery of the item
    // would send it to them twice. A missed staff post is the smaller loss.
    const code = err instanceof ApiError ? err.code : "internal";
    logWarn("staff post failed", { code, chat: chat.id });
    if (code === "chat_denied") {
      await ctx.chats.refresh().catch((e) => logWarn("granted chats refresh failed", { error: String(e) }));
    }
  }
}
