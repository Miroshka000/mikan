// The addon holds the bot of the service: it shows subscribers their subscriptions.
import { setTimeout as sleep } from "node:timers/promises";
import { defineAddon, type Account, type Ctx } from "@getmikan/addon-sdk";
import manifest from "./mikan.addon.json" with { type: "json" };
import { Telegram, type Update } from "./telegram.ts";

/** Between two getUpdates when the first has failed. */
const PAUSE_AFTER_ERROR_MS = 5000;

const addon = defineAddon(manifest, {
  background: {
    updates: async (ctx) => {
      const api = addon.botApi();
      if (api) await takeUpdates(ctx, new Telegram(api)); // without one the journal says why
    },
  },
});

/**
 * Handles what subscribers write until the addon stops. A framework for Telegram does the same: give
 * it the address and the token of botApi, and each update to fromUpdate.
 */
async function takeUpdates(ctx: Ctx, bot: Telegram): Promise<void> {
  let next = 0;
  while (!ctx.signal.aborted) {
    let updates: Update[];
    try {
      updates = await bot.updates(next, ctx.signal);
    } catch (reason) {
      if (ctx.signal.aborted) return;
      ctx.log.warn("no updates", { reason });
      await sleep(PAUSE_AFTER_ERROR_MS, undefined, { signal: ctx.signal }).catch(() => undefined);
      continue;
    }
    for (const update of updates) {
      next = update.update_id + 1;
      try {
        await reply(bot, update);
      } catch (reason) {
        // One subscriber's trouble must not stop the bot for the others.
        ctx.log.error("an update has no answer", { update: update.update_id, reason });
      }
    }
  }
}

async function reply(bot: Telegram, update: Update): Promise<void> {
  if (!update.message) return;
  const ctx = await addon.fromUpdate(update);
  if (!ctx.subject) return;
  const account = await ctx.api.accounts.getAccount(ctx.subject.account, { expand: "subscriptions" });
  await bot.send(update.message.chat.id, textOf(account), ctx.signal);
}

function textOf({ lang, subscriptions = [] }: Account): string {
  const [none, until] = lang === "ru" ? ["У вас пока нет подписок.", "до"] : ["You have no subscriptions yet.", "until"];
  if (subscriptions.length === 0) return none;
  return subscriptions.map((s) => `${s.tariff}: ${s.state}${s.expires_at ? `, ${until} ${s.expires_at.slice(0, 10)}` : ""}`).join("\n");
}

process.exit(await addon.run());
