// What the card's section of sites reads of the filters: the rules that reach the client, and
// whether a site in its traffic is closed to it now, and by which global entry.
import type { Schemas, User } from "../../../api/client";

type Egress = Schemas["EgressFilter"];
type Override = Schemas["SiteFilterOverride"];
type AudienceRule = Schemas["AudienceRule"];

/** What a scoped rule is matched against: the client, its folder, its tariff and its group. */
type Audience = Pick<User, "id" | "folder_id" | "tariff_id" | "effective_group_id">;

/**
 * The filters as they reach one client: the global egress filter (none while the filters load),
 * its own rules of sites, and the rules for chosen clients, folders, tariffs or groups that apply
 * to it.
 */
export type ClientRules = { egress: Egress | undefined; personal: Override[]; scoped: AudienceRule[] };

/** A site in the client's traffic as its menu reads it. */
export type SiteState = {
  /** A domain a rule can name: not the rest of the sites ("*") nor an address. */
  isDomain: boolean;
  /** The client's own rule of this very site. */
  override: Override | undefined;
  listedAs: string | undefined;
  isBlocked: boolean;
};

export function clientRules(filters: Pick<Schemas["FiltersView"], "egress" | "sites"> | undefined, u: Audience): ClientRules {
  const egress = filters?.egress;
  const personal = (filters?.sites ?? []).filter((site) => site.user_id === u.id);
  const scoped = (egress?.rules ?? []).filter((r) => {
    const selected = r.users?.includes(u.id)
      || (u.folder_id !== null && r.folders?.includes(u.folder_id))
      || (u.tariff_id !== null && r.tariffs?.includes(u.tariff_id))
      || (u.effective_group_id !== null && r.groups?.includes(u.effective_group_id));
    return r.scope === "only" ? selected : !selected;
  });
  return { egress, personal, scoped };
}

/** Whether any rule closes something to the client: the section then lists them. */
export function hasAnyRule({ egress, personal, scoped }: ClientRules): boolean {
  return Boolean(personal.length || scoped.length || egress?.ports.length
    || egress?.networks.length || egress?.domains.length || (egress?.enabled && egress?.mail));
}

export function siteState(site: string, { egress, personal, scoped }: ClientRules): SiteState {
  const isDomain = site !== "*" && /[a-z]/i.test(site) && !site.includes(":");
  const override = personal.find((rule) => rule.domain === site);
  // The global entry that closes the site, its own or a parent's: unblocking
  // the site alone would leave it closed.
  const listedAs = egress?.domains.find((domain) => domain === site)
    ?? egress?.domains.find((domain) => matchesDomain(site, domain));
  const personalBlock = personal.some((rule) => !rule.allow && matchesDomain(site, rule.domain));
  const scopedBlock = scoped.some((rule) => rule.kind === "domain" && matchesDomain(site, rule.value));
  const globalBlock = egress?.domains.some((domain) => matchesDomain(site, domain) && !personal.some(
    (rule) => rule.allow && matchesDomain(site, rule.domain) && matchesDomain(rule.domain, domain),
  ));
  const isBlocked = personalBlock || Boolean(egress?.enabled && (scopedBlock || globalBlock));
  return { isDomain, override, listedAs, isBlocked };
}

function matchesDomain(site: string, domain: string): boolean {
  return site === domain || site.endsWith("." + domain);
}
