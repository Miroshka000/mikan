import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import type { UsersSearch } from "../../search";
import { countIn, currentSort, emptyText, idChoiceOf, idFilterLabel, idFilterOf, menuFiltersOn, menuSections, nextSortPatch, setSortPatch, usersSubtitle } from "./model";

const search = (s: Partial<UsersSearch> = {}): UsersSearch => ({ state: "all", q: "", ...s });
/** What the menu reads of the first page: the users by source and how many are hidden. */
const first = (source_counts: Record<string, number>, hidden_total = 0) => ({ source_counts, hidden_total });
const empty = (title: Parameters<typeof t>[0], text: Parameters<typeof t>[0], params?: Record<string, string>) => ({ title: t(title), text: t(text, params) });

describe("the line under the title", () => {
  it("waits for the overview", () => {
    expect(usersSubtitle(undefined, 3)).toBe("…");
  });

  it("counts the clients and the active ones, and the hidden once there are any", () => {
    expect(usersSubtitle({ users_total: 1, users_active: 1 }, 0)).toBe("1 клиент · 1 с активной подпиской");
    expect(usersSubtitle({ users_total: 5, users_active: 2 }, 3)).toBe("5 клиентов · 2 с активной подпиской · 3 скрыто");
    // A panel without clients has an overview all the same.
    expect(usersSubtitle({ users_total: 0, users_active: 0 }, 0)).toBe(t("users.subtitle", { n: 0, active: "0" }));
    // The active ones are a number of the panel's language, the thousands set apart.
    expect(usersSubtitle({ users_total: 1200, users_active: 1100 }, 0)).toBe("1 200 клиентов · 1 100 с активной подпиской");
  });
});

describe("how many users a choice of the filters menu holds", () => {
  const counts = { none: 4, "7": 2, "9": 0 };

  it("is not known before the first page came", () => {
    expect(countIn(undefined, "all")).toBeUndefined();
    expect(countIn(undefined, "none")).toBeUndefined();
    expect(countIn(undefined, "7")).toBeUndefined();
  });

  it("is every count summed for all", () => {
    expect(countIn(counts, "all")).toBe(6);
    expect(countIn({}, "all")).toBe(0);
    // A count under the key "all" is one more count, not the sum.
    expect(countIn({ all: 9, bot: 1 }, "all")).toBe(10);
  });

  it("is the choice's own count, 0 where the counts leave it out", () => {
    expect(countIn(counts, "none")).toBe(4);
    expect(countIn(counts, "7")).toBe(2);
    expect(countIn(counts, "9")).toBe(0);
    expect(countIn(counts, "8")).toBe(0);
    expect(countIn({ all: 9, bot: 1 }, "bot")).toBe(1);
  });
});

describe("the sections of the filters menu", () => {
  it("are none on a panel with nothing to tell apart", () => {
    expect(menuSections(search(), first({ admin: 5, bot: 0 }), 0, 0)).toEqual([]);
    expect(menuSections(search(), undefined, 0, 0)).toEqual([]);
  });

  it("show folders and groups once the panel has any, in the menu's order", () => {
    expect(menuSections(search(), undefined, 2, 1)).toEqual(["folders", "groups"]);
    expect(menuSections(search(), undefined, 0, 1)).toEqual(["groups"]);
    expect(menuSections(search(), undefined, 1, 0)).toEqual(["folders"]);
  });

  it("show sources once a user came from elsewhere than the admin", () => {
    expect(menuSections(search(), first({ admin: 5, bot: 1 }), 0, 0)).toEqual(["sources"]);
    expect(menuSections(search(), first({ admin: 0, import: 2 }), 0, 0)).toEqual(["sources"]);
    // Counts without the admin's own tell nothing apart.
    expect(menuSections(search(), first({ bot: 2 }), 0, 0)).toEqual([]);
    expect(menuSections(search(), first({}), 0, 0)).toEqual([]);
  });

  it("show the hidden once there are any", () => {
    expect(menuSections(search(), first({ admin: 1 }, 2), 0, 0)).toEqual(["hidden"]);
  });

  it("keep the section of a filter that is on", () => {
    expect(menuSections(search({ folder: 4, group: "none", source: "web", hidden: "show" }), undefined, 0, 0)).toEqual(["folders", "groups", "sources", "hidden"]);
    expect(menuSections(search({ folder: "none" }), first({ admin: 1, bot: 1 }, 1), 0, 3)).toEqual(["folders", "groups", "sources", "hidden"]);
  });
});

describe("the filters of the menu that are on", () => {
  it("count the folder, the group, the source and the hidden, each once", () => {
    expect(menuFiltersOn(search())).toBe(0);
    expect(menuFiltersOn(search({ folder: "none" }))).toBe(1);
    expect(menuFiltersOn(search({ group: 2, hidden: "only" }))).toBe(2);
    expect(menuFiltersOn(search({ folder: 3, group: "none", source: "bot", hidden: "show" }))).toBe(4);
  });

  it("leave the state and the search out", () => {
    expect(menuFiltersOn(search({ state: "expired", q: "anna", user: 4, create: true }))).toBe(0);
  });
});

describe("a filter by folder or by group", () => {
  it("is the menu's all while it is off, none or the id while it is on", () => {
    expect(idChoiceOf(undefined)).toBe("all");
    expect(idChoiceOf("none")).toBe("none");
    expect(idChoiceOf(12)).toBe("12");
  });

  it("is set by the menu's choice", () => {
    expect(idFilterOf("all")).toBeUndefined();
    expect(idFilterOf("none")).toBe("none");
    expect(idFilterOf("12")).toBe(12);
  });

  it("names the folder or the group on its chip, or that it is none", () => {
    const byId = new Map([[3, { name: "VIP" }]]);
    expect(idFilterLabel("folder", "none", byId)).toBe("Папки: Без папки");
    expect(idFilterLabel("folder", 3, byId)).toBe("Папки: VIP");
    expect(idFilterLabel("group", "none", byId)).toBe("Группа: Без группы");
    expect(idFilterLabel("group", 3, byId)).toBe("Группа: VIP");
    // One not loaded yet, or gone (the page then drops it from the URL), has no name.
    expect(idFilterLabel("folder", 8, byId)).toBe("Папки: ");
  });
});

describe("what an empty list says", () => {
  it("names the search first", () => {
    expect(emptyText(search({ q: "anna", hidden: "only", folder: 2 }), 10, 0)).toEqual(empty("users.notFoundTitle", "users.notFoundQuery", { q: "anna" }));
  });

  it("names the filter that emptied it, the most specific first", () => {
    expect(emptyText(search({ hidden: "only", folder: 2 }), 10, 0)).toEqual(empty("users.hiddenEmptyTitle", "users.hiddenEmptyText"));
    expect(emptyText(search({ folder: 2, group: 1 }), 10, 0)).toEqual(empty("users.folderEmptyTitle", "users.folderEmptyText"));
    expect(emptyText(search({ folder: "none", group: 1 }), 10, 0)).toEqual(empty("users.noFolderEmptyTitle", "users.noFolderEmptyText"));
    expect(emptyText(search({ group: 1, source: "bot" }), 10, 0)).toEqual(empty("users.groupEmptyTitle", "users.groupEmptyText"));
    expect(emptyText(search({ group: "none", source: "bot" }), 10, 0)).toEqual(empty("users.noGroupEmptyTitle", "users.noGroupEmptyText"));
    expect(emptyText(search({ source: "bot" }), 10, 10)).toEqual(empty("users.sourceEmptyTitle", "users.sourceEmptyText"));
  });

  it("says every client is hidden when the list leaves out all of them", () => {
    expect(emptyText(search({ state: "active" }), 10, 10)).toEqual(empty("users.allHiddenTitle", "users.allHiddenText"));
    // Shown with the rest they are not what emptied it.
    expect(emptyText(search({ hidden: "show" }), 10, 10)).toEqual(empty("users.notFoundTitle", "users.notFoundGroup"));
    expect(emptyText(search({ state: "active" }), 10, 9)).toEqual(empty("users.notFoundTitle", "users.notFoundGroup"));
  });
});

describe("sorting the users list", () => {
  it("defaults to created desc", () => {
    expect(currentSort({})).toEqual({ sort: "created", order: "desc" });
  });

  it("picks natural direction when switching columns and toggles active ones", () => {
    expect(nextSortPatch({}, "name")).toEqual({ sort: "name", order: "asc" });
    expect(nextSortPatch({ sort: "name", order: "asc" }, "name")).toEqual({ sort: "name", order: "desc" });
    expect(nextSortPatch({ sort: "name", order: "desc" }, "expiry")).toEqual({ sort: "expiry", order: "asc" });
    expect(nextSortPatch({}, "traffic")).toEqual({ sort: "traffic", order: "desc" });
    expect(nextSortPatch({ sort: "traffic", order: "desc" }, "traffic")).toEqual({ sort: "traffic", order: "asc" });
    expect(nextSortPatch({}, "created")).toEqual({ sort: undefined, order: "asc" });
    expect(nextSortPatch({ order: "asc" }, "created")).toEqual({ sort: undefined, order: undefined });
  });

  it("omits default sort/order from the URL patch", () => {
    expect(setSortPatch("created", "desc")).toEqual({ sort: undefined, order: undefined });
    expect(setSortPatch("created", "asc")).toEqual({ sort: undefined, order: "asc" });
    expect(setSortPatch("traffic", "asc")).toEqual({ sort: "traffic", order: "asc" });
  });
});
