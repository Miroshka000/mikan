import "../styles/app.css";
import "../styles/fonts-mono.css";
import "./look.css";
import { Fragment, StrictMode, createContext, useCallback, useContext, useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { startWithTexts } from "../components/boot";
import { ErrorBoundary } from "../components/error-boundary";
import { LangSwitch } from "../components/lang";
import { Button, Skeleton } from "../components/ui";
import { t, useLocale } from "../i18n";
import { subDicts } from "../i18n/sub";
import { appLink, type IconSource } from "./apps";
import { onlyLatest, onlyLatestOf } from "../lib/latest";
import { hashParams, initData, json, okData, openOutside, pageURL, postJSON, request, subRoot, tgEvent, tgMode, tokenOf, webShopMode } from "./net";
import { applyCSS, applyLook, PLATFORMS, readPage, titleOf, type DocView, type PagePublic } from "./page";
import { FreePlan, loadShop, Shop, type ShopData } from "./shop";
import { BrowserShop } from "./browser-shop";
import { PromoSection } from "./promo";
import { isBlockOn, newAccountBlocks, newAccountOffers } from "./block-visibility";
import { ReissueSection } from "./reissue";
import type { Info, TgSub } from "./types";
import { DocScreen, PageBackdrop, PageBlocks, PageShell } from "./view";

/** Pauses between the reloads after a payment: the panel applies a paid one within seconds. */
const AFTER_PAYMENT_MS = [2_000, 5_000, 10_000];

type Insets = { top?: number; bottom?: number; left?: number; right?: number };

/**
 * Telegram's two safe areas: the device's (notch, home bar) and, in full screen, the room
 * its own buttons take on top of it. Their sums go to --tg-top and --tg-bottom on <html>,
 * which the page's padding takes when they exceed the browser's own safe area.
 */
const insets: { safe?: Insets; content?: Insets } = {};
function applyInsets() {
  const root = document.documentElement.style;
  const sum = (side: "top" | "bottom") => (insets.safe?.[side] ?? 0) + (insets.content?.[side] ?? 0);
  root.setProperty("--tg-top", `${sum("top")}px`);
  root.setProperty("--tg-bottom", `${sum("bottom")}px`);
}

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
  // The info that came for one subscription's address; it is shown only while that address
  // is the one on screen, so a late answer of another subscription never takes its place.
  const [info, setInfo] = useState<{ url: string; data: Info } | null>(null);
  const [failedURL, setFailedURL] = useState<string | null>(null);
  const [subURL, setSubURL] = useState(tgMode ? "" : pageURL);
  const [tg, setTg] = useState<{ state: "loading" | "none" | "failed" | "ok"; subs: TgSub[] }>({ state: tgMode ? "loading" : "ok", subs: [] });
  const [shop, setShop] = useState<ShopData | null>(null);
  const [packages, setPackages] = useState<{ token: string; data: ShopData } | null>(null);
  const [promoCode, setPromoCode] = useState("");
  // The instruction open on its own screen; the browser's (or Telegram's) back closes it.
  // A reload keeps the instruction that was open (its id is in the history entry).
  const [docId, setDocId] = useState<number | null>(() => {
    const id = (history.state as { doc?: unknown } | null)?.doc;
    return typeof id === "number" ? id : null;
  });
  const docScroll = useRef(0);
  // The element the focus goes back to from the instruction, when another than its row of
  // the list opened it: an app's "Instruction".
  const docFrom = useRef("");
  const current = info && info.url === subURL ? info.data : null;
  const failed = !current && failedURL === subURL;

  // Each of these is loaded on its own (the first time, a switch of the subscription, a
  // refresh after a payment, a retry) and only its latest load lands: a late answer of the
  // subscription switched from, or an older one of this, never takes a fresher one's place.
  // A subscription's info and packages load only while it is the one on screen: a reload made
  // for the one switched from (a device renamed after the switch) would call off the load of
  // the one on screen and leave it on the skeleton.
  const [loads] = useState(() => ({ info: onlyLatestOf<string>(), session: onlyLatest(), offers: onlyLatest(), packages: onlyLatestOf<string>() }));
  useEffect(() => () => Object.values(loads).forEach((l) => l.stop()), [loads]);

  // A failure shows only while nothing of that address is on screen: a refresh that fails
  // leaves what is there.
  const loadInfo = useCallback(
    async (url: string) => {
      const signal = loads.info.next(url);
      if (!signal) return;
      return request(url + "/info", { signal })
        .then((r) => json<Info>(r))
        .then((d) => {
          if (signal.aborted) return;
          setInfo({ url, data: d });
          setFailedURL(null);
          document.title = d.brand;
        })
        .catch(() => {
          if (!signal.aborted) setFailedURL(url);
        });
    },
    [loads],
  );

  // The Mini App signs in with the launch data Telegram puts after the #.
  const session = useCallback(() => {
    const signal = loads.session.next();
    return postJSON<{ subs: TgSub[] }>(subRoot + "/tg/session", { init_data: initData }, signal)
      .then(okData)
      .then((d) => {
        if (signal.aborted) return;
        if (d.subs.length === 0) {
          setTg({ state: "none", subs: [] });
          return;
        }
        setTg({ state: "ok", subs: d.subs });
        // A new subscription bought here shows at once; the one on screen stays otherwise.
        setSubURL((cur) => (cur && d.subs.some((s) => cur.endsWith("/" + s.token)) ? cur : subRoot + "/" + d.subs[0]!.token));
      })
      // A refresh that fails leaves what is on screen; only a first sign-in shows the error.
      .catch(() => {
        if (!signal.aborted) setTg((cur) => (cur.state === "ok" && cur.subs.length ? cur : { state: "failed", subs: [] }));
      });
  }, [loads]);

  // The plans on sale. None is offered while they do not load; a refresh that fails keeps them.
  const loadOffers = useCallback(() => {
    const signal = loads.offers.next();
    return loadShop(subRoot, initData, "", signal)
      .then((data) => {
        if (!signal.aborted) setShop(data);
      })
      .catch(() => undefined);
  }, [loads]);

  // The traffic packages and the device on sale for a subscription: a load that fails keeps
  // those of the same subscription and drops another's.
  const loadPackages = useCallback(
    async (url: string) => {
      const signal = loads.packages.next(url);
      if (!signal) return;
      const tok = tokenOf(url);
      return loadShop(subRoot, initData, tok, signal)
        .then((data) => {
          if (!signal.aborted) setPackages({ token: tok, data });
        })
        .catch(() => {
          if (!signal.aborted) setPackages((cur) => (cur?.token === tok ? cur : null));
        });
    },
    [loads],
  );

  const token = tokenOf(subURL);
  // What a refresh reloads: the session, the subscription's info and the shop.
  const refresh = () => {
    void session();
    if (subURL) void loadInfo(subURL);
    if (tgMode) {
      void loadOffers();
      if (subURL) void loadPackages(subURL);
    }
  };
  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;

  useEffect(() => {
    if (!tgMode) return;
    tgEvent("web_app_ready");
    tgEvent("web_app_expand");
    // In full screen Telegram draws its own buttons over the top of the page: it tells how
    // much room they take when asked, and again whenever that changes.
    tgEvent("web_app_request_safe_area");
    tgEvent("web_app_request_content_safe_area");
    void session();
    void loadOffers();
  }, [session, loadOffers]);

  // Telegram tells the Mini App when its payment sheet closes; a paid one is applied by
  // the panel within seconds, so the page reloads a few times, a little later each time.
  useEffect(() => {
    if (!tgMode) return;
    let timers: number[] = [];
    const onEvent = (type: string, data: unknown) => {
      if (type === "safe_area_changed" || type === "content_safe_area_changed") {
        insets[type === "safe_area_changed" ? "safe" : "content"] = data as Insets;
        applyInsets();
        return;
      }
      if (type === "fullscreen_changed") {
        tgEvent("web_app_request_safe_area");
        tgEvent("web_app_request_content_safe_area");
        return;
      }
      if (type === "back_button_pressed") {
        history.back();
        return;
      }
      if (type === "invoice_closed" && (data as { status?: string } | null)?.status === "paid") {
        timers.forEach((id) => window.clearTimeout(id));
        timers = AFTER_PAYMENT_MS.map((ms) => window.setTimeout(() => refreshRef.current(), ms));
      }
    };
    const w = window as Window & { Telegram?: { WebView?: { receiveEvent?: (type: string, data: unknown) => void } } };
    w.Telegram ??= {};
    w.Telegram.WebView ??= {};
    const prev = w.Telegram.WebView.receiveEvent;
    w.Telegram.WebView.receiveEvent = (type, data) => {
      prev?.(type, data);
      onEvent(type, data);
    };
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== "https://web.telegram.org" || typeof e.data !== "string") return;
      try {
        const m = JSON.parse(e.data) as { eventType?: string; eventData?: unknown };
        if (m.eventType) onEvent(m.eventType, m.eventData);
      } catch {
        // not Telegram's
      }
    };
    window.addEventListener("message", onMessage);
    return () => {
      window.removeEventListener("message", onMessage);
      timers.forEach((id) => window.clearTimeout(id));
      if (w.Telegram?.WebView) w.Telegram.WebView.receiveEvent = prev;
    };
  }, []);

  // One subscription's info (and, in the Mini App, its traffic packages) at a time: the
  // loads of a switch cancel what the previous one still waits for.
  useEffect(() => {
    if (!subURL) return;
    loads.info.show(subURL);
    loads.packages.show(subURL);
    void loadInfo(subURL);
    if (tgMode) void loadPackages(subURL);
  }, [subURL, loads, loadInfo, loadPackages]);

  // The Mini App opens with the page for everyone: the subscriber's own (a group's own page
  // and brand) takes its place once their subscription is on screen. One that does not come
  // puts back the page for everyone, which serves every subscriber: not the look, the CSS and
  // the instructions of the subscription shown before.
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

  // The Mini App sends an app's "Add" to the browser as #open=<app id>: open it once, right
  // away. The mark is dropped from the address, or a reload and every refresh of the info
  // would ask the system to open the app again.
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

  // An instruction opens as a step of the history: back (the browser's, the phone's or
  // Telegram's button) returns to the page where it was left.
  useEffect(() => {
    const onPop = (e: PopStateEvent) => {
      const id = (e.state as { doc?: number } | null)?.doc;
      setDocId(typeof id === "number" ? id : null);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  const prevDoc = useRef<number | null>(null);
  useEffect(() => {
    if (tgMode && (docId !== null || prevDoc.current !== null)) tgEvent("web_app_setup_back_button", { is_visible: docId !== null });
    if (docId !== null) window.scrollTo(0, 0);
    else if (prevDoc.current !== null) {
      // Back on the page: where it was, with the focus on what opened the instruction just
      // read; its row of the list after a reload, which forgets the rest.
      const from = docFrom.current || `doc-${prevDoc.current}`;
      docFrom.current = "";
      window.requestAnimationFrame(() => {
        window.scrollTo(0, docScroll.current);
        document.getElementById(from)?.focus({ preventScroll: true });
      });
    }
    prevDoc.current = docId;
  }, [docId]);
  const openDoc = (id: number, from?: string) => {
    docScroll.current = window.scrollY;
    docFrom.current = from ?? "";
    history.pushState({ doc: id }, "");
    setDocId(id);
  };

  // Promo codes go only where the page on screen shows its promo block, as the panel takes them:
  // a code chosen on another subscription's page stays for that page, and a payment here goes
  // without it rather than be refused for it.
  const promoOn = isBlockOn(config, "promo");
  const shopPromo = promoOn ? promoCode : "";
  const shopFor = (shopToken: string, title: string) =>
    shop && shop.offers.length > 0 ? (
      <Shop
        data={shop}
        offers={shop.offers}
        subRoot={subRoot}
        initData={initData}
        token={shopToken}
        title={title}
        openInvoice={(slug) => tgEvent("web_app_open_invoice", { slug })}
        openLink={openOutside}
        onRefresh={refresh}
        promoCode={shopPromo}
      />
    ) : null;
  const promoFor = (url: string) => <PromoSection token={url} activeCode={promoCode} onApplied={setPromoCode} onBonusApplied={refresh} title={titleOf(config, "promo", locale)} />;
  // Traffic packages are for the subscription on screen.
  const packagesShop =
    packages && packages.data.packages?.length && packages.token === token ? (
      <Shop
        key={token}
        data={packages.data}
        offers={packages.data.packages}
        field="package_id"
        pick={t("sub.packagesPick")}
        subRoot={subRoot}
        initData={initData}
        token={token}
        title={t("sub.packages")}
        openInvoice={(slug) => tgEvent("web_app_open_invoice", { slug })}
        openLink={openOutside}
        onRefresh={refresh}
        promoCode={shopPromo}
      />
    ) : null;

  // The packages on sale for this subscription, for the traffic block's "buy more": the main
  // traffic's and each group's. It moves to them, so only while the shop block that holds them
  // is on; the keyboard and the screen reader go there too: the section's heading takes the focus.
  const onSale = packages && packages.token === token ? (packages.data.packages ?? []) : [];
  const shopOn = isBlockOn(config, "shop");
  const buy = tgMode && onSale.length && shopOn
    ? {
        main: onSale.some((o) => !o.pool),
        pools: new Set(onSale.flatMap((o) => (o.pool ? [o.pool] : []))),
        go: () => {
          const el = document.getElementById("sub-packages");
          if (!el) return;
          el.scrollIntoView({ behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth", block: "start" });
          const head = el.querySelector<HTMLElement>("h2");
          if (!head) return;
          head.tabIndex = -1;
          head.focus({ preventScroll: true });
        },
      }
    : undefined;

  // One more device, for the subscription on screen.
  const deviceShop =
    packages && packages.data.device && packages.token === token ? (
      <Shop
        key={"device-" + token}
        data={packages.data}
        offers={[packages.data.device]}
        field="device"
        pick={t("sub.devicePick")}
        subRoot={subRoot}
        initData={initData}
        token={token}
        title={t("sub.device")}
        openInvoice={(slug) => tgEvent("web_app_open_invoice", { slug })}
        openLink={openOutside}
        onRefresh={refresh}
      />
    ) : null;

  // The priced trial comes first in the shop of an account without a subscription; plans after it.
  const trialShop = shop?.trial ? (
    <Shop
      data={shop}
      offers={[shop.trial]}
      field="trial"
      pick={t("sub.trialPick")}
      subRoot={subRoot}
      initData={initData}
      token=""
      title={t("sub.trialTitle")}
      openInvoice={(slug) => tgEvent("web_app_open_invoice", { slug })}
      openLink={openOutside}
      onRefresh={refresh}
    />
  ) : null;
  // The free plan, for an account without a subscription and for one whose free
  // subscription has ended: the subscription it gives shows once the session reloads.
  const freePlan = shop?.free ? <FreePlan offer={shop.free} subRoot={subRoot} initData={initData} openLink={openOutside} onTaken={refresh} /> : null;
  // Without a subscription the page's shop block decides it all, promo codes included; the
  // promo codes and the shop's offers come in the order of their blocks, as a subscriber's do.
  const forNew = newAccountOffers(shop, shopOn, promoOn);
  if (tg.state === "none" && (forNew.plans || forNew.trial || forNew.free)) {
    const sectionOf = {
      promo: forNew.promo ? promoFor("") : null,
      shop: (
        <>
          {forNew.trial ? trialShop : null}
          {forNew.free ? freePlan : null}
          {forNew.plans ? shopFor("", t("sub.shopNew")) : null}
        </>
      ),
    };
    return (
      <Shell>
        <section className="glass sub-card p-6 text-center">
          <h1 className="font-display text-xl font-medium">{t("sub.tgNoSubTitle")}</h1>
          <p className="mt-2 text-[13px] text-[var(--ink-500)]">{t("sub.tgNoSubText")}</p>
        </section>
        {newAccountBlocks(config).map((type) => <Fragment key={type}>{sectionOf[type]}</Fragment>)}
      </Shell>
    );
  }
  if (tg.state === "none" || tg.state === "failed") {
    return (
      <Shell>
        <section className="glass sub-card p-6 text-center" role={tg.state === "failed" ? "alert" : undefined}>
          <h1 className="font-display text-xl font-medium">{tg.state === "none" ? t("sub.tgNoSubTitle") : t("sub.loadFailed")}</h1>
          <p className="mt-2 text-[13px] text-[var(--ink-500)]">{tg.state === "none" ? t("sub.tgNoSubText") : t("sub.tgFailed")}</p>
          {tg.state === "failed" ? (
            <Button variant="primary" className="mt-4" onClick={() => void session()}>
              {t("common.retry")}
            </Button>
          ) : null}
        </section>
      </Shell>
    );
  }
  if (failed) {
    return (
      <Shell>
        <section className="glass sub-card p-6 text-center" role="alert">
          <h1 className="font-display text-xl font-medium">{t("sub.loadFailed")}</h1>
          <p className="mt-2 text-[13px] text-[var(--ink-500)]">{t("sub.loadFailedText")}</p>
          <Button
            variant="primary"
            className="mt-4"
            onClick={() => {
              setFailedURL(null);
              void loadInfo(subURL);
            }}
          >
            {t("common.retry")}
          </Button>
        </section>
      </Shell>
    );
  }
  if (!current || (tgMode && pageFor !== subURL)) {
    return (
      <Shell>
        {tgMode ? (
          <p className="px-1 text-[13px] text-[var(--ink-500)]" role="status">
            {t("sub.tgLoading")}
          </p>
        ) : null}
        <Skeleton className="sub-card" style={{ height: 96 }} />
        <Skeleton className="sub-card" style={{ height: 140 }} />
        <Skeleton className="sub-card" style={{ height: 220 }} />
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
      {tg.subs.length > 1 ? (
        <div className="flex gap-1 overflow-x-auto rounded-[14px] bg-[var(--hover)] p-1" role="group" aria-label={t("sub.link")}>
          {tg.subs.map((s) => (
            <button
              key={s.token}
              type="button"
              aria-pressed={subURL.endsWith("/" + s.token)}
              onClick={() => setSubURL(subRoot + "/" + s.token)}
              className="h-8 shrink-0 rounded-[10px] px-3 text-xs font-semibold text-[var(--ink-600)] aria-pressed:bg-[var(--surface-solid)] aria-pressed:text-[var(--ink-900)] aria-pressed:shadow-sm"
            >
              {s.name}
            </button>
          ))}
        </div>
      ) : null}
      <PageBlocks
        config={config}
        lang={locale}
        info={current}
        subURL={subURL}
        tgMode={tgMode}
        docs={pub.docs}
        catalog={pub.catalog}
        iconSrc={appIconSrc}
        selling={tgMode && !!shop?.offers.length}
        buy={buy}
        promo={tgMode ? promoFor(subURL) : null}
        shop={
          tgMode ? (
            <>
              {shopFor(token, titleOf(config, "shop", locale) || t("sub.shop"))}
              {packagesShop ? <div id="sub-packages" className="scroll-mt-4">{packagesShop}</div> : null}
              {deviceShop}
              {freePlan}
            </>
          ) : (
            <BrowserShop subToken={token} title={titleOf(config, "shop", locale) || t("sub.shop")} onRenewed={() => void loadInfo(subURL)} />
          )
        }
        reissue={
          tgMode ? (
            <ReissueSection
              key={token}
              info={current}
              subURL={subURL}
              title={titleOf(config, "reissue", locale)}
              onDone={(newToken) => {
                // The page opens at the new address; the sign-in's list is told afterwards, so that
                // it finds the new link among the account's and keeps it on screen.
                setSubURL(subRoot + "/" + newToken);
                void session();
              }}
            />
          ) : null
        }
        reload={() => loadInfo(subURL)}
        onOpenDoc={openDoc}
      />
    </Shell>
  );
}

function WebShopPage() {
  useLocale();
  return <Shell><BrowserShop title={t("sub.shopNew")} /></Shell>;
}

function Shell({ brand, children }: { brand?: string; children: React.ReactNode }) {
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
