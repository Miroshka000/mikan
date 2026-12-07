// The figures of the dashboard: the users' counts, the traffic of the servers and of each node.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../client";
import { qk } from "./keys";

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
