// Who answers in the bot of the service, and an addon it is offered to, apart from their screens.
import { ApiError, apiCodeText, codeText, type Schemas } from "../../api/client";
import { t, tMaybe } from "../../i18n";
import { localized } from "../../lib/localized";
import type { Reauth } from "../reauth-fields";

export type BotHolder = Schemas["BotHolderAddon"];
export type HolderOffer = Schemas["BotHolderOffer"];

/** An addon by its name; one of protocol v2, or a removed one, has its id alone. */
export const holderName = (h: BotHolder): string => localized(h.name, h.ref ?? h.iid);

/** Who answers in the bot once holder is stopped or removed: the official addon takes it from any other, and from itself nobody does. */
export function afterHolder(holder: BotHolder, officialReturns: boolean): string {
  if (holder.ref?.startsWith("getmikan/")) return t("botHolder.nobodyAfter");
  return t(officialReturns ? "botHolder.officialReturns" : "botHolder.officialGone");
}

/** What the admin agrees to: who gets the bot and who loses it. */
export function takeText(name: string, holder: BotHolder | undefined): string {
  return holder ? t("botHolder.takeFrom", { name, holder: holderName(holder) }) : t("botHolder.takeFree", { name });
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
