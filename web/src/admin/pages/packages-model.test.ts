import { describe, expect, it } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { bytes, days, GiB } from "../../lib/format";
import { packageBody, packageFormOf, packageLine, targetName, type PackageForm } from "./packages-model";

type Package = Schemas["PackageView"];
type Pool = Schemas["PoolView"];

const saved = (p: Partial<Package> = {}): Package => ({
  id: 1,
  name: "WL",
  bytes: 50 * GiB,
  pool_id: null,
  lifetime: "used",
  days: 0,
  price_stars: null,
  price_rub: null,
  on_sale: false,
  sort: 3,
  tariffs: [],
  ...p,
});

/** A new package's form, named, with `edit` made. */
const form = (edit: Partial<PackageForm> = {}): PackageForm => ({ ...packageFormOf(null), name: "WL", ...edit });

const bodyOf = (f: PackageForm, sort?: number) => {
  const made = packageBody(f, sort);
  if ("errors" in made) throw new Error(`errors: ${JSON.stringify(made.errors)}`);
  return made.body;
};
const errorsOf = (f: PackageForm) => {
  const made = packageBody(f, undefined);
  return "errors" in made ? made.errors : {};
};

describe("the form of a package", () => {
  it("starts a new one at 50 GB of the main traffic until used up, 30 days for a lifetime in days, not on sale", () => {
    expect(packageFormOf(null)).toEqual({ name: "", gb: "50", pool: 0, lifetime: "used", days: "30", stars: "", rub: "", onSale: false, some: false, chosen: new Set() });
  });

  it("takes a saved one's fields as the inputs show them", () => {
    const f = packageFormOf(saved({ name: "Video", bytes: 1.5 * GiB, pool_id: 7, lifetime: "days", days: 14, price_stars: 75, price_rub: 7950, on_sale: true, tariffs: [2, 5] }));
    expect(f).toEqual({ name: "Video", gb: "1.5", pool: 7, lifetime: "days", days: "14", stars: "75", rub: "79.5", onSale: true, some: true, chosen: new Set([2, 5]) });
  });

  it("takes a saved one with no group and no prices as the main traffic with empty prices", () => {
    expect(packageFormOf(saved())).toEqual({ name: "WL", gb: "50", pool: 0, lifetime: "used", days: "30", stars: "", rub: "", onSale: false, some: false, chosen: new Set() });
  });

  it("shows the size in GB to the hundredth, without trailing zeros", () => {
    expect(packageFormOf(saved({ bytes: 50 * GiB })).gb).toBe("50");
    expect(packageFormOf(saved({ bytes: Math.round(1.2 * GiB) })).gb).toBe("1.2");
    expect(packageFormOf(saved({ bytes: Math.round(1.234 * GiB) })).gb).toBe("1.23");
  });

  it("starts the days at 30 for a package that runs no days, and keeps a price of 0", () => {
    const f = packageFormOf(saved({ days: 0, price_stars: 0, price_rub: 0 }));
    expect(f.days).toBe("30");
    expect(f.stars).toBe("0");
    expect(f.rub).toBe("0");
  });

  it("sells a package with no tariffs of its own to every tariff it fits", () => {
    const f = packageFormOf(saved({ tariffs: [] }));
    expect(f.some).toBe(false);
    expect(f.chosen).toEqual(new Set());
  });

  it("sells a package with one tariff of its own to that tariff alone", () => {
    const f = packageFormOf(saved({ tariffs: [3] }));
    expect(f.some).toBe(true);
    expect(f.chosen).toEqual(new Set([3]));
  });
});

describe("the body of a package's form", () => {
  it("sends a new package on the main traffic, until used up, with no prices", () => {
    const body = bodyOf(form({ name: "  WL  " }));
    expect(body).toEqual({ name: "WL", bytes: 50 * GiB, lifetime: "used", on_sale: false, tariffs: [] });
    expect(body.pool_id).toBeUndefined();
    expect(body.days).toBeUndefined();
    expect(body.price_stars).toBeUndefined();
    expect(body.price_rub).toBeUndefined();
    expect(body.sort).toBeUndefined();
  });

  it("sends a whole form in the body's order, the size rounded to whole bytes", () => {
    const body = bodyOf(form({ name: "Video", gb: "1.23", pool: 7, lifetime: "days", days: "14", stars: "75", rub: "79,50", onSale: true, some: true, chosen: new Set([5, 2]) }), 3);
    expect(JSON.stringify(body)).toBe(JSON.stringify({ name: "Video", bytes: 1320702444, pool_id: 7, lifetime: "days", days: 14, price_stars: 75, price_rub: 7950, on_sale: true, tariffs: [5, 2], sort: 3 }));
  });

  it("reads the size with a decimal comma", () => {
    expect(bodyOf(form({ gb: "1,5" })).bytes).toBe(Math.round(1.5 * GiB));
    expect(bodyOf(form({ gb: "2.25" })).bytes).toBe(Math.round(2.25 * GiB));
  });

  it("sends the group the package adds to", () => {
    expect(bodyOf(form({ pool: 7 })).pool_id).toBe(7);
  });

  it("sends the days only for a lifetime in days", () => {
    expect(bodyOf(form({ lifetime: "days", days: "14" })).days).toBe(14);
    expect(bodyOf(form({ lifetime: "period", days: "14" })).days).toBeUndefined();
    expect(bodyOf(form({ lifetime: "used", days: "0" })).days).toBeUndefined();
  });

  it("sends the prices typed, in Stars and in kopecks", () => {
    const body = bodyOf(form({ stars: "75", rub: "1 500,50", onSale: true }));
    expect(body.price_stars).toBe(75);
    expect(body.price_rub).toBe(150050);
    expect(body.on_sale).toBe(true);
    expect(bodyOf(form({ stars: "  ", rub: " " })).price_stars).toBeUndefined();
    expect(bodyOf(form({ stars: "  ", rub: " " })).price_rub).toBeUndefined();
  });

  it("sends the chosen tariffs only while the package is sold to them alone", () => {
    expect(bodyOf(form({ some: true, chosen: new Set([2, 5]) })).tariffs).toEqual([2, 5]);
    expect(bodyOf(form({ some: false, chosen: new Set([2, 5]) })).tariffs).toEqual([]);
  });

  it("keeps a saved package's place in the list", () => {
    expect(bodyOf(form(), 4).sort).toBe(4);
  });
});

describe("the errors of a package's form", () => {
  it("names each wrong field with its text, in the order of the form", () => {
    const errors = errorsOf(form({ name: " ", gb: "0", lifetime: "days", days: "0", stars: "1.5", rub: "1e3", some: true, chosen: new Set() }));
    expect(errors).toEqual({
      name: t("packages.errName"),
      bytes: t("errors.api.bad_bytes"),
      days: t("errors.api.bad_days"),
      price_stars: t("tariffs.errStars"),
      price_rub: t("tariffs.errRub"),
      tariffs: t("packages.errTariffs"),
    });
    expect(Object.keys(errors)).toEqual(["name", "bytes", "days", "price_stars", "price_rub", "tariffs"]);
  });

  it("takes a size from 1 GB to 100 TB", () => {
    for (const gb of ["0", "0,5", "abc", "", "102401"]) expect(Object.keys(errorsOf(form({ gb })))).toEqual(["bytes"]);
    for (const gb of ["1", "102400"]) expect(errorsOf(form({ gb }))).toEqual({});
  });

  it("checks the days only for a lifetime in days: whole, from 1 to 3650", () => {
    for (const days of ["0", "", "1.5", "3651"]) expect(Object.keys(errorsOf(form({ lifetime: "days", days })))).toEqual(["days"]);
    expect(errorsOf(form({ lifetime: "days", days: "3650" }))).toEqual({});
    expect(errorsOf(form({ lifetime: "used", days: "0" }))).toEqual({});
    expect(errorsOf(form({ lifetime: "period", days: "" }))).toEqual({});
  });

  it("checks a price only once it is typed", () => {
    expect(Object.keys(errorsOf(form({ stars: "0" })))).toEqual(["price_stars"]);
    expect(Object.keys(errorsOf(form({ rub: "0,5" })))).toEqual(["price_rub"]);
    expect(Object.keys(errorsOf(form({ rub: "abc" })))).toEqual(["price_rub"]);
    expect(errorsOf(form({ stars: " ", rub: "  " }))).toEqual({});
  });

  it("puts a package on sale only with a price", () => {
    expect(errorsOf(form({ onSale: true }))).toEqual({ on_sale: t("errors.api.on_sale_no_price") });
    expect(Object.keys(errorsOf(form({ onSale: true, stars: " ", rub: " " })))).toEqual(["on_sale"]);
    expect(errorsOf(form({ onSale: true, stars: "75" }))).toEqual({});
    expect(errorsOf(form({ onSale: true, rub: "79" }))).toEqual({});
  });

  it("needs a tariff chosen when the package is sold to the chosen ones", () => {
    expect(Object.keys(errorsOf(form({ some: true, chosen: new Set() })))).toEqual(["tariffs"]);
    expect(errorsOf(form({ some: true, chosen: new Set([2]) }))).toEqual({});
    expect(errorsOf(form({ some: false, chosen: new Set() }))).toEqual({});
  });
});

describe("where a package adds traffic", () => {
  const pools = [{ id: 7, name: "WL" }, { id: 8, name: "Video" }] as Pool[];

  it("is the main traffic without a group, whether the groups have loaded or not", () => {
    expect(targetName(null, pools)).toBe(t("pools.mainTraffic"));
    expect(targetName(undefined, pools)).toBe(t("pools.mainTraffic"));
    expect(targetName(null, undefined)).toBe(t("pools.mainTraffic"));
  });

  it("is the group by name, and a group gone or not loaded yet says so", () => {
    expect(targetName(8, pools)).toBe("Video");
    expect(targetName(9, pools)).toBe(t("packages.poolGone"));
    expect(targetName(7, undefined)).toBe(t("packages.poolGone"));
    expect(targetName(0, pools)).toBe(t("packages.poolGone"));
  });
});

describe("a package in a line", () => {
  const pools = [{ id: 7, name: "WL" }] as Pool[];

  it("says the size, where it adds traffic and how long it lasts", () => {
    expect(packageLine(saved({ bytes: 50 * GiB, pool_id: 7, lifetime: "used" }), pools)).toBe(`${bytes(50 * GiB)} · WL · ${t("packages.lifetime.used")}`);
    expect(packageLine(saved({ lifetime: "period" }), pools)).toBe(`${bytes(50 * GiB)} · ${t("pools.mainTraffic")} · ${t("packages.lifetime.period")}`);
  });

  it("counts the days of a package that lasts a number of days", () => {
    expect(packageLine(saved({ lifetime: "days", days: 14 }), pools)).toBe(`${bytes(50 * GiB)} · ${t("pools.mainTraffic")} · ${t("packages.lifetimeDaysN", { days: days(14) })}`);
    expect(packageLine(saved({ lifetime: "days", days: 14 }), pools)).toContain("14");
  });
});
