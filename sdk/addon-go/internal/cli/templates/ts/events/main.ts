// The addon remembers when each node last stopped answering, and for how long.
import { defineAddon, type Ctx } from "@getmikan/addon-sdk";
import manifest from "./mikan.addon.json" with { type: "json" };

/** How long an outage is remembered, in seconds. */
const KEPT = 90 * 24 * 3600;

interface Outage {
  node: string;
  since: string;
  /** null while the node is down. */
  until: string | null;
}

const addon = defineAddon(manifest, {
  events: {
    "node.down": async ({ data }, ctx) => {
      ctx.log.warn("a node is down", { node: data.name });
      await remember(ctx, data.node, { node: data.name, since: data.since, until: null });
    },
    "node.up": async ({ at, data }, ctx) => {
      ctx.log.info("a node is up again", { node: data.name, since: data.down_since });
      await remember(ctx, data.node, { node: data.name, since: data.down_since, until: at });
    },
  },
});

/** May be called twice for one event, which may come again: the second write is the same. */
async function remember(ctx: Ctx, node: number, outage: Outage): Promise<void> {
  await ctx.kv.put(`outage:${node}`, JSON.stringify(outage), { ttl: KEPT });
}

process.exit(await addon.run());
