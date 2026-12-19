// The users (clients): the lists, a user's card and its views, and what a change of them reads
// again (user-cache.ts says how).
import { infiniteQueryOptions, keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type InfiniteData, type Query, type QueryClient, type QueryFilters, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import type { UsersSearch } from "../../admin/search";
import { offsetAfter } from "../../lib/paging";
import { api, unwrap, type Schemas, type User } from "../client";
import { boundaryOf, DEVICE_VIEWS, moreStale, touchedByUser, USER_VIEWS, userIdOf, userOf, withUserRow, type MorePage, type UsersPage } from "../user-cache";
import { qk } from "./keys";
import { nextPageOf } from "./users-model";

/** What the list is asked for: left out, a part of the filter is "any" (hidden: everyone, as
 * the API has it; the Users page asks for "hide"). */
type UsersFilter = Pick<UsersSearch, "q" | "folder" | "group" | "source" | "sort" | "order"> & {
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
  sort: f.sort,
  order: f.order,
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

/** A page of a list of users `offset` rows in, as the panel gives it. */
type UsersAsk = (offset: number, signal: AbortSignal) => Promise<UsersPage>;

/**
 * The pages after the first one of the users page's list, from `firstEnd` rows in: where the
 * first page ended, so a row it had to leave out is not skipped.
 */
export function usersMoreOptions(f: UsersFilter, limit: number, firstEnd: number, ask: UsersAsk) {
  return infiniteQueryOptions({
    queryKey: qk.usersMore(f, limit),
    initialPageParam: firstEnd,
    // Each page keeps where the first page (as the cache has it) ended when the page was asked
    // for, not when it came: a poll of the first page that comes meanwhile may count a client
    // added after the page was read, and the page would seem to follow it (moreStale). At worst
    // the pages are read once more, never with a row left out.
    queryFn: async ({ pageParam, signal, client }): Promise<MorePage> => {
      const after = boundaryOf(client.getQueryData<UsersPage>(qk.usersHead(f, limit)));
      return { ...(await ask(pageParam, signal)), after };
    },
    getNextPageParam: (last, _pages, offset) => offsetAfter(offset, last),
  });
}

/**
 * The users page's list, a page at a time. The first page alone is polled and asked again
 * when the tab comes back: it holds the counts and the top of the list, and every page asked
 * again at each poll and each change cost the panel a scan of all its users a page. The pages
 * after it ("show more") are asked again when who is in the list may have changed: a user
 * added or deleted here, a bulk action, or a first page that ends elsewhere than when they
 * were asked for (a client added or gone in the background, moreStale). A change of one user
 * puts its row in them from the answer, and reads them again if a read of them was under way,
 * a read of the next page aside: that one goes on (putUser). A picker asks for fewer a page
 * (`limit`) and polls nothing.
 */
export function useUsersPages(f: UsersFilter, opts: { limit?: number; poll?: boolean } = {}): UsersPages {
  const limit = opts.limit ?? USERS_PAGE;
  const ask: UsersAsk = (offset, signal) => unwrap(api.GET("/api/v1/users", { params: { query: { ...usersQuery(f), limit, offset } }, signal }));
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
    ...usersMoreOptions(f, limit, head.data?.items.length || limit, ask),
    enabled: wanted,
    staleTime: MORE_FRESH_MS,
    refetchOnWindowFocus: false,
  });
  const first = head.isPlaceholderData ? undefined : head.data;
  // Where the first page ends now, while the pages after it follow another end: they are read
  // again, once for each new end; a read that failed waits for the button or the next end. A
  // read of the next page under way is let come first and read again with them: called off, the
  // button would have to be pressed again (a change of a client that moves the end, #384).
  const stale = wanted && moreStale(first, more.data?.pages) ? boundaryOf(first) : "";
  const { refetch: refetchMore, isFetchingNextPage: nextUnderWay } = more;
  useEffect(() => {
    if (stale && !nextUnderWay) void refetchMore();
  }, [stale, nextUnderWay, refetchMore]);
  const loaded = wanted ? more.data?.pages : undefined;
  // The same array while no page changed: the list's rows are worked out from it.
  const pages = useMemo(() => head.data && [head.data, ...(loaded ?? [])], [head.data, loaded]);
  return {
    head,
    pages,
    ...nextPageOf(more, { wanted, loaded, first, stale }),
    fetchNextPage: () => (!wanted ? setMoreOf(filter) : stale ? void refetchMore() : void more.fetchNextPage()),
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
 * The reads of the pages after the first under way, or waiting to go on (offline, or a retry
 * while the tab is hidden): the answer of one replaces all its pages.
 */
const MORE_READS: QueryFilters = { queryKey: [...qk.users, "pages"], predicate: (q) => q.queryKey[4] === "more" && q.state.fetchStatus !== "idle" };

/** A read of the next page of them ("show more"), as InfiniteQueryObserver.fetchNextPage asks for it. */
const nextPageRead = (q: Query) => q.state.fetchMeta?.fetchMore?.direction === "forward";

/** Once the read of `q` under way has come, `fix` goes over what it wrote; called off or failed, it wrote nothing. */
function afterRead(qc: QueryClient, q: Query, fix: (d: InfiniteData<UsersPage, number>) => InfiniteData<UsersPage, number>) {
  const stop = qc.getQueryCache().subscribe((e) => {
    if (e.query !== q) return;
    if (e.type === "removed") return stop();
    if (e.type !== "updated") return;
    // A read of all the pages in its place brings the rows as they are when it left; one more
    // read of the next page takes the pages kept here, as this one did, and is waited for.
    if (e.action.type === "fetch" && !nextPageRead(q)) return stop();
    // A write of the cache meanwhile (setQueryData) leaves the read under way.
    if (q.state.fetchStatus !== "idle") return;
    stop();
    if (e.action.type !== "success" || e.action.manual) return;
    // Written once every listener has seen the read come: written here, it would reach the
    // listeners of the other changes first, as a write of the cache, and they would miss the read.
    // Undefined, when the row was not in the pages, writes nothing.
    queueMicrotask(() =>
      qc.setQueryData<InfiniteData<UsersPage, number>>(q.queryKey, (d) => {
        const next = d && fix(d);
        return next === d ? undefined : next;
      }),
    );
  });
}

/**
 * The card and every row of the user show it as the server answered. Reads under way may have
 * left before the change, and their late answer would put the user as it was back, so they are
 * called off first. The card is not read again after the change: the answer gave it. The pages
 * after the first are, at once: called off alone, they would keep following the end they did
 * (moreStale would not ask again), and a first read of them would never come. A read of the
 * next page goes on instead, or the button would have to be pressed again: it comes with the
 * pages as they were when it left, and the row is put in them again then. The lists' first
 * pages are read again after any change (refreshUser), which calls off theirs.
 */
export async function putUser(qc: QueryClient, u: User) {
  const reads = qc.getQueryCache().findAll(MORE_READS);
  const nextReads = reads.filter(nextPageRead);
  const rereads = reads.filter((q) => !nextReads.includes(q));
  for (const q of nextReads) afterRead(qc, q, (d) => withUserRow(d, u));
  await Promise.all([qc.cancelQueries({ queryKey: qk.user(u.id), exact: true }), qc.cancelQueries({ predicate: (q) => rereads.includes(q) })]);
  qc.setQueryData(qk.user(u.id), u);
  qc.setQueriesData<UsersPage | InfiniteData<UsersPage, number>>({ queryKey: [...qk.users, "list"] }, (d) => d && withUserRow(d, u));
  qc.setQueriesData<UsersPage | InfiniteData<UsersPage, number>>({ queryKey: [...qk.users, "pages"] }, (d) => d && withUserRow(d, u));
  void qc.refetchQueries({ predicate: (q) => rereads.includes(q) });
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
  grantBoost: ({ id, body }: { id: number; body: Schemas["GrantBoostInputBody"] }) =>
    unwrap(api.POST("/api/v1/users/{id}/boost", { params: { path: { id } }, body })),
  revokeBoost: (id: number) => unwrap(api.DELETE("/api/v1/users/{id}/boost", { params: { path: { id } } })),
};

/** One paid period: a month up to the billing day, or 30 days without one. */
export const onePeriod = (u: Pick<User, "billing_day">): Schemas["ExtendInputBody"] => (u.billing_day != null ? { months: 1 } : { days: 30 });

export function useUserGrants(id: number) {
  return useQuery({ queryKey: qk.userGrants(id), queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/grants", { params: { path: { id } }, signal })) });
}

/** The latest requests of a user's subscription, newest first. */
export function useUserSubLog(id: number) {
  return useQuery({ queryKey: qk.userSubLog(id), queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users/{id}/sub-log", { params: { path: { id }, query: { limit: 50 } }, signal })) });
}
