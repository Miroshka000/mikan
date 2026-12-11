// What the forms of sellable things (tariffs, traffic packages, grants) check before they
// send. The bounds are the API's own (its validation tags); a form that says no earlier than
// the server saves a round trip, and one place to change them keeps the forms alike.

/** A price in Telegram Stars, a whole number. */
const STARS_MIN = 1;
const STARS_MAX = 10_000;

/** A price in rubles, in kopecks: from a ruble to a million. */
const RUB_KOPECKS_MIN = 100;
const RUB_KOPECKS_MAX = 100_000_000;

/** The size of a traffic package or a grant, in GiB. */
const TRAFFIC_GB_MIN = 1;
const TRAFFIC_GB_MAX = 102_400;

/** How long a package or a grant lasts when it runs for a number of days. */
const LIFETIME_DAYS_MIN = 1;
const LIFETIME_DAYS_MAX = 3650;
/** The days offered as one-tap choices beside that field. */
export const LIFETIME_DAYS_PRESETS = [7, 30, 90] as const;

/** A port clients connect to. */
const PORT_MIN = 1;
const PORT_MAX = 65_535;

/**
 * A port as typed, digits only; empty is `empty`, the form's own (0: none of its own, the
 * CDN's 443). null when it is no port: "0", "1e3", "-1" or "70000", which Number() takes.
 */
export function typedPort(text: string, empty: number): number | null {
  const s = text.trim();
  if (s === "") return empty;
  const n = Number(s);
  return /^\d{1,5}$/.test(s) && n >= PORT_MIN && n <= PORT_MAX ? n : null;
}

/** A number as people type it: the comma of "12,5" is a decimal point too. NaN when it is not one. */
export function parseDecimal(text: string): number {
  return Number(text.replace(",", "."));
}

/**
 * A sum as people type it ("199", "199,50", "1 500") in hundredths: kopecks of rubles, cents.
 * null when it is no sum: empty, a sign, an exponent ("1e3"), a hex number ("0x64") or more
 * than two decimals ("1,005"), all of which Number() takes, and rounding would hide the last.
 */
export function parseHundredths(text: string): number | null {
  const s = text.replace(/\s/g, "").replace(",", ".");
  return /^\d{1,9}(\.\d{1,2})?$/.test(s) ? Math.round(Number(s) * 100) : null;
}

/** A price in Stars and in kopecks as its two inputs hold it, the kopecks in rubles (parseHundredths reads them back): empty where there is none. */
export function priceInputs(p: { price_stars?: number | null; price_rub?: number | null } | null | undefined): { stars: string; rub: string } {
  return { stars: p?.price_stars != null ? String(p.price_stars) : "", rub: p?.price_rub != null ? String(p.price_rub / 100) : "" };
}

export const isStars = (n: number) => Number.isInteger(n) && n >= STARS_MIN && n <= STARS_MAX;
export const isKopecks = (n: number | null): n is number => n !== null && Number.isFinite(n) && n >= RUB_KOPECKS_MIN && n <= RUB_KOPECKS_MAX;
export const isTrafficGB = (gb: number) => Number.isFinite(gb) && gb >= TRAFFIC_GB_MIN && gb <= TRAFFIC_GB_MAX;
export const isLifetimeDays = (n: number) => Number.isInteger(n) && n >= LIFETIME_DAYS_MIN && n <= LIFETIME_DAYS_MAX;
