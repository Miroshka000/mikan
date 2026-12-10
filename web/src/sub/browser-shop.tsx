import { useEffect, useEffectEvent, useState } from "react";
import { Button, Skeleton } from "../components/ui";
import { t, useLocale } from "../i18n";
import { safeHref } from "../lib/url";
import { checkoutRoot, hashAnchor, postJSON } from "./net";
import { Shop, type ShopData } from "./shop";
import { ENDED_STATUSES, remember, savedCheckout, settle, type Checkout } from "./browser-checkout";

type Result = { status: string; token?: string; url?: string; code?: string; retryable?: boolean; reference?: string };

// The renewal link of mikan's own apps opens the page at #shop: the shop is scrolled to once,
// when it first shows (its offers come after the page).
let shopScrolled = false;

function useScrollToShop(shown: boolean) {
  useEffect(() => {
    if (!shown || shopScrolled || hashAnchor !== "shop") return;
    const el = document.getElementById("shop");
    if (!el) return;
    shopScrolled = true;
    el.scrollIntoView({ block: "start" });
  }, [shown]);
}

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
          setResult({ status: "missing" });
          settle(checkoutRoot, checkout, { status: "missing" });
          return;
        }
        if (r.ok) {
          if (r.data.reference && checkout.reference !== r.data.reference) {
            if (!remember(checkoutRoot, { ...checkout, reference: r.data.reference }, "update")) setStorageFailed(true);
          }
          setPollFailed(false);
          setResult(r.data);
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

export function BrowserShop({ subToken = "", title, onRenewed }: { subToken?: string; title: string; onRenewed?: () => void }) {
  useLocale();
  const [checkout, setCheckout] = useState(() => savedCheckout(checkoutRoot, subToken, subToken ? null : new URLSearchParams(location.search).get("checkout")));
  // A new subscription's order the buyer stepped back from: kept, with a way back to it above
  // the tariffs, as its link may show nowhere but here.
  const [parked, setParked] = useState(false);
  const [result, setResult] = useState<Partial<Result>>({});
  const [data, setData] = useState<ShopData | null>();
  const [pollFailed, setPollFailed] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const [retryFailed, setRetryFailed] = useState(false);
  const [storageFailed, setStorageFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const ctl = new AbortController();
    postJSON<ShopData>(checkoutRoot + "/offers", { token: subToken }, ctl.signal)
      .then((response) => {
        if (!ctl.signal.aborted) setData(response.ok ? response.data as ShopData : null);
      })
      .catch(() => { if (!ctl.signal.aborted) setData(null); });
    return () => ctl.abort();
  }, [subToken, attempt]);

  useCheckoutStatus(checkout, parked || retrying, attempt, setResult, setPollFailed, setStorageFailed);

  // What renders a section below: an order under way, the offers, or the failure to read them.
  useScrollToShop(!!checkout || !!data?.offers.length || data === null || !subToken);

  const finished = result.status === "applied";
  const refresh = useEffectEvent(() => onRenewed?.());
  useEffect(() => {
    if (finished && checkout?.subToken === subToken) refresh();
  }, [finished, checkout, subToken]);

  const clear = () => {
    const cleared = !checkout || remember(checkoutRoot, checkout, "clear");
    if (!subToken && new URLSearchParams(location.search).has("checkout")) history.replaceState(null, "", checkoutRoot);
    setCheckout(cleared ? savedCheckout(checkoutRoot, subToken) : null);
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

  if (checkout && !parked) {
    const href = result.url && safeHref(result.url);
    const token = result.token || checkout.subToken;
    const sub = token ? checkoutRoot.slice(0, -"/shop".length) + "/" + encodeURIComponent(token) : "";
    const failed = ENDED_STATUSES.includes(result.status ?? "");
    const pending = !finished && !failed;
    const canRetry = result.retryable && checkout.order;
    const retry = async () => {
      setRetrying(true);
      setRetryFailed(false);
      try {
        const r = await openInvoice(checkout);
        if (r.ok) {
          if (!remember(checkoutRoot, { ...checkout, reference: r.data.reference }, "update")) setStorageFailed(true);
          setResult(r.data);
        }
        else setRetryFailed(true);
      } catch {
        setRetryFailed(true);
      } finally {
        setRetrying(false);
      }
    };
    return (
      <section id="shop" className="glass sub-card flex scroll-mt-4 flex-col gap-3 p-4" aria-label={title}>
        <h2 className="text-[15px] font-semibold">{title}</h2>
        <p className="text-sm text-[var(--ink-600)]" role="status">
          {t(finished ? "sub.webApplied" : canRetry ? "sub.webInvoiceMissing" : failed ? "sub.webEnded" : pollFailed ? "sub.webCheckFailed" : "sub.webPending")}
        </p>
        {pending && storageFailed ? <p className="text-sm">{t("sub.webStorageUnavailable")}</p> : null}
        {pending && href ? <a className="btn btn-primary" href={href} target={storageFailed ? "_blank" : undefined} rel={storageFailed ? "noopener noreferrer" : undefined}>{t("sub.shopGo")}</a> : null}
        {finished && sub ? <a className="btn btn-primary" href={sub}>{t("sub.webOpenLink")}</a> : null}
        {finished && !sub ? <p className="text-sm">{t("sub.webLinkUnavailable")}</p> : null}
        {canRetry ? <Button disabled={retrying} onClick={() => void retry()}>{t("sub.webRetryInvoice")}</Button> : null}
        {canRetry && retryFailed ? <p role="alert" className="text-sm">{t("sub.shopFail")}</p> : null}
        {pending && !canRetry ? <Button variant="ghost" onClick={() => setAttempt((n) => n + 1)}>{t("sub.shopRefresh")}</Button> : null}
        {/* A renewal the buyer changed their mind about goes back to the tariffs: its invoice,
            if paid after all, still renews the subscription. A new subscription's order is set
            aside, not dropped (parked), as its link may show nowhere but here. */}
        {pending && !canRetry && checkout.subToken ? <Button variant="ghost" onClick={clear}>{t("sub.webBack")}</Button> : null}
        {pending && !canRetry && !checkout.subToken ? <Button variant="ghost" onClick={park}>{t("sub.webOtherPlan")}</Button> : null}
        {!pending || canRetry ? <Button variant="ghost" disabled={retrying} onClick={clear}>{t(finished || canRetry ? "sub.webBack" : "common.retry")}</Button> : null}
      </section>
    );
  }

  const resume = checkout ? (
    <div className="glass sub-card mb-3 flex flex-wrap items-center gap-3 p-4">
      <p className="min-w-0 flex-1 text-sm" role="status">{t("sub.webParked")}</p>
      <Button size="sm" onClick={() => setParked(false)}>{t("sub.webResume")}</Button>
    </div>
  ) : null;

  if (!data?.offers.length) {
    if (subToken && data !== null) return null;
    return (
      <section id="shop" className="glass sub-card scroll-mt-4 p-4" aria-label={title}>
        <h1 className="mb-2 text-[15px] font-semibold">{title}</h1>
        {resume}
        {data === undefined ? <Skeleton className="h-8" /> : <p role="status">{t(data ? "sub.webOff" : "sub.shopFail")}</p>}
        {data === null ? <Button variant="ghost" onClick={() => setAttempt((n) => n + 1)}>{t("common.retry")}</Button> : null}
      </section>
    );
  }

  return (
    <div id="shop" className="scroll-mt-4">
      {resume}
      <Shop data={data} offers={data.offers} subRoot="" initData="" token={subToken} title={title}
        openInvoice={() => undefined} openLink={() => undefined} onRefresh={() => undefined}
        browserPay={async ({ email, ...order }) => {
          const current = { key: newKey(), subToken, order };
          // Save before opening the invoice so a reload or a provider redirect can resume. A
          // parked order stays saved beside it, found again by its provider's return.
          setStorageFailed(!remember(checkoutRoot, current));
          try {
            const r = await openInvoice(current, email);
            if (!r.ok) {
              if (r.status >= 500 || r.status === 429 || r.data.code === "invoice_in_progress") {
                setParked(false);
                setCheckout(current);
              } else remember(checkoutRoot, current, "clear");
              return r.data.code ?? "invoice_failed";
            }
            const saved = { ...current, reference: r.data.reference };
            if (!remember(checkoutRoot, saved, "update")) setStorageFailed(true);
            setParked(false);
            setCheckout(saved);
            setResult(r.data);
          } catch {
            setParked(false);
            setCheckout(current);
            return "invoice_failed";
          }
          return undefined;
        }}
      />
    </div>
  );
}
