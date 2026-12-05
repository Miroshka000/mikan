// The reissue of a client's link from the card: whether the new link may go to the client's
// Telegram, what the dialog asks the API for, and what the admin is told after.
import type { Schemas, User } from "../../../api/client";
import type { Key } from "../../../i18n";

/** What the dialog reads of the bot (GET /api/v1/telegram). */
type Bot = Pick<Schemas["TelegramView"], "enabled" | "running">;

/** What the reissue answers besides the client: whether the bot sent the new link, and why not. */
type ReissueAnswer = Pick<Schemas["ReissueResult"], "telegram_notified" | "telegram_error">;

type TelegramError = NonNullable<ReissueAnswer["telegram_error"]>;

/** What the admin is told: the link changed; changed and sent; changed, asked for and not sent. */
export type ReissueOutcome = "ok" | "ok_sent" | "warn_failed";

/** The box to send the new link starts ticked at every opening: the client cannot open the old link any more. */
export const NOTIFY_ON_OPEN = true;

/** The bot's state as the dialog reads it (the query of GET /api/v1/telegram). */
type BotQuery = { data?: Bot; isPending: boolean; isError: boolean };

/** What the dialog shows of the box that sends the new link: the box, when the client linked a
 * Telegram and the bot is on and running; its place held while the bot's state is on its way (the
 * confirm waits too: a click then would send no message unasked); or nothing. A state that could
 * not be read, a failed refresh's old one too, offers no box. */
export type NotifyBox = "shown" | "pending" | "none";

export function notifyBox(u: Pick<User, "telegram">, bot: BotQuery): NotifyBox {
  if (!u.telegram?.id) return "none";
  if (bot.isPending) return "pending";
  const known = bot.isError ? undefined : bot.data;
  return known?.enabled && known.running ? "shown" : "none";
}

/** What the dialog sends: always an answer to "send it?", no while the box is not shown. */
export function reissueBody(shown: boolean, ticked: boolean): { notify_telegram: boolean } {
  return { notify_telegram: shown && ticked };
}

/** The outcome by what the server says it sent, and whether sending was asked for. */
export function reissueOutcome(asked: boolean, r: ReissueAnswer): ReissueOutcome {
  if (r.telegram_notified) return "ok_sent";
  return asked ? "warn_failed" : "ok";
}

const TOASTS: Record<ReissueOutcome, Key> = {
  ok: "userDrawer.reissued",
  ok_sent: "userDrawer.reissuedSent",
  warn_failed: "userDrawer.reissuedNotSent",
};

const TELEGRAM_ERRORS: Record<TelegramError, Key> = {
  tg_not_linked: "userDrawer.telegramError.tg_not_linked",
  bot_off: "userDrawer.telegramError.bot_off",
  tg_blocked: "userDrawer.telegramError.tg_blocked",
  tg_send_failed: "userDrawer.telegramError.tg_send_failed",
};

/** Why the new link did not reach the client, in the admin's words; none for a code without them. */
export function telegramErrorKey(code: string | undefined): Key | undefined {
  return code !== undefined && Object.hasOwn(TELEGRAM_ERRORS, code) ? TELEGRAM_ERRORS[code as TelegramError] : undefined;
}

/** The toast after a reissue: its sentences, one after another, and whether it warns. A link
 * asked for and not sent is the admin's to pass on, so that one warns, with why when it is known. */
export function reissueToast(asked: boolean, r: ReissueAnswer): { warn: boolean; keys: Key[] } {
  const outcome = reissueOutcome(asked, r);
  if (outcome !== "warn_failed") return { warn: false, keys: [TOASTS[outcome]] };
  const why = telegramErrorKey(r.telegram_error);
  return { warn: true, keys: why ? [TOASTS.warn_failed, why] : [TOASTS.warn_failed] };
}
