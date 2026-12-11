// What the web shop's card of an order under way shows, from the panel's answer about it.
import type { Key } from "../i18n";
import { safeHref } from "../lib/url";
import { ENDED_STATUSES, type Checkout } from "./browser-checkout";

// forKey is the checkout key of the order an answer is about, set in browser-shop-state.ts: an
// answer is shown under its own order only.
export type Result = { status: string; token?: string; url?: string; code?: string; retryable?: boolean; reference?: string; forKey?: string };

/**
 * The card of checkout, from the answer shown for it: the payment page to follow while it is
 * pending, the link of the subscription it made or renewed (beside the shop's root), whether
 * its invoice can be asked for again, and what the status line says.
 */
export function orderView(root: string, checkout: Checkout, { shown, finished, pollFailed }: { shown: Partial<Result>; finished: boolean; pollFailed: boolean }) {
  const href = shown.url && safeHref(shown.url);
  const token = shown.token || checkout.subToken;
  const sub = token ? root.slice(0, -"/shop".length) + "/" + encodeURIComponent(token) : "";
  const failed = ENDED_STATUSES.includes(shown.status ?? "");
  const pending = !finished && !failed;
  const canRetry = shown.retryable && checkout.order;
  const statusKey: Key = finished ? "sub.webApplied" : canRetry ? "sub.webInvoiceMissing" : failed ? "sub.webEnded" : pollFailed ? "sub.webCheckFailed" : "sub.webPending";
  return { href, sub, pending, canRetry, statusKey };
}

export type OrderView = ReturnType<typeof orderView>;
