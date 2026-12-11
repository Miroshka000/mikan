import { describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { isOwnCertError, orderFailed, ownCertInfo } from "./acme-model";

type CertStatus = Schemas["Status"];

/** The panel's certificate as the settings report it: the self-signed one, no order running. */
const status = (over: Partial<CertStatus> = {}): CertStatus => ({
  kind: "self-signed",
  identifier: "panel.example.com",
  ca_wanted: "letsencrypt",
  checked_at: "2026-12-01T00:00:00Z",
  not_after: "2027-03-01T00:00:00Z",
  ...over,
});

describe("an error of the own certificate", () => {
  it("is one of the custom_ codes", () => {
    expect(isOwnCertError("custom_expired")).toBe(true);
    expect(isOwnCertError("custom_wrong_host")).toBe(true);
  });

  it("is not an order's error, nor none", () => {
    expect(isOwnCertError("port80_busy")).toBe(false);
    expect(isOwnCertError("no_public_host")).toBe(false);
    expect(isOwnCertError("acme_custom_failed")).toBe(false);
    expect(isOwnCertError("")).toBe(false);
    expect(isOwnCertError()).toBe(false);
  });
});

describe("the own certificate its drawer shows", () => {
  it("shows an own certificate by its names, issuer, expiry and trust, whatever the error", () => {
    const c = status({ kind: "custom", names: ["panel.example.com"], issuer: "R11", trusted: true, error: "acme_failed", holder: "nginx" });
    const shown = { names: ["panel.example.com"], issuer: "R11", not_after: "2027-03-01T00:00:00Z", trusted: true };
    expect(ownCertInfo(c)).toEqual(shown);
    // An own certificate for another address is still in place: the drawer shows it, not its error.
    expect(ownCertInfo({ ...c, error: "custom_wrong_host" })).toEqual(shown);
  });

  it("shows a refused own certificate by its error", () => {
    expect(ownCertInfo(status({ error: "custom_expired" }))).toEqual({ error: "custom_expired" });
    expect(ownCertInfo(status({ kind: "acme", error: "custom_wrong_host" }))).toEqual({ error: "custom_wrong_host" });
  });

  it("shows none without an own certificate", () => {
    expect(ownCertInfo(status())).toBeNull();
    expect(ownCertInfo(status({ error: "" }))).toBeNull();
    expect(ownCertInfo(status({ kind: "acme", error: "rate_limited" }))).toBeNull();
  });
});

describe("a failed order of the public certificate", () => {
  it("is an error of the order", () => {
    expect(orderFailed(status({ error: "port80_busy" }))).toBe(true);
    expect(orderFailed(status({ kind: "acme", error: "rate_limited" }))).toBe(true);
  });

  it("is not an error of the own certificate, nor a panel without a public address", () => {
    expect(orderFailed(status())).toBe(false);
    expect(orderFailed(status({ error: "" }))).toBe(false);
    expect(orderFailed(status({ error: "custom_invalid" }))).toBe(false);
    expect(orderFailed(status({ error: "no_public_host" }))).toBe(false);
  });
});
