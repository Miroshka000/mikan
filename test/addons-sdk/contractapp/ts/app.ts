// The addon of the checks of the contract (spec §13.6) on the TypeScript SDK: ../go says what the scenarios
// are and what they tell. Node strips the types itself: node app.ts
import { readFileSync } from "node:fs";
import { setTimeout as sleep } from "node:timers/promises";
import { defineAddon, OPERATIONS, ScopeError, UnsupportedError, type Ctx, type Handlers } from "@getmikan/addon-sdk";
import manifest from "./mikan.addon.json" with { type: "json" };

const CALL_EVERY_MS = 200;

const user = Number(process.env["CONTRACT_USER"] ?? 0);

const tell = (what: object): void => console.log(JSON.stringify(what));

/** What became of a call, by the same word in every language. */
async function outcome(call: Promise<unknown>): Promise<string> {
  try {
    await call;
    return "ok";
  } catch (err) {
    if (err instanceof ScopeError) return "scope";
    return err instanceof UnsupportedError ? "unsupported" : "failed";
  }
}

async function grant(ctx: Ctx): Promise<void> {
  const bootstrap = readFileSync(process.env["MIKAN_BOOTSTRAP_FILE"]!, "utf8").trim();
  ctx.log.info(`the addon starts with ${bootstrap}`, { bootstrap });
  tell({
    can: { "users:grant": ctx.can("users:grant"), "alerts:send": ctx.can("alerts:send") },
    alert: await outcome(ctx.call({ op: OPERATIONS["send-addon-alert"], body: { text: "stand" } })),
    later: await outcome(ctx.call({ op: { id: "of-3-9", method: "GET", path: "/api/v1/of-3-9", since: "3.9" } })),
  });
}

async function keys(ctx: Ctx): Promise<void> {
  const give = (): Promise<string> => outcome(ctx.api.users.extendUser(user, { days: 1 }, { key: `stand-${user}` }));
  const first = await give();
  tell({ first, again: await give() });
}

async function calls(ctx: Ctx): Promise<void> {
  while (!ctx.signal.aborted) {
    tell({ call: await outcome(ctx.kv.get("beat")) });
    await sleep(CALL_EVERY_MS);
  }
}

const events: Handlers = {
  events: {
    "user.created": async (event, ctx) => {
      const created = event.subject.user!;
      await ctx.api.users.extendUser(created, { days: 1 });
      tell({ event: event.id, user: created });
      if (created === user) process.exit(3);
    },
  },
  gap: ({ after, resume }) => tell({ gap: { after, resume } }),
};

const scenarios: Readonly<Record<string, Handlers>> = { grant: { background: { grant } }, keys: { background: { keys } }, calls: { background: { calls } }, events };

const handlers = scenarios[process.env["CONTRACT_SCENARIO"] ?? ""];
if (handlers === undefined) {
  console.error("no such scenario");
  process.exit(2);
}
process.exit(await defineAddon(manifest, handlers).run());
