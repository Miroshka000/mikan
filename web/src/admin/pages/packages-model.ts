// A traffic package without its screen: how a list names it, its form's fields as the inputs
// hold them, and the body the form sends of them, or the errors of its fields. Pure, so the
// tests run in node.
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { bytes, days as daysText, GiB } from "../../lib/format";
import { isKopecks, isLifetimeDays, isStars, isTrafficGB, parseDecimal, parseHundredths, priceInputs } from "../../lib/validate";

type Package = Schemas["PackageView"];
type Pool = Schemas["PoolView"];
type Body = Schemas["PackageBody"];
type Errors = Record<string, string>;
export type Lifetime = Package["lifetime"];

/** Where a package or a grant adds traffic: the main quota or a pool by name. */
export function targetName(poolId: number | null | undefined, pools: Pool[] | undefined): string {
  if (poolId == null) return t("pools.mainTraffic");
  return pools?.find((p) => p.id === poolId)?.name ?? t("packages.poolGone");
}

/** A package in a line: "50 GB · WL · until used up". */
export function packageLine(p: Package, pools: Pool[] | undefined): string {
  return [bytes(p.bytes), targetName(p.pool_id, pools), lifetimeText(p.lifetime, p.days)].join(" · ");
}

/** How long a package lasts: until used up, until the period ends, or N days. */
function lifetimeText(lifetime: Lifetime, days: number): string {
  if (lifetime === "days") return t("packages.lifetimeDaysN", { days: daysText(days) });
  return t(`packages.lifetime.${lifetime}`);
}

/** The package form's fields as its inputs hold them. */
export type PackageForm = {
  name: string;
  gb: string;
  /** The server group the package adds to; 0: the main traffic. */
  pool: number;
  lifetime: Lifetime;
  days: string;
  stars: string;
  rub: string;
  onSale: boolean;
  // Sold to the chosen tariffs only (some), or to every tariff it fits.
  some: boolean;
  chosen: Set<number>;
};

/** The form of package p; a new one's without: 50 GB of the main traffic until used up, not on sale. */
export function packageFormOf(p: Package | null): PackageForm {
  if (!p) return { name: "", gb: "50", pool: 0, lifetime: "used", days: "30", stars: "", rub: "", onSale: false, some: false, chosen: new Set<number>() };
  return {
    name: p.name,
    gb: String(+(p.bytes / GiB).toFixed(2)),
    pool: p.pool_id ?? 0,
    lifetime: p.lifetime,
    days: String(p.days || 30),
    ...priceInputs(p),
    onSale: p.on_sale,
    some: p.tariffs.length > 0,
    chosen: new Set(p.tariffs),
  };
}

/** The numbers the fields hold as typed: NaN where one is no number, null for rubles that are no sum. */
type Numbers = { gbN: number; daysN: number; starsN: number; rubN: number | null };

/** The errors of the form's fields, under the names of the body's fields. */
function errorsOf(f: PackageForm, { gbN, daysN, starsN, rubN }: Numbers): Errors {
  const errs: Errors = {};
  if (!f.name.trim()) errs.name = t("packages.errName");
  if (!isTrafficGB(gbN)) errs.bytes = t("errors.api.bad_bytes");
  if (f.lifetime === "days" && !isLifetimeDays(daysN)) errs.days = t("errors.api.bad_days");
  if (f.stars.trim() && !isStars(starsN)) errs.price_stars = t("tariffs.errStars");
  if (f.rub.trim() && !isKopecks(rubN)) errs.price_rub = t("tariffs.errRub");
  if (f.onSale && !f.stars.trim() && !f.rub.trim()) errs.on_sale = t("errors.api.on_sale_no_price");
  if (f.some && f.chosen.size === 0) errs.tariffs = t("packages.errTariffs");
  return errs;
}

/** The body the form saves, or the errors of its fields; sort is the place of the package saved (none for a new one). */
export function packageBody(f: PackageForm, sort: number | undefined): { body: Body } | { errors: Errors } {
  const n: Numbers = { gbN: parseDecimal(f.gb), daysN: Number(f.days), starsN: Number(f.stars), rubN: parseHundredths(f.rub) };
  const errors = errorsOf(f, n);
  if (Object.keys(errors).length) return { errors };
  return {
    body: {
      name: f.name.trim(),
      bytes: Math.round(n.gbN * GiB),
      pool_id: f.pool || undefined,
      lifetime: f.lifetime,
      days: f.lifetime === "days" ? n.daysN : undefined,
      price_stars: f.stars.trim() ? n.starsN : undefined,
      price_rub: n.rubN ?? undefined,
      on_sale: f.onSale,
      tariffs: f.some ? [...f.chosen] : [],
      // PUT replaces the package: keep its place in the list.
      sort,
    },
  };
}
