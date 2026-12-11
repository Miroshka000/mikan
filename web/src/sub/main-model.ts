// The subscription page's rules that need no screen: which subscription the Mini App shows after
// its sign-in and what a failed one leaves, what is on sale for the subscription on screen, and
// which instruction an entry of the history opens.
import type { TgSub } from "./types";

/** The Mini App's sign-in: under way, failed, an account without a subscription, or the account's subscriptions. */
export type TgSession = { state: "loading" | "none" | "failed" | "ok"; subs: TgSub[] };

/**
 * The address the Mini App shows once it signs in, of the account's subscriptions (never none):
 * the one on screen while the account has it, the first of them otherwise.
 */
export function subAfterSignIn(cur: string, subs: readonly { token: string }[], root: string): string {
  return cur && subs.some((s) => cur.endsWith("/" + s.token)) ? cur : root + "/" + subs[0]!.token;
}

/** The sign-in after a failed one: the subscriptions on screen stay; without them, the failure shows. */
export function afterFailedSignIn(cur: TgSession): TgSession {
  return cur.state === "ok" && cur.subs.length ? cur : { state: "failed", subs: [] };
}

/**
 * What the shop sells for the subscription of this token (its traffic packages, one more device),
 * of what was loaded for one: none while that is another subscription's.
 */
export function packagesFor<T>(packages: { token: string; data: T } | null, token: string): T | null {
  return packages && packages.token === token ? packages.data : null;
}

/**
 * What the traffic block offers more of, for these packages on sale: the main traffic (a package
 * of no group) and these groups by name. Nothing without packages, or while the page does not
 * show them (shown: the Mini App's shop block is on).
 */
export function buyTargets(onSale: readonly { pool?: string }[], shown: boolean): { main: boolean; pools: Set<string> } | undefined {
  if (!shown || !onSale.length) return undefined;
  return { main: onSale.some((o) => !o.pool), pools: new Set(onSale.flatMap((o) => (o.pool ? [o.pool] : []))) };
}

/** The instruction an entry of the history opens: its id, none (the page) for an entry without one. */
export function docOf(state: unknown): number | null {
  const id = (state as { doc?: unknown } | null)?.doc;
  return typeof id === "number" ? id : null;
}
