import type { PanelClient } from "./panel.ts";
import type { Session } from "./session.ts";
import type { BotApi } from "./telegram.ts";
import type { GrantedChat } from "./types.ts";
import { logInfo } from "./log.ts";

// the addons-v3/bot docs: the admin grants chats on the add-on page; the add-on cannot ask for one in phase 1.
// The list is cached and refreshed on grant.changed, the item the panel sends after a
// grant or a revoke (the addons-v3/runtime docs). A revoke works from the next request, so a stale cache
// costs at most one 403 chat_denied.

const PAGE_LIMIT = 100;

interface ChatsPage {
  items: GrantedChat[];
  next_cursor?: string | null;
}

export class StaffChats {
  readonly #panel: PanelClient;
  readonly #session: Session;
  readonly #bot: BotApi;
  #chats: GrantedChat[] = [];

  constructor(panel: PanelClient, session: Session, bot: BotApi) {
    this.#panel = panel;
    this.#session = session;
    this.#bot = bot;
  }

  list(): GrantedChat[] {
    return this.#chats;
  }

  async refresh(): Promise<void> {
    // bot:chats is optional in the manifest: without it the bot simply has no staff chat.
    if (!this.#session.can("bot:chats")) {
      this.#chats = [];
      return;
    }
    const chats: GrantedChat[] = [];
    let cursor = "";
    do {
      const query = `?limit=${PAGE_LIMIT}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`;
      const page = await this.#panel.call<ChatsPage>({ method: "GET", path: `/api/v1/bot/chats${query}` });
      chats.push(...page.items);
      cursor = page.next_cursor ?? "";
    } while (cursor);
    this.#chats = chats;
    logInfo("granted chats", { count: chats.length });
  }

  // The chat chosen in settings, or the first granted one when none is chosen. A chosen
  // chat that was revoked gives nothing: posting to another chat would surprise the admin.
  pick(preferred: number | undefined): GrantedChat | undefined {
    if (preferred === undefined) return this.#chats[0];
    return this.#chats.find((c) => c.id === preferred);
  }

  async post(chat: GrantedChat, text: string): Promise<void> {
    await this.#bot.sendMessage(chat.id, text, { threadId: chat.thread_id });
  }
}
