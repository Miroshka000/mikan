import { describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { paymentState, stillLoading, type Market } from "./market-common";

// The module reaches the API client, which reads the page's address when it loads.
vi.mock("../../api/client", () => ({ api: {}, unwrap: (v: unknown) => v }));

const ready = { enabled: true, available: true };

describe("paymentState", () => {
  it("accepts payments when it is on, set up and selling is on", () => {
    expect(paymentState(ready, true)).toEqual({ tone: "ok", text: t("addons.payAccepts") });
  });
  it("says selling is off before anything of its own: the panel takes no method then", () => {
    // With selling off the server counts no method as available, a set-up one included.
    expect(paymentState({ enabled: true, available: false }, false)).toEqual({ tone: "off", text: t("addons.paySalesOff") });
  });
  it("names what stops the method itself", () => {
    expect(paymentState({ enabled: true, available: false }, true)).toEqual({ tone: "warn", text: t("addons.payNotSet") });
    expect(paymentState({ enabled: false, available: false }, false)).toEqual({ tone: "off", text: t("addons.off") });
    expect(paymentState({ ...ready, info_error: "unreachable" }, true)).toEqual({ tone: "bad", text: t("addons.payUnreachable") });
  });
  it("blames neither the method nor selling while it is not known whether selling is on", () => {
    // The settings of payments not read yet, or not read at all: selling off also leaves the method unavailable.
    expect(paymentState({ enabled: true, available: false }, undefined)).toEqual({ tone: "off", text: t("addons.payNotTaking") });
    expect(paymentState(ready, undefined)).toEqual({ tone: "ok", text: t("addons.payAccepts") });
    expect(paymentState({ enabled: false, available: false }, undefined)).toEqual({ tone: "off", text: t("addons.off") });
  });
});

describe("stillLoading", () => {
  const market: Market = { catalog: [], community: [], installed: [], host_ready: true, supported: true };
  const payments: Schemas["AddonsView"] = { catalog: [], installed: [], supported: true };
  /** A list as its query has it: what came, and whether the last read failed. */
  const read = <T>(data: T | undefined, isError = false) => ({ data, isError });

  it("waits while either list has not come and its read has not failed", () => {
    expect(stillLoading(read(undefined), read(payments))).toBe(true);
    expect(stillLoading(read(market), read(undefined))).toBe(true);
    expect(stillLoading(read(undefined), read(undefined))).toBe(true);
    expect(stillLoading(read(undefined, true), read(undefined))).toBe(true);
  });
  it("waits for neither a list whose read failed nor two that came", () => {
    expect(stillLoading(read(undefined, true), read(payments))).toBe(false);
    expect(stillLoading(read(market), read(undefined, true))).toBe(false);
    expect(stillLoading(read(undefined, true), read(undefined, true))).toBe(false);
    expect(stillLoading(read(market), read(payments))).toBe(false);
  });
});
