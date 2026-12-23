import { describe, expect, it } from "vitest";
import { addonInstallSearch, addonsSearch, diagSearch, loginSearch, nodesSearch, noneOrId, ownBotSearch, paymentsSearch, positiveId, settingsSearch, supportSearch, tariffsSearch, telegramSearch, usersSearch } from "./search";

describe("an id in the address", () => {
  it("is a whole number from 1, as a number or as text", () => {
    expect(positiveId(7)).toBe(7);
    expect(positiveId("7")).toBe(7);
  });

  it("is none for anything else: below 1, a fraction, not a number", () => {
    for (const v of [-1, 0, 1.5, "-1", "1.5", "", "abc", null, undefined, true, 2 ** 60]) expect(positiveId(v)).toBeUndefined();
  });

  it("of a filter may be none", () => {
    expect(noneOrId("none")).toBe("none");
    expect(noneOrId("3")).toBe(3);
    expect(noneOrId("x")).toBeUndefined();
  });
});

describe("the sign-in page's address", () => {
  it("keeps where to go next as it is written", () => {
    expect(loginSearch({ next: "/users?q=a" })).toStrictEqual({ next: "/users?q=a" });
    expect(loginSearch({ next: "" })).toStrictEqual({ next: "" });
  });

  it("drops a next that is no text", () => {
    for (const next of [7, true, null, undefined, ["/users"]]) expect(loginSearch({ next })).toStrictEqual({ next: undefined });
  });
});

describe("the operator's entry page's address", () => {
  it("says the access ended for true, as a value or as text", () => {
    expect(supportSearch({ ended: true })).toStrictEqual({ ended: true });
    expect(supportSearch({ ended: "true" })).toStrictEqual({ ended: true });
  });

  it("says nothing for anything else", () => {
    for (const ended of [false, "false", "1", 1, "", undefined]) expect(supportSearch({ ended })).toStrictEqual({ ended: undefined });
  });
});

describe("the users list's address", () => {
  const none = { state: "all", q: "", user: undefined, create: undefined, folder: undefined, group: undefined, source: undefined, hidden: undefined, sort: undefined, order: undefined };

  it("is every user, unfiltered, when the address has nothing", () => {
    expect(usersSearch({})).toStrictEqual(none);
  });

  it("keeps every filter it knows", () => {
    expect(usersSearch({ state: "expired", q: "bob", user: "7", create: "true", folder: "none", group: 3, source: "bot", hidden: "only", sort: "traffic", order: "asc" })).toStrictEqual({
      state: "expired",
      q: "bob",
      user: 7,
      create: true,
      folder: "none",
      group: 3,
      source: "bot",
      hidden: "only",
      sort: "traffic",
      order: "asc",
    });
    expect(usersSearch({ create: true, folder: "4", group: "none", hidden: "show" })).toStrictEqual({ ...none, create: true, folder: 4, group: "none", hidden: "show" });
  });

  it("keeps the search as it is typed", () => {
    expect(usersSearch({ q: " bob " }).q).toBe(" bob ");
  });

  it("drops what a hand-made link gets wrong", () => {
    expect(usersSearch({ state: "deleted", q: 5, user: "0", create: "1", folder: "x", group: -2, source: "robot", hidden: "all", sort: "bogus", order: "sideways" })).toStrictEqual(none);
  });

  it("leaves the defaults out: all sources, hidden users hidden, created desc", () => {
    expect(usersSearch({ source: "all", hidden: "hide", sort: "created", order: "desc" })).toStrictEqual(none);
    expect(usersSearch({ sort: "created", order: "asc" })).toStrictEqual({ ...none, order: "asc" });
  });
});

describe("the tariffs page's address", () => {
  it("keeps a tab it has", () => {
    expect(tariffsSearch({ tab: "pools" })).toStrictEqual({ tab: "pools" });
  });

  it("opens on the tariffs otherwise", () => {
    expect(tariffsSearch({ tab: "codes" })).toStrictEqual({ tab: "tariffs" });
    expect(tariffsSearch({})).toStrictEqual({ tab: "tariffs" });
  });
});

describe("the servers page's address", () => {
  const none = { node: undefined, add: undefined, view: undefined, rtab: undefined, profile: undefined, rule: undefined };

  it("is the list when the address has nothing", () => {
    expect(nodesSearch({})).toStrictEqual(none);
    expect(nodesSearch({ view: "list" })).toStrictEqual(none);
  });

  it("opens a node's card or the form of a new one", () => {
    expect(nodesSearch({ node: "5", add: "true" })).toStrictEqual({ ...none, node: 5, add: true });
    expect(nodesSearch({ add: true })).toStrictEqual({ ...none, add: true });
    expect(nodesSearch({ node: 0, add: "yes" })).toStrictEqual(none);
  });

  it("keeps the routing's places in the routing view", () => {
    expect(nodesSearch({ view: "routing", rtab: "groups", profile: "2", rule: 3 })).toStrictEqual({ ...none, view: "routing", rtab: "groups", profile: 2, rule: 3 });
  });

  it("leaves the profiles tab out: it is the routing's default", () => {
    expect(nodesSearch({ view: "routing", rtab: "profiles" })).toStrictEqual({ ...none, view: "routing" });
    expect(nodesSearch({ view: "routing", rtab: "rules" })).toStrictEqual({ ...none, view: "routing" });
  });

  it("drops the routing's places in another view", () => {
    expect(nodesSearch({ view: "topology", rtab: "groups", profile: 2, rule: 3 })).toStrictEqual({ ...none, view: "topology" });
  });
});

describe("the diagnostics page's address", () => {
  it("keeps a tab other than the logs, the default", () => {
    expect(diagSearch({ tab: "check" })).toStrictEqual({ tab: "check", source: undefined });
    expect(diagSearch({ tab: "logs" })).toStrictEqual({ tab: undefined, source: undefined });
    expect(diagSearch({ tab: "shell" })).toStrictEqual({ tab: undefined, source: undefined });
  });

  it("keeps a node's logs as their source; the panel's are the default", () => {
    expect(diagSearch({ source: "node:12" })).toStrictEqual({ tab: undefined, source: "node:12" });
    expect(diagSearch({ source: "node:123456789" })).toStrictEqual({ tab: undefined, source: "node:123456789" });
    for (const source of ["panel", "node:1234567890", "node:", "node:1x", "a node:1", 12, ["node:1"]]) expect(diagSearch({ source })).toStrictEqual({ tab: undefined, source: undefined });
  });
});

describe("the settings' address", () => {
  it("takes the old links of the sections that moved to their new places", () => {
    expect(settingsSearch({ tab: "rules", part: "dns", group: 3 })).toStrictEqual({ tab: "routing", part: "rules" });
    expect(settingsSearch({ tab: "routing", part: "simple" })).toStrictEqual({ tab: "routing", part: "mode" });
    expect(settingsSearch({ tab: "routing", part: "yaml" })).toStrictEqual({ tab: "subscription", part: "templates" });
  });

  it("keeps the torrent blocker's old part for the route to send it on to its addon", () => {
    expect(settingsSearch({ tab: "routing", part: "torrent" })).toStrictEqual({ tab: "routing", part: "torrent" });
  });

  it("keeps a part of the tab it is in", () => {
    expect(settingsSearch({ tab: "routing", part: "dns" })).toStrictEqual({ tab: "routing", part: "dns", group: undefined });
    expect(settingsSearch({ tab: "subscription", part: "templates" })).toStrictEqual({ tab: "subscription", part: "templates", group: undefined });
  });

  it("drops a part of another tab, a part of a tab that has none, a part that is no text", () => {
    expect(settingsSearch({ tab: "routing", part: "look" })).toStrictEqual({ tab: "routing", part: undefined, group: undefined });
    expect(settingsSearch({ tab: "general", part: "main" })).toStrictEqual({ tab: "general", part: undefined, group: undefined });
    expect(settingsSearch({ tab: "page", part: 1 })).toStrictEqual({ tab: "page", part: undefined, group: undefined });
  });

  it("opens on the general tab otherwise", () => {
    expect(settingsSearch({})).toStrictEqual({ tab: "general", part: undefined, group: undefined });
    expect(settingsSearch({ tab: "billing", part: "main" })).toStrictEqual({ tab: "general", part: undefined, group: undefined });
  });

  it("keeps a group only for the page's editor, and only by its id", () => {
    expect(settingsSearch({ tab: "page", part: "brand", group: "4" })).toStrictEqual({ tab: "page", part: "brand", group: 4 });
    expect(settingsSearch({ tab: "page", group: "none" })).toStrictEqual({ tab: "page", part: undefined, group: undefined });
    expect(settingsSearch({ tab: "subscription", group: 4 })).toStrictEqual({ tab: "subscription", part: undefined, group: undefined });
  });
});

describe("the addons' address", () => {
  const none = { tab: undefined, q: undefined, kind: undefined };

  it("is what is installed when the address has nothing", () => {
    expect(addonsSearch({})).toStrictEqual(none);
    expect(addonsSearch({ tab: "installed" })).toStrictEqual(none);
    expect(addonsSearch({ tab: "market", kind: "theme" })).toStrictEqual(none);
  });

  it("keeps the tab, the search and the kind", () => {
    expect(addonsSearch({ tab: "catalog", q: "vpn", kind: "bot" })).toStrictEqual({ tab: "catalog", q: "vpn", kind: "bot" });
    expect(addonsSearch({ tab: "community" })).toStrictEqual({ ...none, tab: "community" });
  });

  it("keeps a search as typed, cut to 100 characters, and drops a blank one", () => {
    expect(addonsSearch({ q: " vpn " })).toStrictEqual({ ...none, q: " vpn " });
    expect(addonsSearch({ q: "a".repeat(150) })).toStrictEqual({ ...none, q: "a".repeat(100) });
    for (const q of ["", "   ", 5]) expect(addonsSearch({ q })).toStrictEqual(none);
  });
});

describe("the bot's address", () => {
  it("keeps a tab it has and opens on connecting otherwise", () => {
    expect(telegramSearch({ tab: "broadcast" })).toStrictEqual({ tab: "broadcast" });
    expect(telegramSearch({ tab: "codes" })).toStrictEqual({ tab: "connect" });
    expect(telegramSearch({})).toStrictEqual({ tab: "connect" });
  });
});

describe("the payments' address", () => {
  it("keeps a tab and a tab of the promo codes it has", () => {
    expect(paymentsSearch({ tab: "promocodes", promo: "history" })).toStrictEqual({ tab: "promocodes", promo: "history" });
    expect(paymentsSearch({ tab: "history" })).toStrictEqual({ tab: "history", promo: undefined });
  });

  it("drops the rest", () => {
    expect(paymentsSearch({ tab: "codes", promo: "promocodes" })).toStrictEqual({ tab: undefined, promo: undefined });
    expect(paymentsSearch({})).toStrictEqual({ tab: undefined, promo: undefined });
  });
});

describe("the card of an installed addon", () => {
  it("opens on its state, or on the tab in the address", () => {
    expect(addonInstallSearch({ tab: "rights" })).toEqual({ tab: "rights" });
    for (const tab of ["overview", "of_tomorrow", 1, undefined]) expect(addonInstallSearch({ tab }).tab).toBeUndefined();
  });
  it("takes no other id into the command of an own bot's credentials", () => {
    expect(ownBotSearch({ iid: "own-bot" })).toEqual({ iid: "own-bot" });
    for (const iid of ["x; reboot", "-x", "Bot", "", 1, undefined]) expect(ownBotSearch({ iid }).iid).toBeUndefined();
  });
});
