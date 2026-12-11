import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { botError, botOrphaned, botSub, installedLoad, marketGroups } from "./addons-installed-model";
import type { Market, MarketInstalled } from "./market-common";

type Payments = Schemas["AddonsView"];

const addon = (over: Partial<MarketInstalled> = {}): MarketInstalled => ({ id: "shop", kind: "ui", mode: "http", source: "official", status: "running", granted: [], version: "1.2.0", ...over });
const market = (installed: MarketInstalled[] = []): Market => ({ catalog: [], community: [], installed, host_ready: true, supported: true });
const payments = (installed: Payments["installed"] = []): Payments => ({ catalog: [], installed, supported: true });
const method: Payments["installed"][number] = { id: "yookassa", name: {}, help: {}, settings: [], status: "running", version: "1.0.0", webhook_url: "", enabled: true, available: true };
/** A list as its query has it: what came, and whether the last read failed. */
const read = <T>(data: T | undefined, isError = false) => ({ data, isError });

describe("installedLoad", () => {
  it("is empty only when both lists came with nothing installed", () => {
    expect(installedLoad(read(market()), read(payments()))).toEqual({ loading: false, empty: true, stale: false });
    expect(installedLoad(read(market([addon()])), read(payments())).empty).toBe(false);
    expect(installedLoad(read(market()), read(payments([method]))).empty).toBe(false);
    expect(installedLoad(read(undefined), read(payments()))).toEqual({ loading: true, empty: false, stale: false });
    expect(installedLoad(read(market()), read(undefined, true))).toEqual({ loading: false, empty: false, stale: false });
  });
  it("is stale when a list is shown from before a read that failed", () => {
    expect(installedLoad(read(market(), true), read(payments())).stale).toBe(true);
    expect(installedLoad(read(market()), read(payments(), true)).stale).toBe(true);
    // A read that failed with nothing before it is not shown at all.
    expect(installedLoad(read(undefined, true), read(payments())).stale).toBe(false);
  });
});

describe("marketGroups", () => {
  const bot = addon({ id: "telegram", kind: "bot" });
  const pages = addon({ id: "shop", kind: "ui" });
  const tools = addon({ id: "tools", kind: "generic" });
  const m = market([pages, bot, tools]);

  it("puts the bots and the addon holding the bot first, the rest after, each in its order", () => {
    expect(marketGroups(m, "tools")).toEqual({ bots: [bot, tools], others: [pages] });
  });
  it("puts only the bots first while no addon holds the bot or it is not known who does", () => {
    expect(marketGroups(m, "")).toEqual({ bots: [bot], others: [pages, tools] });
    expect(marketGroups(m, undefined)).toEqual({ bots: [bot], others: [pages, tools] });
  });
  it("has nothing before the marketplace is read", () => {
    expect(marketGroups(undefined, "telegram")).toEqual({ bots: [], others: [] });
  });
});

describe("botOrphaned", () => {
  const none = { addon: "", auto: false };

  it("is when the bot is on, no addon answers in it and the panel will not put one back", () => {
    expect(botOrphaned({ enabled: true }, none)).toBe(true);
  });
  it("is not while the bot is off or not read, an addon answers, or the panel puts the official one back", () => {
    expect(botOrphaned({ enabled: false }, none)).toBe(false);
    expect(botOrphaned(undefined, none)).toBe(false);
    expect(botOrphaned({ enabled: true }, undefined)).toBe(false);
    expect(botOrphaned({ enabled: true }, { addon: "telegram", auto: false })).toBe(false);
    expect(botOrphaned({ enabled: true }, { addon: "", auto: true })).toBe(false);
  });
});

describe("botSub", () => {
  const bot = addon({ id: "telegram", kind: "bot" });

  it("names the bot and its subscriptions while the addon holds it", () => {
    expect(botSub(bot, true, { bot: { name: "Shop", username: "shop_bot" }, linked: 3 })).toBe(`@shop_bot · ${t("addons.subsN", { n: 3 })} · v1.2.0`);
    expect(botSub(bot, true, { linked: 0 })).toBe(`${t("market.kind.bot")} · ${t("addons.subsN", { n: 0 })} · v1.2.0`);
  });
  it("says what the addon is when it does not hold the bot or the bot is not read", () => {
    expect(botSub(bot, false, { bot: { name: "Shop", username: "shop_bot" }, linked: 3 })).toBe(`${t("market.kind.bot")} · v1.2.0`);
    expect(botSub(bot, true, undefined)).toBe(`${t("market.kind.bot")} · v1.2.0`);
  });
  it("gives where the addon comes from when it has no version", () => {
    expect(botSub(addon({ kind: "bot", version: "", source: "external" }), false, undefined)).toBe(`${t("market.kind.bot")} · ${t("market.source.external")}`);
  });
});

describe("botError", () => {
  it("is the error of the bot the addon holds while it is on, in words where the panel has them", () => {
    expect(botError(true, { enabled: true, error: "token_invalid" })).toBe(t("telegram.err.token_invalid"));
    expect(botError(true, { enabled: true, error: "Too Many Requests" })).toBe("Too Many Requests");
  });
  it("is none for an addon that does not hold the bot, a bot that is off or not read, and a bot without an error", () => {
    expect(botError(false, { enabled: true, error: "token_invalid" })).toBeNull();
    expect(botError(true, { enabled: false, error: "token_invalid" })).toBeNull();
    expect(botError(true, undefined)).toBeNull();
    expect(botError(true, { enabled: true })).toBeNull();
    expect(botError(true, { enabled: true, error: "" })).toBeNull();
  });
});
