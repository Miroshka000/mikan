import type { Transport } from "./http.ts";
import type { InlineKeyboard, TgUpdate } from "./types.ts";
import { ApiError, botProblemFrom, sleep } from "./problem.ts";

// the addons-v3/bot docs: the holder talks to Telegram only through the panel's Bot API proxy,
// <MIKAN_BOT_API>/bot<n>:mbt_…/<method>. Direct api.telegram.org is closed by egress
// (the addons-v3/proxy docs), and the proxy checks every method and parameter against bot_methods.yaml.
// The token lives for the whole container epoch, so it is read once at start.

const CALL_TIMEOUT_MS = 15_000;
const POLL_SECONDS = 25;
const MAX_ATTEMPTS = 3;

export interface SendOptions {
  keyboard?: InlineKeyboard;
  // A granted forum topic must be named in every call (the addons-v3/bot docs, chat_denied otherwise).
  threadId?: number;
}

export class BotApi {
  readonly #base: string;
  readonly #transport: Transport;

  constructor(botApiBase: string, token: string, transport: Transport) {
    this.#base = `${botApiBase}/bot${token}`;
    this.#transport = transport;
  }

  getUpdates(offset: number, signal: AbortSignal): Promise<TgUpdate[]> {
    return this.call<TgUpdate[]>(
      "getUpdates",
      { offset, timeout: POLL_SECONDS, allowed_updates: ["message", "callback_query"] },
      { timeoutMs: (POLL_SECONDS + 10) * 1000, signal },
    );
  }

  sendMessage(chatId: number, text: string, opts: SendOptions = {}): Promise<{ message_id: number }> {
    const params: Record<string, unknown> = { chat_id: chatId, text };
    if (opts.keyboard) params.reply_markup = { inline_keyboard: opts.keyboard };
    if (opts.threadId !== undefined) params.message_thread_id = opts.threadId;
    return this.call("sendMessage", params);
  }

  answerCallbackQuery(id: string, text?: string): Promise<boolean> {
    return this.call("answerCallbackQuery", text ? { callback_query_id: id, text } : { callback_query_id: id });
  }

  async call<T>(method: string, params: unknown, opts: { timeoutMs?: number; signal?: AbortSignal } = {}): Promise<T> {
    for (let attempt = 1; ; attempt++) {
      const res = await this.#transport({
        method: "POST",
        url: `${this.#base}/${method}`,
        headers: {},
        body: params,
        timeoutMs: opts.timeoutMs ?? CALL_TIMEOUT_MS,
        signal: opts.signal,
      });
      const body = res.json as { ok?: boolean; result?: T } | null;
      if (res.status === 200 && body?.ok) return body.result as T;
      const err = botProblemFrom(res);
      if (!this.#shouldRetry(err, method, attempt)) throw err;
      await sleep(err.retryAfterMs, opts.signal);
    }
  }

  // Sending is not idempotent at Telegram: a retry after a timeout could post twice.
  // Only a 429, which means "not sent", is retried for send methods.
  #shouldRetry(err: ApiError, method: string, attempt: number): boolean {
    if (attempt >= MAX_ATTEMPTS) return false;
    if (err.status === 429) return true;
    return err.retryable && !method.startsWith("send");
  }
}
