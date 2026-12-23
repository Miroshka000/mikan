import "../styles/app.css";
import "../styles/fonts-mono.css";
import "./look.css";
import { StrictMode, createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { startWithTexts } from "../components/boot";
import { ErrorBoundary } from "../components/error-boundary";
import { LangSwitch } from "../components/lang";
import { t, useLocale, type Locale } from "../i18n";
import { subDicts } from "../i18n/sub";
import { appLink, type IconSource } from "./apps";
import { hashParams, initData, json, request, subRoot, tgMode, webShopMode } from "./net";
import { applyCSS, applyLook, PLATFORMS, readPage, titleOf, type DocView, type PagePublic } from "./page";
import { BrowserShop } from "./browser-shop";
import { PromoSection } from "./promo";
import { isBlockOn, newAccountBlocks, newAccountOffers } from "./block-visibility";
import { ReissueSection } from "./reissue";
import { useDocScreen } from "./main-docs";
import { Notice, PageLoading, SubSwitch } from "./main-screens";
import { buyMore, MiniAppShop, NewAccountSections, type Sale } from "./main-shops";
import { useSubscription, type Subscription } from "./main-subscription";
import type { Info } from "./types";
import { DocScreen, PageBackdrop, PageBlocks, PageShell } from "./view";

// What the admin made of the page, in its HTML: the look goes on before the first paint. Its
// CSS is the server's <style id="mikan-css">: the Mini App puts it back when the subscriber's
// own page does not come.
const page = readPage();
const pageCSS = document.getElementById("mikan-css")?.textContent ?? "";
// The subscription path, as the server's <base> gives it: the images and instructions are
// under it, whether the page is opened by its token or as the Mini App (/tg).
const pageRoot = new URL(".", document.baseURI).href.replace(/\/$/, "");
// encodeURI keeps the path and its ?v= as they are and leaves no raw quote or bracket in them.
const asset = (path?: string) => (path ? pageRoot + "/" + encodeURI(path) : undefined);
const appIconSrc: IconSource = (app) => asset(app.icon.path);
applyLook(page, asset);

// The page on screen: the one the HTML came with, or in the Mini App the subscriber's own (a
// group's own page and brand) once their subscription is known (SubPage).
const PageContext = createContext<PagePublic>(page);

function SubPage({ onPage }: { onPage: (p: PagePublic) => void }) {
  // Texts are read at render time: follow a language switch without remounting the page
  // (a remount would sign in to the Mini App and fetch everything again).
  const locale = useLocale();
  const pub = useContext(PageContext);
  const config = pub.config;
  const sub = useSubscription();
  const { current, subURL } = sub;
  const [promoCode, setPromoCode] = useState("");
  const pageReady = useSubscriberPage(subURL, onPage);
  useOpenRequestedApp(current, subURL, pub);
  const { docId, openDoc } = useDocScreen();

  // Promo codes go only where the page on screen shows its promo block, as the panel takes them:
  // a code chosen on another subscription's page stays for that page, and a payment here goes
  // without it rather than be refused for it.
  const promoOn = isBlockOn(config, "promo");
  const sale: Sale = { shop: sub.shop, subShop: sub.subShop, token: sub.token, promoCode: promoOn ? promoCode : "", onRefresh: sub.refresh };
  const promoFor = (url: string) => <PromoSection token={url} activeCode={promoCode} onApplied={setPromoCode} onBonusApplied={sub.refresh} title={titleOf(config, "promo", locale)} />;
  const shopOn = isBlockOn(config, "shop");
  // Without a subscription the page's shop block decides it all, promo codes included; the
  // promo codes and the shop's offers come in the order of their blocks, as a subscriber's do.
  const forNew = newAccountOffers(sub.shop, shopOn, promoOn);
  const newAccount = () => <NewAccountSections blocks={newAccountBlocks(config)} offers={forNew} sale={sale} promo={promoFor("")} />;
  const noSubscription = noSubscriptionScreen(sub, forNew.plans || forNew.trial || forNew.free ? newAccount : null);
  if (noSubscription) return noSubscription;
  if (!current || !pageReady) {
    return (
      <Shell>
        <PageLoading />
      </Shell>
    );
  }

  if (docId !== null) {
    return (
      <Shell brand={current.brand}>
        <DocScreen
          key={docId}
          item={pub.docs.find((d) => d.id === docId)}
          load={() => request(`${subURL}/docs/${docId}`).then((r) => json<DocView>(r))}
          onBack={() => history.back()}
          tgMode={tgMode}
          lang={locale}
        />
      </Shell>
    );
  }

  return (
    <Shell brand={current.brand}>
      <SubscriptionScreen sub={sub} info={current} sale={sale} promo={tgMode ? promoFor(subURL) : null} shopOn={shopOn} lang={locale} onOpenDoc={openDoc} />
    </Shell>
  );
}

/**
 * The page when there is no subscription to show: in the Mini App an account without one (with
 * the offers for a new one, newAccount, where there are any) or a sign-in that failed, or a read
 * of the subscription that failed. Null when there is one to show, or one on its way.
 */
function noSubscriptionScreen(sub: Subscription, newAccount: (() => ReactNode) | null): ReactNode {
  if (sub.tg.state === "none" && newAccount) {
    return (
      <Shell>
        <Notice title={t("sub.tgNoSubTitle")} text={t("sub.tgNoSubText")} />
        {newAccount()}
      </Shell>
    );
  }
  if (sub.tg.state === "none") {
    return (
      <Shell>
        <Notice title={t("sub.tgNoSubTitle")} text={t("sub.tgNoSubText")} />
      </Shell>
    );
  }
  if (sub.tg.state === "failed") {
    return (
      <Shell>
        {initData ? (
          <Notice title={t("sub.loadFailed")} text={t("sub.tgFailed")} onRetry={() => void sub.session()} />
        ) : (
          <Notice title={t("sub.loadFailed")} text={t("sub.tgOpenFromBot")} />
        )}
      </Shell>
    );
  }
  if (sub.failed) {
    return (
      <Shell>
        <Notice title={t("sub.loadFailed")} text={t("sub.loadFailedText")} onRetry={sub.retryInfo} />
      </Shell>
    );
  }
  return null;
}

/**
 * The page of the subscription on screen, under the switch between the account's subscriptions
 * in the Mini App. Its blocks hold the Mini App's own sections, or the browser's shop.
 */
function SubscriptionScreen({ sub, info, sale, promo, shopOn, lang, onOpenDoc }: ScreenProps) {
  const pub = useContext(PageContext);
  const config = pub.config;
  const { subURL, token } = sub;
  const shopTitle = titleOf(config, "shop", lang) || t("sub.shop");
  return (
    <>
      <SubSwitch subs={sub.tg.subs} subURL={subURL} onSwitch={sub.setSubURL} />
      <PageBlocks
        config={config}
        lang={lang}
        info={info}
        subURL={subURL}
        tgMode={tgMode}
        docs={pub.docs}
        catalog={pub.catalog}
        iconSrc={appIconSrc}
        selling={tgMode && !!sale.shop?.offers.length}
        buy={buyMore(sale, shopOn)}
        promo={promo}
        shop={tgMode ? <MiniAppShop sale={sale} title={shopTitle} /> : <BrowserShop subToken={token} title={shopTitle} onRenewed={() => void sub.loadInfo(subURL)} />}
        reissue={
          tgMode ? (
            <ReissueSection
              key={token}
              info={info}
              subURL={subURL}
              title={titleOf(config, "reissue", lang)}
              onDone={(newToken) => {
                // The page opens at the new address; the sign-in's list is told afterwards, so that
                // it finds the new link among the account's and keeps it on screen.
                sub.setSubURL(subRoot + "/" + newToken);
                void sub.session();
              }}
            />
          ) : null
        }
        reload={() => sub.loadInfo(subURL)}
        onOpenDoc={onOpenDoc}
      />
    </>
  );
}

type ScreenProps = {
  sub: Subscription;
  info: Info;
  sale: Sale;
  promo: ReactNode;
  shopOn: boolean;
  lang: Locale;
  onOpenDoc: (id: number, from?: string) => void;
};

/**
 * The Mini App opens with the page for everyone: the subscriber's own (a group's own page
 * and brand) takes its place once their subscription is on screen. One that does not come
 * puts back the page for everyone, which serves every subscriber: not the look, the CSS and
 * the instructions of the subscription shown before. True once the page on screen is the one
 * for subURL, as it always is outside the Mini App.
 */
function useSubscriberPage(subURL: string, onPage: (p: PagePublic) => void) {
  const [pageFor, setPageFor] = useState("");
  useEffect(() => {
    if (!tgMode || !subURL) return;
    const ctl = new AbortController();
    const show = (p: PagePublic, css: string) => {
      applyLook(p, asset);
      applyCSS(css);
      onPage(p);
    };
    request(subURL + "/page", { signal: ctl.signal })
      .then((r) => json<{ page: PagePublic; css?: string }>(r))
      .then((d) => {
        if (!ctl.signal.aborted) show(d.page, d.css ?? "");
      })
      .catch(() => {
        if (!ctl.signal.aborted) show(page, pageCSS);
      })
      .finally(() => {
        if (!ctl.signal.aborted) setPageFor(subURL);
      });
    return () => ctl.abort();
  }, [subURL, onPage]);
  return !tgMode || pageFor === subURL;
}

/**
 * The Mini App sends an app's "Add" to the browser as #open=<app id>: open it once, right
 * away. The mark is dropped from the address, or a reload and every refresh of the info
 * would ask the system to open the app again.
 */
function useOpenRequestedApp(current: Info | null, subURL: string, pub: PagePublic) {
  const launched = useRef(false);
  useEffect(() => {
    if (tgMode || !current || launched.current) return;
    const want = hashParams.get("open");
    if (!want) return;
    launched.current = true;
    history.replaceState(null, "", location.pathname + location.search);
    const app = PLATFORMS.flatMap((k) => pub.catalog[k]).find((a) => a.id === want && !current.blocked_apps?.includes(a.id));
    const link = app && appLink(app, { url: subURL, brand: current.brand, happ: current.happ_link });
    if (link) location.href = link;
  }, [current, subURL, pub]);
}

function WebShopPage() {
  useLocale();
  return <Shell><BrowserShop title={t("sub.shopNew")} /></Shell>;
}

function Shell({ brand, children }: { brand?: string; children: ReactNode }) {
  const locale = useLocale();
  const pub = useContext(PageContext);
  return (
    <PageShell config={pub.config} brand={brand ?? pub.brand} logo={asset(pub.logo)} lang={locale} right={<LangSwitch className="ml-auto" />}>
      {children}
    </PageShell>
  );
}

/** The page on screen with its backdrop: the HTML's, then in the Mini App the subscriber's own. */
function Root() {
  const [shown, setShown] = useState(page);
  return (
    <PageContext.Provider value={shown}>
      <PageBackdrop look={shown.config.look} image={asset(shown.background)} />
      {webShopMode ? <WebShopPage /> : <SubPage onPage={setShown} />}
    </PageContext.Provider>
  );
}

// Dictionaries load before the first render: t() stays synchronous everywhere.
startWithTexts(subDicts, (root) => {
  // The tab's title until the subscription says its brand (sub.html's own is Russian).
  document.title = t("sub.pageTitle");
  createRoot(root).render(
    <StrictMode>
      <ErrorBoundary>
        <Root />
      </ErrorBoundary>
    </StrictMode>,
  );
});
