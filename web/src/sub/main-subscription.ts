// The subscription on screen and what the page loads for it: its info and, in the Mini App, the
// account's sign-in, the plans on sale and the subscription's own traffic packages and device.
import { useCallback, useEffect, useState } from "react";
import { onlyLatest, onlyLatestOf } from "../lib/latest";
import { afterFailedSignIn, packagesFor, subAfterSignIn, type TgSession } from "./main-model";
import { useMiniApp } from "./main-telegram";
import { initData, json, okData, pageURL, postJSON, request, subRoot, tgMode, tokenOf } from "./net";
import { loadShop, type ShopData } from "./shop";
import type { Info, TgSub } from "./types";

// Each of these is loaded on its own (the first time, a switch of the subscription, a
// refresh after a payment, a retry) and only its latest load lands: a late answer of the
// subscription switched from, or an older one of this, never takes a fresher one's place.
// A subscription's info and packages load only while it is the one on screen: a reload made
// for the one switched from (a device renamed after the switch) would call off the load of
// the one on screen and leave it on the skeleton.
const newLoads = () => ({ info: onlyLatestOf<string>(), session: onlyLatest(), offers: onlyLatest(), packages: onlyLatestOf<string>() });
type Loads = ReturnType<typeof newLoads>;

/** The info that came last with the address it came for, the address whose load failed, and the load. */
function useInfo(latest: Loads["info"]) {
  // The info that came for one subscription's address; it is shown only while that address
  // is the one on screen, so a late answer of another subscription never takes its place.
  const [info, setInfo] = useState<{ url: string; data: Info } | null>(null);
  const [failedURL, setFailedURL] = useState<string | null>(null);

  // A failure shows only while nothing of that address is on screen: a refresh that fails
  // leaves what is there.
  const loadInfo = useCallback(
    async (url: string) => {
      const signal = latest.next(url);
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
    [latest],
  );
  return { info, failedURL, setFailedURL, loadInfo };
}

/** The address of the subscription on screen (the page's own outside the Mini App) and the Mini App's sign-in. */
function useSession(latest: Loads["session"]) {
  const [subURL, setSubURL] = useState(tgMode ? "" : pageURL);
  const [tg, setTg] = useState<TgSession>({ state: tgMode ? "loading" : "ok", subs: [] });

  // The Mini App signs in with the launch data Telegram puts after the #.
  const session = useCallback(() => {
    const signal = latest.next();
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
        setSubURL((cur) => subAfterSignIn(cur, d.subs, subRoot));
      })
      // A refresh that fails leaves what is on screen; only a first sign-in shows the error.
      .catch(() => {
        if (!signal.aborted) setTg(afterFailedSignIn);
      });
  }, [latest]);
  return { subURL, setSubURL, tg, session };
}

/** The account's offers in the Mini App (plans, the priced trial, the free plan) and their load. */
function useOffers(latest: Loads["offers"]) {
  const [shop, setShop] = useState<ShopData | null>(null);

  // The plans on sale. None is offered while they do not load; a refresh that fails keeps them.
  const loadOffers = useCallback(() => {
    const signal = latest.next();
    return loadShop(subRoot, initData, "", signal)
      .then((data) => {
        if (!signal.aborted) setShop(data);
      })
      .catch(() => undefined);
  }, [latest]);
  return { shop, loadOffers };
}

/** What the Mini App sells for a subscription, by its token, and the load. */
function usePackages(latest: Loads["packages"]) {
  const [packages, setPackages] = useState<{ token: string; data: ShopData } | null>(null);

  // The traffic packages and the device on sale for a subscription: a load that fails keeps
  // those of the same subscription and drops another's.
  const loadPackages = useCallback(
    async (url: string) => {
      const signal = latest.next(url);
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
    [latest],
  );
  return { packages, loadPackages };
}

/**
 * The subscription on screen (subURL, none in the Mini App until the sign-in names one) and what
 * the page has of it: its info (current; failed while its load failed and none came before) and,
 * in the Mini App, the sign-in (tg), the account's offers (shop) and the subscription's (subShop).
 * refresh reloads all of it.
 */
export function useSubscription() {
  const [loads] = useState(newLoads);
  useEffect(() => () => Object.values(loads).forEach((l) => l.stop()), [loads]);
  const { info, failedURL, setFailedURL, loadInfo } = useInfo(loads.info);
  const { subURL, setSubURL, tg, session } = useSession(loads.session);
  const { shop, loadOffers } = useOffers(loads.offers);
  const { packages, loadPackages } = usePackages(loads.packages);
  const current = info && info.url === subURL ? info.data : null;
  const failed = !current && failedURL === subURL;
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
  useMiniApp({ session, loadOffers, refresh });

  // One subscription's info (and, in the Mini App, its traffic packages) at a time: the
  // loads of a switch cancel what the previous one still waits for.
  useEffect(() => {
    if (!subURL) return;
    loads.info.show(subURL);
    loads.packages.show(subURL);
    void loadInfo(subURL);
    if (tgMode) void loadPackages(subURL);
  }, [subURL, loads, loadInfo, loadPackages]);

  const retryInfo = () => {
    setFailedURL(null);
    void loadInfo(subURL);
  };
  return { current, failed, subURL, setSubURL, tg, shop, subShop: packagesFor(packages, token), token, loadInfo, session, refresh, retryInfo };
}

/** The subscription on screen and what the page has of it (useSubscription). */
export type Subscription = ReturnType<typeof useSubscription>;
