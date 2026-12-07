import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type InfiniteData, type QueryClient, type QueryKey, type UseMutationOptions, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import type { UsersSearch } from "../admin/search";
import { nextOffset, offsetAfter } from "../lib/paging";
import { withOrder } from "../lib/reorder";
import { api, setCsrf, unwrap, type Schemas, type User } from "./client";
import { boundaryOf, DEVICE_VIEWS, moreStale, touchedByUser, USER_VIEWS, userIdOf, userOf, withUserRow, type MorePage, type UsersPage } from "./user-cache";

export const qk = {
  me: ["me"] as const,
  users: ["users"] as const,
  user: (id: number) => ["users", "one", id] as const,
  // The users page's list (useUsersPages): its first page, polled, with the counts, and the
  // pages loaded after it. user-cache.ts reads the last part of the key.
  usersHead: (f: object, limit: number) => ["users", "pages", f, limit, "head"] as const,
  usersMore: (f: object, limit: number) => ["users", "pages", f, limit, "more"] as const,
  userTraffic: (id: number) => ["users", "traffic", id] as const,
  devices: (id: number) => ["users", "devices", id] as const,
  boundDevices: (id: number) => ["users", "bound", id] as const,
  deviceBans: (id: number) => ["users", "bans", id] as const,
  userOnline: (id: number) => ["users", "online", id] as const,
  userNodes: (id: number) => ["users", "nodes", id] as const,
  tariffs: ["tariffs"] as const,
  inbounds: ["inbounds"] as const,
  // Under the inbounds: a change of any of them (or of their addresses) moves the list.
  serverOrder: ["inbounds", "order"] as const,
  presets: ["presets"] as const,
  inboundSchema: ["inbound-schema"] as const,
  overview: ["overview"] as const,
  traffic: (range: string) => ["traffic", range] as const,
  node: ["node"] as const,
  nodes: ["nodes"] as const,
  nodeProfiles: ["node-profiles"] as const,
  settings: ["settings"] as const,
  sessions: ["sessions"] as const,
  passkeys: ["passkeys"] as const,
  identities: ["identities"] as const,
  identityProviders: ["identity-providers"] as const,
  telegram: ["telegram"] as const,
  updates: ["updates"] as const,
  apiKeys: ["api-keys"] as const,
  payments: ["payments"] as const,
  paymentSettings: ["payment-settings"] as const,
  addons: ["addons"] as const,
  marketplace: ["marketplace"] as const,
  addonSources: ["addon-sources"] as const,
  botSlot: ["bot-slot"] as const,
  addonStorage: ["addon-storage"] as const,
  addonPage: (id: string) => ["addon-page", id] as const,
  telegramBackup: ["telegram-backup"] as const,
  warp: (node: number) => ["warp", node] as const,
  cascade: (node: number) => ["cascade", node] as const,
  pools: ["pools"] as const,
  userPools: (id: number) => ["users", "pools", id] as const,
  packages: ["packages"] as const,
  promocodes: ["promocodes"] as const,
  promocodeRedemptions: ["promocodes", "redemptions"] as const,
  userGrants: (id: number) => ["users", "grants", id] as const,
  torrent: ["torrent"] as const,
  filters: ["filters"] as const,
  trafficDetail: ["traffic-detail"] as const,
  exitDns: ["exit-dns"] as const,
  torrentHits: (user: number) => ["torrent", "hits", user] as const,
  speedTests: (node: number) => ["speedtests", node] as const,
  subPage: ["sub-page"] as const,
  subPageApps: ["sub-page-apps"] as const,
  subDocs: ["sub-docs"] as const,
  subApps: ["sub-apps"] as const,
  subRules: ["sub-rules"] as const,
  subTemplates: ["sub-templates"] as const,
  subTemplate: (id: number) => ["sub-templates", "one", id] as const,
  subSnippets: ["sub-snippets"] as const,
  readySubTemplates: ["sub-templates-ready"] as const,
  userSubLog: (id: number) => ["users", "sub-log", id] as const,
  folders: ["folders"] as const,
  userTemplates: ["user-templates"] as const,
  customFields: ["custom-fields"] as const,
  groups: ["groups"] as const,
  // Under the groups: a group's page is read again with them.
  groupPage: (id: number) => ["groups", "page", id] as const,
  lifecycle: ["lifecycle"] as const,
  // Under the users: a change of any of them may move who the removal reaches.
  inactive: (days: number) => ["users", "inactive", days] as const,
  nodeTraffic: (node: number, range: string) => ["node-traffic", node, range] as const,
  nodeShares: (range: string) => ["node-shares", range] as const,
  nodeClients: (node: number, q: string) => ["node-clients", node, q] as const,
  nodeReports: (node: number, range: string) => ["node-reports", node, range] as const,
  nodeAutoEvents: (node: number) => ["node-auto-events", node] as const,
  // The server's routing: a change of any part is read again under the one prefix, as the
  // profiles name the proxies and groups and list the nodes they are assigned to.
  routing: ["routing"] as const,
  routingOutbounds: ["routing", "outbounds"] as const,
  routingGroups: ["routing", "groups"] as const,
  routingProfiles: ["routing", "profiles"] as const,
  nodeRouting: (node: number) => ["routing", "node", node] as const,
  // The geo bases change only by their own refresh: apart from the routing's prefix.
  routingGeo: ["routing-geo"] as const,
  routingGeoNames: (kind: GeoKind) => ["routing-geo", "names", kind] as const,
};

/** The geo bases of the server's routing. */
export type GeoKind = Schemas["GeoBase"]["kind"];

export const meQuery = {
  queryKey: qk.me,
  // Each read takes the session's CSRF token: a sign-in in another tab gives the browser a new one.
  queryFn: async ({ signal }: { signal: AbortSignal }) => {
    const me = await unwrap(api.GET("/api/v1/auth/me", { signal }));
    setCsrf(me.csrf_token, me.admin.id);
    return me;
  },
  staleTime: 60_000,
  retry: false,
};

/** What the list is asked for: left out, a part of the filter is "any" (hidden: everyone, as
 * the API has it; the Users page asks for "hide"). */
type UsersFilter = Pick<UsersSearch, "q" | "folder" | "group" | "source"> & {
  /** "attention": out of traffic, expiring and expired in that order, for the overview. */
  state: UsersSearch["state"] | "attention";
  hidden?: "hide" | "show" | "only";
};

const usersQuery = (f: UsersFilter) => ({
  state: f.state,
  q: f.q || undefined,
  folder: f.folder === undefined ? undefined : String(f.folder),
  group: f.group === undefined ? undefined : String(f.group),
  source: f.source,
  hidden: f.hidden,
});

/** A card or a picker that shows a few users asks for just those; `refetchInterval` false: no poll. */
export function useUsers(f: UsersFilter, o: { limit: number; refetchInterval?: number | false }) {
  return useQuery({
    queryKey: [...qk.users, "list", f, o.limit],
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users", { params: { query: { ...usersQuery(f), limit: o.limit } }, signal })),
    placeholderData: keepPreviousData,
    // Who is online is the only thing in the list that moves on its own; edits refresh it at once.
    refetchInterval: o.refetchInterval ?? 30_000,
  });
}

// The users page asks for as many as the API gives at once, then the next ones ("show more").
const USERS_PAGE = 500;
// How long the pages after the first are taken as they are when asked for again.
const MORE_FRESH_MS = 60_000;

/** The users page's list: its first page and the pages loaded after it. */
export type UsersPages = {
  /** The first page: the counts, and what QueryBoundary shows (pending, failed, stale). */
  head: UseQueryResult<UsersPage>;
  /** Every page loaded, the first one first; undefined until it came. */
  pages: UsersPage[] | undefined;
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: () => void;
  /** The last ask for the pages after the first failed: why. */
  nextPageError: unknown;
};

/**
 * The users page's list, a page at a time. The first page alone is polled and asked again
 * when the tab comes back: it holds the counts and the top of the list, and every page asked
 * again at each poll and each change cost the panel a scan of all its users a page. The pages
 * after it ("show more") are asked again when who is in the list may have changed: a user
 * added or deleted here, a bulk action, or a first page that ends elsewhere than when they
 * were read (a client added or gone in the background, moreStale). A change of one user puts
 * its row in them from the answer (useUserMutation). A picker asks for fewer a page (`limit`)
 * and polls nothing.
 */
export function useUsersPages(f: UsersFilter, opts: { limit?: number; poll?: boolean } = {}): UsersPages {
  const limit = opts.limit ?? USERS_PAGE;
  const ask = (offset: number, signal: AbortSignal) => unwrap(api.GET("/api/v1/users", { params: { query: { ...usersQuery(f), limit, offset } }, signal }));
  const head = useQuery({
    queryKey: qk.usersHead(f, limit),
    queryFn: ({ signal }) => ask(0, signal),
    placeholderData: keepPreviousData,
    refetchInterval: opts.poll === false ? false : 30_000,
  });
  // The pages after the first are loaded once asked for, for this filter only: another one
  // starts with its first page. Asked for again after a minute (the filter left and taken
  // again), they come anew.
  const filter = JSON.stringify(f);
  const [moreOf, setMoreOf] = useState<string | null>(null);
  const wanted = moreOf === filter;
  const more = useInfiniteQuery({
    queryKey: qk.usersMore(f, limit),
    // Where the first page ended: a row it had to leave out is not skipped.
    initialPageParam: head.data?.items.length || limit,
    // Each page keeps where the first page (as the cache has it) ended when it was read.
    queryFn: async ({ pageParam, signal, client }): Promise<MorePage> => ({ ...(await ask(pageParam, signal)), after: boundaryOf(client.getQueryData<UsersPage>(qk.usersHead(f, limit))) }),
    getNextPageParam: (last, _pages, offset) => offsetAfter(offset, last),
    enabled: wanted,
    staleTime: MORE_FRESH_MS,
    refetchOnWindowFocus: false,
  });
  const first = head.isPlaceholderData ? undefined : head.data;
  // Where the first page ends now, while the pages after it follow another end: they are read
  // again, once for each new end (a read that fails is not repeated until the next one).
  const stale = wanted && moreStale(first, more.data?.pages) ? boundaryOf(first) : "";
  const { refetch: refetchMore } = more;
  useEffect(() => {
    if (stale) void refetchMore();
  }, [stale, refetchMore]);
  const rereading = stale !== "" && more.isFetching;
  const loaded = wanted ? more.data?.pages : undefined;
  // The same array while no page changed: the list's rows are worked out from it.
  const pages = useMemo(() => head.data && [head.data, ...(loaded ?? [])], [head.data, loaded]);
  return {
    head,
    pages,
    // While the pages after the first are read again, the button waits for them: the last one
    // read before may end before the list does now.
    hasNextPage: loaded ? more.hasNextPage || rereading : !!first && offsetAfter(0, first) !== undefined,
    isFetchingNextPage: wanted && (more.isFetchingNextPage || (more.isPending && more.isFetching) || rereading),
    fetchNextPage: () => (wanted ? void more.fetchNextPage() : setMoreOf(filter)),
    nextPageError: wanted && more.isError && !more.isFetching ? more.error : null,
  };
}

export function useUser(id: number | undefined) {
  return useQuery({
    queryKey: qk.user(id ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}", { params: { path: { id: id! } }, signal })),
    enabled: !!id,
    refetchInterval: 15_000,
  });
}

export function useUserTraffic(id: number) {
  return useQuery({
    queryKey: qk.userTraffic(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/traffic", { params: { path: { id }, query: { range: "30d" } }, signal })),
  });
}

export function useDevices(id: number) {
  return useQuery({
    queryKey: qk.devices(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/devices", { params: { path: { id } }, signal })),
    refetchInterval: 30_000,
  });
}

/** Devices bound to the subscription (each with keys of its own). */
export function useBoundDevices(id: number) {
  return useQuery({
    queryKey: qk.boundDevices(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/bound-devices", { params: { path: { id } }, signal })),
    refetchInterval: 30_000,
  });
}

/** Devices banned from a user's subscription; they change only from the card. */
export function useDeviceBans(id: number) {
  return useQuery({
    queryKey: qk.deviceBans(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/device-bans", { params: { path: { id } }, signal })),
  });
}

/** Where a user is online now, by node and by device: the nodes report every few seconds. */
export function useUserOnline(id: number) {
  return useQuery({
    queryKey: qk.userOnline(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/online", { params: { path: { id } }, signal })),
    refetchInterval: 15_000,
  });
}

/** The nodes a user went through: last seen and traffic on each, and where online now. */
export function useUserNodes(id: number) {
  return useQuery({
    queryKey: qk.userNodes(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/nodes", { params: { path: { id } }, signal })),
    refetchInterval: 60_000,
  });
}

/** enabled false: nothing is asked (a picker that does not offer tariffs). */
export function useTariffs(enabled = true) {
  return useQuery({ queryKey: qk.tariffs, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/tariffs", { signal })), enabled });
}

export function useInbounds() {
  // The listeners' state; an edit refreshes the list at once.
  return useQuery({ queryKey: qk.inbounds, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/inbounds", { signal })), refetchInterval: 30_000 });
}

/** Every server of the subscriptions in their order: each address of each protocol, across the nodes. */
export function useServerOrder(enabled = true) {
  return useQuery({ queryKey: qk.serverOrder, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/inbounds/order", { signal })), enabled });
}

export function usePresets() {
  return useQuery({ queryKey: qk.presets, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/presets", { signal })), staleTime: Infinity });
}

export function useInboundSchema() {
  return useQuery({ queryKey: qk.inboundSchema, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/inbounds/schema", { signal })), staleTime: Infinity });
}

/**
 * The overview's figures. The overview page polls them; elsewhere (the menu's count of
 * clients) they are read once and refreshed by edits and on return to the tab: each read
 * counts every user and sums the month's traffic.
 */
export function useOverview(o: { poll?: boolean } = {}) {
  return useQuery({
    queryKey: qk.overview,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/stats/overview", { signal })),
    refetchInterval: o.poll === false ? false : 15_000,
  });
}

export function useServerTraffic(range: "24h" | "7d" | "30d") {
  return useQuery({
    queryKey: qk.traffic(range),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/stats/traffic", { params: { query: { range } }, signal })),
    placeholderData: keepPreviousData,
    refetchInterval: 60_000,
  });
}

export function useNode() {
  return useQuery({ queryKey: qk.node, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/node", { signal })), refetchInterval: 10_000 });
}

/** The nodes; `watch` polls closely while something waits for a node (a new one joining). */
export function useNodes(watch?: boolean) {
  return useQuery({
    queryKey: qk.nodes,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes", { signal })),
    // Closer while a node updates: it goes down and comes back on the new version.
    refetchInterval: (q) => (watch ? 2_500 : q.state.data?.some((n) => n.update?.state === "running") ? 4_000 : 30_000),
  });
}

/** Payment settings: also whether selling is on, which shows Payments in the menu. */
export function usePaymentSettings() {
  return useQuery({ queryKey: qk.paymentSettings, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/payments/settings", { signal })) });
}

/** The payment methods (protocol 1 adapters): followed every few seconds while the server works on a request. */
export function useAddons() {
  return useQuery({
    queryKey: qk.addons,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addons", { signal })),
    refetchInterval: (q) => (q.state.data?.queue?.length ? 3_000 : false),
  });
}

/** The marketplace of protocol 2: followed every few seconds while the server works on a request. */
export function useMarketplace() {
  return useQuery({
    queryKey: qk.marketplace,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/marketplace", { signal })),
    refetchInterval: (q) => (q.state.data?.queue?.length ? 3_000 : false),
  });
}

/** The sources of third-party addons. The server reads them from their own servers, so it is asked only while the drawer is open. */
export function useAddonSources(enabled: boolean) {
  return useQuery({
    queryKey: qk.addonSources,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-sources", { signal })),
    enabled,
    staleTime: 0,
  });
}

/** Which addon answers in the subscribers' bot; empty while none does. */
export function useBotSlot() {
  return useQuery({
    queryKey: qk.botSlot,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/telegram/bot-addon", { signal })),
  });
}

export function useTorrent() {
  return useQuery({ queryKey: qk.torrent, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/torrent", { signal })) });
}

/** The ingress and egress filters of the nodes. */
export function useFilters() {
  return useQuery({ queryKey: qk.filters, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/filters", { signal })) });
}

/** Whether the nodes count the subscriptions' traffic by site, and for how many days. */
export function useTrafficDetail() {
  return useQuery({ queryKey: qk.trafficDetail, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/traffic-detail", { signal })) });
}

/** The DNS at the exit of the nodes. */
export function useExitDns() {
  return useQuery({ queryKey: qk.exitDns, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/exit-dns", { signal })) });
}

/** The torrent blocker's catches, newest first, a page at a time; user 0: everyone's. */
export function useTorrentHits(user = 0, limit = 50) {
  return useInfiniteQuery({
    queryKey: [...qk.torrentHits(user), limit],
    queryFn: ({ pageParam, signal }) =>
      unwrap(api.GET("/api/v1/torrent/hits", { params: { query: { user_id: user || undefined, before: pageParam || undefined, limit } }, signal })),
    initialPageParam: 0,
    getNextPageParam: (last) => (last.length < limit ? undefined : last[last.length - 1]!.id),
    refetchInterval: 30_000,
  });
}

export function useSettings() {
  return useQuery({ queryKey: qk.settings, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/settings", { signal })) });
}

/** The rules of the subscriptions' lifecycle: the carry-over of traffic and the removal of the inactive. */
export function useLifecycle() {
  return useQuery({ queryKey: qk.lifecycle, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/lifecycle", { signal })) });
}

/** Whom the removal of the inactive reaches with days (the saved number, or one being tried). */
export function useInactive(days: number, enabled = true) {
  return useQuery({
    queryKey: qk.inactive(days),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/lifecycle/inactive", { params: { query: { days } }, signal })),
    placeholderData: keepPreviousData,
    enabled,
  });
}

/** Followed every few seconds while the server updates, hourly otherwise. */
export function useUpdates() {
  return useQuery({
    queryKey: qk.updates,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/updates", { signal })),
    refetchInterval: (q) => (q.state.data?.requested_at || q.state.data?.host?.state === "running" ? 5_000 : 3_600_000),
    retry: (n) => n < 30,
    retryDelay: 3_000,
  });
}

/**
 * What a user mutation changes, so that only that is asked again:
 * - "user": one user (its id in the arguments); the answer that carries the user goes to its
 *   card and its rows, its own views and the lists' first pages are read again;
 * - "devices": one user's devices (renaming, unbinding, banning): their views of that user and
 *   the lists' first pages (the device count), not the traffic, the dashboard or the folders;
 * - "users": who is in the lists (a user added or deleted, a bulk action): every view of the users.
 */
type UserScope = "user" | "devices" | "users";

/**
 * The card and every row of the user show it as the server answered. A read of the card under
 * way may have left before the change: its late answer would put the user as it was back over
 * the card, which is not read again after the change, so it is called off first. The lists'
 * first pages are read again after any change (refreshUser), which calls off theirs.
 */
export async function putUser(qc: QueryClient, u: User) {
  await qc.cancelQueries({ queryKey: qk.user(u.id), exact: true });
  qc.setQueryData(qk.user(u.id), u);
  qc.setQueriesData<UsersPage | InfiniteData<UsersPage, number>>({ queryKey: [...qk.users, "list"] }, (d) => d && withUserRow(d, u));
  qc.setQueriesData<UsersPage | InfiniteData<UsersPage, number>>({ queryKey: [...qk.users, "pages"] }, (d) => d && withUserRow(d, u));
}

/** Every view of the users read again, with the counts of the dashboard, the folders and the groups. */
function refreshUsers(qc: QueryClient) {
  void qc.invalidateQueries({ queryKey: qk.users });
  void qc.invalidateQueries({ queryKey: qk.overview });
  void qc.invalidateQueries({ queryKey: qk.folders });
  void qc.invalidateQueries({ queryKey: qk.groups });
}

/**
 * What a change of one user moves, read again: its own views (`views`; the card left out when
 * the answer gave it), the first page of every list and the counts: the dashboard's, the
 * folders', the groups' and whom the removal of the inactive reaches.
 */
export function refreshUser(qc: QueryClient, id: number, opts: { views?: ReadonlySet<string>; cardTold?: boolean } = {}) {
  const views = opts.views ?? USER_VIEWS;
  void qc.invalidateQueries({ queryKey: qk.users, predicate: (q) => touchedByUser(q.queryKey, id, views, !!opts.cardTold) });
  if (views === DEVICE_VIEWS) return;
  void qc.invalidateQueries({ queryKey: [...qk.users, "inactive"] });
  void qc.invalidateQueries({ queryKey: qk.overview });
  void qc.invalidateQueries({ queryKey: qk.folders });
  void qc.invalidateQueries({ queryKey: qk.groups });
}

/** Mutations that change users refresh the views of them they change (see UserScope). */
export function useUserMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, scope: UserScope = "user") {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: async (answer) => {
      const u = scope === "user" ? userOf(answer) : undefined;
      if (u) await putUser(qc, u);
    },
    onSettled: (answer, _error, args) => {
      const id = userIdOf(args);
      if (scope === "users" || id === undefined) return refreshUsers(qc);
      refreshUser(qc, id, { views: scope === "devices" ? DEVICE_VIEWS : USER_VIEWS, cardTold: scope === "user" && userOf(answer) !== undefined });
    },
  });
}

export const userActions = {
  create: (body: Schemas["CreateUserInputBody"]) => unwrap(api.POST("/api/v1/users", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchUserInputBody"] }) =>
    unwrap(api.PATCH("/api/v1/users/{id}", { params: { path: { id } }, body })),
  extend: ({ id, ...body }: { id: number } & Schemas["ExtendInputBody"]) => unwrap(api.POST("/api/v1/users/{id}/extend", { params: { path: { id } }, body })),
  reset: (id: number) => unwrap(api.POST("/api/v1/users/{id}/reset-traffic", { params: { path: { id } } })),
  /** A new link; notify_telegram asks the bot to send it to the client. */
  reissue: ({ id, notify_telegram }: { id: number; notify_telegram: boolean }) =>
    unwrap(api.POST("/api/v1/users/{id}/reissue", { params: { path: { id } }, body: { notify_telegram } })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/users/{id}", { params: { path: { id } } })),
  batch: (body: Schemas["CreateUsersBatchInputBody"]) => unwrap(api.POST("/api/v1/users/batch", { body })),
  bulk: (body: Schemas["BulkInputBody"]) => unwrap(api.POST("/api/v1/users/bulk", { body })),
  bulkPreview: (body: Schemas["BulkInputBody"]) => unwrap(api.POST("/api/v1/users/bulk/preview", { body })),
  setNextTariff: ({ id, ...body }: { id: number } & Schemas["NextTariffInputBody"]) =>
    unwrap(api.PUT("/api/v1/users/{id}/next-tariff", { params: { path: { id } }, body })),
  clearNextTariff: (id: number) => unwrap(api.DELETE("/api/v1/users/{id}/next-tariff", { params: { path: { id } } })),
  unbindDevice: ({ id, device }: { id: number; device: number }) =>
    unwrap(api.DELETE("/api/v1/users/{id}/bound-devices/{device}", { params: { path: { id, device } } })),
  renameDevice: ({ id, device, name }: { id: number; device: number; name: string }) =>
    unwrap(api.PATCH("/api/v1/users/{id}/bound-devices/{device}", { params: { path: { id, device } }, body: { name } })),
  banDevice: ({ id, device }: { id: number; device: number }) => unwrap(api.POST("/api/v1/users/{id}/bound-devices/{device}/ban", { params: { path: { id, device } } })),
  unbanDevice: ({ id, ban }: { id: number; ban: number }) => unwrap(api.DELETE("/api/v1/users/{id}/device-bans/{ban}", { params: { path: { id, ban } } })),
  /** Close the user's open connections and keep the access: on every node, or one node's of one set of keys. */
  resetConnections: ({ id, ...body }: { id: number } & Schemas["ResetConnectionsInputBody"]) =>
    unwrap(api.POST("/api/v1/users/{id}/reset-connections", { params: { path: { id } }, body })),
};

/** One paid period: a month up to the billing day, or 30 days without one. */
export const onePeriod = (u: Pick<User, "billing_day">): Schemas["ExtendInputBody"] => (u.billing_day != null ? { months: 1 } : { days: 30 });

/** enabled false: nothing is asked (a picker that does not offer folders). */
export function useFolders(enabled = true) {
  return useQuery({ queryKey: qk.folders, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/folders", { signal })), enabled });
}

/**
 * A folder's change, the folders read again with it; `users` false: it moves no user (a new
 * folder, its name, colour or place: the rows show folders by the folders' list), and the
 * users' views, every page of every list among them, are not asked again.
 */
export function useFolderMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { users?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.folders });
      if (opts.users !== false) void qc.invalidateQueries({ queryKey: qk.users });
    },
  });
}

export function useCustomFields() {
  return useQuery({ queryKey: qk.customFields, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/custom-fields", { signal })) });
}

/**
 * A field's change, the fields read again with it; one that takes values off the users and the
 * nodes (a field deleted) asks them again too. `values` false: a new field, its name or place:
 * the cards show the fields by the fields' list.
 */
export function useCustomFieldMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { values?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.customFields });
      if (opts.values === false) return;
      void qc.invalidateQueries({ queryKey: qk.users });
      void qc.invalidateQueries({ queryKey: qk.nodes });
    },
  });
}

/** A list's order saved at each move: keys, the lists that show it, the one moved first; ids, the order a save sends; onError, says why a save was refused. */
export type OrderSave<TArgs> = { keys: readonly [QueryKey, ...QueryKey[]]; save: (args: TArgs) => Promise<unknown>; ids: (args: TArgs) => readonly number[]; onError: (e: unknown) => void };

/**
 * The order of a list saved at each move of its arrows (PUT …/order): the cache shows a move at
 * once, so the arrows never wait and keep the focus; the saves go one after another in the order
 * they were made, and the lists are read again after the last one, a refused one too (the
 * panel's order is the one to show then).
 */
export function orderMutationOptions<TArgs>(qc: QueryClient, { keys, save, ids, onError }: OrderSave<TArgs>): UseMutationOptions<unknown, Error, TArgs> {
  const [list] = keys;
  const mutationKey = ["order", ...list];
  return {
    mutationKey,
    scope: { id: mutationKey.join("/") },
    mutationFn: save,
    onMutate: async (args) => {
      // A read under way would put the order before the move back over it.
      await qc.cancelQueries({ queryKey: list });
      qc.setQueryData<{ id: number }[]>(list, (cur) => cur && withOrder(cur, ids(args)));
    },
    onError,
    onSettled: () => {
      // The saves still to come carry the order shown: a read now would show one already left.
      if (qc.isMutating({ mutationKey }) > 1) return;
      for (const key of keys) void qc.invalidateQueries({ queryKey: key });
    },
  };
}

export function useOrderMutation<TArgs>(o: OrderSave<TArgs>) {
  return useMutation(orderMutationOptions(useQueryClient(), o));
}

export const customFieldActions = {
  create: (body: Schemas["CreateCustomFieldInputBody"]) => unwrap(api.POST("/api/v1/custom-fields", { body })),
  rename: ({ id, label }: { id: number; label: string }) => unwrap(api.PATCH("/api/v1/custom-fields/{id}", { params: { path: { id } }, body: { label } })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/custom-fields/{id}", { params: { path: { id } } })),
  order: (body: Schemas["OrderCustomFieldsInputBody"]) => unwrap(api.PUT("/api/v1/custom-fields/order", { body })),
};

export const folderActions = {
  create: (body: Schemas["CreateFolderInputBody"]) => unwrap(api.POST("/api/v1/folders", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchFolderInputBody"] }) => unwrap(api.PATCH("/api/v1/folders/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/folders/{id}", { params: { path: { id } } })),
  order: (ids: number[]) => unwrap(api.PUT("/api/v1/folders/order", { body: { ids } })),
};

/** The templates of clients: what a new client gets over its tariff, a batch's names. */
export function useUserTemplates() {
  return useQuery({ queryKey: qk.userTemplates, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/user-templates", { signal })) });
}

export function useUserTemplateMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>) {
  const qc = useQueryClient();
  return useMutation({ mutationFn: fn, onSettled: () => void qc.invalidateQueries({ queryKey: qk.userTemplates }) });
}

export const userTemplateActions = {
  create: (body: Schemas["UserTemplateBody"]) => unwrap(api.POST("/api/v1/user-templates", { body })),
  update: ({ id, body }: { id: number; body: Schemas["UserTemplateBody"] }) => unwrap(api.PUT("/api/v1/user-templates/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/user-templates/{id}", { params: { path: { id } } })),
};

/**
 * The groups of clients: each with its clients, tariffs, servers and the addresses shown by it.
 * enabled false: nothing is asked (a picker that does not offer groups).
 */
export function useGroups(enabled = true) {
  return useQuery({ queryKey: qk.groups, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/groups", { signal })), enabled });
}

/**
 * A group decides what its clients see: the users, the tariffs (their groups) and the
 * addresses' audiences are read again with the groups. `users` false: a change that moves no
 * client's view (a new group, its place, its own page): the users are not asked again.
 */
export function useGroupMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>, opts: { users?: boolean } = {}) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.groups });
      if (opts.users !== false) void qc.invalidateQueries({ queryKey: qk.users });
      void qc.invalidateQueries({ queryKey: qk.tariffs });
      void qc.invalidateQueries({ queryKey: qk.inbounds });
    },
  });
}

export const groupActions = {
  create: (body: Schemas["CreateGroupInputBody"]) => unwrap(api.POST("/api/v1/groups", { body })),
  update: ({ id, body }: { id: number; body: Schemas["PatchGroupInputBody"] }) => unwrap(api.PATCH("/api/v1/groups/{id}", { params: { path: { id } }, body })),
  remove: (id: number) => unwrap(api.DELETE("/api/v1/groups/{id}", { params: { path: { id } } })),
  order: (ids: number[]) => unwrap(api.PUT("/api/v1/groups/order", { body: { ids } })),
  /** The group's own subscription page: config saved as its own. */
  // A brand left out stays the group's as it is.
  putPage: ({ id, ...body }: { id: number; config: Schemas["Page"]; brand?: string; brand_accent?: string }) => unwrap(api.PUT("/api/v1/groups/{id}/page", { params: { path: { id } }, body })),
  /** The panel's page for the group again. */
  removePage: (id: number) => unwrap(api.DELETE("/api/v1/groups/{id}/page", { params: { path: { id } } })),
};

/** The subscription page a group's clients see: its own, or the panel's (own false). */
export function useGroupPage(id: number | undefined) {
  return useQuery({
    queryKey: qk.groupPage(id ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/groups/{id}/page", { params: { path: { id: id! } }, signal })),
    enabled: !!id,
  });
}

/** One node's traffic by the hour (24 h, 7 days) or by the day (30 days). */
export function useNodeTraffic(id: number | undefined, range: "24h" | "7d" | "30d") {
  return useQuery({
    queryKey: qk.nodeTraffic(id ?? 0, range),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/traffic", { params: { path: { id: id! }, query: { range } }, signal })),
    enabled: !!id,
    // Another range of the same node keeps its chart while loading; another node never
    // shows the previous one's.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === (id ?? 0) ? prev : undefined),
    refetchInterval: 60_000,
  });
}

/** What the mikan apps reported of a node's inbounds in the last hour, day or week, by network. */
export function useNodeReports(id: number | undefined, range: "1h" | "24h" | "7d") {
  return useQuery({
    queryKey: qk.nodeReports(id ?? 0, range),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/device-reports", { params: { path: { id: id! }, query: { range } }, signal })),
    enabled: !!id,
    // Another range of the same node keeps its list while loading; another node never shows
    // the previous one's.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === (id ?? 0) ? prev : undefined),
    // A week sums a week of ten-minute rows, and a minute adds little to it.
    refetchInterval: range === "7d" ? 300_000 : 60_000,
  });
}

/** A node's latest automatic changes, newest first, with why the detector made each one. */
export function useNodeAutoEvents(id: number | undefined) {
  return useQuery({
    queryKey: qk.nodeAutoEvents(id ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/auto-events", { params: { path: { id: id! } }, signal })),
    enabled: !!id,
    refetchInterval: 60_000,
  });
}

const NODE_CLIENTS_PAGE = 50;

/** Who went through a node, the latest seen first, a page at a time; q is a part of the name. */
export function useNodeClients(id: number | undefined, q: string) {
  return useInfiniteQuery({
    queryKey: qk.nodeClients(id ?? 0, q),
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) =>
      unwrap(api.GET("/api/v1/nodes/{id}/clients", { params: { path: { id: id! }, query: { q: q || undefined, limit: NODE_CLIENTS_PAGE, offset: pageParam } }, signal })),
    getNextPageParam: nextOffset,
    enabled: !!id,
    // Another search keeps the last list while it loads; another node never shows the previous one's.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === (id ?? 0) ? prev : undefined),
    refetchInterval: (query) => 30_000 * Math.max(1, query.state.data?.pages.length ?? 1),
  });
}

/** What every node carried in a range, biggest first: the dashboard's share of each. */
export function useNodeShares(range: "24h" | "7d" | "30d", enabled = true) {
  return useQuery({
    queryKey: qk.nodeShares(range),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/stats/nodes", { params: { query: { range } }, signal })),
    placeholderData: keepPreviousData,
    refetchInterval: 60_000,
    enabled,
  });
}

export function usePools() {
  return useQuery({ queryKey: qk.pools, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/pools", { signal })) });
}

export function usePackages() {
  return useQuery({ queryKey: qk.packages, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/packages", { signal })) });
}

export function useUserGrants(id: number) {
  return useQuery({ queryKey: qk.userGrants(id), queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/grants", { params: { path: { id } }, signal })) });
}


/** Promo codes and their history are what the API's schema says they are. */
export type PromoCode = Schemas["PromoCodeView"];
export type PromoRedemption = Schemas["PromoRedemptionView"];
type PromoBody = Schemas["PromoBody"];

// The promo lists come a page at a time, the next one by its offset ("show more").
const PROMO_PAGE = 100;

export function usePromocodes() {
  return useInfiniteQuery({
    queryKey: [...qk.promocodes, "list"],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) => unwrap(api.GET("/api/v1/promocodes", { params: { query: { limit: PROMO_PAGE, offset: pageParam } }, signal })),
    getNextPageParam: nextOffset,
  });
}

/** The activations, newest first; q is searched on the server (a part of the code, a client's id). */
export function usePromoRedemptions(q: string) {
  return useInfiniteQuery({
    queryKey: [...qk.promocodeRedemptions, q],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) =>
      unwrap(api.GET("/api/v1/promocodes/redemptions", { params: { query: { limit: PROMO_PAGE, offset: pageParam, q: q || undefined } }, signal })),
    getNextPageParam: nextOffset,
    placeholderData: keepPreviousData,
  });
}

export function usePromoMutations() {
  const queryClient = useQueryClient();
  // The codes and their activations, both under qk.promocodes: one call, as a second one on the
  // activations would call off the read of them the first had started and start it again.
  const refresh = () => queryClient.invalidateQueries({ queryKey: qk.promocodes });
  const create = useMutation({
    mutationFn: (body: PromoBody) => unwrap(api.POST("/api/v1/promocodes", { body })),
    onSuccess: refresh,
  });
  const update = useMutation({
    mutationFn: ({ id, body }: { id: number; body: PromoBody }) => unwrap(api.PUT("/api/v1/promocodes/{id}", { params: { path: { id } }, body })),
    onSuccess: refresh,
  });
  const toggle = useMutation({
    mutationFn: ({ id, enabled }: { id: number; enabled: boolean }) => unwrap(api.POST("/api/v1/promocodes/{id}/enabled", { params: { path: { id } }, body: { enabled } })),
    onSuccess: refresh,
  });
  return { create, update, toggle };
}

export const promoActions = {
  remove: (id: number) => unwrap(api.DELETE("/api/v1/promocodes/{id}", { params: { path: { id } } })),
};

/**
 * A pool changed or went: everything that shows pools is asked again - the tariffs' limits
 * in it, the protocols that belong to it and the packages bought into it.
 */
export function invalidatePoolRelated(qc: QueryClient) {
  for (const key of [qk.pools, qk.tariffs, qk.inbounds, qk.packages]) void qc.invalidateQueries({ queryKey: key });
}

/** The bot's settings and state. A broadcast in progress moves every second; otherwise little changes.
 * enabled false: nothing is asked, for a view that needs the bot only while something is open. */
export function useTelegram(enabled = true) {
  return useQuery({
    queryKey: qk.telegram,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/telegram", { signal })),
    refetchInterval: (q) => (q.state.data?.broadcast?.active ? 2_000 : 10_000),
    enabled,
  });
}

/** How many speed tests of a node are kept and shown; the list and the cache agree on it. */
export const SPEEDTESTS_LIMIT = 30;

/** A node's speed tests, newest first; nothing is asked until there is a node. */
export function useSpeedTests(node: number | undefined) {
  return useQuery({
    queryKey: qk.speedTests(node ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/speedtests", { params: { path: { id: node! }, query: { limit: SPEEDTESTS_LIMIT } }, signal })),
    enabled: !!node,
  });
}

/** The known apps and which of them the admin turned away. */
export function useSubApps() {
  return useQuery({ queryKey: qk.subApps, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-apps", { signal })) });
}

/** The ids of the apps turned away in Settings → Subscription → Apps: the subscription page does not offer them. */
export function useBlockedAppIds(): string[] {
  const known = useSubApps();
  return useMemo(() => (known.data?.apps ?? []).filter((a) => a.blocked).map((a) => a.id), [known.data]);
}

const subPageAppsQuery = {
  queryKey: qk.subPageApps,
  queryFn: ({ signal }: { signal: AbortSignal }) => unwrap(api.GET("/api/v1/sub-page/apps", { signal })),
};

/** The subscription page's apps: what the admin changed of them, the built-in ones and the catalogue every page shows. */
export function useSubPageApps() {
  return useQuery(subPageAppsQuery);
}

/**
 * Saves the page's apps. PUT takes the whole document, so change is made to the document as
 * the server has it a moment before, read again rather than the one in the cache: a dialog's
 * save keeps what another admin or tab saved meanwhile. The answer is the new view, kept as
 * the query's.
 */
export function useSubPageAppsMutation() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (change: (apps: Schemas["AppsConfig"]) => Schemas["AppsConfig"]) => {
      const now = await qc.fetchQuery({ ...subPageAppsQuery, staleTime: 0 });
      return unwrap(api.PUT("/api/v1/sub-page/apps", { body: change(now.apps) }));
    },
    onSuccess: (view) => qc.setQueryData(qk.subPageApps, view),
  });
}

/** Uploads an app's icon (the file in base64) or, with no data, removes it; the apps' view is read again for its icons. */
export function useAppIconMutation() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, data }: { id: string; data?: string }) =>
      data ? unwrap(api.PUT("/api/v1/sub-page/apps/{id}/icon", { params: { path: { id } }, body: { data } })) : unwrap(api.DELETE("/api/v1/sub-page/apps/{id}/icon", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: qk.subPageApps }),
  });
}

/** The response rules of the subscription, and what the editor needs to keep within their limits. */
export function useSubRules() {
  return useQuery({ queryKey: qk.subRules, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-rules", { signal })) });
}

/** The subscription templates of every core, without their texts, and how many a core may have. */
export function useSubTemplates() {
  return useQuery({ queryKey: qk.subTemplates, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-templates", { signal })) });
}

/** One subscription template with its text; its text is hidden from a key or an operator not shown secrets. */
export function useSubTemplate(id: number | undefined) {
  return useQuery({
    queryKey: qk.subTemplate(id ?? 0),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-templates/{id}", { params: { path: { id: id! } }, signal })),
    enabled: id !== undefined,
  });
}

/** The catalog of ready subscription templates: mikan's own and the community's, without their texts. */
export function useReadySubTemplates() {
  return useQuery({ queryKey: qk.readySubTemplates, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-templates/ready", { signal })), staleTime: Infinity });
}

/** The latest requests of a user's subscription, newest first. */
export function useUserSubLog(id: number) {
  return useQuery({ queryKey: qk.userSubLog(id), queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/sub-log", { params: { path: { id }, query: { limit: 50 } }, signal })) });
}

export function useNodeProfiles() {
  return useQuery({ queryKey: qk.nodeProfiles, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/node-profiles", { signal })) });
}

/** The external proxies of the server's routing, their secrets never. */
export function useRoutingOutbounds() {
  return useQuery({ queryKey: qk.routingOutbounds, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/outbounds", { signal })) });
}

/** The groups of ways out a node's core picks from. */
export function useRoutingGroups() {
  return useQuery({ queryKey: qk.routingGroups, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/groups", { signal })) });
}

/** The profiles of rules, each with its rules in order and the nodes it is assigned to. */
export function useRoutingProfiles() {
  return useQuery({ queryKey: qk.routingProfiles, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/profiles", { signal })) });
}

/** A node's profiles in order and how the node applied them, followed as the nodes' list is. */
export function useNodeRouting(id: number) {
  return useQuery({
    queryKey: qk.nodeRouting(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/routing", { params: { path: { id } }, signal })),
    refetchInterval: 30_000,
  });
}

/** The geo bases the panel holds; followed closely while they download. */
export function useRoutingGeo() {
  return useQuery({
    queryKey: qk.routingGeo,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/geo", { signal })),
    refetchInterval: (q) => (q.state.data?.refreshing ? 3_000 : false),
  });
}

/** The categories (geosite) or codes (geoip) of a loaded base, for a rule's form. */
export function useRoutingGeoNames(kind: GeoKind, enabled: boolean) {
  return useQuery({
    queryKey: qk.routingGeoNames(kind),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/routing/geo/names", { params: { query: { kind } }, signal })),
    enabled,
    staleTime: 300_000,
  });
}

/** A change of the routing: every part of it is read again after it. */
export function useRoutingMutation<TArgs, TResult>(fn: (args: TArgs) => Promise<TResult>) {
  const qc = useQueryClient();
  return useMutation({ mutationFn: fn, onSettled: () => void qc.invalidateQueries({ queryKey: qk.routing }) });
}

type ProfileRule = { profile: number; rule: number };

export const routingActions = {
  createOutbound: (body: Schemas["EgressOutboundInput"]) => unwrap(api.POST("/api/v1/routing/outbounds", { body })),
  updateOutbound: ({ id, body }: { id: number; body: Schemas["EgressOutboundInput"] }) => unwrap(api.PATCH("/api/v1/routing/outbounds/{id}", { params: { path: { id } }, body })),
  removeOutbound: (id: number) => unwrap(api.DELETE("/api/v1/routing/outbounds/{id}", { params: { path: { id } } })),
  createGroup: (body: Schemas["EgressGroupInput"]) => unwrap(api.POST("/api/v1/routing/groups", { body })),
  updateGroup: ({ id, body }: { id: number; body: Schemas["EgressGroupInput"] }) => unwrap(api.PATCH("/api/v1/routing/groups/{id}", { params: { path: { id } }, body })),
  removeGroup: (id: number) => unwrap(api.DELETE("/api/v1/routing/groups/{id}", { params: { path: { id } } })),
  createProfile: (body: Schemas["RoutingProfileInput"]) => unwrap(api.POST("/api/v1/routing/profiles", { body })),
  updateProfile: ({ id, body }: { id: number; body: Schemas["RoutingProfileInput"] }) => unwrap(api.PATCH("/api/v1/routing/profiles/{id}", { params: { path: { id } }, body })),
  removeProfile: (id: number) => unwrap(api.DELETE("/api/v1/routing/profiles/{id}", { params: { path: { id } } })),
  createRule: ({ profile, body }: { profile: number; body: Schemas["RoutingRuleInput"] }) => unwrap(api.POST("/api/v1/routing/profiles/{id}/rules", { params: { path: { id: profile } }, body })),
  updateRule: ({ profile, rule, body, signal }: ProfileRule & { body: Schemas["RoutingRuleInput"]; signal?: AbortSignal }) =>
    unwrap(api.PATCH("/api/v1/routing/profiles/{id}/rules/{rule_id}", { params: { path: { id: profile, rule_id: rule } }, body, signal })),
  removeRule: ({ profile, rule }: ProfileRule) => unwrap(api.DELETE("/api/v1/routing/profiles/{id}/rules/{rule_id}", { params: { path: { id: profile, rule_id: rule } } })),
  orderRules: ({ profile, ids }: { profile: number; ids: number[] }) => unwrap(api.PUT("/api/v1/routing/profiles/{id}/rules/order", { params: { path: { id: profile } }, body: { ids } })),
  setNodeProfiles: ({ node, profiles }: { node: number; profiles: Schemas["NodeProfile"][] }) => unwrap(api.PUT("/api/v1/nodes/{id}/routing", { params: { path: { id: node } }, body: { profiles } })),
  probe: ({ node, target }: { node: number; target: string }) => unwrap(api.POST("/api/v1/nodes/{id}/routing/probe", { params: { path: { id: node } }, body: { target } })),
  test: ({ node, body }: { node: number; body: Schemas["RouteTestInput"] }) => unwrap(api.POST("/api/v1/nodes/{id}/routing/test", { params: { path: { id: node } }, body })),
  configureGeo: (body: Schemas["GeoConfig"]) => unwrap(api.PATCH("/api/v1/routing/geo", { body })),
  refreshGeo: (kinds?: GeoKind[]) => unwrap(api.POST("/api/v1/routing/geo/refresh", { body: { kinds } })),
};

export function useSubSnippets(core?: "all" | "mihomo" | "singbox" | "xray") {
  return useQuery({
    queryKey: [...qk.subSnippets, core ?? ""] as const,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-snippets", { params: { query: core ? { core } : {} }, signal })),
  });
}
