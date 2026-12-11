// A shop's purchase: the offer and term picked, the address typed and the payment, which the
// browser's own checkout makes (BrowserShop) or, in the Mini App, the panel.
import { useEffect, useState } from "react";
import { t } from "../i18n";
import { postJSON } from "./net";
import type { Provider, ShopField, ShopProps } from "./shop";
import { failText, offerChoice, orderOf, type PromoPreview } from "./shop-model";

/** What a purchase goes by: the shop's offers and how it pays, with Shop's defaults filled in. */
type PurchaseSetup = Pick<ShopProps, "offers" | "subRoot" | "initData" | "token" | "openInvoice" | "browserPay"> & { field: ShopField; promoCode: string };

/**
 * The purchase of a shop: the offer picked (the only one, when there is one), its term, the
 * address typed and the payment. What a payment came to (its refusal, the promo code's
 * discount, the page to open) goes once the offer, the term or the promo code changes.
 */
export function usePurchase(setup: PurchaseSetup) {
  const { offers, field, token, promoCode, browserPay } = setup;
  const [email, setEmail] = useState("");
  const [picked, setPicked] = useState<number | null>(offers.length === 1 ? offers[0]!.id : null);
  // The chosen term of a plan sold for several; the first until another is chosen.
  const [termDays, setTermDays] = useState<number | null>(null);
  const [busy, setBusy] = useState<Provider | null>(null);
  const outcome = usePaymentOutcome(picked, termDays, promoCode);
  useEffect(() => setTermDays(null), [picked]);
  const choice = offerChoice(offers, picked, termDays);
  const { offer, sold } = choice;
  const order = orderOf(field, offer, sold);
  const { setError } = outcome;

  const pay = async (provider: Provider, receiptEmail?: boolean) => {
    if (!offer) return;
    setBusy(provider);
    setError("");
    outcome.setReady(null);
    try {
      if (browserPay) {
        const code = await browserPay({ tariff_id: offer.id, term_days: sold?.days, provider, email: !token || receiptEmail ? email.trim() : "" });
        if (code) setError(code === "invalid_email" ? t("sub.webEmailError") : failText(field, code));
        return;
      }
      await payInTelegram(provider, setup, order, outcome);
    } catch {
      setError(t("sub.shopFail"));
    } finally {
      setBusy(null);
    }
  };

  const { error, promoPreview, opened, setOpened, ready } = outcome;
  return { ...choice, picked, setPicked, setTermDays, email, setEmail, busy, error, promoPreview, opened, setOpened, ready, pay };
}

/**
 * What a payment came to: its refusal, the promo code's discount, the Stars sheet opened or a
 * provider's page to open. The refusal, the discount and the page go once the offer, the term or
 * the promo code changes.
 */
function usePaymentOutcome(picked: number | null, termDays: number | null, promoCode: string) {
  const [error, setError] = useState("");
  const [promoPreview, setPromoPreview] = useState<PromoPreview | null>(null);
  const [opened, setOpened] = useState(false);
  // The payment page of a ruble provider, ready to open. Telegram opens a link only for a tap
  // it sees, and the requests that made this link took that tap, so the buyer taps again.
  const [ready, setReady] = useState<{ url: string; provider: Provider } | null>(null);
  useEffect(() => { setError(""); setPromoPreview(null); setReady(null); }, [picked, termDays, promoCode]);
  return { error, setError, promoPreview, setPromoPreview, opened, setOpened, ready, setReady };
}

/** In the Mini App the panel makes the payment, the promo code checked against the order first. */
async function payInTelegram(provider: Provider, setup: PurchaseSetup, order: ReturnType<typeof orderOf>, outcome: ReturnType<typeof usePaymentOutcome>) {
  const { field, subRoot, initData, token, promoCode, openInvoice } = setup;
  const { setError } = outcome;
  if (promoCode) {
    const preview = await postJSON<{ code: string } & PromoPreview>(subRoot + "/tg/promo", {
      init_data: initData,
      token,
      code: promoCode,
      ...order,
      provider,
      validate_only: true,
    });
    const result = preview.data;
    if (!preview.ok) {
      setError(failText(field, result.code ?? "promo_unavailable"));
      return;
    }
    if (result.discount != null && result.final_amount != null && result.currency) {
      outcome.setPromoPreview({ discount: result.discount, final_amount: result.final_amount, currency: result.currency });
    }
  }
  const r = await postJSON<{ url: string; code: string }>(subRoot + "/tg/pay", { init_data: initData, ...order, provider, token, promo_code: promoCode });
  const body = r.data;
  if (!r.ok || !body.url) {
    setError(failText(field, body.code ?? ""));
    return;
  }
  // A Stars link is https://t.me/$<slug>: Telegram opens its payment sheet for it.
  const slug = /^https:\/\/t\.me\/\$(.+)$/.exec(body.url)?.[1];
  if (provider === "stars" && slug) {
    openInvoice(slug);
    outcome.setOpened(true);
  } else outcome.setReady({ url: body.url, provider });
}

export type Purchase = ReturnType<typeof usePurchase>;
