// What each page keeps in its URL, and what each route takes from its address (the router's
// validateSearch): the values its page knows; anything else a hand-made or an old link brings
// is dropped. Kept apart from the pages: the router checks the search of a route before its
// (lazy) page is loaded, so these must not pull the pages into the first chunk.
import type { User } from "../api/client";

/** An id in the address: a whole number from 1; anything else is none. */
export function positiveId(v: unknown): number | undefined {
  return (typeof v === "number" || typeof v === "string") && Number.isSafeInteger(Number(v)) && Number(v) >= 1 ? Number(v) : undefined;
}

/** A filter of the users' list that is "none" or an id; anything else is no filter. */
export function noneOrId(v: unknown): number | "none" | undefined {
  return v === "none" ? "none" : positiveId(v);
}

/** A flag in the address: true, as a value or as text; anything else is none. */
function flag(v: unknown): true | undefined {
  return v === true || v === "true" ? true : undefined;
}

export const USER_STATES = ["all", "active", "expiring", "limited", "expired", "disabled"] as const;
export const USER_SOURCES = ["all", "admin", "bot", "web", "trial", "free", "addon", "import"] as const;
/** Hidden users: left off the list, listed with the rest, or the only ones listed. */
export const USER_HIDDEN = ["hide", "show", "only"] as const;
export const USER_SORTS = ["created", "traffic", "expiry", "name"] as const;
export const USER_ORDERS = ["asc", "desc"] as const;
export type UserSort = (typeof USER_SORTS)[number];
export type UserOrder = (typeof USER_ORDERS)[number];
/**
 * The filters of the users list live in the URL, so a reload or a shared link keeps them.
 * What is the default (any folder, any group, any source, hidden left off, created desc) is
 * left out of it.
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
  sort?: UserSort;
  order?: UserOrder;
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

/** The pages of one addon: which of them is open, the first one without. A page of protocol v2 is one, and has none. */
export type AddonAppSearch = { page?: string };

/** The card of an installed addon v3: how it does, what it may do, what it did, the chats it publishes in, what it warns of, its settings. */
export const ADDON_INSTALL_TABS = ["overview", "rights", "activity", "chats", "alerts", "settings"] as const;
export type AddonInstallSearch = { tab?: (typeof ADDON_INSTALL_TABS)[number] };

/** The form of a bot of the admin's own; `iid` once it is installed, for the command of its credentials. */
export type OwnBotSearch = { iid?: string };

/** Diagnostics: the logs, the server check with the restart, and (for support) the terminal. */
export const DIAG_TABS = ["logs", "check", "reach", "geo", "terminal"] as const;
export type DiagSearch = { tab?: (typeof DIAG_TABS)[number]; source?: string };

/** The operator's entry page: `ended` after a link that stopped working under them. */
export type SupportSearch = { ended?: true };

/** The sign-in page's address: where to go once signed in. */
export function loginSearch(s: Record<string, unknown>): { next?: string } {
  return { next: typeof s.next === "string" ? s.next : undefined };
}

export function supportSearch(s: Record<string, unknown>): SupportSearch {
  return { ended: flag(s.ended) };
}

export function usersSearch(s: Record<string, unknown>): UsersSearch {
  const sort = USER_SORTS.includes(s.sort as UserSort) && s.sort !== "created" ? (s.sort as UserSort) : undefined;
  const rawOrder = USER_ORDERS.includes(s.order as UserOrder) ? (s.order as UserOrder) : undefined;
  const order = sort === undefined && rawOrder === "desc" ? undefined : rawOrder;
  return {
    state: USER_STATES.includes(s.state as (typeof USER_STATES)[number]) ? (s.state as UsersSearch["state"]) : "all",
    q: typeof s.q === "string" ? s.q : "",
    user: positiveId(s.user),
    create: flag(s.create),
    // A folder or a group is "none" or an id; anything else in a hand-made link is dropped.
    folder: noneOrId(s.folder),
    group: noneOrId(s.group),
    source: USER_SOURCES.includes(s.source as (typeof USER_SOURCES)[number]) && s.source !== "all" ? (s.source as UsersSearch["source"]) : undefined,
    hidden: s.hidden === "show" || s.hidden === "only" ? s.hidden : undefined,
    sort,
    order,
  };
}

export function tariffsSearch(s: Record<string, unknown>): TariffsSearch {
  return {
    tab: TARIFF_TABS.includes(s.tab as TariffsSearch["tab"]) ? (s.tab as TariffsSearch["tab"]) : "tariffs",
  };
}

/** The servers page's address: the view, and the routing's own places only in the routing view. */
export function nodesSearch(s: Record<string, unknown>): NodesSearch {
  const view = s.view === "topology" || s.view === "routing" ? s.view : undefined;
  const routing = view === "routing";
  return {
    node: positiveId(s.node),
    add: flag(s.add),
    view,
    rtab: routing && ROUTING_TABS.includes(s.rtab as RoutingTab) && s.rtab !== "profiles" ? (s.rtab as NodesSearch["rtab"]) : undefined,
    profile: routing ? positiveId(s.profile) : undefined,
    rule: routing ? positiveId(s.rule) : undefined,
  };
}

export function diagSearch(s: Record<string, unknown>): DiagSearch {
  return {
    tab: DIAG_TABS.includes(s.tab as (typeof DIAG_TABS)[number]) && s.tab !== "logs" ? (s.tab as DiagSearch["tab"]) : undefined,
    source: typeof s.source === "string" && /^(panel|node:\d{1,9})$/.test(s.source) && s.source !== "panel" ? s.source : undefined,
  };
}

export function settingsSearch(s: Record<string, unknown>): SettingsSearch {
  // Sections that moved keep their old links working: the Clash rules are a part of the
  // routing now, its old simple view is the mode, the own YAML is a subscription
  // template, the torrent blocker is an addon (its link goes on in the route's beforeLoad).
  if (s.tab === "rules") return { tab: "routing", part: "rules" };
  if (s.tab === "routing" && s.part === "simple") return { tab: "routing", part: "mode" };
  if (s.tab === "routing" && s.part === "yaml") return { tab: "subscription", part: "templates" };
  if (s.tab === "routing" && s.part === "torrent") return { tab: "routing", part: "torrent" };
  const tab = SETTINGS_TABS.includes(s.tab as SettingsSearch["tab"]) ? (s.tab as SettingsSearch["tab"]) : "general";
  const parts: readonly string[] | undefined = (SETTINGS_PARTS as Record<string, readonly string[]>)[tab];
  // The page's editor edits a group's own page with the group's id; any other tab has none.
  const group = tab === "page" ? noneOrId(s.group) : undefined;
  return { tab, part: parts && typeof s.part === "string" && parts.includes(s.part) ? s.part : undefined, group: typeof group === "number" ? group : undefined };
}

export function addonsSearch(s: Record<string, unknown>): AddonsSearch {
  return {
    tab: ADDON_TABS.includes(s.tab as (typeof ADDON_TABS)[number]) && s.tab !== "installed" ? (s.tab as AddonsSearch["tab"]) : undefined,
    q: typeof s.q === "string" && s.q.trim() ? s.q.slice(0, 100) : undefined,
    kind: ADDON_KINDS.includes(s.kind as (typeof ADDON_KINDS)[number]) ? (s.kind as AddonsSearch["kind"]) : undefined,
  };
}

export function addonAppSearch(s: Record<string, unknown>): AddonAppSearch {
  // The form of a page's id in the manifest; whether the addon has such a page its own list says.
  return { page: typeof s.page === "string" && /^[a-z][a-z0-9-]{0,31}$/.test(s.page) ? s.page : undefined };
}

export function addonInstallSearch(s: Record<string, unknown>): AddonInstallSearch {
  return { tab: ADDON_INSTALL_TABS.includes(s.tab as (typeof ADDON_INSTALL_TABS)[number]) && s.tab !== "overview" ? (s.tab as AddonInstallSearch["tab"]) : undefined };
}

export function ownBotSearch(s: Record<string, unknown>): OwnBotSearch {
  // The form of an installation's id: it goes into a command the admin runs as root.
  return { iid: typeof s.iid === "string" && /^[a-z0-9][a-z0-9-]{0,31}$/.test(s.iid) ? s.iid : undefined };
}

export function telegramSearch(s: Record<string, unknown>): TelegramSearch {
  return {
    tab: TELEGRAM_TABS.includes(s.tab as TelegramSearch["tab"]) ? (s.tab as TelegramSearch["tab"]) : "connect",
  };
}

export function paymentsSearch(s: Record<string, unknown>): PaymentsSearch {
  return {
    tab: PAYMENT_TABS.includes(s.tab as (typeof PAYMENT_TABS)[number]) ? (s.tab as PaymentsSearch["tab"]) : undefined,
    promo: PROMO_TABS.includes(s.promo as (typeof PROMO_TABS)[number]) ? (s.promo as PaymentsSearch["promo"]) : undefined,
  };
}
