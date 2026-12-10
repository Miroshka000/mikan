import type { BrowserOrder } from "./shop";

// A web purchase is kept in this browser while it is of use: its key asks the panel for the
// outcome and, once applied, for the link of the subscription bought, so a return from the
// payment page or a reload finds it again. Kept longer, it would open that subscription to
// whoever uses the browser next (a shared computer).

export type Checkout = { key: string; subToken: string; order?: BrowserOrder; reference?: string };
type SavedCheckout = Checkout & { startedAt?: number; doneAt?: number };

/** The outcomes after which nothing is paid or applied any more. */
export const ENDED_STATUSES: readonly string[] = ["failed", "expired", "refunded", "missing"];

/**
 * Whether s is an address the panel takes for the buyer (billing's buyerEmail): a domain
 * without a dot ("name@gmail", a typo) would never get the letter with the link.
 */
export function buyerEmail(s: string): boolean {
  return /^[^\s@]+@[^\s@.]+(\.[^\s@.]+)+$/.test(s);
}
/** How long a checkout is kept from its start: the panel expires an unpaid invoice after a day. */
const KEEP_MS = 48 * 3_600_000;
/** How long an applied one is kept after its link first showed: enough to come back after a reload. */
const KEEP_DONE_MS = 15 * 60_000;

const storageKey = (root: string) => "mikan-checkout:" + root;
const recordKey = (root: string, key: string) => storageKey(root) + ":order:" + key;

function readCheckout(key: string): SavedCheckout | null {
  const raw = localStorage.getItem(key);
  if (!raw) return null;
  try {
    const value: SavedCheckout | null = JSON.parse(raw);
    return value && /^[a-f0-9]{64}$/.test(value.key) && typeof value.subToken === "string" ? value : null;
  } catch {
    return null;
  }
}

/** Whether a saved checkout is past its use; one without its start is too. */
function outdated(c: SavedCheckout, now: number): boolean {
  if (c.startedAt === undefined || now - c.startedAt > KEEP_MS) return true;
  return c.doneAt !== undefined && now - c.doneAt > KEEP_DONE_MS;
}

/**
 * Saves a checkout as it starts, its reference as the panel gives it ("update"), that its
 * link showed ("done": the first time counts) or that it is over ("clear").
 */
export function remember(root: string, checkout: Checkout, operation: "start" | "update" | "done" | "clear" = "start", now = Date.now()): boolean {
  try {
    const key = recordKey(root, checkout.key);
    if (operation === "start") {
      localStorage.setItem(key, JSON.stringify({ ...checkout, startedAt: now }));
      return true;
    }
    if (operation === "clear") {
      localStorage.removeItem(key);
      return true;
    }
    const current = readCheckout(key);
    if (!current) return false;
    const next = operation === "done" ? { ...current, doneAt: current.doneAt ?? now } : { ...current, reference: checkout.reference ?? current.reference };
    if (next.reference !== current.reference || next.doneAt !== current.doneAt) localStorage.setItem(key, JSON.stringify(next));
    return true;
  } catch {
    return false;
  }
}

/** What a status of the checkout leaves of it: an applied one is kept a while for its link, one ended otherwise goes. */
export function settle(root: string, checkout: Checkout, result: { status?: string; retryable?: boolean }, now = Date.now()): void {
  if (result.status === "applied") remember(root, checkout, "done", now);
  // A failed invoice that never opened can be asked again with the same key.
  else if (ENDED_STATUSES.includes(result.status ?? "") && !result.retryable) remember(root, checkout, "clear");
}

/** Removes the checkouts of root that are past their use, and those that cannot be read. */
function forgetOutdated(root: string, now: number) {
  const prefix = storageKey(root) + ":order:";
  const keys = Array.from({ length: localStorage.length }, (_, i) => localStorage.key(i)).filter((k): k is string => !!k?.startsWith(prefix));
  for (const key of keys) {
    const checkout = readCheckout(key);
    if (!checkout || outdated(checkout, now)) localStorage.removeItem(key);
  }
}

export function savedCheckout(root: string, subToken: string, reference?: string | null, now = Date.now()): Checkout | null {
  try {
    forgetOutdated(root, now);
    let latest: SavedCheckout | null = null;
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key?.startsWith(storageKey(root) + ":order:")) continue;
      const checkout = readCheckout(key);
      if (!checkout) continue;
      // The provider return URL identifies the order, and only this browser has its key.
      if (reference && checkout.reference === reference) return checkout;
      if (!reference && checkout.subToken === subToken && (checkout.startedAt ?? 0) >= (latest?.startedAt ?? 0)) latest = checkout;
    }
    return latest;
  } catch {
    return null;
  }
}
/**
 * The orders set aside once current gives way to next (the buyer started another plan from
 * the tariffs), current last and once: kept in memory, as the browser may have saved neither.
 */
export function asideWith(aside: readonly Checkout[], current: Checkout | null, next: Checkout): Checkout[] {
  if (!current || current.key === next.key) return [...aside];
  return [...aside.filter((c) => c.key !== current.key), current];
}

/**
 * What the shop shows once cleared is cleared: the order the browser saved, else the last one
 * set aside, never cleared itself; and what still waits aside.
 */
export function backFrom(aside: readonly Checkout[], cleared: Checkout | null, saved: Checkout | null): { back: Checkout | null; aside: Checkout[] } {
  const rest = aside.filter((c) => c.key !== cleared?.key);
  const back = saved ?? rest.at(-1) ?? null;
  return { back, aside: rest.filter((c) => c.key !== back?.key) };
}
