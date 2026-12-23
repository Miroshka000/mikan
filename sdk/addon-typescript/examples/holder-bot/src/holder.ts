import { defineAddon, type Addon, type AddonOptions, type Manifest } from "@getmikan/addon-sdk";
import manifest from "../mikan.addon.json" with { type: "json" };
import { tellNotice } from "./notices.ts";
import { checkBot, checkForm, type Settings } from "./settings.ts";
import { Telegram } from "./telegram.ts";
import { pollUpdates } from "./updates.ts";

export function holder(options: AddonOptions = {}): Addon<Settings> {
  const addon: Addon<Settings> = defineAddon<Settings>(
    manifest as Manifest,
    {
      notice: (notice, ctx) => tellNotice(telegram, notice, ctx),
      settings: { check: checkForm },
      check: checkBot,
      background: { updates: (ctx) => pollUpdates(addon, telegram, ctx) },
    },
    options,
  );
  const telegram = new Telegram(addon.botApi());
  return addon;
}
