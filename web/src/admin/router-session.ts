// Who gets the shell's pages: the router asks before any of them (the app route's beforeLoad).
import type { QueryClient } from "@tanstack/react-query";
import { redirect } from "@tanstack/react-router";
import { ApiError } from "../api/client";
import { meQuery } from "../api/hooks";
import { whoamiQuery } from "../api/support";

/**
 * Lets in the admin signed in, or a support operator by their own session. Anyone else goes to
 * sign in, back to this address after it; an operator whose session ended, to their entry page.
 */
export async function requireSession(context: { queryClient: QueryClient }, location: { href: string }): Promise<void> {
  // Known as a support operator already: the admin's own data is not asked again.
  if (context.queryClient.getQueryData(whoamiQuery.queryKey)) return;
  // The reads set the session's CSRF token; the cached data may hold an older one than the page has.
  try {
    await context.queryClient.ensureQueryData(meQuery);
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      throw redirect({ to: "/login", search: { next: location.href } });
    }
    // The admin's own data is closed to a support operator (403): they are known by their
    // own session, which says what they may do.
    if (e instanceof ApiError && e.status === 403) {
      try {
        await context.queryClient.ensureQueryData(whoamiQuery);
        return;
      } catch (e2) {
        if (e2 instanceof ApiError && e2.status === 401) throw redirect({ to: "/support", search: { ended: true } });
        throw e2;
      }
    }
    throw e;
  }
}
