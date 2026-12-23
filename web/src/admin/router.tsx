import type { QueryClient } from "@tanstack/react-query";
import { createRootRouteWithContext, createRoute, createRouter, lazyRouteComponent, Outlet, redirect, type AsyncRouteComponent } from "@tanstack/react-router";
import { basePath } from "../api/client";
import { useLocale } from "../i18n";
import { useDisplayPrefs } from "../lib/display-prefs";
import { NotFoundPage, PageLoading, RouteError } from "./route-states";
import { requireSession } from "./router-session";
import { addonAppSearch, addonInstallSearch, addonsSearch, diagSearch, loginSearch, nodesSearch, ownBotSearch, paymentsSearch, PROMO_TABS, settingsSearch, supportSearch, tariffsSearch, telegramSearch, usersSearch, type TelegramSearch } from "./search";
import { Shell } from "./shell";

/**
 * A page loaded on demand: the first screen (login, the shell) does not carry the code of
 * every page. The page subscribes to the language itself, so a switch redraws it with its
 * form state and open drawers intact (texts are read at render time).
 */
function page<M extends Record<string, unknown>, K extends keyof M & string>(load: () => Promise<M>, name: K) {
  const Lazy = lazyRouteComponent(load, name) as AsyncRouteComponent<object>;
  const Page = () => {
    useLocale();
    useDisplayPrefs(); // re-render page dates and clocks when display preferences change
    return <Lazy />;
  };
  // The router warms the chunk up when a link is hovered (defaultPreload: "intent").
  return Object.assign(Page, { preload: Lazy.preload });
}

/** The root of the routes: the router's context gives each of them the query client. */
function rootRoute() {
  return createRootRouteWithContext<{ queryClient: QueryClient }>()({ component: () => <Outlet /> });
}

/** The shell around the panel's pages, for the admin's session or a support operator's. */
function appRoute(root: ReturnType<typeof rootRoute>) {
  return createRoute({
    getParentRoute: () => root,
    id: "_app",
    component: Shell,
    beforeLoad: ({ context, location }) => requireSession(context, location),
  });
}

type AppRoute = ReturnType<typeof appRoute>;

/** The panel's sections in the shell, each with what it keeps in its address (search.ts). */
function sectionRoutes(app: AppRoute) {
  const dashboard = createRoute({ getParentRoute: () => app, path: "/", component: page(() => import("./pages/dashboard"), "Dashboard") });
  const users = createRoute({
    getParentRoute: () => app,
    path: "/users",
    component: page(() => import("./pages/users"), "UsersPage"),
    validateSearch: usersSearch,
  });
  const tariffs = createRoute({
    getParentRoute: () => app,
    path: "/tariffs",
    component: page(() => import("./pages/tariffs"), "TariffsPage"),
    validateSearch: tariffsSearch,
  });
  const nodes = createRoute({
    getParentRoute: () => app,
    path: "/nodes",
    component: page(() => import("./pages/nodes"), "NodesPage"),
    validateSearch: nodesSearch,
  });
  const diagnostics = createRoute({
    getParentRoute: () => app,
    path: "/diagnostics",
    component: page(() => import("./pages/diagnostics"), "DiagnosticsPage"),
    validateSearch: diagSearch,
  });
  const payments = createRoute({
    getParentRoute: () => app,
    path: "/payments",
    component: page(() => import("./pages/payments"), "PaymentsPage"),
    validateSearch: paymentsSearch,
  });
  return { dashboard, users, tariffs, nodes, diagnostics, payments };
}

/** The settings, with what they keep in their address (search.ts), and the pages under them. */
function settingsRoutes(app: AppRoute) {
  const settings = createRoute({
    getParentRoute: () => app,
    path: "/settings",
    component: page(() => import("./pages/settings"), "SettingsPage"),
    // The torrent blocker was a part of the routing until it became an addon.
    beforeLoad: ({ search }) => {
      if (search.tab === "routing" && search.part === "torrent") throw redirect({ to: "/addons/torrent" });
    },
    validateSearch: settingsSearch,
  });
  const apiDocs = createRoute({ getParentRoute: () => app, path: "/settings/api", component: page(() => import("./pages/api"), "ApiPage") });
  const siteBuilder = createRoute({ getParentRoute: () => app, path: "/settings/site-builder", component: page(() => import("./pages/site-builder"), "SiteBuilderPage") });
  const webhooks = createRoute({ getParentRoute: () => app, path: "/settings/webhooks", component: page(() => import("./pages/webhooks"), "WebhooksPage") });
  return { settings, apiDocs, siteBuilder, webhooks };
}

/** The addons' pages, with what the addons and the bot keep in their address (search.ts). */
function addonRoutes(app: AppRoute) {
  // The addons: what is installed (the bot, payment methods, pages, the built-in tools) and
  // the catalog of the marketplace.
  const addons = createRoute({
    getParentRoute: () => app,
    path: "/addons",
    component: page(() => import("./pages/addons"), "AddonsPage"),
    validateSearch: addonsSearch,
  });
  const telegram = createRoute({
    getParentRoute: () => app,
    path: "/addons/telegram",
    component: page(() => import("./pages/telegram"), "TelegramPage"),
    validateSearch: telegramSearch,
  });
  const torrent = createRoute({
    getParentRoute: () => app,
    path: "/addons/torrent",
    component: page(() => import("./pages/torrent-page"), "TorrentPage"),
  });
  const filters = createRoute({
    getParentRoute: () => app,
    path: "/addons/filters",
    component: page(() => import("./pages/filters"), "FiltersPage"),
  });
  const addonInstall = createRoute({
    getParentRoute: () => app,
    path: "/addons/installed/$iid",
    component: page(() => import("./pages/addon-install"), "AddonInstallPage"),
    validateSearch: addonInstallSearch,
  });
  const ownBot = createRoute({
    getParentRoute: () => app,
    path: "/addons/own-bot",
    component: page(() => import("./pages/addon-own-bot"), "OwnBotPage"),
    validateSearch: ownBotSearch,
  });
  // An addon's own pages (the permission ui of protocol 2, contributes.ui of v3), framed in a sandbox.
  const addonApp = createRoute({
    getParentRoute: () => app,
    path: "/addons/app/$id",
    component: page(() => import("./pages/addon-app"), "AddonAppPage"),
    validateSearch: addonAppSearch,
  });
  return { addons, telegram, torrent, filters, addonInstall, ownBot, addonApp };
}

/** The addresses of pages that moved: old bookmarks and links land on the new places. */
function oldLinkRoutes(app: AppRoute) {
  // The protocols were a section of their own until they moved into the node cards of
  // «Серверы»: old bookmarks and links land there.
  const inbounds = createRoute({
    getParentRoute: () => app,
    path: "/inbounds",
    beforeLoad: () => {
      throw redirect({ to: "/nodes", replace: true });
    },
  });
  // The marketplace had a page of its own until 0.5.1.0: old links land on the catalog.
  const market = createRoute({
    getParentRoute: () => app,
    path: "/addons/market",
    beforeLoad: () => {
      throw redirect({ to: "/addons", search: { tab: "catalog" } });
    },
  });
  // The bot was a section of the menu until it moved to the addons: old links still work.
  const telegramOld = createRoute({
    getParentRoute: () => app,
    path: "/telegram",
    beforeLoad: ({ search }) => {
      throw redirect({ to: "/addons/telegram", search: search as TelegramSearch });
    },
  });
  // Promo codes were a page of their own until 0.5.0.5: old links land on their tab in Payments.
  const promocodes = createRoute({
    getParentRoute: () => app,
    path: "/promocodes",
    beforeLoad: ({ search }) => {
      const tab = (search as { tab?: string }).tab;
      throw redirect({ to: "/payments", search: { tab: "promocodes", promo: PROMO_TABS.includes(tab as (typeof PROMO_TABS)[number]) ? (tab as (typeof PROMO_TABS)[number]) : undefined } });
    },
  });
  // The API section lived in the sidebar until 0.4.2: old links land on its new place.
  const apiDocsOld = createRoute({ getParentRoute: () => app, path: "/api-docs", beforeLoad: () => { throw redirect({ to: "/settings/api" }); } });
  return { inbounds, market, telegramOld, promocodes, apiDocsOld };
}

export function createAppRouter(queryClient: QueryClient) {
  const root = rootRoute();

  const login = createRoute({
    getParentRoute: () => root,
    path: "/login",
    component: page(() => import("./pages/login"), "LoginPage"),
    validateSearch: loginSearch,
  });

  // Where a support operator comes in by the link the admin gave them (the token is in the
  // address after #, so it never reaches a server log).
  const supportEnter = createRoute({
    getParentRoute: () => root,
    path: "/support",
    component: page(() => import("./pages/support-enter"), "SupportEnterPage"),
    validateSearch: supportSearch,
  });

  const app = appRoute(root);
  const { dashboard, users, tariffs, nodes, diagnostics, payments } = sectionRoutes(app);
  const { settings, apiDocs, siteBuilder, webhooks } = settingsRoutes(app);
  const { addons, telegram, torrent, filters, addonInstall, ownBot, addonApp } = addonRoutes(app);
  const { inbounds, market, telegramOld, promocodes, apiDocsOld } = oldLinkRoutes(app);

  const routeTree = root.addChildren([login, supportEnter, app.addChildren([dashboard, users, tariffs, inbounds, nodes, diagnostics, promocodes, payments, addons, telegram, torrent, filters, market, addonInstall, ownBot, addonApp, telegramOld, apiDocs, apiDocsOld, siteBuilder, webhooks, settings])]);
  return createRouter({
    routeTree,
    basepath: basePath || "/",
    context: { queryClient },
    defaultPreload: "intent",
    scrollRestoration: true,
    defaultErrorComponent: RouteError,
    defaultNotFoundComponent: NotFoundPage,
    // A page's code is usually cached after the first visit: the placeholder shows only
    // when loading really takes a moment, and then stays long enough not to flash.
    defaultPendingComponent: PageLoading,
    defaultPendingMs: 200,
    defaultPendingMinMs: 300,
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
