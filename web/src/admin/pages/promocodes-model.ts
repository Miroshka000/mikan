// A promo code's form without its screen: the draft its fields hold, the sums in the payment's
// smallest unit, what the form refuses before it sends, which refusals show under its fields and
// what Save hands over. Pure, so the tests run in node.
import type { PromoCode } from "../../api/hooks";
import { t } from "../../i18n";
import { GiB } from "../../lib/format";
import { parseHundredths } from "../../lib/validate";

/** What Save hands over: the code without what only the panel sets. */
export type PromoSave = Omit<PromoCode, "created_at" | "created_by">;

/** The form as its fields hold it: the value, the sums, the dates and the total limit as typed. */
export type PromoDraft = Omit<PromoCode, "created_at" | "created_by" | "value" | "min_order" | "max_discount" | "max_uses" | "starts_at" | "ends_at"> & {
  starts_at: string; ends_at: string; max_uses: string | number | undefined; value: string | number; min_order: string | number; max_discount: string | number;
};

export type PromoSums = Record<"value" | "min_order" | "max_discount", number | null>;

/** A discount at payment, in percent or a fixed sum, rather than a bonus of days or traffic. */
export function isDiscount(type: PromoCode["type"]): boolean {
  return type === "percent" || type === "fixed";
}

/** The fields of the limits, folded under «Ограничения»: an error in one of them opens the fold. */
export const LIMIT_FIELDS = ["starts_at", "ends_at", "max_uses", "per_user_limit", "min_order", "max_discount", "discount_ttl", "tariff_ids", "first_purchase_only", "new_users_only", "description"];

/**
 * The keys of the refusals the promo code's form shows under its fields (body.<field> of the
 * panel's fieldErr); the others go over the form. The currency, the sums and the lifetime of a
 * discount show for a discount only, the group for a traffic bonus only.
 */
export function promoErrorPaths(type: PromoCode["type"], currency: string): string[] {
  const discount = isDiscount(type);
  return [
    "code",
    "type",
    "value",
    "name",
    ...LIMIT_FIELDS.filter((k) => (k === "min_order" || k === "max_discount" ? discount && !!currency : k === "discount_ttl" ? discount : true)),
    ...(discount ? ["currency"] : []),
    ...(type === "traffic" ? ["pool_id"] : []),
  ];
}

// Sums are kept in the payment's smallest unit (kopecks, Stars); the form shows rubles.
function fromUnits(n: number, currency: string) {
  return currency === "RUB" ? n / 100 : n;
}

/** A sum as typed, in the payment's smallest unit: empty is 0, null is no sum (rubles to two decimals, Stars whole). */
function toUnits(v: string | number, currency: string): number | null {
  const text = String(v).trim();
  if (!text) return 0;
  if (currency === "RUB") return parseHundredths(text);
  return /^\d{1,9}$/.test(text) ? Number(text) : null;
}

/** The form's sums in the payment's smallest unit; null where the text is no sum. */
export function sumsOf(p: PromoDraft): PromoSums {
  return {
    value: p.type === "fixed" ? toUnits(p.value, p.currency) : 0,
    // Sums mean nothing without a currency: a code for any currency has none.
    min_order: p.currency ? toUnits(p.min_order, p.currency) : 0,
    max_discount: p.currency ? toUnits(p.max_discount, p.currency) : 0,
  };
}

function dateInput(value?: string) {
  if (!value) return "";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** A filled date field that is not a date in four digits: saving it would drop it silently. */
function badDate(value: string) {
  if (!value) return false;
  const d = new Date(value);
  return Number.isNaN(d.getTime()) || d.getFullYear() > 9999;
}

/** The draft of a code as the form shows it: traffic in GiB, a fixed discount and the sums in rubles or Stars, the dates in local time to the minute. */
export function draftOf(value: PromoCode): PromoDraft {
  return {
    ...value,
    value: value.type === "traffic" ? value.value / GiB : value.type === "fixed" ? fromUnits(value.value, value.currency) : value.value,
    min_order: fromUnits(value.min_order, value.currency),
    max_discount: fromUnits(value.max_discount, value.currency),
    starts_at: dateInput(value.starts_at),
    ends_at: dateInput(value.ends_at),
    max_uses: value.max_uses,
    tariff_ids: [...value.tariff_ids],
  };
}

/** What the form refuses itself before it sends, by field: a date not in four digits, a sum that is no sum. */
export function draftErrors(p: PromoDraft, sums: PromoSums): Record<string, string> {
  return {
    ...(badDate(p.starts_at) ? { starts_at: t("promocodes.badDate") } : {}),
    ...(badDate(p.ends_at) ? { ends_at: t("promocodes.badDate") } : {}),
    ...Object.fromEntries(Object.entries(sums).flatMap(([k, n]) => (n === null ? [[k, t("promocodes.badSum")]] : []))),
  };
}

/** What Save hands over of draft `p`, `sums` being sumsOf(p): traffic in bytes, the sums in the payment's smallest unit, the counts as numbers, no empty date. */
export function promoOf(p: PromoDraft, sums: PromoSums): PromoSave {
  return {
    ...p,
    value: p.type === "traffic" ? Math.round(Number(p.value) * GiB) : p.type === "fixed" ? (sums.value ?? 0) : Number(p.value),
    per_user_limit: Number(p.per_user_limit),
    discount_ttl: Number(p.discount_ttl),
    min_order: sums.min_order ?? 0,
    max_discount: sums.max_discount ?? 0,
    max_uses: p.max_uses ? Number(p.max_uses) : undefined,
    tariff_ids: p.tariff_ids,
    starts_at: p.starts_at || undefined,
    ends_at: p.ends_at || undefined,
  };
}
