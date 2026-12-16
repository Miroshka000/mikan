import type { BotContext } from "./context.ts";
import type { InboxItem, Notice } from "./types.ts";
import { handleControl } from "./handlers/control.ts";
import { handleNotice } from "./handlers/notices.ts";
import { ApiError } from "./problem.ts";
import { logInfo, logWarn } from "./log.ts";

// the addons-v3/runtime docs: the add-on pulls its work; the panel never calls into the container.
// The holder needs two lanes: events (bot.notice, at-least-once, acknowledged by id) and
// control (one item at a time, answered by lease). interactive is for bot.router (phase 2).

const POLL_BODY = { lanes: ["events", "control"], max: 50, wait_ms: 25_000 };
const POLL_TIMEOUT_MS = 35_000;
const SEEN_LIMIT = 1000;

export class InboxWorker {
  readonly #ctx: BotContext;
  // Ids handled in this process. A batch whose ack failed comes again after the 60 s
  // lease; these ids are skipped so subscribers do not get the same notice twice.
  readonly #seen = new Set<number>();

  constructor(ctx: BotContext) {
    this.#ctx = ctx;
  }

  async pollOnce(signal: AbortSignal): Promise<void> {
    const { items } = await this.#ctx.panel.call<{ items: InboxItem[] }>({
      method: "POST",
      path: "/api/v1/addon/inbox/poll",
      body: POLL_BODY,
      timeoutMs: POLL_TIMEOUT_MS,
      signal,
    });
    await this.#handleEvents(items.filter((i) => i.lane === "events"));
    for (const item of items.filter((i) => i.lane === "control")) await this.#answerControl(item);
  }

  async #handleEvents(items: InboxItem[]): Promise<void> {
    let upto: number | undefined;
    for (const item of items) {
      const id = Number(item.id);
      if (!this.#seen.has(id)) {
        const done = await this.#handleEvent(item);
        // Stop at the first item to retry: ack moves a cursor, so nothing after it may be acked.
        if (!done) break;
        this.#remember(id);
      }
      upto = id;
    }
    if (upto === undefined) return;
    await this.#ctx.panel.call({ method: "POST", path: "/api/v1/addon/inbox/ack", body: { lane: "events", upto } });
  }

  // true: handled or skipped for good; false: leave it for redelivery.
  async #handleEvent(item: InboxItem): Promise<boolean> {
    try {
      if (item.kind === "bot.notice") await handleNotice(this.#ctx, item.body as Notice);
      else if (item.kind === "gap") logWarn("event gap: notices older than 7 days are gone", { id: String(item.id) });
      return true;
    } catch (err) {
      // chat_denied and the like will not change on retry (the subscriber blocked the bot):
      // skip, or one blocked chat would hold every notice behind it.
      if (err instanceof ApiError && !err.retryable) {
        logWarn("notice skipped", { id: String(item.id), code: err.code });
        return true;
      }
      logWarn("notice will be redelivered", { id: String(item.id), error: String(err) });
      return false;
    }
  }

  async #answerControl(item: InboxItem): Promise<void> {
    let answer: unknown;
    try {
      answer = { ok: true, result: await handleControl(this.#ctx, item.kind, item.body) };
    } catch (err) {
      const code = err instanceof ApiError ? err.code : "internal";
      answer = { ok: false, error: { code, retry: err instanceof ApiError && err.retryable } };
    }
    logInfo("control", { kind: item.kind });
    await this.#ctx.panel.call({
      method: "POST",
      path: `/api/v1/addon/inbox/${encodeURIComponent(item.lease)}`,
      body: answer,
    });
  }

  #remember(id: number): void {
    this.#seen.add(id);
    if (this.#seen.size > SEEN_LIMIT) this.#seen.delete(this.#seen.values().next().value as number);
  }
}
