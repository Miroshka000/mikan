import { Failure, type Ctx, type Notice } from "@getmikan/addon-sdk";
import { showMenu } from "./menu.ts";
import { noticeScreen, staffText } from "./screens.ts";
import { grantedChats, type Settings } from "./settings.ts";
import { TelegramError, type Telegram } from "./telegram.ts";

/**
 * Writes out a notice of the panel and sends it. An error brings the notice again, so what follows
 * the message to the subscriber gives none: he would get the message twice.
 */
export async function tellNotice(telegram: Telegram, notice: Notice, ctx: Ctx<Settings>): Promise<void> {
  const screen = noticeScreen(notice);
  if (screen === undefined) return;
  try {
    await telegram.send({ chat_id: notice.tg_id, ...screen }, ctx.signal);
  } catch (err) {
    if (err instanceof TelegramError && err.final) throw new Failure("not_sent", { cause: err }); // he has blocked the bot, for one
    throw err;
  }
  if (notice.type !== "payment.paid") return;
  await tellStaff(telegram, notice, ctx).catch((reason: unknown) => ctx.log.warn("the staff is not told of a payment", { reason }));
  if (ctx.subject === undefined) return;
  await showMenu({ telegram, ctx, chat: notice.tg_id, account: ctx.subject.account }).catch((reason: unknown) => ctx.log.warn("no menu after a payment", { reason }));
}

/** Posts to the chat the admin has chosen in the settings, or to the first he has granted. One he has taken back gets nothing, and no other gets it instead. */
async function tellStaff(telegram: Telegram, notice: Notice, ctx: Ctx<Settings>): Promise<void> {
  const { post_payments = true, staff_chat } = ctx.settings;
  if (!post_payments) return;
  const chat = (await grantedChats(ctx)).find(({ id }) => staff_chat === undefined || id === staff_chat);
  if (chat === undefined) return;
  // A granted topic has to be named.
  const topic = chat.thread_id === undefined ? {} : { message_thread_id: chat.thread_id };
  await telegram.send({ chat_id: chat.id, text: staffText(notice), ...topic }, ctx.signal);
}
