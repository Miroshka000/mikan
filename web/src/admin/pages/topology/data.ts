// The topology's own reads besides the nodes and protocols the page polls: each node's
// cascade (its transit and the probes of its exits) and the WARP of the nodes that send
// anything through it. Reading a cascade runs the probes on its node, so a cascade is read
// when the view opens, by «Обновить пробы» and after a change, never on a timer or a focus.
// A bulk endpoint of every node's cascade would replace the query per node here.
import { useQueries, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, unwrap, type Schemas } from "../../../api/client";
import { qk } from "../../../api/hooks";

type Cascade = Schemas["CascadeView"];
type Warp = Schemas["WarpView"];

/** A node keeps a probe's answer for a minute: reading it again sooner asks for nothing new. */
const PROBE_FRESH_MS = 60_000;

type Parts<T> = { data: (T | undefined)[]; failed: boolean[]; fetching: boolean };

// At module level: an inline combine would run on every render. Plain arrays, so the query
// layer can keep the result's identity while nothing in it changed.
function combineParts<T>(results: UseQueryResult<T>[]): Parts<T> {
  return { data: results.map((r) => r.data), failed: results.map((r) => r.isError), fetching: results.some((r) => r.isFetching) };
}

function byId<T>(ids: readonly number[], data: readonly (T | undefined)[]): ReadonlyMap<number, T> {
  return new Map(ids.flatMap((id, i) => (data[i] === undefined ? [] : [[id, data[i]] as const])));
}

export type Cascades = {
  /** The cascades read so far, by node. */
  byNode: ReadonlyMap<number, Cascade>;
  /** The nodes whose cascade could not be read. */
  failed: readonly number[];
  fetching: boolean;
  /** Reads every cascade again: the probes run anew. */
  refetch: () => void;
};

/** The cascades of `ids`; keep `ids` the same array while the nodes are the same. */
export function useCascades(ids: readonly number[]): Cascades {
  const qc = useQueryClient();
  const parts = useQueries({
    queries: ids.map((id) => ({
      queryKey: qk.cascade(id),
      queryFn: ({ signal }: { signal: AbortSignal }) => unwrap(api.GET("/api/v1/nodes/{id}/cascade", { params: { path: { id } }, signal })),
      staleTime: PROBE_FRESH_MS,
      refetchOnWindowFocus: false,
    })),
    combine: combineParts<Cascade>,
  });
  const byNode = useMemo(() => byId(ids, parts.data), [ids, parts.data]);
  const failed = useMemo(() => ids.filter((_, i) => parts.failed[i]), [ids, parts.failed]);
  const refetch = () => ids.forEach((id) => void qc.refetchQueries({ queryKey: qk.cascade(id), exact: true }));
  return { byNode, failed, fetching: parts.fetching, refetch };
}

/** The WARP of `ids`, the query node-warp.tsx reads; keep `ids` the same array while they are the same. */
export function useWarps(ids: readonly number[]): ReadonlyMap<number, Warp> {
  const parts = useQueries({
    queries: ids.map((id) => ({
      queryKey: qk.warp(id),
      queryFn: ({ signal }: { signal: AbortSignal }) => unwrap(api.GET("/api/v1/nodes/{id}/warp", { params: { path: { id } }, signal })),
    })),
    combine: combineParts<Warp>,
  });
  return useMemo(() => byId(ids, parts.data), [ids, parts.data]);
}
