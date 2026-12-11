// What a shop's choices come to: the offer and term picked, what a payment request names, the
// ways to pay for it and the words for a refused payment.
import { t, type Key } from "../i18n";
import { rubles } from "../lib/format";
import type { Offer, Provider, ShopData, ShopField, Term } from "./shop";

// YooKassa and CryptoBot keep the words buyers knew them by, and come first.
const KNOWN: Record<string, Key> = { "addon:yookassa": "sub.shopCard", "addon:cryptobot": "sub.shopCrypto" };
const rank = (p: string) => (p === "addon:yookassa" ? 0 : p === "addon:cryptobot" ? 1 : 2);

const FAIL: Record<string, Key> = {
  shop_closed: "sub.shopClosed",
  not_for_sale: "sub.shopNotForSale",
  too_many_invoices: "sub.shopTooMany",
  too_many_subs: "sub.shopTooManySubs",
  promo_unavailable: "sub.promoUnavailable",
  promo_method: "sub.promoMethod",
  promo_try_later: "sub.promoTryLater",
  trial_used: "sub.trialUsed",
  trial_off: "sub.trialOff",
};

/** The discount the panel found for the promo code: what it takes off and the total, in the payment's currency. */
export type PromoPreview = { discount: number; final_amount: number; currency: string };

/** A way to pay: its provider, its name for the buyer and the price it takes; receiptEmail: it mails a receipt. */
export type PayMethod = { id: Provider; label: string; price?: string; receiptEmail?: boolean };

/**
 * The buyer's choice: the offer picked, its terms when it is sold for several and the term
 * chosen of them (the first until another is), what is paid for and the term sold.
 */
export function offerChoice(offers: Offer[], picked: number | null, termDays: number | null) {
  const offer = offers.find((o) => o.id === picked);
  const terms = offer?.terms && offer.terms.length > 1 ? offer.terms : null;
  const term = terms ? (terms.find((x) => x.days === termDays) ?? terms[0]!) : null;
  // What is paid for: the chosen term's prices, or the offer's own.
  const price = term ?? offer;
  // A single term the providers take now is named too: it may not be the plan's first,
  // which a request without days is for.
  const sold = term ?? offer?.terms?.[0];
  return { offer, terms, term, price, sold };
}

/** What a payment request names: the trial, a device, or the offer by field with the days of the term sold. */
export function orderOf(field: ShopField, offer: Offer | undefined, sold: Term | undefined) {
  return field === "trial" ? { trial: true } : field === "device" ? { device: true } : { [field]: offer?.id, ...(sold ? { term_days: sold.days } : {}) };
}

/** The words for a payment refused with code; a package or a device off sale has its own. */
export function failText(field: ShopField, code: string): string {
  return field === "package_id" && code === "not_for_sale" ? t("sub.packageNotForSale") : field === "device" && code === "not_for_sale" ? t("sub.deviceNotForSale") : t(FAIL[code] ?? "sub.shopFail");
}

/** The ways to pay price: Stars where the shop takes them, then the marketplace's ruble adapters. */
export function payMethods(data: Pick<ShopData, "providers" | "addons">, price: Pick<Offer, "stars" | "rub"> | undefined): PayMethod[] {
  const methods: PayMethod[] = [];
  if (price?.stars && data.providers.stars) methods.push({ id: "stars", label: t("sub.shopStars"), price: `⭐ ${price.stars}` });
  if (price?.rub) {
    const adapters = [...(data.addons ?? [])].sort((a, b) => rank(a.provider) - rank(b.provider) || a.provider.localeCompare(b.provider));
    for (const a of adapters) methods.push({ id: a.provider, label: KNOWN[a.provider] ? t(KNOWN[a.provider]!) : a.name, price: rubles(price.rub), receiptEmail: a.receipt_email });
  }
  return methods;
}
