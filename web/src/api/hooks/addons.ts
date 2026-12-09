// The addons: the payment methods and the marketplace's, the subscribers' bot, and the built-in
// tools (the torrent blocker, the filters, the traffic by site, the DNS at the exit).
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../client";
import { qk } from "./keys";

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
