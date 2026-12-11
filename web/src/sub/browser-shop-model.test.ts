import { describe, expect, it } from "vitest";
import type { Checkout } from "./browser-checkout";
import { orderView, type Result } from "./browser-shop-model";

const root = "https://store.example/sub/shop";
const order = { tariff_id: 1, provider: "addon:yookassa" as const };
const purchase: Checkout = { key: "a".repeat(64), subToken: "", order };
const renewal: Checkout = { key: "b".repeat(64), subToken: "renewed-token", order };

/** The card of checkout for the answer shown, finished as the shop takes it: applied. */
const view = (checkout: Checkout, shown: Partial<Result>, pollFailed = false) => orderView(root, checkout, { shown, finished: shown.status === "applied", pollFailed });

describe("orderView", () => {
  it("shows a pending order's payment page, only one to follow", () => {
    const pending = view(purchase, { status: "pending", url: "https://pay.example/invoice/1" });
    expect(pending.pending).toBe(true);
    expect(pending.href).toBe("https://pay.example/invoice/1");
    expect(pending.statusKey).toBe("sub.webPending");
    expect(view(purchase, { status: "pending", url: "javascript:alert(1)" }).href).toBeUndefined();
    expect(view(purchase, { status: "pending" }).href).toBeUndefined();
    expect(view(purchase, { status: "pending", url: "" }).href).toBe("");
  });

  it("takes an order with no answer yet, or a paid one, for pending", () => {
    expect(view(purchase, {})).toMatchObject({ pending: true, statusKey: "sub.webPending" });
    expect(view(purchase, { status: "paid" })).toMatchObject({ pending: true, statusKey: "sub.webPending" });
  });

  it("says when the order could not be checked", () => {
    expect(view(purchase, { status: "pending" }, true).statusKey).toBe("sub.webCheckFailed");
  });

  it("links the subscription an applied order made, else the one it renewed", () => {
    expect(view(purchase, { status: "applied", token: "new token/1" })).toMatchObject({ pending: false, sub: "https://store.example/sub/new%20token%2F1", statusKey: "sub.webApplied" });
    expect(view(renewal, { status: "applied" }).sub).toBe("https://store.example/sub/renewed-token");
    expect(view(renewal, { status: "applied", token: "reissued" }).sub).toBe("https://store.example/sub/reissued");
    expect(view(renewal, { status: "applied", token: "" }).sub).toBe("https://store.example/sub/renewed-token");
  });

  it("has no link for a new subscription the answer gave no token of", () => {
    expect(view(purchase, { status: "applied" }).sub).toBe("");
    expect(view(purchase, { status: "applied", token: "" }).sub).toBe("");
  });

  it("ends an order failed, expired, refunded or missing", () => {
    for (const status of ["failed", "expired", "refunded", "missing"]) {
      expect(view(purchase, { status }, true)).toMatchObject({ pending: false, statusKey: "sub.webEnded" });
    }
  });

  it("asks for the invoice again only where the panel allows it and the order is known", () => {
    const missing = view(purchase, { status: "failed", retryable: true });
    expect(missing.canRetry).toBeTruthy();
    expect(missing.statusKey).toBe("sub.webInvoiceMissing");
    const unknown = view({ ...purchase, order: undefined }, { status: "failed", retryable: true });
    expect(unknown.canRetry).toBeFalsy();
    expect(unknown.statusKey).toBe("sub.webEnded");
    expect(view(purchase, { status: "failed", retryable: false }).canRetry).toBeFalsy();
    expect(view(purchase, { status: "failed" }).canRetry).toBeFalsy();
  });

  it("keeps an order whose invoice can be asked again pending until it ends", () => {
    const retry = view(purchase, { status: "pending", retryable: true }, true);
    expect(retry.pending).toBe(true);
    expect(retry.canRetry).toBeTruthy();
    expect(retry.statusKey).toBe("sub.webInvoiceMissing");
  });

  it("says an applied order is applied, whatever else the answer says", () => {
    expect(view(purchase, { status: "applied", retryable: true }, true).statusKey).toBe("sub.webApplied");
  });
});
