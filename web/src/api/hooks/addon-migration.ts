// What came of the addons of v1 and v2 with the update to v3, and what the admin does about it.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, unwrap, type Schemas } from "../client";
import { addonInstallsChanged } from "./addons-v3";
import { qk } from "./keys";

export type AddonMigration = Schemas["AddonMigrationSummary"];

/** How often the summary is asked about again: while the addons go over, and while the panel tries again those that did not. */
const MOVING_MS = 5_000;
const RETRIED_MS = 30_000;

function pollOf(m: AddonMigration | undefined): number | false {
  if (m?.state === "running" || m?.state === "waiting_host") return MOVING_MS;
  return m?.addons.some((a) => a.outcome === "failed") ? RETRIED_MS : false;
}

/** The summary of the move. A panel without the addons v3 answers too: it is what tells the admin to update the server. */
export function useAddonMigration() {
  return useQuery({
    queryKey: qk.addonMigration,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-migration", { signal })),
    refetchInterval: (q) => pollOf(q.state.data),
  });
}

/** Whether there is a version of v3 for an addon that stopped with its protocol, and whether the data go to it. */
export function useAddonSuccessor(iid: string) {
  return useQuery({
    queryKey: qk.addonSuccessor(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/successor", { params: { path: { iid } }, signal })),
  });
}

/** Revokes and keeps the keys of the API that were found, by the ids of the finds. */
export function useDecideFoundKeys() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Pick<Schemas["AddonMigrationKeysInputBody"], "revoke" | "keep">) => unwrap(api.POST("/api/v1/addon-migration/keys", { body })),
    // A refusal is read again too: a key may be gone since.
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.addonMigration });
      void qc.invalidateQueries({ queryKey: qk.apiKeys });
    },
  });
}

export function useDismissAddonMigration() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/addon-migration/dismiss")),
    onSettled: () => qc.invalidateQueries({ queryKey: qk.addonMigration }),
  });
}

/** Has the panel try again an addon that did not go over. It does so in the background. */
export function useRetryAddonMove(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/addon-migration/retry", { body: { iid } })),
    onSettled: () => addonInstallsChanged(qc),
  });
}
