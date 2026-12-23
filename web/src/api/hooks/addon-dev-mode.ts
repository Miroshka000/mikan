// The admin's developer mode of addons v3: 7 days in which an addon of their own may hold what
// is otherwise for official and verified ones alone.
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useNow } from "../../lib/now";
import { api, unwrap, type Schemas } from "../client";
import { useSupportMode } from "../support";
import { devModeUntil } from "./addon-dev-mode-model";
import { qk } from "./keys";
import { meQuery } from "./me";

/** How often the strip asks again: the mode may be turned on or off from another browser. */
const POLL_MS = 60_000;
/** How often the time left is redrawn. */
const TICK_MS = 15_000;

/**
 * The mode's end and the time it was read against, `until` null while the mode is off. It is the
 * admin's own: a support operator neither sees nor turns it. `poll` keeps it fresh in one place.
 */
export function useDevMode(poll = false): { until: string | null; now: number } {
  const operator = useSupportMode();
  const me = useQuery({ ...meQuery, enabled: !operator, refetchInterval: (q) => (poll && q.state.data?.addons_v3 ? POLL_MS : false) });
  const now = useNow(TICK_MS);
  return { until: operator ? null : devModeUntil(me.data, now), now };
}

/** Shows the mode as the answer left it, before the admin's me is read again. */
function keepUntil(qc: QueryClient, until?: string) {
  qc.setQueryData(meQuery.queryKey, (me: Schemas["MeBody"] | undefined) => me && { ...me, addon_dev_mode_until: until });
}

/** Reads again what the mode decides: the admin's me, the installations, whose permissions it suspends, and the menu, where a suspended addon has no pages. */
function readAgain(qc: QueryClient) {
  void qc.invalidateQueries({ queryKey: meQuery.queryKey });
  void qc.invalidateQueries({ queryKey: qk.addonInstalls });
  void qc.invalidateQueries({ queryKey: qk.addonMenu });
}

/** Turns the mode on for 7 days, or extends it to 7 days from now. */
export function useTurnOnDevMode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { password: string; totp: string }) => unwrap(api.PUT("/api/v1/addon-dev-mode", { body })),
    onSuccess: (r) => keepUntil(qc, r.until),
    // A refusal is read again too: the 2FA may have been turned off elsewhere.
    onSettled: () => readAgain(qc),
  });
}

/** Turns the mode off: the permissions approved in it are suspended at once. */
export function useTurnOffDevMode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.DELETE("/api/v1/addon-dev-mode")),
    onSuccess: () => keepUntil(qc),
    onSettled: () => readAgain(qc),
  });
}
