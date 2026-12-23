// The panel's settings, the subscriptions' lifecycle and the updates.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api, unwrap } from "../client";
import { qk } from "./keys";

export function useSettings() {
  return useQuery({ queryKey: qk.settings, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/settings", { signal })) });
}

/** Where an outdated TLS fingerprint is set: the panel's shared one, protocols, external proxies. */
export function useOutdatedFingerprints() {
  return useQuery({ queryKey: qk.fingerprints, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/settings/fingerprints", { signal })) });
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
