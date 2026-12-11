// The web shop's state: the offers on sale, and the order under way with the panel's answers
// about it, which this browser keeps (browser-checkout.ts) for a reload or a provider's return.
import { useEffect, useState } from "react";
import { asideWith, backFrom, remember, savedCheckout, settle, type Checkout } from "./browser-checkout";
import type { Result } from "./browser-shop-model";
import { checkoutRoot, postJSON } from "./net";
import type { BrowserPay, ShopData } from "./shop";

function newKey() {
  return Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) => b.toString(16).padStart(2, "0")).join("");
}

function openInvoice(checkout: Checkout, email?: string) {
  return postJSON<Result>(checkoutRoot + "/pay", {
    ...checkout.order, email, token: checkout.subToken, checkout_key: checkout.key,
  });
}

/**
 * Asks the panel how checkout stands every 4 s while it is pending or paid, and saves the
 * reference it gets; off is an order parked or retried, which is not asked about meanwhile.
 */
function useCheckoutStatus(
  checkout: Checkout | null, off: boolean, attempt: number,
  setResult: (r: Partial<Result>) => void, setPollFailed: (failed: boolean) => void, setStorageFailed: (failed: boolean) => void,
) {
  useEffect(() => {
    if (!checkout || off) return;
    const ctl = new AbortController();
    let timer: number | undefined;
    let missing = 0;
    const poll = async () => {
      try {
        const r = await postJSON<Result>(checkoutRoot + "/status", { checkout_key: checkout.key }, ctl.signal);
        if (ctl.signal.aborted) return;
        if (r.status === 404 && ++missing >= 3) {
          setResult({ status: "missing", forKey: checkout.key });
          settle(checkoutRoot, checkout, { status: "missing" });
          return;
        }
        if (r.ok) {
          if (r.data.reference && checkout.reference !== r.data.reference) {
            if (!remember(checkoutRoot, { ...checkout, reference: r.data.reference }, "update")) setStorageFailed(true);
          }
          setPollFailed(false);
          setResult({ ...r.data, forKey: checkout.key });
          // The card shows the outcome until «Назад»; the browser keeps it only while it is of use.
          settle(checkoutRoot, checkout, r.data);
          if (r.data.status !== "pending" && r.data.status !== "paid") return;
        } else if (r.status !== 404) setPollFailed(true);
      } catch {
        if (ctl.signal.aborted) return;
        setPollFailed(true);
      }
      timer = window.setTimeout(poll, 4_000);
    };
    void poll();
    return () => { ctl.abort(); window.clearTimeout(timer); };
  }, [checkout, off, attempt, setResult, setPollFailed, setStorageFailed]);
}

/** The web shop's offers for subToken, read again on each attempt: undefined until they come, null when they cannot be read. */
export function useShopOffers(subToken: string, attempt: number) {
  const [data, setData] = useState<ShopData | null>();
  useEffect(() => {
    const ctl = new AbortController();
    postJSON<ShopData>(checkoutRoot + "/offers", { token: subToken }, ctl.signal)
      .then((response) => {
        if (!ctl.signal.aborted) setData(response.ok ? response.data as ShopData : null);
      })
      .catch(() => { if (!ctl.signal.aborted) setData(null); });
    return () => ctl.abort();
  }, [subToken, attempt]);
  return data;
}

/**
 * The order the web shop shows: the one this browser saved (for a new subscription, the one a
 * provider's return names) or one started here, with the panel's answers about it
 * (useCheckoutStatus), and the ways it is parked, cleared, retried or replaced by a purchase.
 */
export function useCheckout(subToken: string, attempt: number) {
  const [checkout, setCheckout] = useState(() => savedCheckout(checkoutRoot, subToken, subToken ? null : new URLSearchParams(location.search).get("checkout")));
  // A new subscription's order the buyer stepped back from: kept, with a way back to it above
  // the tariffs, as its link may show nowhere but here.
  const [parked, setParked] = useState(false);
  // Orders that gave way to another, which the browser may not have saved (asideWith).
  const [aside, setAside] = useState<Checkout[]>([]);
  const [result, setResult] = useState<Partial<Result>>({});
  const [pollFailed, setPollFailed] = useState(false);
  const [storageFailed, setStorageFailed] = useState(false);
  const { retrying, retryFailed, setRetryFailed, retry } = useRetry(setResult, setStorageFailed);

  useCheckoutStatus(checkout, parked || retrying, attempt, setResult, setPollFailed, setStorageFailed);

  // An answer about another order (one switched while its poll answered) never shows here.
  const shown: Partial<Result> = checkout && result.forKey === checkout.key ? result : {};

  const clear = () => {
    const cleared = !checkout || remember(checkoutRoot, checkout, "clear");
    if (!subToken && new URLSearchParams(location.search).has("checkout")) history.replaceState(null, "", checkoutRoot);
    const next = backFrom(aside, checkout, cleared ? savedCheckout(checkoutRoot, subToken) : null);
    setAside(next.aside);
    setCheckout(next.back);
    setParked(false);
    setResult({});
    setPollFailed(false);
    setRetryFailed(false);
    setStorageFailed(false);
  };

  // Stepping back from a new subscription's order: its last answer goes with it (the poll asks
  // again on the way back), so a purchase started meanwhile shows only its own.
  const park = () => {
    setParked(true);
    setResult({});
    setPollFailed(false);
  };

  // A purchase started from the tariffs becomes the order shown, with answer as its own; the
  // order it replaces waits aside.
  const take = (next: Checkout, answer: Partial<Result> = {}) => {
    setAside((a) => asideWith(a, checkout, next));
    setParked(false);
    setCheckout(next);
    setResult({ ...answer, forKey: next.key });
    setPollFailed(false);
  };

  const unpark = () => setParked(false);
  const buy = purchase(subToken, take, setStorageFailed);
  return { checkout, parked, shown, finished: shown.status === "applied", pollFailed, storageFailed, retrying, retryFailed, clear, park, unpark, retry, buy };
}

/** The invoice of an order opened again: whether that is under way and whether it failed; its answer shows as the order's own. */
function useRetry(setResult: (r: Partial<Result>) => void, setStorageFailed: (failed: boolean) => void) {
  const [retrying, setRetrying] = useState(false);
  const [retryFailed, setRetryFailed] = useState(false);
  const retry = async (current: Checkout) => {
    setRetrying(true);
    setRetryFailed(false);
    try {
      const r = await openInvoice(current);
      if (r.ok) {
        if (!remember(checkoutRoot, { ...current, reference: r.data.reference }, "update")) setStorageFailed(true);
        setResult({ ...r.data, forKey: current.key });
      }
      else setRetryFailed(true);
    } catch {
      setRetryFailed(true);
    } finally {
      setRetrying(false);
    }
  };
  return { retrying, retryFailed, setRetryFailed, retry };
}

/** A purchase of subToken's: the order is saved, its invoice opened, and it becomes the order shown (take) unless the panel turned it down. */
function purchase(subToken: string, take: (next: Checkout, answer?: Partial<Result>) => void, setStorageFailed: (failed: boolean) => void): BrowserPay {
  return async ({ email, ...order }) => {
    const current = { key: newKey(), subToken, order };
    // Save before opening the invoice so a reload or a provider redirect can resume. A
    // parked order stays saved beside it, found again by its provider's return.
    setStorageFailed(!remember(checkoutRoot, current));
    try {
      const r = await openInvoice(current, email);
      if (!r.ok) {
        if (r.status >= 500 || r.status === 429 || r.data.code === "invoice_in_progress") take(current);
        else remember(checkoutRoot, current, "clear");
        return r.data.code ?? "invoice_failed";
      }
      const saved = { ...current, reference: r.data.reference };
      if (!remember(checkoutRoot, saved, "update")) setStorageFailed(true);
      take(saved, r.data);
    } catch {
      take(current);
      return "invoice_failed";
    }
    return undefined;
  };
}

export type CheckoutState = ReturnType<typeof useCheckout>;
