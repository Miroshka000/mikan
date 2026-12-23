// The command palette's lines (palette.tsx draws them): the clients a search finds, the nodes,
// the actions the panel has a button for and the sections of the menu, each opening its page.
import type { UseNavigateResult } from "@tanstack/react-router";
import { ArrowUpCircle, LayoutPanelTop, Network, Plus, UserPlus, UserRound, type LucideIcon } from "lucide-react";
import type { Schemas, User } from "../api/client";
import type { SupportWhoami } from "../api/support";
import { t, type Key } from "../i18n";
import { nodeLabel } from "../lib/node-label";
import { matches, userIdOf } from "../lib/palette";
import type { AddonLink } from "./nav";
import type { NavItem } from "./use-nav";

export const GROUPS = ["users", "nodes", "actions", "sections"] as const;
type Group = (typeof GROUPS)[number];
export type Item = { id: string; group: Group; icon: LucideIcon; label: string; hint?: string; run: () => void };

/** What the session may do from the palette. */
export type PaletteAccess = { hidesPeople: boolean; writes: boolean; addsNodes: boolean };

export function paletteAccess(operator: SupportWhoami | undefined): PaletteAccess {
  // An operator the admin did not let see the subscribers may not search them (the API says
  // 403): a client is found by its id only. One who only looks creates nothing, and a node is
  // added by a session of the admin's or in the extended mode.
  const hidesPeople = !!operator && !operator.show_people;
  const writes = !operator || operator.level !== "view";
  const addsNodes = writes && (!operator || operator.extended);
  return { hidesPeople, writes, addsNodes };
}

/**
 * The search typed in the palette and the server's answer to it. The answer is the query's
 * result itself, its values read only where they are used: a query re-renders the palette for
 * the changes of the values the palette has read.
 */
export type PaletteSearch = {
  /** What is typed, trimmed. */
  query: string;
  /** What the server was asked: the query once the typing stood still. */
  asked: string;
  hidesPeople: boolean;
  users: { data?: { items: User[] }; isFetching: boolean; isError: boolean };
};

/** The rest the lines are made of: the panel's nodes and update (the queries' results, as the search's answer), the menu, what the session may do. */
export type PaletteSources = {
  nodes: { data?: Schemas["NodeInfo"][] };
  updates: { data?: Schemas["UpdatesView"] };
  nav: readonly NavItem[];
  links: readonly AddonLink[];
  access: PaletteAccess;
};

/** How a line opens its page: go closes the palette and then runs what it is given. */
export type PaletteOpener = { go: (to: () => unknown) => () => void; navigate: UseNavigateResult<string> };

/** The palette's lines in the order of their groups. */
export function paletteItems(search: PaletteSearch, sources: PaletteSources, open: PaletteOpener): Item[] {
  const { query } = search;
  const found = query ? [...userItems(search, open), ...nodeItems(query, sources.nodes.data ?? [], open)] : [];
  return [...found, ...actionItems(query, sources, open), ...sectionItems(query, sources.nav, open), ...addonItems(query, sources.links, open)];
}

/** The client whose id is typed (unless the server found them), then the clients it found. */
function userItems({ query, asked, hidesPeople, users }: PaletteSearch, { go, navigate }: PaletteOpener): Item[] {
  const items: Item[] = [];
  const typedId = userIdOf(query);
  const found = asked === query && !hidesPeople ? (users.data?.items ?? []) : [];
  if (typedId && !found.some((u) => u.id === typedId)) {
    items.push({ id: `user-id-${typedId}`, group: "users", icon: UserRound, label: t("palette.userById", { id: typedId }), run: go(() => navigate({ to: "/users", search: { state: "all", q: "", user: typedId } })) });
  }
  for (const u of found) {
    items.push({ id: `user-${u.id}`, group: "users", icon: UserRound, label: u.name, hint: `#${u.id} · ${t(`states.${u.state}`)}`, run: go(() => navigate({ to: "/users", search: { state: "all", q: "", user: u.id } })) });
  }
  return items;
}

function nodeItems(query: string, nodes: Schemas["NodeInfo"][], { go, navigate }: PaletteOpener): Item[] {
  const items: Item[] = [];
  for (const n of nodes) {
    const label = nodeLabel(n);
    if (!matches(`${label} ${n.public_name} ${n.server_host} ${n.domain} #${n.id}`, query)) continue;
    items.push({ id: `node-${n.id}`, group: "nodes", icon: Network, label, hint: n.domain || n.server_host, run: go(() => navigate({ to: "/nodes", search: { node: n.id } })) });
  }
  return items;
}

function actionItems(query: string, { access, updates }: PaletteSources, { go, navigate }: PaletteOpener): Item[] {
  const actions: Item[] = [];
  if (access.writes) actions.push({ id: "new-user", group: "actions", icon: UserPlus, label: t("palette.newUser"), run: go(() => navigate({ to: "/users", search: { state: "all", q: "", create: true } })) });
  if (access.addsNodes) actions.push({ id: "add-node", group: "actions", icon: Plus, label: t("palette.addNode"), run: go(() => navigate({ to: "/nodes", search: { add: true } })) });
  if (updates.data?.available) {
    actions.push({ id: "update", group: "actions", icon: ArrowUpCircle, label: t("shell.update", { v: updates.data.latest }), hint: t("shell.updateHint"), run: go(() => navigate({ to: "/settings", search: { tab: "system" }, hash: "updates" })) });
  }
  return actions.filter((a) => matches(a.label, query));
}

// A section is found by its name in the language in use and by its English key ("users").
function sectionItems(query: string, nav: readonly NavItem[], { go, navigate }: PaletteOpener): Item[] {
  const items: Item[] = [];
  for (const n of nav) {
    const label = t(`nav.${n.key}`);
    if (matches(`${label} ${n.key}`, query)) items.push({ id: `section-${n.key}`, group: "sections", icon: n.icon, label, run: go(() => navigate({ to: n.to })) });
  }
  return items;
}

/** The pages of addons stand among the sections, as in the menu. */
function addonItems(query: string, links: readonly AddonLink[], { go, navigate }: PaletteOpener): Item[] {
  return links
    .filter((l) => matches(`${l.label} ${l.iid}`, query))
    .map((l) => ({ id: `addon-${l.iid}/${l.page}`, group: "sections", icon: LayoutPanelTop, label: l.label, run: go(() => navigate({ to: "/addons/app/$id", params: { id: l.iid }, search: { page: l.page } })) }));
}

/** The server has not yet answered for what is typed. */
export function isSearching({ query, asked, hidesPeople, users }: PaletteSearch): boolean {
  return query !== "" && !hidesPeople && (asked !== query || users.isFetching);
}

/** Why clients may be missing from the list: the session may not search them, or the search failed. */
export function searchNote({ query, hidesPeople, users }: PaletteSearch): Key | undefined {
  if (query && hidesPeople && !userIdOf(query)) return "palette.peopleHidden";
  if (query && users.isError) return "palette.searchFailed";
  return undefined;
}
