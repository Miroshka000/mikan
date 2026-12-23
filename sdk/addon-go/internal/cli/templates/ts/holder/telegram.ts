import type { BotApi } from "@getmikan/addon-sdk";

/** How long getUpdates waits for an update; a call has more time than that. */
const POLL_SECONDS = 25;
const CALL_TIMEOUT_MS = 40_000;

export interface Update {
  update_id: number;
  message?: { chat: { id: number } };
}

/** The Bot API as the panel passes it on. */
export class Telegram {
  /** Has the token in it: never write it into the journal. */
  readonly #address: string;

  constructor({ base, token }: BotApi) {
    this.#address = `${base}/bot${token}/`;
  }

  updates(next: number, signal: AbortSignal): Promise<Update[]> {
    return this.#call("getUpdates", { offset: next, timeout: POLL_SECONDS, allowed_updates: ["message"] }, signal);
  }

  async send(chat: number, text: string, signal: AbortSignal): Promise<void> {
    await this.#call("sendMessage", { chat_id: chat, text }, signal);
  }

  async #call<T>(method: string, params: object, signal: AbortSignal): Promise<T> {
    const response = await fetch(this.#address + method, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(params),
      signal: AbortSignal.any([signal, AbortSignal.timeout(CALL_TIMEOUT_MS)]),
    });
    const answer = (await response.json()) as { ok: boolean; description?: string; result: T };
    if (!answer.ok) throw new Error(`${method}: status ${response.status}: ${answer.description}`);
    return answer.result;
  }
}
