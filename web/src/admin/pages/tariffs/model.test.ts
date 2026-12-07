import { describe, expect, it } from "vitest";
import { formOf, newTerm, tariffBody, type TariffContext, type TariffForm } from "./model";

const ctx: TariffContext = { pools: [], packages: [], draft: { trafficLimited: true, groups: {} }, savedGroup: 0 };

/** A new tariff's form, named and on sale for 199 ₽, with `edit` made. */
const form = (edit: Partial<TariffForm> = {}): TariffForm => ({ ...formOf(null), name: "Month", rub: "199", onSale: true, ...edit });

const bodyOf = (f: TariffForm) => {
  const made = tariffBody(f, ctx);
  if ("errors" in made) throw new Error(`errors: ${JSON.stringify(made.errors)}`);
  return made.body;
};
const errorsOf = (f: TariffForm) => {
  const made = tariffBody(f, ctx);
  return "errors" in made ? made.errors : {};
};

describe("the body of a tariff's form", () => {
  it("sends the first term in days and its prices", () => {
    const body = bodyOf(form({ duration: "30", stars: "150" }));
    expect(body.duration_days).toBe(30);
    expect(body.terms).toEqual([{ days: 30, price_stars: 150, price_rub: 19900 }]);
    expect(body.price_rub).toBe(19900);
    expect(body.billing_day).toBeUndefined();
  });

  it("counts months up to the billing day as 30 days each", () => {
    const body = bodyOf(form({ term: "day", monthsN: "3", billingDay: "15" }));
    expect(body.duration_days).toBe(90);
    expect(body.billing_day).toBe(15);
  });

  it("sends no expiry for an explicit 0", () => {
    expect(bodyOf(form({ duration: "0" })).duration_days).toBe(0);
    expect(bodyOf(form({ term: "day", monthsN: "0", billingDay: "1" })).duration_days).toBe(0);
  });

  it("takes an empty term for a mistake, never for no expiry", () => {
    // A term left empty went as 0, no expiry: the bot sold it forever at the price of a short one.
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), rub: "499" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: " ", rub: "499" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ duration: "" })))).toEqual(["duration_days"]);
    expect(Object.keys(errorsOf(form({ term: "day", monthsN: "", billingDay: "1" })))).toEqual(["duration_days"]);
    expect(Object.keys(errorsOf(form({ term: "day", monthsN: "1", billingDay: "" })))).toEqual(["billing_day"]);
  });

  it("sends the terms after the first with their prices", () => {
    const body = bodyOf(form({ duration: "30", more: [{ ...newTerm(), days: "90", rub: "499" }] }));
    expect(body.terms).toEqual([
      { days: 30, price_rub: 19900 },
      { days: 90, price_rub: 49900 },
    ]);
  });

  it("names the fields that are wrong", () => {
    expect(Object.keys(errorsOf(form({ name: " ", duration: "4000", gb: "0" }))).sort()).toEqual(["duration_days", "name", "traffic_limit"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: "30", rub: "1" }] })))).toEqual(["terms[1].days"]);
    expect(Object.keys(errorsOf(form({ more: [{ ...newTerm(), days: "60" }] })))).toEqual(["terms[1].price_rub"]);
    expect(Object.keys(errorsOf(form({ rub: "", onSale: true })))).toEqual(["on_sale"]);
  });

  it("takes a price in rubles only as a sum: no exponent, hex or third decimal", () => {
    for (const rub of ["1e3", "0x64", "199,505"]) expect(Object.keys(errorsOf(form({ rub })))).toEqual(["price_rub"]);
    expect(bodyOf(form({ rub: "1 500,5" })).price_rub).toBe(150050);
  });

  it("keeps what has not loaded out of the body", () => {
    const made = tariffBody(form(), { ...ctx, pools: undefined, packages: undefined });
    expect("body" in made && made.body.pools).toBeUndefined();
    expect("body" in made && made.body.gifts).toBeUndefined();
  });
});
