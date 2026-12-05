import { describe, expect, it } from "vitest";
import { isBlockOn } from "./promo-visibility";

const page = (...blocks: { type: string; on: boolean }[]) => ({ blocks });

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
