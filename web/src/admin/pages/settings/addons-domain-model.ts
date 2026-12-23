// What the addons' domain card reads off the settings: the domain as the panel saves it, the
// one it offers in one click, and how far the domain has come. The panel frames the addons'
// pages from the domain only once browsers trust its certificate and the panel has a domain of
// its own, from its own address before (spec §8.6): it says itself which it is now.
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
 * The addons' domain's state as the card shows it: ready once the pages open from it. Before,
 * a certificate the CA refused is failed and anything else pending, a panel that keeps no
 * certificate (development) and one that has no domain of its own included.
 */
export function addonsDomainState(s: Pick<Settings, "addons_domain" | "addons_domain_ready" | "addons_certificate">): AddonsDomainState {
  if (!s.addons_domain) return "off";
  if (s.addons_domain_ready) return "ready";
  return s.addons_certificate?.error && !s.addons_certificate.ordering ? "failed" : "pending";
}
