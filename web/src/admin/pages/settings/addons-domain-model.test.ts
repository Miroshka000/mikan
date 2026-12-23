import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { addonsDomainOf, addonsDomainState, suggestedAddonsDomain } from "./addons-domain-model";

type Status = Schemas["Status"];

/** A certificate's status as the settings give it, with `edit` made. */
const cert = (edit: Partial<Status> = {}): Status => ({ kind: "off", identifier: "", not_after: "", ca_wanted: "letsencrypt", checked_at: "", ...edit });

describe("the addons' domain as it is saved", () => {
  it("is trimmed, lower-case and without the final dot", () => {
    expect(addonsDomainOf("  Addons.Example.COM. ")).toBe("addons.example.com");
    expect(addonsDomainOf("   ")).toBe("");
  });
});

describe("the domain the card offers in one click", () => {
  it("is addons. before the panel's domain, as the panel keeps names", () => {
    expect(suggestedAddonsDomain({ domain: "VPN.example.com.", addons_domain: "" })).toBe("addons.vpn.example.com");
  });

  it("is none once the addons have a domain, whatever it is", () => {
    expect(suggestedAddonsDomain({ domain: "vpn.example.com", addons_domain: "addons.vpn.example.com" })).toBeNull();
    expect(suggestedAddonsDomain({ domain: "vpn.example.com", addons_domain: "pages.example.net" })).toBeNull();
  });

  it("is none for a panel reached at its address: it has no subdomains", () => {
    expect(suggestedAddonsDomain({ domain: "", addons_domain: "" })).toBeNull();
    expect(suggestedAddonsDomain({ domain: "  ", addons_domain: "" })).toBeNull();
    expect(suggestedAddonsDomain({ domain: "203.0.113.10", addons_domain: "" })).toBeNull();
    expect(suggestedAddonsDomain({ domain: "2001:db8::1", addons_domain: "" })).toBeNull();
  });
});

describe("how far the addons' domain has come", () => {
  /** The state of a saved domain with a certificate; ready is what the panel says of it. */
  const state = (ready: boolean, certificate?: Status) => addonsDomainState({ addons_domain: "addons.example.com", addons_domain_ready: ready, addons_certificate: certificate });

  it("is off without a domain, whatever certificate is left", () => {
    expect(addonsDomainState({ addons_domain: "", addons_domain_ready: false, addons_certificate: cert({ kind: "acme" }) })).toBe("off");
    expect(addonsDomainState({ addons_domain: "", addons_domain_ready: false })).toBe("off");
  });

  it("is ready once the panel opens the pages from it, on a certificate of the panel's as well", () => {
    expect(state(true, cert({ kind: "acme" }))).toBe("ready");
    expect(state(true, cert({ kind: "self-signed", error: "port80_busy" }))).toBe("ready");
  });

  it("is pending with a certificate while the pages stay on the panel's address, as at a panel without a domain", () => {
    expect(state(false, cert({ kind: "acme" }))).toBe("pending");
    expect(state(false, cert({ kind: "custom" }))).toBe("pending");
  });

  it("is pending while the certificate is on the way, failed once an order was refused", () => {
    expect(state(false, cert({ kind: "self-signed" }))).toBe("pending");
    expect(state(false, cert({ kind: "self-signed", ordering: true, error: "port80_busy" }))).toBe("pending");
    expect(state(false, cert({ kind: "self-signed", error: "port80_busy" }))).toBe("failed");
    expect(state(false, cert({ kind: "custom", trusted: true, error: "custom_wrong_host" }))).toBe("failed");
  });

  it("is pending where the panel keeps no certificate (development)", () => {
    expect(state(false)).toBe("pending");
  });
});
