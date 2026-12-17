import type { PanelClient } from "./panel.ts";
import { DEFAULT_SETTINGS, parseSettings } from "./settings.ts";
import type { BotSettings } from "./settings.ts";

// Current settings in memory. Read with GET /api/v1/addon/settings at start and after every
// settings.changed (the addons-v3/runtime docs); configure only proposes values. Secrets are
// never in this answer, only a `set` flag (the addons-v3/runtime docs), and this example declares none.

interface SettingsAnswer {
  values?: Record<string, unknown>;
}

export class SettingsStore {
  readonly #panel: PanelClient;
  #current: BotSettings = DEFAULT_SETTINGS;

  constructor(panel: PanelClient) {
    this.#panel = panel;
  }

  get(): BotSettings {
    return this.#current;
  }

  async load(): Promise<void> {
    const answer = await this.#panel.call<SettingsAnswer>({ method: "GET", path: "/api/v1/addon/settings" });
    this.#current = parseSettings(answer.values ?? {});
  }
}
