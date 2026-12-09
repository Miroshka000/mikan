// The reads of a node's cascade and WARP that several screens share («Выход и каскад», the
// protocol forms, the topology): one key, one fetcher and one freshness for each.
import { queryOptions } from "@tanstack/react-query";
import { api, unwrap } from "../../api/client";
import { qk } from "../../api/hooks";

/** A node keeps a probe's answer for a minute: reading the cascade again sooner learns nothing new. */
const PROBE_FRESH_MS = 60_000;

/** A node's cascade. Reading it runs the node's checks of its exits, so nothing reads it on a timer or on a return to the tab. */
export const cascadeQuery = (id: number) =>
  queryOptions({
    queryKey: qk.cascade(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/cascade", { params: { path: { id } }, signal })),
    staleTime: PROBE_FRESH_MS,
    refetchOnWindowFocus: false,
  });

/** WARP on a node, as the node reports it. Reading it asks the node, so a return to the tab does not, as for the cascade. */
export const warpQuery = (id: number) =>
  queryOptions({
    queryKey: qk.warp(id),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/nodes/{id}/warp", { params: { path: { id } }, signal })),
    refetchOnWindowFocus: false,
  });
