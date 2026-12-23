// The addon has a page in the admin panel with an overview of the subscriptions.
import { defineAddon, type Ctx } from "@getmikan/addon-sdk";
import manifest from "./mikan.addon.json" with { type: "json" };

const addon = defineAddon(manifest, {
  // Any framework with a function from a Request to a Response fits here, such as app.fetch of Hono.
  pageRpc: async (request, ctx) => {
    const { pathname } = new URL(request.url);
    if (request.method === "GET" && pathname === "/overview") return overview(ctx);
    return Response.json({ code: "not_found" }, { status: 404 });
  },
});

/** Answers panel.fetch("/overview") of ui/app.js. */
async function overview(ctx: Ctx): Promise<Response> {
  try {
    const stats = await ctx.api.stats.statsOverview();
    return Response.json({ total: stats.users_total, active: stats.users_active, online: stats.online });
  } catch (reason) {
    ctx.log.error("the panel gives no statistics", { reason });
    return Response.json({ code: "no_stats" }, { status: 502 });
  }
}

process.exit(await addon.run());
