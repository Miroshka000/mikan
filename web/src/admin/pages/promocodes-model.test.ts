import { describe, expect, it } from "vitest";
import type { PromoCode } from "../../api/hooks";
import { t } from "../../i18n";
import { looseErrors } from "../../lib/fields";
import { GiB } from "../../lib/format";
import { draftErrors, draftOf, isDiscount, promoErrorPaths, promoOf, sumsOf, type PromoDraft } from "./promocodes-model";

/** A saved code of 30 bonus days, once a client, with no dates, sums or tariffs; with `p` made. */
const code = (p: Partial<PromoCode> = {}): PromoCode => ({
  id: 7, code: "SPRING", name: "", description: "", type: "days", value: 30, currency: "", used_count: 0,
  per_user_limit: 1, discount_ttl: 0, min_order: 0, max_discount: 0, tariff_ids: [], first_purchase_only: false,
  new_users_only: false, enabled: true, status: "active", created_at: "2026-01-01T00:00:00Z", ...p,
});

/** The form of that code with `edit` typed. */
const draft = (edit: Partial<PromoDraft> = {}): PromoDraft => ({ ...draftOf(code()), ...edit });

/** The text a number input gives, which the form keeps in the fields its type says are numbers. */
const typed = (text: string) => text as unknown as number;

/** What Save hands over of a draft, its sums read as the form reads them. */
const saved = (p: PromoDraft) => promoOf(p, sumsOf(p));
const errorsOf = (p: PromoDraft) => draftErrors(p, sumsOf(p));

describe("isDiscount", () => {
  it("is a percent off or a fixed sum, not a bonus of days or traffic", () => {
    expect(isDiscount("percent")).toBe(true);
    expect(isDiscount("fixed")).toBe(true);
    expect(isDiscount("days")).toBe(false);
    expect(isDiscount("traffic")).toBe(false);
  });
});

describe("the draft of a code", () => {
  it("shows traffic in GiB, and days and a percent as they are", () => {
    expect(draftOf(code({ type: "traffic", value: 3 * GiB })).value).toBe(3);
    expect(draftOf(code({ type: "days", value: 45 })).value).toBe(45);
    expect(draftOf(code({ type: "percent", value: 15, currency: "RUB" })).value).toBe(15);
  });

  it("shows a fixed discount and the sums in rubles for a code in rubles, in Stars for one in Stars", () => {
    const rub = draftOf(code({ type: "fixed", value: 19950, currency: "RUB", min_order: 100000, max_discount: 5050 }));
    expect([rub.value, rub.min_order, rub.max_discount]).toEqual([199.5, 1000, 50.5]);
    const stars = draftOf(code({ type: "fixed", value: 50, currency: "XTR", min_order: 200, max_discount: 0 }));
    expect([stars.value, stars.min_order, stars.max_discount]).toEqual([50, 200, 0]);
  });

  it("shows the sums of a percent off in rubles too, the percent as it is", () => {
    const d = draftOf(code({ type: "percent", value: 10, currency: "RUB", min_order: 50000 }));
    expect([d.value, d.min_order]).toEqual([10, 500]);
  });

  it("fills the date fields in local time to the minute, and leaves them empty without a date or with a broken one", () => {
    const d = draftOf(code({ starts_at: "2026-03-05T07:09:59", ends_at: undefined }));
    expect(d.starts_at).toBe("2026-03-05T07:09");
    expect(d.ends_at).toBe("");
    expect(draftOf(code({ starts_at: "not a date" })).starts_at).toBe("");
  });

  it("copies the tariffs: a tick in the form leaves the code it was opened on alone", () => {
    const opened = code({ tariff_ids: [1, 2] });
    const d = draftOf(opened);
    expect(d.tariff_ids).toEqual([1, 2]);
    expect(d.tariff_ids).not.toBe(opened.tariff_ids);
  });

  it("keeps the rest of the code as it is", () => {
    const d = draftOf(code({ max_uses: 100, per_user_limit: 2, pool_id: 4, name: "Spring" }));
    expect([d.id, d.code, d.name, d.max_uses, d.per_user_limit, d.pool_id]).toEqual([7, "SPRING", "Spring", 100, 2, 4]);
  });
});

describe("the sums of the form", () => {
  it("reads rubles to two decimals in kopecks, Stars whole, an empty sum as 0", () => {
    expect(sumsOf(draft({ type: "fixed", currency: "RUB", value: "199,5", min_order: "1 000", max_discount: 50.25 }))).toEqual({ value: 19950, min_order: 100000, max_discount: 5025 });
    expect(sumsOf(draft({ type: "fixed", currency: "XTR", value: " 50 ", min_order: "200", max_discount: "  " }))).toEqual({ value: 50, min_order: 200, max_discount: 0 });
  });

  it("has a value only for a fixed discount, and sums only with a currency", () => {
    expect(sumsOf(draft({ type: "percent", currency: "RUB", value: "x", min_order: "x" }))).toEqual({ value: 0, min_order: null, max_discount: 0 });
    expect(sumsOf(draft({ type: "fixed", currency: "", value: "x", min_order: "x", max_discount: "x" }))).toEqual({ value: null, min_order: 0, max_discount: 0 });
    expect(sumsOf(draft({ type: "days", currency: "XTR", value: "1.5", max_discount: "x" }))).toEqual({ value: 0, min_order: 0, max_discount: null });
  });

  it("takes no exponent, sign, hex or third decimal for rubles, and only up to nine whole digits for Stars", () => {
    for (const value of ["1e3", "-5", "0x64", "1,005"]) expect(sumsOf(draft({ type: "fixed", currency: "RUB", value })).value).toBeNull();
    for (const value of ["1.5", "1e3", "-5", "1 000", "1234567890"]) expect(sumsOf(draft({ type: "fixed", currency: "XTR", value })).value).toBeNull();
    expect(sumsOf(draft({ type: "fixed", currency: "XTR", value: "123456789" })).value).toBe(123456789);
  });
});

describe("what the form refuses before it sends", () => {
  it("refuses nothing in a form that is fine", () => {
    expect(errorsOf(draft({ starts_at: "2026-03-05T07:09", ends_at: "9999-12-31T23:59" }))).toEqual({});
    expect(errorsOf(draft({ type: "fixed", currency: "RUB", value: "199,50", min_order: "", max_discount: "0" }))).toEqual({});
  });

  it("refuses a date that is not a date in four digits, and no empty one", () => {
    const bad = t("promocodes.badDate");
    expect(errorsOf(draft({ starts_at: "+010000-01-01T00:00", ends_at: "2026-13-01T00:00" }))).toEqual({ starts_at: bad, ends_at: bad });
    expect(errorsOf(draft({ starts_at: "", ends_at: "202600-01-01T00:00" }))).toEqual({ ends_at: bad });
  });

  it("refuses a sum that is no sum under its own field", () => {
    const bad = t("promocodes.badSum");
    expect(errorsOf(draft({ type: "fixed", currency: "RUB", value: "1e3", min_order: "1,005", max_discount: "10" }))).toEqual({ value: bad, min_order: bad });
    expect(errorsOf(draft({ type: "percent", currency: "XTR", max_discount: "2.5" }))).toEqual({ max_discount: bad });
  });

  it("names the dates first, then the sums", () => {
    const all = errorsOf(draft({ type: "fixed", currency: "XTR", value: "x", min_order: "x", max_discount: "x", starts_at: "x", ends_at: "x" }));
    expect(Object.keys(all)).toEqual(["starts_at", "ends_at", "value", "min_order", "max_discount"]);
  });
});

describe("what Save hands over", () => {
  it("sends traffic in bytes, rounded to a byte", () => {
    expect(saved(draft({ type: "traffic", value: "1.5" })).value).toBe(1.5 * GiB);
    expect(saved(draft({ type: "traffic", value: "0.0000000014" })).value).toBe(2);
    expect(saved(draft({ type: "traffic", value: "0.000000001" })).value).toBe(1);
  });

  it("sends a fixed discount in the payment's smallest unit, a percent and days as numbers", () => {
    expect(saved(draft({ type: "fixed", currency: "RUB", value: "199,50" })).value).toBe(19950);
    expect(saved(draft({ type: "fixed", currency: "XTR", value: "50" })).value).toBe(50);
    expect(saved(draft({ type: "percent", currency: "RUB", value: "15" })).value).toBe(15);
    expect(saved(draft({ type: "days", value: "45" })).value).toBe(45);
  });

  it("sends the sums of a currency in its smallest unit, none without one, and 0 for a sum that is no sum", () => {
    const rub = saved(draft({ type: "percent", currency: "RUB", min_order: "500", max_discount: "99,99" }));
    expect([rub.min_order, rub.max_discount]).toEqual([50000, 9999]);
    const any = saved(draft({ type: "percent", currency: "", min_order: "500", max_discount: "100" }));
    expect([any.min_order, any.max_discount]).toEqual([0, 0]);
    const unread = promoOf(draft({ type: "fixed", currency: "RUB", value: "x" }), { value: null, min_order: null, max_discount: null });
    expect([unread.value, unread.min_order, unread.max_discount]).toEqual([0, 0, 0]);
  });

  it("sends the counts typed as numbers, and no total limit for an empty one", () => {
    const body = saved(draft({ per_user_limit: typed("3"), discount_ttl: typed("600"), max_uses: "100" }));
    expect([body.per_user_limit, body.discount_ttl, body.max_uses]).toEqual([3, 600, 100]);
    expect(saved(draft({ per_user_limit: typed("") })).per_user_limit).toBe(0);
    for (const max_uses of ["", 0, undefined]) expect(saved(draft({ max_uses })).max_uses).toBeUndefined();
  });

  it("sends no empty date, and a date as the field holds it", () => {
    const body = saved(draft({ starts_at: "", ends_at: "2026-03-05T07:09" }));
    expect(body.starts_at).toBeUndefined();
    expect(body.ends_at).toBe("2026-03-05T07:09");
    const reversed = saved(draft({ starts_at: "2026-03-05T07:09", ends_at: "" }));
    expect(reversed.starts_at).toBe("2026-03-05T07:09");
    expect(reversed.ends_at).toBeUndefined();
  });

  it("keeps the rest of the draft", () => {
    const body = saved(draft({ code: "WINTER", name: "Winter", tariff_ids: [3], pool_id: 2, first_purchase_only: true, enabled: false }));
    expect(body).toMatchObject({ id: 7, code: "WINTER", name: "Winter", tariff_ids: [3], pool_id: 2, first_purchase_only: true, new_users_only: false, enabled: false });
  });

  it("gives back what a code opened and saved unchanged gives, and its sums", () => {
    const opened = code({ type: "fixed", value: 19999, currency: "RUB", min_order: 100000, max_discount: 5050 });
    const body = saved(draftOf(opened));
    expect([body.value, body.min_order, body.max_discount]).toEqual([19999, 100000, 5050]);
    expect(saved(draftOf(code({ type: "traffic", value: 3 * GiB }))).value).toBe(3 * GiB);
  });
});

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
