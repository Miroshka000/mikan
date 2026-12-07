import { describe, expect, it } from "vitest";
import { looseErrors } from "../../lib/fields";
import { promoErrorPaths } from "./promocodes";

describe("the refusals of a promo code's form", () => {
  it("puts the panel's refusals under the fields the form shows", () => {
    // The panel's codes by field (B-09, B-22): a group gone, a tariff gone, an end in the past.
    const errors = { pool_id: "pool", tariff_ids: "tariffs", ends_at: "past", code: "taken" };
    expect(looseErrors(errors, promoErrorPaths("traffic", ""))).toEqual([]);
  });

  it("says over the form what a field hidden for the type would hold", () => {
    expect(looseErrors({ pool_id: "pool" }, promoErrorPaths("days", ""))).toEqual(["pool"]);
    expect(looseErrors({ currency: "cur", min_order: "sum" }, promoErrorPaths("days", ""))).toEqual(["cur", "sum"]);
    expect(looseErrors({ min_order: "sum" }, promoErrorPaths("percent", ""))).toEqual(["sum"]);
    expect(looseErrors({ min_order: "sum", discount_ttl: "ttl" }, promoErrorPaths("fixed", "RUB"))).toEqual([]);
  });
});
