// The installed tab without its screen: how its two lists were read, the groups the addons of
// the marketplace fall into, and what a bot's row says of the bot.
import type { Schemas } from "../../api/client";
import { t, tMaybe } from "../../i18n";
import { sourceLabel, stillLoading, type ListRead, type Market, type MarketInstalled } from "./market-common";

type Payments = Schemas["AddonsView"];
type Telegram = Schemas["TelegramView"];
type BotSlot = Schemas["BotSlotView"];

/**
 * How the two lists were read: one still on its way, both in with nothing installed, or one
 * shown from before because its last read failed.
 */
export function installedLoad(market: ListRead<Market>, pay: ListRead<Payments>) {
  const m = market.data;
  const p = pay.data;
  return {
    loading: stillLoading(market, pay),
    empty: !!m && !!p && m.installed.length === 0 && p.installed.length === 0,
    stale: (market.isError && !!m) || (pay.isError && !!p),
  };
}

/** The addons of the marketplace in their groups: the bots with whichever addon holds the bot, and the others. */
export function marketGroups(m: Market | undefined, slot: string | undefined) {
  const bots = m?.installed.filter((a) => a.kind === "bot" || a.id === slot) ?? [];
  const others = m?.installed.filter((a) => !bots.includes(a)) ?? [];
  return { bots, others };
}

/** The bot is on and no addon answers in it: the admin removed the one that did, and the panel will not put the official one back by itself. */
export function botOrphaned(tg: Pick<Telegram, "enabled"> | undefined, slotView: BotSlot | undefined): boolean {
  return !!tg?.enabled && !!slotView && !slotView.addon && !slotView.auto;
}

/** The line under a bot addon's name: the bot and its subscriptions while the addon holds it, then the addon's version or source. */
export function botSub(a: MarketInstalled, holds: boolean, tg: Pick<Telegram, "bot" | "linked"> | undefined): string {
  return [
    holds && tg?.bot ? `@${tg.bot.username}` : t(`market.kind.${a.kind}`),
    holds && tg ? t("addons.subsN", { n: tg.linked }) : null,
    a.version ? `v${a.version}` : sourceLabel(a),
  ]
    .filter(Boolean)
    .join(" · ");
}

/** What is wrong with the bot the addon holds while it is on: in words where the panel has them, else the code. */
export function botError(holds: boolean, tg: Pick<Telegram, "enabled" | "error"> | undefined): string | null {
  return holds && tg?.enabled && tg.error ? (tMaybe(`telegram.err.${tg.error}`) ?? tg.error) : null;
}
