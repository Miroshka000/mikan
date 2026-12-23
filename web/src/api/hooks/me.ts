// The admin signed in: their session, which carries the token of their changes.
import { useQuery } from "@tanstack/react-query";
import { api, setCsrf, unwrap } from "../client";
import { useSupportMode } from "../support";
import { qk } from "./keys";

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

/**
 * Whether a node runs on the panel's server: false for a panel installed alone. The router
 * reads the admin's me or the operator's whoami before any page, and both carry it; until
 * then the node is taken to be there, as on every panel before.
 */
export function useLocalNode(): boolean {
  const operator = useSupportMode();
  const me = useQuery({ ...meQuery, enabled: !operator });
  return (operator ? operator.local_node : me.data?.local_node) ?? true;
}

/**
 * Whether the panel runs the addons of protocol v3 (MIKAN_ADDONS_LISTEN): until they are
 * released, a panel without them shows nothing of theirs, the addons' domain included. Read
 * from the admin's me or the operator's whoami, as useLocalNode is; until either is read, nothing
 * of v3 is shown.
 */
export function useAddonsV3(): boolean {
  const operator = useSupportMode();
  const me = useQuery({ ...meQuery, enabled: !operator });
  return (operator ? operator.addons_v3 : me.data?.addons_v3) ?? false;
}
