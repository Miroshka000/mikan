import type { BotContext } from "./context.ts";
import { handleUpdate } from "./handlers/updates.ts";

// getUpdates through the proxy (the addons-v3/bot docs). The panel keeps the buffer and confirms an update
// only when the next call carries a higher offset, as Telegram does. So the offset moves
// after the update is handled: a crash mid-update brings it back with the same update_id,
// and the Idempotency-Key built from that id keeps a repeated purchase from doubling.

export class UpdatesWorker {
  readonly #ctx: BotContext;
  #offset = 0;

  constructor(ctx: BotContext) {
    this.#ctx = ctx;
  }

  async pollOnce(signal: AbortSignal): Promise<void> {
    const updates = await this.#ctx.bot.getUpdates(this.#offset, signal);
    for (const update of updates) {
      await handleUpdate(this.#ctx, update);
      this.#offset = update.update_id + 1;
    }
  }
}
