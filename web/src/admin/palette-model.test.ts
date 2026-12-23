import { describe, expect, it } from "vitest";
import type { Schemas, User } from "../api/client";
import type { SupportWhoami } from "../api/support";
import { t } from "../i18n";
import { NAV } from "./nav";
import { GROUPS, isSearching, paletteAccess, paletteItems, searchNote, type Item, type PaletteAccess, type PaletteOpener, type PaletteSearch, type PaletteSources } from "./palette-model";

type Node = Schemas["NodeInfo"];

const admin: PaletteAccess = { hidesPeople: false, writes: true, addsNodes: true };
const client = (id: number, name: string) => ({ id, name, state: "active" }) as User;
const frankfurt = { id: 1, name: "Frankfurt", local: false, public_name: "de-1", server_host: "1.2.3.4", domain: "de.example.com" } as Node;
const own = { id: 2, name: "", local: true, public_name: "", server_host: "10.0.0.1", domain: "" } as Node;

const search = (query: string, edit: Partial<PaletteSearch> = {}): PaletteSearch => ({ query, asked: query, hidesPeople: false, users: { isFetching: false, isError: false }, ...edit });
const found = (...items: User[]): PaletteSearch["users"] => ({ data: { items }, isFetching: false, isError: false });
const sources = (edit: Partial<PaletteSources> = {}): PaletteSources => ({ nodes: { data: [frankfurt, own] }, updates: {}, nav: NAV, links: [], access: admin, ...edit });

/** An opener that writes down what the lines do: "close" for the palette, the router's options for a page. */
function opener() {
  const log: unknown[] = [];
  const navigate = (to: unknown) => {
    log.push(to);
    return Promise.resolve();
  };
  const open: PaletteOpener = {
    go: (to) => () => {
      log.push("close");
      void to();
    },
    navigate: navigate as unknown as PaletteOpener["navigate"],
  };
  return { log, open };
}

const linesOf = (s: PaletteSearch, src: PaletteSources = sources()) => paletteItems(s, src, opener().open);
const ids = (items: Item[]) => items.map((it) => it.id);
const sections = NAV.map((n) => `section-${n.key}`);

describe("what the session may do from the palette", () => {
  const operator = (edit: Partial<SupportWhoami>) => ({ level: "change", extended: false, show_people: true, ...edit }) as SupportWhoami;

  it("is all of it in the admin's own session", () => {
    expect(paletteAccess(undefined)).toEqual(admin);
  });

  it("is no search by name for an operator who may not see the clients", () => {
    expect(paletteAccess(operator({ show_people: false })).hidesPeople).toBe(true);
    expect(paletteAccess(operator({ show_people: true })).hidesPeople).toBe(false);
  });

  it("is nothing made by an operator who only looks", () => {
    expect(paletteAccess(operator({ level: "view", extended: true }))).toEqual({ hidesPeople: false, writes: false, addsNodes: false });
  });

  it("is a node added in the extended mode only", () => {
    expect(paletteAccess(operator({ level: "change" }))).toEqual({ hidesPeople: false, writes: true, addsNodes: false });
    expect(paletteAccess(operator({ level: "terminal", extended: true }))).toEqual({ hidesPeople: false, writes: true, addsNodes: true });
  });
});

describe("the palette's lines", () => {
  it("are the actions and every section before anything is typed", () => {
    expect(ids(linesOf(search("", { users: found(client(7, "Anna")) })))).toEqual(["new-user", "add-node", ...sections]);
  });

  it("read the nodes and the clients found only for a search typed and answered", () => {
    const reads: string[] = [];
    const users = (items: User[]): PaletteSearch["users"] => ({
      get data() {
        reads.push("users");
        return { items };
      },
      isFetching: false,
      isError: false,
    });
    const nodes = {
      get data() {
        reads.push("nodes");
        return [frankfurt];
      },
    };
    linesOf(search("", { users: users([client(7, "Anna")]) }), sources({ nodes }));
    linesOf(search("fra", { asked: "fr", users: users([client(7, "Anna")]) }));
    expect(reads).toEqual([]);
    linesOf(search("fra", { users: users([client(7, "Anna")]) }), sources({ nodes }));
    expect(reads).toEqual(["users", "nodes"]);
  });

  it("put the client whose id is typed before those the server found", () => {
    const items = linesOf(search("12", { users: found(client(7, "Anna")) }));
    expect(ids(items).slice(0, 2)).toEqual(["user-id-12", "user-7"]);
    expect(items[0]!.label).toBe(t("palette.userById", { id: 12 }));
    expect(items[1]).toMatchObject({ label: "Anna", hint: `#7 · ${t("states.active")}` });
  });

  it("do not give the client of the typed id twice", () => {
    expect(ids(linesOf(search("#12", { users: found(client(12, "Anna")) }))).filter((id) => id.startsWith("user"))).toEqual(["user-12"]);
  });

  it("take no clients from an answer to another search, nor where the session may not see them", () => {
    expect(ids(linesOf(search("12", { asked: "1", users: found(client(7, "Anna")) }))).filter((id) => id.startsWith("user"))).toEqual(["user-id-12"]);
    expect(ids(linesOf(search("7", { hidesPeople: true, users: found(client(7, "Anna")) }))).filter((id) => id.startsWith("user"))).toEqual(["user-id-7"]);
  });

  it("find a node by its name, address, domain or id", () => {
    const nodeIds = (query: string) => ids(linesOf(search(query)).filter((it) => it.group === "nodes"));
    for (const query of ["frank", "DE-1", "1.2.3", "example.com", "#1"]) expect(nodeIds(query), query).toEqual(["node-1"]);
    expect(nodeIds("10.0")).toEqual(["node-2"]);
    expect(nodeIds(t("nodes.localName"))).toEqual(["node-2"]);
    expect(nodeIds("berlin")).toEqual([]);
  });

  it("have the pages of addons after the sections, found by the addon's name or id", () => {
    const { log, open } = opener();
    const links = [{ iid: "tool", page: "settings", label: "Правила" }, { iid: "ref", page: "main", label: "Рефералы: Обзор" }];
    const items = (query: string) => paletteItems(search(query), sources({ links, nodes: {} }), open).filter((it) => it.id.startsWith("addon-"));
    expect(ids(linesOf(search(""), sources({ links }))).slice(-3)).toEqual([sections.at(-1), "addon-tool/settings", "addon-ref/main"]);
    for (const query of ["прав", "TOOL"]) expect(ids(items(query)), query).toEqual(["addon-tool/settings"]);
    expect(items("node")).toEqual([]);
    items("рефер")[0]!.run();
    expect(log).toEqual(["close", { to: "/addons/app/$id", params: { id: "ref" }, search: { page: "main" } }]);
  });

  it("name a node's domain under it, else its server", () => {
    const nodes = linesOf(search("#")).filter((it) => it.group === "nodes");
    expect(nodes.map((it) => [it.label, it.hint])).toEqual([
      ["Frankfurt", "de.example.com"],
      [t("nodes.localName"), "10.0.0.1"],
    ]);
  });

  it("offer only the actions the session may take", () => {
    expect(ids(linesOf(search(""), sources({ access: { hidesPeople: false, writes: false, addsNodes: false } })))).toEqual(sections);
    expect(ids(linesOf(search(""), sources({ access: { hidesPeople: false, writes: true, addsNodes: false } })))).toEqual(["new-user", ...sections]);
  });

  it("offer the update while one is out", () => {
    const items = linesOf(search(""), sources({ updates: { data: { available: true, latest: "0.6.1" } as Schemas["UpdatesView"] } }));
    expect(items.find((it) => it.id === "update")).toMatchObject({ label: t("shell.update", { v: "0.6.1" }), hint: t("shell.updateHint") });
    expect(ids(linesOf(search(""), sources({ updates: { data: { available: false, latest: "0.6.1" } as Schemas["UpdatesView"] } })))).not.toContain("update");
  });

  it("find an action by its name and a section by its name or its English key", () => {
    expect(ids(linesOf(search("нов")))).toEqual(["new-user"]);
    expect(ids(linesOf(search("settings")))).toEqual(["section-settings"]);
    expect(ids(linesOf(search(t("nav.tariffs").toLowerCase())))).toEqual(["section-tariffs"]);
    expect(ids(linesOf(search("обновить"), sources({ updates: { data: { available: true, latest: "0.6.1" } as Schemas["UpdatesView"] } })))).toEqual([]);
  });

  it("list the menu as this panel shows it", () => {
    const nav = NAV.filter((n) => n.key !== "payments");
    expect(ids(linesOf(search(""), sources({ nav })))).not.toContain("section-payments");
  });

  it("come in the order of their groups", () => {
    const items = linesOf(search("1", { users: found(client(5, "Anna")) }), sources({ updates: { data: { available: true, latest: "0.6.1" } as Schemas["UpdatesView"] } }));
    expect(ids(items)).toEqual(["user-id-1", "user-5", "node-1", "node-2", "update"]);
    const groups = items.map((it) => GROUPS.indexOf(it.group));
    expect(groups).toEqual([...groups].sort((a, b) => a - b));
  });

  it("open their pages, the palette closed first", () => {
    const { log, open } = opener();
    const items = paletteItems(search("12", { users: found(client(7, "Anna")) }), sources({ updates: { data: { available: true, latest: "0.6.1" } as Schemas["UpdatesView"] } }), open);
    const run = (id: string) => {
      log.length = 0;
      items.find((it) => it.id === id)!.run();
      return [...log];
    };
    expect(run("user-id-12")).toEqual(["close", { to: "/users", search: { state: "all", q: "", user: 12 } }]);
    expect(run("user-7")).toEqual(["close", { to: "/users", search: { state: "all", q: "", user: 7 } }]);
    const all = paletteItems(search(""), sources({ updates: { data: { available: true, latest: "0.6.1" } as Schemas["UpdatesView"] } }), open);
    const runAll = (id: string) => {
      log.length = 0;
      all.find((it) => it.id === id)!.run();
      return [...log];
    };
    expect(runAll("new-user")).toEqual(["close", { to: "/users", search: { state: "all", q: "", create: true } }]);
    expect(runAll("add-node")).toEqual(["close", { to: "/nodes", search: { add: true } }]);
    expect(runAll("update")).toEqual(["close", { to: "/settings", search: { tab: "system" }, hash: "updates" }]);
    expect(runAll("section-tariffs")).toEqual(["close", { to: "/tariffs" }]);
    const nodes = paletteItems(search("frank"), sources(), open);
    log.length = 0;
    nodes.find((it) => it.id === "node-1")!.run();
    expect(log).toEqual(["close", { to: "/nodes", search: { node: 1 } }]);
  });
});

describe("the state of the palette's search", () => {
  it("is searching while the server has not answered for what is typed", () => {
    expect(isSearching(search("anna", { asked: "ann" }))).toBe(true);
    expect(isSearching(search("anna", { users: { isFetching: true, isError: false } }))).toBe(true);
    expect(isSearching(search("anna"))).toBe(false);
  });

  it("is no search with nothing typed or with the clients hidden", () => {
    expect(isSearching(search("", { asked: "anna", users: { isFetching: true, isError: false } }))).toBe(false);
    expect(isSearching(search("anna", { asked: "ann", hidesPeople: true }))).toBe(false);
  });

  it("notes that clients are found by id only where they are hidden", () => {
    expect(searchNote(search("anna", { hidesPeople: true }))).toBe("palette.peopleHidden");
    expect(searchNote(search("#12", { hidesPeople: true }))).toBeUndefined();
    expect(searchNote(search("#12", { hidesPeople: true, users: { isFetching: false, isError: true } }))).toBe("palette.searchFailed");
  });

  it("notes a failed search, and nothing before a search", () => {
    expect(searchNote(search("anna", { users: { isFetching: false, isError: true } }))).toBe("palette.searchFailed");
    expect(searchNote(search("anna"))).toBeUndefined();
    expect(searchNote(search("", { hidesPeople: true, users: { isFetching: false, isError: true } }))).toBeUndefined();
  });
});
