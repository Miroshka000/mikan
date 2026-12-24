// What the users page works out from the overview, its filter in the URL and the first page of
// its list: the line under the title, the sections of the filters menu and what each choice
// holds, the filters of the menu that are on, and what an empty list says.
import type { Schemas } from "../../../api/client";
import { t, type Key } from "../../../i18n";
import { num } from "../../../lib/format";
import type { UserOrder, UserSort, UsersSearch } from "../../search";

/** The first page of the list: the counts of the whole filter come with it. */
type FirstPage = Schemas["ListUsersOutputBody"];

/** The line under the title: how many clients and how many of them active, and how many hidden. */
export function usersSubtitle(overview: Pick<Schemas["OverviewOutputBody"], "users_total" | "users_active"> | undefined, hiddenTotal: number): string {
  if (!overview) return "…";
  return `${t("users.subtitle", { n: overview.users_total, active: num(overview.users_active) })}${hiddenTotal > 0 ? ` · ${t("users.hiddenCount", { n: hiddenTotal })}` : ""}`;
}

const sumOf = (counts?: Record<string, number>) => Object.values(counts ?? {}).reduce((a, b) => a + b, 0);

/** How many users a choice of the filters menu holds by the first page's counts ("all": every one of them); none before they came. */
export function countIn(counts: Record<string, number> | undefined, key: string): number | undefined {
  return counts ? (key === "all" ? sumOf(counts) : (counts[key] ?? 0)) : undefined;
}

/** The sections of the filters menu, in its order. */
const MENU_SECTIONS = ["folders", "groups", "sources", "hidden"] as const;
export type MenuSection = (typeof MENU_SECTIONS)[number];

/**
 * The sections the filters menu shows. Folders, groups and sources are rows of their own only
 * once there is something to tell apart: a panel that never made a folder or took a user from
 * elsewhere sees neither.
 */
export function menuSections(s: UsersSearch, first: Pick<FirstPage, "source_counts" | "hidden_total"> | undefined, folders: number, groups: number): MenuSection[] {
  const sources = first?.source_counts;
  const shown: Record<MenuSection, boolean> = {
    folders: folders > 0 || s.folder !== undefined,
    groups: groups > 0 || s.group !== undefined,
    sources: (sources && sumOf(sources) - sources.admin! > 0) || s.source !== undefined,
    hidden: (first?.hidden_total ?? 0) > 0 || s.hidden !== undefined,
  };
  return MENU_SECTIONS.filter((section) => shown[section]);
}

/** How many filters of the menu are on, beside the state chips and the search. */
export function menuFiltersOn(s: UsersSearch): number {
  return (s.folder !== undefined ? 1 : 0) + (s.group !== undefined ? 1 : 0) + (s.source ? 1 : 0) + (s.hidden ? 1 : 0);
}

/** The filters set to an id or to "none": by folder and by group. */
export type IdFilterKind = "folder" | "group";

/** The texts of the filters by folder and by group. */
export const ID_FILTER_TEXTS = {
  folder: { label: "users.foldersLabel", all: "users.foldersAll", none: "users.foldersNone", menu: "users.folderFilter" },
  group: { label: "users.groupsLabel", all: "users.groupsAll", none: "users.groupsNone", menu: "users.groupFilter" },
} as const satisfies Record<IdFilterKind, Record<"label" | "all" | "none" | "menu", Key>>;

/** The choice of the menu a filter by folder or by group is: "all" while it is off. */
export const idChoiceOf = (v: number | "none" | undefined): string => (v === undefined ? "all" : String(v));

/** The filter by folder or by group a choice of the menu sets. */
export const idFilterOf = (choice: string): number | "none" | undefined => (choice === "all" ? undefined : choice === "none" ? "none" : Number(choice));

/** The chip of a filter by folder or by group that is on: the folder's or the group's name, or that it is none. */
export function idFilterLabel(kind: IdFilterKind, v: number | "none", byId: ReadonlyMap<number, { name: string }>): string {
  const texts = ID_FILTER_TEXTS[kind];
  return `${t(texts.label)}: ${v === "none" ? t(texts.none) : (byId.get(v)?.name ?? "")}`;
}

/** What an empty list says: the filter that emptied it, the most specific first. */
export function emptyText(s: UsersSearch, total: number, hidden: number): { title: string; text: string } {
  if (s.q) return { title: t("users.notFoundTitle"), text: t("users.notFoundQuery", { q: s.q }) };
  if (s.hidden === "only") return { title: t("users.hiddenEmptyTitle"), text: t("users.hiddenEmptyText") };
  if (typeof s.folder === "number") return { title: t("users.folderEmptyTitle"), text: t("users.folderEmptyText") };
  if (s.folder === "none") return { title: t("users.noFolderEmptyTitle"), text: t("users.noFolderEmptyText") };
  if (typeof s.group === "number") return { title: t("users.groupEmptyTitle"), text: t("users.groupEmptyText") };
  if (s.group === "none") return { title: t("users.noGroupEmptyTitle"), text: t("users.noGroupEmptyText") };
  if (s.source) return { title: t("users.sourceEmptyTitle"), text: t("users.sourceEmptyText") };
  if (s.hidden === undefined && hidden === total) return { title: t("users.allHiddenTitle"), text: t("users.allHiddenText") };
  return { title: t("users.notFoundTitle"), text: t("users.notFoundGroup") };
}

/** The active sort column and direction, with defaults filled in. */
export function currentSort(s: Pick<UsersSearch, "sort" | "order">): { sort: UserSort; order: UserOrder } {
  return { sort: s.sort ?? "created", order: s.order ?? "desc" };
}

/** Natural first direction when switching to a column. */
function defaultOrderFor(sort: UserSort): UserOrder {
  return sort === "name" || sort === "expiry" ? "asc" : "desc";
}

/** URL patch produced by clicking a sort column header (toggles direction if already active). */
export function nextSortPatch(s: Pick<UsersSearch, "sort" | "order">, column: UserSort): Pick<UsersSearch, "sort" | "order"> {
  const cur = currentSort(s);
  const order: UserOrder = cur.sort === column ? (cur.order === "asc" ? "desc" : "asc") : defaultOrderFor(column);
  if (column === "created" && order === "desc") return { sort: undefined, order: undefined };
  return { sort: column === "created" ? undefined : column, order };
}

/** URL patch produced by choosing a sort field or direction from the sort menu. */
export function setSortPatch(sort: UserSort, order: UserOrder): Pick<UsersSearch, "sort" | "order"> {
  if (sort === "created" && order === "desc") return { sort: undefined, order: undefined };
  return { sort: sort === "created" ? undefined : sort, order };
}
