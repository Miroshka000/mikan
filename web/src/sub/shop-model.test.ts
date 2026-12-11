import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { rubles } from "../lib/format";
import type { Offer, ShopData, Term } from "./shop";
import { failText, offerChoice, orderOf, payMethods } from "./shop-model";

const month: Term = { days: 30, label: "30 days", description: "", stars: 150, rub: 19900 };
const quarter: Term = { days: 90, label: "3 months", description: "", stars: 400, rub: 49900 };
const plain: Offer = { id: 1, name: "Basic", description: "", stars: 100, rub: 9900 };
const oneTerm: Offer = { id: 2, name: "Quarter", description: "", stars: 120, rub: 12900, terms: [quarter] };
const twoTerms: Offer = { id: 3, name: "Flexible", description: "", stars: 150, rub: 19900, terms: [month, quarter] };
const offers = [plain, oneTerm, twoTerms];

describe("offerChoice", () => {
  it("has nothing to pay for until an offer of the list is picked", () => {
    for (const picked of [null, 99]) {
      const choice = offerChoice(offers, picked, 30);
      expect(choice.offer).toBeUndefined();
      expect(choice.terms).toBeNull();
      expect(choice.term).toBeNull();
      expect(choice.price).toBeUndefined();
      expect(choice.sold).toBeUndefined();
    }
  });

  it("pays an offer without terms at its own prices and names no term", () => {
    const choice = offerChoice(offers, 1, null);
    expect(choice.offer).toBe(plain);
    expect(choice.terms).toBeNull();
    expect(choice.term).toBeNull();
    expect(choice.price).toBe(plain);
    expect(choice.sold).toBeUndefined();
  });

  it("gives no choice of a single term, pays the offer's prices and still names the term", () => {
    const choice = offerChoice(offers, 2, 90);
    expect(choice.terms).toBeNull();
    expect(choice.term).toBeNull();
    expect(choice.price).toBe(oneTerm);
    expect(choice.sold).toBe(quarter);
  });

  it("takes the first of several terms until another is chosen, and pays the term's prices", () => {
    const first = offerChoice(offers, 3, null);
    expect(first.terms).toBe(twoTerms.terms);
    expect(first.term).toBe(month);
    expect(first.price).toBe(month);
    expect(first.sold).toBe(month);
    const chosen = offerChoice(offers, 3, 90);
    expect(chosen.term).toBe(quarter);
    expect(chosen.price).toBe(quarter);
    expect(chosen.sold).toBe(quarter);
  });

  it("falls back to the first term for days the offer is not sold for", () => {
    expect(offerChoice(offers, 3, 7).term).toBe(month);
  });
});

describe("orderOf", () => {
  it("names the trial and one more device by themselves, whatever is picked", () => {
    expect(orderOf("trial", twoTerms, month)).toStrictEqual({ trial: true });
    expect(orderOf("device", plain, undefined)).toStrictEqual({ device: true });
  });

  it("names a plan or a package by its field, with the days of the term sold", () => {
    expect(orderOf("tariff_id", twoTerms, quarter)).toStrictEqual({ tariff_id: 3, term_days: 90 });
    expect(orderOf("package_id", oneTerm, quarter)).toStrictEqual({ package_id: 2, term_days: 90 });
  });

  it("sends no days without a term sold, and no id while nothing is picked", () => {
    expect(orderOf("package_id", plain, undefined)).toStrictEqual({ package_id: 1 });
    expect(orderOf("tariff_id", undefined, undefined)).toStrictEqual({ tariff_id: undefined });
  });
});

describe("failText", () => {
  it("says a package or a device is off sale in its own words, a plan or the trial in the plan's", () => {
    expect(failText("package_id", "not_for_sale")).toBe(t("sub.packageNotForSale"));
    expect(failText("device", "not_for_sale")).toBe(t("sub.deviceNotForSale"));
    expect(failText("tariff_id", "not_for_sale")).toBe(t("sub.shopNotForSale"));
    expect(failText("trial", "not_for_sale")).toBe(t("sub.shopNotForSale"));
    expect(t("sub.packageNotForSale")).not.toBe(t("sub.shopNotForSale"));
  });

  it("names the other refusals it knows, whatever is sold", () => {
    expect(failText("package_id", "shop_closed")).toBe(t("sub.shopClosed"));
    expect(failText("device", "too_many_invoices")).toBe(t("sub.shopTooMany"));
    expect(failText("tariff_id", "too_many_subs")).toBe(t("sub.shopTooManySubs"));
    expect(failText("tariff_id", "promo_unavailable")).toBe(t("sub.promoUnavailable"));
    expect(failText("tariff_id", "promo_method")).toBe(t("sub.promoMethod"));
    expect(failText("tariff_id", "promo_try_later")).toBe(t("sub.promoTryLater"));
    expect(failText("trial", "trial_used")).toBe(t("sub.trialUsed"));
    expect(failText("trial", "trial_off")).toBe(t("sub.trialOff"));
  });

  it("gives the payment's failure for a code it does not know, or none", () => {
    expect(failText("tariff_id", "")).toBe(t("sub.shopFail"));
    expect(failText("device", "invalid_email")).toBe(t("sub.shopFail"));
  });
});

describe("payMethods", () => {
  const shop = (addons?: ShopData["addons"], stars = true) => ({ providers: { stars }, addons });
  const addons: NonNullable<ShopData["addons"]> = [
    { provider: "addon:platega", name: "Platega", receipt_email: true },
    { provider: "addon:cryptobot", name: "CryptoBot" },
    { provider: "addon:antilopay", name: "Antilopay" },
    { provider: "addon:yookassa", name: "YooKassa", receipt_email: true },
  ];

  it("offers Stars at the Stars price only where the shop takes them", () => {
    expect(payMethods(shop(), { stars: 150 })).toStrictEqual([{ id: "stars", label: t("sub.shopStars"), price: "⭐ 150" }]);
    expect(payMethods(shop(undefined, false), { stars: 150 })).toStrictEqual([]);
  });

  it("offers the ruble adapters after Stars, YooKassa and CryptoBot first in the words buyers know", () => {
    const rub = rubles(19900);
    expect(payMethods(shop(addons), { stars: 150, rub: 19900 })).toStrictEqual([
      { id: "stars", label: t("sub.shopStars"), price: "⭐ 150" },
      { id: "addon:yookassa", label: t("sub.shopCard"), price: rub, receiptEmail: true },
      { id: "addon:cryptobot", label: t("sub.shopCrypto"), price: rub, receiptEmail: undefined },
      { id: "addon:antilopay", label: "Antilopay", price: rub, receiptEmail: undefined },
      { id: "addon:platega", label: "Platega", price: rub, receiptEmail: true },
    ]);
  });

  it("leaves the shop's list of adapters in its order", () => {
    payMethods(shop(addons), { rub: 19900 });
    expect(addons.map((a) => a.provider)).toEqual(["addon:platega", "addon:cryptobot", "addon:antilopay", "addon:yookassa"]);
  });

  it("offers no ruble way without a ruble price or without adapters", () => {
    expect(payMethods(shop(addons), { stars: 150 }).map((m) => m.id)).toEqual(["stars"]);
    expect(payMethods(shop(), { rub: 19900 })).toStrictEqual([]);
  });

  it("offers nothing without a price, or for prices of 0", () => {
    expect(payMethods(shop(addons), undefined)).toStrictEqual([]);
    expect(payMethods(shop(addons), { stars: 0, rub: 0 })).toStrictEqual([]);
  });
});
