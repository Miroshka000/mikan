import type { BotApi } from "@getmikan/addon-sdk";
import { setTimeout as sleep } from "node:timers/promises";

const CALL_TIMEOUT_MS = 40_000; // over a poll, with room for the answer
/** A longer wait after a 429 is left to the caller. */
const SHORT_WAIT_MAX_S = 10;

export interface Button {
  text: string;
  callback_data?: string;
  url?: string;
  copy_text?: { text: string };
}

export interface Message {
  chat_id: number;
  text: string;
  /** The granted topic of a forum. */
  message_thread_id?: number;
  reply_markup?: { inline_keyboard: Button[][] };
}

interface Answer {
  ok: boolean;
  result?: unknown;
  description?: string;
  parameters?: { retry_after?: number };
}

/** A refusal in the form of the Bot API, of Telegram or of the panel. */
export class TelegramError extends Error {
  readonly status: number;
  /** The panel's code at the start of the description, as in "chat_denied: …"; "" for a refusal of Telegram, which starts with a capital. */
  readonly code: string;
  readonly retryAfterS: number;

  constructor(method: string, status: number, answer: Answer) {
    const description = answer.description ?? "";
    super(`${method}: ${status} ${description}`);
    this.status = status;
    this.code = /^([a-z][a-z0-9_]*):/.exec(description)?.[1] ?? "";
    this.retryAfterS = answer.parameters?.retry_after ?? 0;
  }

  /** The same call would be refused again. */
  get final(): boolean {
    return this.status !== 429 && this.status < 500;
  }
}

/**
 * Calls the Bot API through the panel, which checks every call. A framework for Telegram takes the
 * same address and token; the example has none, to stay without dependencies.
 */
export class Telegram {
  /** The token is in it: it goes into no journal. */
  readonly #base: string | undefined;

  /** Takes what botApi of the addon gives: nothing when the addon does not hold the bot. */
  constructor(api: BotApi | undefined) {
    this.#base = api && `${api.base}/bot${api.token}/`;
  }

  get held(): boolean {
    return this.#base !== undefined;
  }

  async call(method: string, params: object, signal: AbortSignal): Promise<unknown> {
    if (this.#base === undefined) throw new Error(`${method}: the addon does not hold the bot`);
    const response = await fetch(this.#base + method, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(params),
      signal: AbortSignal.any([signal, AbortSignal.timeout(CALL_TIMEOUT_MS)]),
    });
    const answer = (await response.json()) as Answer;
    if (!answer.ok) throw new TelegramError(method, response.status, answer);
    return answer.result;
  }

  /** Tries once more after a short 429: the message has not gone out then. After any other failure it may have, and a repeat would show it twice. */
  async send(message: Message, signal: AbortSignal): Promise<void> {
    try {
      await this.call("sendMessage", message, signal);
    } catch (err) {
      if (!(err instanceof TelegramError) || err.status !== 429 || err.retryAfterS > SHORT_WAIT_MAX_S) throw err;
      await sleep(err.retryAfterS * 1000, undefined, { signal });
      await this.call("sendMessage", message, signal);
    }
  }
}
