// What the addons' domain card reads off the settings: the domain as the panel saves it, the
// one it offers in one click, and how far the domain's certificate has come. The panel frames
// the addons' pages from the domain only once its certificate is trusted, from its own address
// before (spec §8.6).
import type { Schemas } from "../../../api/client";
import { destIsIP } from "../../../lib/format";

type Settings = Schemas["SettingsView"];

/** The label the card puts before the panel's domain. */
const ADDONS_LABEL = "addons";

/** A name as the panel saves it: trimmed, lower-case, without the final dot. */
export function addonsDomainOf(v: string): string {
  return v.trim().toLowerCase().replace(/\.$/, "");
}

/**
 * The domain the card offers in one click while the panel has none for its addons:
 * addons.<the panel's domain>. None for a panel reached at its address alone, which needs a
 * name of the admin's own.
 */
export function suggestedAddonsDomain(s: Pick<Settings, "domain" | "addons_domain">): string | null {
  const panel = addonsDomainOf(s.domain);
  if (s.addons_domain || !panel || destIsIP(panel)) return null;
  return `${ADDONS_LABEL}.${panel}`;
}

/** How far the addons' domain has come: none, its certificate on the way, refused, or ready. */
export type AddonsDomainState = "off" | "pending" | "failed" | "ready";

/**
 * The addons' domain's state as the card shows it. Ready is what the panel frames the pages
 * from: a certificate from the CA, or the admin's own when it is publicly trusted for the
 * domain. A panel in development keeps no certificate: its domain stays pending.
 */
export function addonsDomainState(s: Pick<Settings, "addons_domain" | "addons_certificate">): AddonsDomainState {
  const c = s.addons_certificate;
  if (!s.addons_domain) return "off";
  if (!c) return "pending";
  if (c.kind === "acme" || (c.kind === "custom" && c.trusted && !c.error)) return "ready";
  return c.error && !c.ordering ? "failed" : "pending";
}
