import { describe, expect, it } from "vitest";
import { isBlockOn, newAccountBlocks, newAccountOffers } from "./block-visibility";

const page = (...blocks: { type: string; on: boolean }[]) => ({ blocks });

describe("newAccountOffers", () => {
  const plan = { id: 1 };
  const all = { allow_new: true, offers: [plan], trial: plan, free: { name: "Free" } };

  it("offers the trial, the free plan, the plans and promo codes while the shop block is on", () => {
    expect(newAccountOffers(all, true, true)).toEqual({ trial: true, free: true, plans: true, promo: true });
  });

  it("offers nothing, promo codes neither, while the shop block is off", () => {
    expect(newAccountOffers(all, false, true)).toEqual({ trial: false, free: false, plans: false, promo: false });
  });

  it("shows promo codes only with the plans and their own block", () => {
    expect(newAccountOffers(all, true, false).promo).toBe(false);
    expect(newAccountOffers({ ...all, allow_new: false }, true, true)).toEqual({ trial: true, free: true, plans: false, promo: false });
    expect(newAccountOffers({ ...all, offers: [] }, true, true).promo).toBe(false);
  });

  it("offers what the shop has: nothing before it loads", () => {
    expect(newAccountOffers({ allow_new: true, offers: [plan] }, true, true)).toEqual({ trial: false, free: false, plans: true, promo: true });
    expect(newAccountOffers(null, true, true)).toEqual({ trial: false, free: false, plans: false, promo: false });
  });
});

describe("newAccountBlocks", () => {
  it("puts promo codes before the shop where the page has their block above it", () => {
    expect(newAccountBlocks(page({ type: "status", on: true }, { type: "promo", on: true }, { type: "shop", on: true }, { type: "traffic", on: true }))).toEqual(["promo", "shop"]);
  });

  it("puts promo codes after the shop where the page has their block below it", () => {
    expect(newAccountBlocks(page({ type: "status", on: true }, { type: "shop", on: true }, { type: "traffic", on: true }, { type: "promo", on: true }))).toEqual(["shop", "promo"]);
  });

  it("leaves out a block that is off", () => {
    expect(newAccountBlocks(page({ type: "promo", on: false }, { type: "shop", on: true }))).toEqual(["shop"]);
    expect(newAccountBlocks(page({ type: "shop", on: true }, { type: "promo", on: false }))).toEqual(["shop"]);
    expect(newAccountBlocks(page({ type: "promo", on: false }, { type: "shop", on: false }))).toEqual([]);
  });
});

describe("isBlockOn", () => {
  it("is on when the page has the promo block and it is on", () => {
    expect(isBlockOn(page({ type: "status", on: true }, { type: "promo", on: true }), "promo")).toBe(true);
  });

  it("is off when the promo block is off", () => {
    expect(isBlockOn(page({ type: "status", on: true }, { type: "promo", on: false }), "promo")).toBe(false);
  });

  it("is off when the page has no promo block", () => {
    expect(isBlockOn(page({ type: "status", on: true }, { type: "shop", on: true }), "promo")).toBe(false);
  });

  it("does not take another block's switch for the promo's", () => {
    expect(isBlockOn(page({ type: "shop", on: true }, { type: "promo", on: false }, { type: "reissue", on: true }), "promo")).toBe(false);
    expect(isBlockOn(page({ type: "shop", on: false }, { type: "promo", on: true }, { type: "reissue", on: false }), "promo")).toBe(true);
  });

  it("is off for a page without blocks", () => {
    expect(isBlockOn(page(), "promo")).toBe(false);
  });
});
