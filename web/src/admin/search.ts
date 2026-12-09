// What each page keeps in its URL. Kept apart from the pages: the router checks the search
// of a route before its (lazy) page is loaded, so these must not pull the pages into the
// first chunk.
import type { User } from "../api/client";

/** An id in the address: a whole number from 1; anything else is none. */
export function positiveId(v: unknown): number | undefined {
  return (typeof v === "number" || typeof v === "string") && Number.isSafeInteger(Number(v)) && Number(v) >= 1 ? Number(v) : undefined;
}

/** A filter of the users' list that is "none" or an id; anything else is no filter. */
export function noneOrId(v: unknown): number | "none" | undefined {
  return v === "none" ? "none" : positiveId(v);
}

export const USER_STATES = ["all", "active", "expiring", "limited", "expired", "disabled"] as const;
export const USER_SOURCES = ["all", "admin", "bot", "web", "trial", "free", "import"] as const;
/** Hidden users: left off the list, listed with the rest, or the only ones listed. */
export const USER_HIDDEN = ["hide", "show", "only"] as const;
/**
 * The filters of the users list live in the URL, so a reload or a shared link keeps them.
 * What is the default (any folder, any group, any source, hidden left off) is left out of it.
 * folder: "none" (outside folders) or a folder's id; group: "none" (in no group) or the id
 * of the group a client is in, its own or its tariff's.
 */
export type UsersSearch = {
  state: "all" | User["state"];
  q: string;
  user?: number;
  create?: true;
  folder?: number | "none";
  group?: number | "none";
  source?: Exclude<(typeof USER_SOURCES)[number], "all">;
  hidden?: Exclude<(typeof USER_HIDDEN)[number], "hide">;
};

/** The servers page as a list of node cards, as the topology of their exits, or as the server's routing. */
export const NODES_VIEWS = ["list", "topology", "routing"] as const;
export type NodesView = (typeof NODES_VIEWS)[number];
/** The tabs of the routing view: the profiles of rules, the groups of ways out, the external proxies, the profiles of each node, the route test. */
export const ROUTING_TABS = ["profiles", "groups", "outbounds", "nodes", "test"] as const;
export type RoutingTab = (typeof ROUTING_TABS)[number];
/**
 * Where the routing view stands: its tab (the profiles are the default and stay out of the
 * address), the profile shown, and a rule of it with its form open (the topology's way in).
 */
export type RoutingAddress = { rtab?: Exclude<RoutingTab, "profiles">; profile?: number; rule?: number };
/**
 * A node's card open by its id, or the form of a new one: the command palette's way in.
 * view: the list is the default and stays out of the address.
 */
export type NodesSearch = { node?: number; add?: true; view?: NodesView } & RoutingAddress;

export const SETTINGS_TABS = ["general", "subscription", "page", "routing", "security", "support", "system", "import"] as const;
/** The parts of the sections that have them: the subscription (its settings, its apps, how it answers requests, its templates), the subscription page's editor and the routing. */
export const SETTINGS_PARTS = {
  subscription: ["main", "clients", "responses", "templates"],
  page:["look", "brand", "blocks", "apps", "docs", "css"],
  routing: ["mode", "lists", "rules", "dns", "advanced"],
} as const;
/** group: the subscription page's editor edits that group's own page (#290) instead of the panel's. */
export type SettingsSearch = { tab: (typeof SETTINGS_TABS)[number]; part?: string; group?: number };

export const TARIFF_TABS = ["tariffs", "pools", "packages"] as const;
export type TariffsSearch = { tab: (typeof TARIFF_TABS)[number] };

/** Payments open on their history; without a way to take payments yet, on setting one up. */
export const PAYMENT_TABS = ["history", "topups", "methods", "rules", "promocodes", "campaigns"] as const;
export type PaymentsSearch = { tab?: (typeof PAYMENT_TABS)[number]; promo?: (typeof PROMO_TABS)[number] };

export const PROMO_TABS = ["codes", "history"] as const;

export const TELEGRAM_TABS = ["connect", "menu", "notify", "infra", "broadcast"] as const;
export type TelegramSearch = { tab: (typeof TELEGRAM_TABS)[number] };

/** The addons open on what is installed; the catalog and the community keep their search and filter by kind. */
export const ADDON_TABS = ["installed", "catalog", "community"] as const;
export const ADDON_KINDS = ["bot", "payment", "ui"] as const;
export type AddonKind = (typeof ADDON_KINDS)[number];
export type AddonsSearch = { tab?: (typeof ADDON_TABS)[number]; q?: string; kind?: AddonKind };

/** Diagnostics: the logs, the server check with the restart, and (for support) the terminal. */
export const DIAG_TABS = ["logs", "check", "reach", "geo", "terminal"] as const;
export type DiagSearch = { tab?: (typeof DIAG_TABS)[number]; source?: string };

/** The operator's entry page: `ended` after a link that stopped working under them. */
export type SupportSearch = { ended?: true };
