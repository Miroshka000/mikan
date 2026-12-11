// The Mini App's shops: the plans, the priced trial and the free plan of the account, and the
// traffic packages and one more device of the subscription on screen. Payments go through
// Telegram's bridge; a purchase reloads what the page shows.
import { Fragment, type ReactNode } from "react";
import { t } from "../i18n";
import type { NewAccountOffers } from "./block-visibility";
import { buyTargets } from "./main-model";
import { initData, openOutside, subRoot, tgEvent, tgMode } from "./net";
import { FreePlan, Shop, type ShopData } from "./shop";

/** The section of the traffic packages: the traffic block's "buy more" moves to it. */
const PACKAGES_ID = "sub-packages";

/**
 * What the Mini App's shops sell and how they pay: the account's offers (shop), those of the
 * subscription on screen (subShop, none while those that came are another's), its token, the
 * promo code a payment goes with ("" none) and what a purchase reloads.
 */
export type Sale = { shop: ShopData | null; subShop: ShopData | null; token: string; promoCode: string; onRefresh: () => void };

const openInvoice = (slug: string) => tgEvent("web_app_open_invoice", { slug });

/** The plans on sale for a new subscription (token "") or to renew the one of token; none while there are none. */
function PlansShop({ sale, token, title }: { sale: Sale; token: string; title: string }) {
  const { shop } = sale;
  return shop && shop.offers.length > 0 ? (
    <Shop
      data={shop}
      offers={shop.offers}
      subRoot={subRoot}
      initData={initData}
      token={token}
      title={title}
      openInvoice={openInvoice}
      openLink={openOutside}
      onRefresh={sale.onRefresh}
      promoCode={sale.promoCode}
    />
  ) : null;
}

/** Traffic packages are for the subscription on screen. */
function PackagesShop({ sale }: { sale: Sale }) {
  const { subShop, token } = sale;
  return subShop?.packages?.length ? (
    <div id={PACKAGES_ID} className="scroll-mt-4">
      <Shop
        key={token}
        data={subShop}
        offers={subShop.packages}
        field="package_id"
        pick={t("sub.packagesPick")}
        subRoot={subRoot}
        initData={initData}
        token={token}
        title={t("sub.packages")}
        openInvoice={openInvoice}
        openLink={openOutside}
        onRefresh={sale.onRefresh}
        promoCode={sale.promoCode}
      />
    </div>
  ) : null;
}

/** One more device, for the subscription on screen. */
function DeviceShop({ sale }: { sale: Sale }) {
  const { subShop, token } = sale;
  return subShop?.device ? (
    <Shop
      key={"device-" + token}
      data={subShop}
      offers={[subShop.device]}
      field="device"
      pick={t("sub.devicePick")}
      subRoot={subRoot}
      initData={initData}
      token={token}
      title={t("sub.device")}
      openInvoice={openInvoice}
      openLink={openOutside}
      onRefresh={sale.onRefresh}
    />
  ) : null;
}

/** The priced trial comes first in the shop of an account without a subscription; plans after it. */
function TrialShop({ sale }: { sale: Sale }) {
  const { shop } = sale;
  return shop?.trial ? (
    <Shop
      data={shop}
      offers={[shop.trial]}
      field="trial"
      pick={t("sub.trialPick")}
      subRoot={subRoot}
      initData={initData}
      token=""
      title={t("sub.trialTitle")}
      openInvoice={openInvoice}
      openLink={openOutside}
      onRefresh={sale.onRefresh}
    />
  ) : null;
}

/**
 * The free plan, for an account without a subscription and for one whose free
 * subscription has ended: the subscription it gives shows once the session reloads.
 */
function FreePlanOffer({ sale }: { sale: Sale }) {
  const { shop } = sale;
  return shop?.free ? <FreePlan offer={shop.free} subRoot={subRoot} initData={initData} openLink={openOutside} onTaken={sale.onRefresh} /> : null;
}

/** The shop block of a subscription in the Mini App: its plans, traffic packages and one more device, and the free plan. */
export function MiniAppShop({ sale, title }: { sale: Sale; title: string }) {
  return (
    <>
      <PlansShop sale={sale} token={sale.token} title={title} />
      <PackagesShop sale={sale} />
      <DeviceShop sale={sale} />
      <FreePlanOffer sale={sale} />
    </>
  );
}

/**
 * What the Mini App offers an account without a subscription (newAccountOffers) in the order of
 * the page's blocks (newAccountBlocks): the promo codes (promo) and the shop with the priced
 * trial, the free plan and the plans.
 */
export function NewAccountSections({ blocks, offers, sale, promo }: { blocks: ("promo" | "shop")[]; offers: NewAccountOffers; sale: Sale; promo: ReactNode }) {
  const sectionOf = {
    promo: offers.promo ? promo : null,
    shop: (
      <>
        {offers.trial ? <TrialShop sale={sale} /> : null}
        {offers.free ? <FreePlanOffer sale={sale} /> : null}
        {offers.plans ? <PlansShop sale={sale} token="" title={t("sub.shopNew")} /> : null}
      </>
    ),
  };
  return blocks.map((type) => <Fragment key={type}>{sectionOf[type]}</Fragment>);
}

/** Scrolls to the traffic packages and puts the focus on their section's heading. */
function showPackages() {
  const el = document.getElementById(PACKAGES_ID);
  if (!el) return;
  el.scrollIntoView({ behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth", block: "start" });
  const head = el.querySelector<HTMLElement>("h2");
  if (!head) return;
  head.tabIndex = -1;
  head.focus({ preventScroll: true });
}

/**
 * The packages on sale for this subscription, for the traffic block's "buy more": the main
 * traffic's and each group's. It moves to them, so only while the shop block that holds them
 * is on; the keyboard and the screen reader go there too: the section's heading takes the focus.
 */
export function buyMore(sale: Sale, shopOn: boolean) {
  const targets = buyTargets(sale.subShop?.packages ?? [], tgMode && shopOn);
  return targets && { ...targets, go: showPackages };
}
