import type { QueryClient } from "@tanstack/react-query";
import { isRedirect } from "@tanstack/react-router";
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { meQuery } from "../api/hooks";
import { whoamiQuery } from "../api/support";
import { requireSession } from "./router-session";

type Read = () => Promise<unknown>;
const ok: Read = () => Promise.resolve({});
const refused = (e: unknown): Read => () => Promise.reject(e);

/** A query client whose reads of the admin (me) and of the operator (whoami) answer as given; it writes down what was read. */
function session(me: Read, whoami: Read = ok, knownOperator?: object) {
  const read: string[] = [];
  const queryClient = {
    getQueryData: (key: unknown) => (key === whoamiQuery.queryKey ? knownOperator : undefined),
    ensureQueryData: (query: unknown) => {
      if (query === meQuery) {
        read.push("me");
        return me();
      }
      if (query === whoamiQuery) {
        read.push("whoami");
        return whoami();
      }
      throw new Error("an unexpected query");
    },
  } as unknown as QueryClient;
  return { context: { queryClient }, read };
}

const location = { href: "/users?q=a" };

/** What the check threw: undefined when it let the page open. */
const thrownBy = (s: ReturnType<typeof session>) => requireSession(s.context, location).then(
  () => undefined,
  (e: unknown) => e,
);

/** Where a redirect sends the visitor: its route and search. */
function target(e: unknown) {
  if (!isRedirect(e)) throw new Error(`not a redirect: ${String(e)}`);
  return { to: e.options.to, search: e.options.search };
}

describe("the check before the shell's pages", () => {
  it("lets the admin in once their own data reads", async () => {
    const s = session(ok);
    expect(await thrownBy(s)).toBeUndefined();
    expect(s.read).toEqual(["me"]);
  });

  it("lets a known operator in without asking again", async () => {
    const s = session(refused(new ApiError(401, {})), ok, { id: 1 });
    expect(await thrownBy(s)).toBeUndefined();
    expect(s.read).toEqual([]);
  });

  it("sends a visitor with no session to sign in, back to this address after it", async () => {
    const s = session(refused(new ApiError(401, {})));
    expect(target(await thrownBy(s))).toEqual({ to: "/login", search: { next: "/users?q=a" } });
    expect(s.read).toEqual(["me"]);
  });

  it("lets an operator in by their own session when the admin's data is closed to them", async () => {
    const s = session(refused(new ApiError(403, {})));
    expect(await thrownBy(s)).toBeUndefined();
    expect(s.read).toEqual(["me", "whoami"]);
  });

  it("sends an operator whose session ended to their entry page", async () => {
    const s = session(refused(new ApiError(403, {})), refused(new ApiError(401, {})));
    expect(target(await thrownBy(s))).toEqual({ to: "/support", search: { ended: true } });
  });

  it("lets any other failure through to the error page", async () => {
    const down = new ApiError(503, {});
    expect(await thrownBy(session(refused(down)))).toBe(down);
    expect(await thrownBy(session(refused(new ApiError(403, {})), refused(down)))).toBe(down);
    const offline = new TypeError("Failed to fetch");
    expect(await thrownBy(session(refused(offline)))).toBe(offline);
    // Only a 401 says the session is gone; any other refusal of either read is an error to show.
    const refusedRequest = new ApiError(400, {});
    expect(await thrownBy(session(refused(refusedRequest)))).toBe(refusedRequest);
    expect(await thrownBy(session(refused(new ApiError(403, {})), refused(refusedRequest)))).toBe(refusedRequest);
  });
});
