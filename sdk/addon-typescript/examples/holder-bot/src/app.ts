import type { Config, Env } from "./config.ts";
import type { BotContext } from "./context.ts";
import type { Transport } from "./http.ts";
import { makeProbe } from "./egress.ts";
import { PanelClient } from "./panel.ts";
import { Session } from "./session.ts";
import { SettingsStore } from "./settings-store.ts";
import { StaffChats } from "./staff-chats.ts";
import { BotApi } from "./telegram.ts";

export interface AppDeps {
  config: Config;
  env: Env;
  transport: Transport;
  readBootstrap: () => string;
  botToken: string;
  onStop: (reason: string) => void;
}

// Wires the pieces once; the real run and --dry-run differ only in the deps.
export function buildContext(deps: AppDeps): BotContext {
  const session = new Session({
    apiBase: deps.config.apiBase,
    ref: deps.config.ref,
    version: deps.config.version,
    readBootstrap: deps.readBootstrap,
    transport: deps.transport,
    onFatal: (reason) => deps.onStop(`panel refused the session: ${reason}`),
  });
  const panel = new PanelClient(deps.config.apiBase, session, deps.transport);
  const bot = new BotApi(deps.config.botApiBase, deps.botToken, deps.transport);
  return {
    panel,
    bot,
    session,
    chats: new StaffChats(panel, session, bot),
    settings: new SettingsStore(panel),
    probeUrl: makeProbe(deps.transport, deps.env),
    requestStop: deps.onStop,
  };
}

// Handshake first: without a grant nothing else may be called. Settings and chats next,
// so the first notice already knows where to post.
export async function startUp(ctx: BotContext): Promise<void> {
  await ctx.session.renew();
  await ctx.settings.load();
  await ctx.chats.refresh();
}
