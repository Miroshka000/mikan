import { ApiError, type Addon, type Ctx, type Subject } from "@getmikan/addon-sdk";
import { setTimeout as sleep } from "node:timers/promises";
import { choose, pay, sendLink, showMenu, type Turn } from "./menu.ts";
import { failureText, linkText } from "./screens.ts";
import type { Settings } from "./settings.ts";
import { TelegramError, type Telegram } from "./telegram.ts";

const POLL_S = 25;
const RETRY_PAUSE_MAX_S = 30;
const CONFIRM_TIMEOUT_MS = 3_000;

/** The fields of Telegram's the example reads. The field mikan is the SDK's. */
interface Update {
  update_id: number;
  message?: { chat: { id: number }; text?: string };
  callback_query?: { id: string; from: { id: number }; data?: string };
}

/**
 * The loop of getUpdates. An update is confirmed by the next request once it is handled, so one the
 * addon has not got to comes again after a restart.
 */
export async function pollUpdates(addon: Addon<Settings>, telegram: Telegram, ctx: Ctx<Settings>): Promise<void> {
  if (!telegram.held) return; // the bot is another addon's; the SDK has written what is missing
  let offset = 0;
  let failures = 0;
  while (!ctx.signal.aborted) {
    try {
      const batch = await telegram.call("getUpdates", { offset, timeout: POLL_S, allowed_updates: ["message", "callback_query"] }, ctx.signal);
      for (const update of batch as Update[]) {
        if (ctx.signal.aborted) break;
        await take(telegram, update, await addon.fromUpdate(update));
        offset = update.update_id + 1;
      }
      failures = 0;
    } catch (err) {
      if (ctx.signal.aborted) break;
      ctx.log.warn("the updates do not come", { reason: err });
      const asked = err instanceof TelegramError ? err.retryAfterS : 0;
      const pause = Math.max(Math.min(2 ** failures++, RETRY_PAUSE_MAX_S), asked);
      await sleep(pause * 1000, undefined, { signal: ctx.signal }).catch(() => undefined); // the loop looks at the signal
    }
  }
  if (offset === 0) return;
  // No request comes after the last ones handled, and they would come once more.
  await telegram
    .call("getUpdates", { offset, timeout: 0, limit: 1 }, AbortSignal.timeout(CONFIRM_TIMEOUT_MS))
    .catch((reason: unknown) => ctx.log.warn("the last updates may come again", { reason }));
}

/** Handles an update. What goes wrong with one subscriber is told to him and is no error: the others wait for theirs. */
async function take(telegram: Telegram, update: Update, ctx: Ctx<Settings>): Promise<void> {
  // A bot's chat with someone has his id.
  const chat = update.message?.chat.id ?? update.callback_query?.from.id;
  if (ctx.subject === undefined || chat === undefined) return;
  const turn: Turn = { telegram, ctx, chat, account: ctx.subject.account };
  try {
    if (update.callback_query) await pressed(turn, update.callback_query);
    else await said(turn, ctx.subject, update.message?.text ?? "");
  } catch (err) {
    // The addon stops: the update is not handled, and comes again at its next start.
    if (ctx.signal.aborted) throw err;
    ctx.log.warn("an update failed", { reason: err });
    const code = err instanceof ApiError || err instanceof TelegramError ? err.code : "";
    await telegram
      .send({ chat_id: chat, text: failureText(code) }, ctx.signal)
      .catch((reason: unknown) => ctx.log.warn("the subscriber is not told of the failure", { reason }));
  }
}

async function said(turn: Turn, { link }: Subject, text: string): Promise<void> {
  const { telegram, ctx, chat } = turn;
  // The panel takes a code or a subscription address itself, and the update is a plain /start.
  if (link) await telegram.send({ chat_id: chat, text: linkText(link.result) }, ctx.signal);
  if (link || /^\/(start|menu)(\s|$)/.test(text)) return showMenu(turn);
  await telegram.send({ chat_id: chat, text: "Не понял. Откройте меню: /menu" }, ctx.signal);
}

async function pressed(turn: Turn, query: { id: string; data?: string }): Promise<void> {
  const { telegram, ctx } = turn;
  // Answered first: the button shows a spinner until then.
  await telegram
    .call("answerCallbackQuery", { callback_query_id: query.id }, ctx.signal)
    .catch((reason: unknown) => ctx.log.warn("a button is not answered", { reason }));
  const [action, user, offer, ...method] = (query.data ?? "").split(":");
  const subscription = Number(user);
  if (user === undefined || !Number.isSafeInteger(subscription)) return showMenu(turn);
  if (action === "link") return sendLink(turn, subscription);
  if (action === "buy" && offer !== undefined) return choose(turn, subscription, offer);
  if (action === "pay" && offer !== undefined) return pay(turn, subscription, offer, method.join(":"));
  return showMenu(turn); // a button of an older version of the bot
}
