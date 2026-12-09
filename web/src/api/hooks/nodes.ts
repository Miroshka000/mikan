// The nodes and the protocols on them: their state, traffic, reports, clients and speed tests.
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { nextOffset } from "../../lib/paging";
import { api, unwrap } from "../client";
import { qk } from "./keys";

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

/** The panel's own node; `enabled` false on a panel installed alone, which has none (useLocalNode). */
export function useNode(enabled = true) {
  return useQuery({ queryKey: qk.node, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/node", { signal })), refetchInterval: 10_000, enabled });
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

export function useNodeProfiles() {
  return useQuery({ queryKey: qk.nodeProfiles, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/node-profiles", { signal })) });
}
