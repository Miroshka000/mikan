import { useEffect, useEffectEvent, useState } from "react";
import { Button, Skeleton } from "../components/ui";
import { t, useLocale } from "../i18n";
import { checkoutRoot, hashAnchor } from "./net";
import { Shop, type ShopData } from "./shop";
import type { Checkout } from "./browser-checkout";
import { orderView, type OrderView } from "./browser-shop-model";
import { useCheckout, useShopOffers, type CheckoutState } from "./browser-shop-state";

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

export function BrowserShop({ subToken = "", title, onRenewed }: { subToken?: string; title: string; onRenewed?: () => void }) {
  useLocale();
  const [attempt, setAttempt] = useState(0);
  const data = useShopOffers(subToken, attempt);
  const order = useCheckout(subToken, attempt);
  const { checkout, parked, finished } = order;

  // What renders a section below: an order under way, the offers, or the failure to read them.
  useScrollToShop(!!checkout || !!data?.offers.length || data === null || !subToken);

  const refresh = useEffectEvent(() => onRenewed?.());
  useEffect(() => {
    if (finished && checkout?.subToken === subToken) refresh();
  }, [finished, checkout, subToken]);
  const askAgain = () => setAttempt((n) => n + 1);

  if (checkout && !parked) {
    return (
      <section id="shop" className="glass sub-card flex scroll-mt-4 flex-col gap-3 p-4" aria-label={title}>
        <h2 className="text-[15px] font-semibold">{title}</h2>
        <OrderUnderWay checkout={checkout} order={order} onRefresh={askAgain} />
      </section>
    );
  }

  const resume = checkout ? (
    <div className="glass sub-card mb-3 flex flex-wrap items-center gap-3 p-4">
      <p className="min-w-0 flex-1 text-sm" role="status">{t("sub.webParked")}</p>
      <Button size="sm" onClick={order.unpark}>{t("sub.webResume")}</Button>
    </div>
  ) : null;

  if (!data?.offers.length) {
    if (subToken && data !== null) return null;
    return (
      <section id="shop" className="glass sub-card scroll-mt-4 p-4" aria-label={title}>
        <h1 className="mb-2 text-[15px] font-semibold">{title}</h1>
        {resume}
        <NoOffers data={data} onRetry={askAgain} />
      </section>
    );
  }

  return (
    <div id="shop" className="scroll-mt-4">
      {resume}
      <Shop data={data} offers={data.offers} subRoot="" initData="" token={subToken} title={title}
        openInvoice={() => undefined} openLink={() => undefined} onRefresh={() => undefined}
        browserPay={order.buy}
      />
    </div>
  );
}

/**
 * The order under way: how it stands, its payment page while it is pending, the link of the
 * subscription once applied, and its invoice asked for again where it never opened.
 */
function OrderUnderWay({ checkout, order, onRefresh }: { checkout: Checkout; order: CheckoutState; onRefresh: () => void }) {
  const view = orderView(checkoutRoot, checkout, order);
  const { href, sub, pending, canRetry } = view;
  const { finished, storageFailed, retrying, retryFailed } = order;
  return (
    <>
      <p className="text-sm text-[var(--ink-600)]" role="status">
        {t(view.statusKey)}
      </p>
      {pending && storageFailed ? <p className="text-sm">{t("sub.webStorageUnavailable")}</p> : null}
      {pending && href ? <a className="btn btn-primary" href={href} target={storageFailed ? "_blank" : undefined} rel={storageFailed ? "noopener noreferrer" : undefined}>{t("sub.shopGo")}</a> : null}
      {finished && sub ? <a className="btn btn-primary" href={sub}>{t("sub.webOpenLink")}</a> : null}
      {finished && !sub ? <p className="text-sm">{t("sub.webLinkUnavailable")}</p> : null}
      {canRetry ? <Button disabled={retrying} onClick={() => void order.retry(checkout)}>{t("sub.webRetryInvoice")}</Button> : null}
      {canRetry && retryFailed ? <p role="alert" className="text-sm">{t("sub.shopFail")}</p> : null}
      <OrderButtons checkout={checkout} order={order} view={view} onRefresh={onRefresh} />
    </>
  );
}

/** The buttons under the order: a refresh while it is pending, and the ways back to the tariffs. */
function OrderButtons({ checkout, order, view, onRefresh }: { checkout: Checkout; order: CheckoutState; view: OrderView; onRefresh: () => void }) {
  const { pending, canRetry } = view;
  const { finished, retrying, clear, park } = order;
  return (
    <>
      {pending && !canRetry ? <Button variant="ghost" onClick={onRefresh}>{t("sub.shopRefresh")}</Button> : null}
      {/* A renewal the buyer changed their mind about goes back to the tariffs: its invoice,
          if paid after all, still renews the subscription. A new subscription's order is set
          aside, not dropped (parked), as its link may show nowhere but here. */}
      {pending && !canRetry && checkout.subToken ? <Button variant="ghost" onClick={clear}>{t("sub.webBack")}</Button> : null}
      {pending && !canRetry && !checkout.subToken ? <Button variant="ghost" onClick={park}>{t("sub.webOtherPlan")}</Button> : null}
      {!pending || canRetry ? <Button variant="ghost" disabled={retrying} onClick={clear}>{t(finished || canRetry ? "sub.webBack" : "common.retry")}</Button> : null}
    </>
  );
}

/** The shop without offers: a skeleton while they load, that none is on sale, or that they cannot be read, with a retry. */
function NoOffers({ data, onRetry }: { data: ShopData | null | undefined; onRetry: () => void }) {
  return (
    <>
      {data === undefined ? <Skeleton className="h-8" /> : <p role="status">{t(data ? "sub.webOff" : "sub.shopFail")}</p>}
      {data === null ? <Button variant="ghost" onClick={onRetry}>{t("common.retry")}</Button> : null}
    </>
  );
}
