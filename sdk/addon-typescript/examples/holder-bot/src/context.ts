import type { PanelClient } from "./panel.ts";
import type { Session } from "./session.ts";
import type { SettingsStore } from "./settings-store.ts";
import type { StaffChats } from "./staff-chats.ts";
import type { BotApi } from "./telegram.ts";

// What every handler needs, built once in bot.ts. Handlers take it as an argument instead
// of importing singletons, so --dry-run builds the same thing on a printing transport.
export interface BotContext {
  panel: PanelClient;
  bot: BotApi;
  session: Session;
  chats: StaffChats;
  settings: SettingsStore;
  // Requests to hosts outside the panel, through the egress proxy (the addons-v3/proxy docs).
  probeUrl: (url: string) => Promise<ProbeResult>;
  requestStop: (reason: string) => void;
}

export interface ProbeResult {
  ok: boolean;
  detail: string;
}
