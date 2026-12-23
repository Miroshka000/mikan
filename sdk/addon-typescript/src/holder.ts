import type { Subject } from "./context.ts";
import { Keys } from "./keys.ts";
import { readBotToken } from "./session.ts";

/** What a framework for Telegram takes: its requests go to <base>/bot<token>/<method>. */
export interface BotApi {
  readonly base: string;
  /** A credential, which lives as long as the container. */
  readonly token: string;
}

/** An update of Telegram as getUpdates of the panel's proxy or a framework gives it. */
export interface TelegramUpdate {
  readonly update_id: number;
}

/** The address of the Bot API and the token of the holder. panel is where the proxy is when MIKAN_BOT_API does not say otherwise. */
export function readBotApi(panel: string, bootstrapFile: string): BotApi {
  const base = (process.env["MIKAN_BOT_API"] || panel).trim().replace(/\/+$/, "");
  const token = readBotToken(bootstrapFile).reveal();
  if (base === "") throw new Error("MIKAN_BOT_API is not set");
  return { base: base.includes("://") ? base : `http://${base}`, token };
}

/** What the SDK reads of an update: its id, and the field mikan the panel puts into those of a private chat. */
export function readUpdate(update: TelegramUpdate): { readonly keys: Keys; readonly subject: Subject | undefined } {
  if (typeof update !== "object" || update === null || !Number.isSafeInteger(update.update_id)) {
    throw new Error("this is no update of Telegram: it has no update_id");
  }
  const { mikan } = update as { mikan?: Partial<Subject> & { interaction?: string } };
  const subject = mikan?.account ? { account: mikan.account, ...(mikan.link && { link: mikan.link }) } : undefined;
  return { keys: Keys.update(update.update_id, mikan?.interaction ?? ""), subject };
}
