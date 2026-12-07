// The admin signed in: their session, which carries the token of their changes.
import { api, setCsrf, unwrap } from "../client";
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
