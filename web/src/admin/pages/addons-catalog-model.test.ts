import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { actionLabel, catalogItems, catalogLoad, kindLabel, searchItems, toItem } from "./addons-catalog-model";
import type { Market, MarketEntry } from "./market-common";

type Payments = Schemas["AddonsView"];
type PaymentEntry = Schemas["AddonCatalogEntry"];

const entry = (over: Partial<MarketEntry> = {}): MarketEntry => ({
  id: "shop",
  kind: "ui",
  mode: "http",
  name: { ru: "Магазин", en: "Shop" },
  description: { ru: "Продаёт тарифы" },
  homepage: "https://example.com/shop",
  installed: false,
  update: false,
  wider: false,
  version: "1.0.0",
  permissions: [],
  ...over,
});
const method = (over: Partial<PaymentEntry> = {}): PaymentEntry => ({ id: "yookassa", name: { ru: "ЮKassa" }, description: {}, homepage: "", installed: false, update: false, version: "2.0.0", ...over });
const market = (over: Partial<Market> = {}): Market => ({ catalog: [], community: [], installed: [], host_ready: true, supported: true, ...over });
const payments = (over: Partial<Payments> = {}): Payments => ({ catalog: [], installed: [], supported: true, ...over });
/** A catalog as its query has it: what came, and whether the last read failed. */
const read = <T>(data: T | undefined, isError = false) => ({ data, isError });

describe("toItem", () => {
  it("shows an entry in the panel's language with the marketplace's entry beside it", () => {
    const e = entry();
    expect(toItem(e, e.kind, e)).toEqual({ id: "shop", kind: "ui", name: "Магазин", text: "Продаёт тарифы", version: "1.0.0", homepage: "https://example.com/shop", installed: false, update: false, market: e });
  });
  it("names an entry without a name by its id, and gives a payment method no entry of the marketplace", () => {
    expect(toItem(method({ name: {} }), "payment")).toEqual({ id: "yookassa", kind: "payment", name: "yookassa", text: "", version: "2.0.0", homepage: "", installed: false, update: false, market: undefined });
  });
});

describe("kindLabel", () => {
  it("names a payment method and each kind of the marketplace", () => {
    expect(kindLabel("payment")).toBe(t("addons.kindPayment"));
    expect(kindLabel("bot")).toBe(t("market.kind.bot"));
    expect(kindLabel("generic")).toBe(t("market.kind.generic"));
  });
});

describe("catalogLoad", () => {
  it("fails a catalog that could not be read, or was read with its catalog's error", () => {
    expect(catalogLoad(read(market()), read(undefined, true))).toEqual({ payFailed: true, marketFailed: false, loading: false });
    expect(catalogLoad(read(market()), read(payments({ catalog_error: "unreachable" })))).toEqual({ payFailed: true, marketFailed: false, loading: false });
    expect(catalogLoad(read(undefined, true), read(payments()))).toEqual({ payFailed: false, marketFailed: true, loading: false });
    expect(catalogLoad(read(market({ catalog_error: "bad_signature" })), read(payments()))).toEqual({ payFailed: false, marketFailed: true, loading: false });
  });
  it("does not fail a catalog shown from before a read that failed", () => {
    expect(catalogLoad(read(market(), true), read(payments(), true))).toEqual({ payFailed: false, marketFailed: false, loading: false });
  });
  it("waits for a catalog that has not come and whose read has not failed", () => {
    expect(catalogLoad(read(undefined), read(payments()))).toEqual({ payFailed: false, marketFailed: false, loading: true });
    expect(catalogLoad(read(market()), read(undefined))).toEqual({ payFailed: false, marketFailed: false, loading: true });
  });
});

describe("catalogItems", () => {
  const m = market({
    catalog: [
      entry({ id: "tools", kind: "generic", name: { ru: "Инструменты" } }),
      entry({ id: "pages-b", kind: "ui", name: { ru: "Б" } }),
      entry({ id: "pages-a", kind: "ui", name: { ru: "А" } }),
      entry({ id: "telegram", kind: "bot", name: { ru: "Бот" } }),
    ],
  });
  // Names in one script: how Latin and Cyrillic sort against each other depends on the machine's locale.
  const p = payments({ catalog: [method({ id: "stripe", name: { ru: "Stripe" } }), method({ id: "cloud", name: { ru: "CloudPayments" } })] });

  it("lists the bots, the payment methods, the pages and the rest, each kind by name", () => {
    expect(catalogItems(m, p).map((i) => i.id)).toEqual(["telegram", "cloud", "stripe", "pages-a", "pages-b", "tools"]);
  });
  it("keeps the marketplace's entry with its item, and none with a payment method", () => {
    const items = catalogItems(m, p);
    expect(items.find((i) => i.id === "telegram")?.market).toBe(m.catalog[3]);
    expect(items.find((i) => i.id === "stripe")).toMatchObject({ kind: "payment", market: undefined });
  });
  it("lists what has come of either catalog, and nothing before", () => {
    expect(catalogItems(undefined, p).map((i) => i.id)).toEqual(["cloud", "stripe"]);
    expect(catalogItems(m, undefined).map((i) => i.id)).toEqual(["telegram", "pages-a", "pages-b", "tools"]);
    expect(catalogItems(undefined, undefined)).toEqual([]);
  });
});

describe("searchItems", () => {
  const shop = toItem(entry(), "ui", entry());
  const weatherEntry = entry({ id: "weather", kind: "bot", name: { ru: "Погода" }, description: {}, origin: { id: 3, kind: "community", signed: true, title: "Acme Labs" } });
  const weather = toItem(weatherEntry, "bot", weatherEntry);
  const card = toItem(method(), "payment");
  const items = [shop, weather, card];

  it("keeps every item without a search", () => {
    expect(searchItems(items, "")).toBe(items);
    expect(searchItems(items, "  ")).toBe(items);
  });
  it("finds the search in a name, text, id, kind or source, whatever the case and the spaces around it", () => {
    expect(searchItems(items, "магаз")).toEqual([shop]);
    expect(searchItems(items, " ТАРИФЫ ")).toEqual([shop]);
    expect(searchItems(items, "WEATHER")).toEqual([weather]);
    expect(searchItems(items, "acme")).toEqual([weather]);
    expect(searchItems(items, t("addons.kindPayment").toUpperCase())).toEqual([card]);
  });
  it("finds nothing where the search is in none of them", () => {
    expect(searchItems(items, "example.com")).toEqual([]);
  });
});

describe("actionLabel", () => {
  it("installs an addon that is not installed, whatever its build asks for", () => {
    expect(actionLabel({ installed: false, market: entry({ wider: true }) })).toBe(t("addons.install"));
    expect(actionLabel({ installed: false })).toBe(t("addons.install"));
  });
  it("updates an installed one, and shows the permissions first of a build that asks for more", () => {
    expect(actionLabel({ installed: true, market: entry({ wider: true }) })).toBe(t("addons.reviewPerms"));
    expect(actionLabel({ installed: true, market: entry() })).toBe(t("addons.update"));
    expect(actionLabel({ installed: true })).toBe(t("addons.update"));
  });
});
