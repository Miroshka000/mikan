// Who answers in the bot of the service, and an addon it is offered to, apart from their screens.
import { ApiError, apiCodeText, codeText, type Schemas } from "../../api/client";
import { t, tMaybe } from "../../i18n";
import { localized } from "../../lib/localized";
import type { Reauth } from "../reauth-fields";

export type BotHolder = Schemas["BotHolderAddon"];
export type HolderOffer = Schemas["BotHolderOffer"];

/** An addon by its name; one of protocol v2, or a removed one, has its id alone. */
export const holderName = (h: BotHolder): string => localized(h.name, h.ref ?? h.iid);

/** The name with the ref beside it: any addon may call itself as another does. */
export const holderLabel = (h: BotHolder): string => (h.ref && holderName(h) !== h.ref ? `${holderName(h)} (${h.ref})` : holderName(h));

/** The official bot of protocol v2 has no ref, its id alone. */
const isOfficial = (a: BotHolder): boolean => (a.ref ? a.ref.startsWith("getmikan/") : a.iid === "telegram");

/** Who answers in the bot now. A holder that does not run keeps the bot, and nobody answers. */
export function nowText(holder: BotHolder | undefined): string {
  if (!holder) return t("botHolder.nobody");
  const isSilent = holder.state !== undefined && holder.state !== "running";
  return t(isSilent ? "botHolder.nowSilent" : "botHolder.now", { holder: holderLabel(holder) });
}

/** Who answers in the bot once holder is stopped or removed: the official addon takes it from any other, if it can now, and from itself nobody does. */
export function afterHolder(holder: BotHolder, { official_returns, offers }: Pick<Schemas["BotHolderView"], "official_returns" | "offers">): string {
  if (isOfficial(holder)) return t("botHolder.nobodyAfter");
  if (official_returns) return t("botHolder.officialReturns");
  const official = offers.find(isOfficial);
  if (!official) return t("botHolder.officialGone");
  return t(official.refused === "addon_state" ? "botHolder.officialStopped" : "botHolder.officialWaits");
}

/** What a stop or a removal of the addon that holds the bot does to it. Unless the panel says that the official addon does not return, it is taken to: that costs the addon more. */
export function haltText(action: "stop" | "remove", officialReturns: boolean | undefined): string {
  return t(`botHolder.halt.${action}.${officialReturns === false ? "nobody" : "official"}`);
}

/** What the admin agrees to: who gets the bot and who loses it. */
export function takeText(name: string, holder: BotHolder | undefined): string {
  return holder ? t("botHolder.takeFrom", { name, holder: holderLabel(holder) }) : t("botHolder.takeFree", { name });
}

/** Why the bot cannot be handed to the addon now. */
export const offerRefusal = (code: string): string => tMaybe(`botHolder.refused.${code}`) ?? apiCodeText(code);

export type TakeRefusal = { reauth: Partial<Reauth>; /** Of the change as a whole. */ text?: string; /** What the admin was shown is no longer so. */ changed: boolean };

/** Why the panel would not change the holder. */
export function takeRefusalOf(e: unknown): TakeRefusal {
  const { password, totp } = e instanceof ApiError ? e.fields : {};
  if (password || totp) return { reauth: { password, totp }, changed: false };
  return { reauth: {}, text: codeText(e), changed: e instanceof ApiError && e.detail === "permissions_changed" };
}
