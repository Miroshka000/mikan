import { describe, expect, it } from "vitest";
import { behind, isOpenPlace, itemsV3, placesV3, targetOf, type CatalogPlace, type CatalogV3, type CatalogV3Item } from "./addons-catalog-v3-model";

const item = (over: Partial<CatalogV3Item>): CatalogV3Item => ({ kind: "catalog", ref: "getmikan/bot", tier: "official", name: { ru: "Бот" }, description: {}, version: "3.0.0", installed: [], ...over });
const viewOf = (places: CatalogPlace[], addons: CatalogV3Item[] = []): CatalogV3 => ({ now: "2026-12-23T00:00:00Z", places, addons });

const SOURCE = item({ kind: "source", source_id: 7, ref: "acme/bot", name: { ru: "Акме" }, tier: "community" });
const OTHER_SOURCE = { ...SOURCE, source_id: 8 };
const REGISTRY = item({ kind: "registry", ref: "zed/pay", name: { ru: "Зед" }, tier: "community" });

const VIEW = viewOf(
  [
    { kind: "catalog", state: "fresh" },
    { kind: "registry", state: "absent" },
    { kind: "source", source_id: 7, state: "stale", title: "Мой источник" },
    { kind: "source", source_id: 8, state: "fresh" },
    { kind: "source", source_id: 9, state: "absent" },
    { kind: "source", source_id: 10, state: "unread", error: "source_unreachable" },
  ],
  [REGISTRY, item({}), SOURCE, OTHER_SOURCE],
);

describe("the catalog of addons v3", () => {
  it("keeps the registry to the tab of the community, and finds by the source's title", () => {
    expect(itemsV3(VIEW, "catalog", "").map((i) => i.ref)).toEqual(["acme/bot", "acme/bot", "getmikan/bot"]);
    expect(itemsV3(VIEW, "community", "")).toEqual([REGISTRY]);
    expect(itemsV3(VIEW, "catalog", " МОЙ ")).toEqual([SOURCE]);
  });

  it("lets an addon in only from a fresh place, each source judged by itself", () => {
    expect(isOpenPlace(VIEW, SOURCE)).toBe(false);
    expect(isOpenPlace(VIEW, OTHER_SOURCE)).toBe(true);
    expect(isOpenPlace(VIEW, item({ source_id: 11, kind: "source" }))).toBe(false);
  });

  it("tells what is out of date, unread or not there yet", () => {
    const { stale, failed, absent, reading } = placesV3(VIEW, "catalog");
    expect([stale.map((p) => p.source_id), failed.map((p) => p.source_id), absent, reading]).toEqual([[7], [10], false, false]);
    expect(placesV3(VIEW, "community").absent).toBe(true);
    expect(placesV3(viewOf([{ kind: "catalog", state: "unread" }]), "catalog").reading).toBe(true);
  });

  it("updates an installation from where it is, by its id", () => {
    const i = { ...SOURCE, installed: [{ iid: "a", version: "2.0.0" }, { iid: "b", version: "3.0.0" }] };
    expect(behind(i).map((own) => own.iid)).toEqual(["a"]);
    expect(targetOf(i, "3.0.0", "a")).toEqual({ kind: "listed", ref: "acme/bot", version: "3.0.0", from: "source", source_id: 7, iid: "a" });
  });
});
