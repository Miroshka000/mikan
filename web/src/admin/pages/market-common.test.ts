import { describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { paymentState } from "./market-common";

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
