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
  it("is off without a domain, whatever certificate is left", () => {
    expect(addonsDomainState({ addons_domain: "", addons_certificate: cert({ kind: "acme" }) })).toBe("off");
    expect(addonsDomainState({ addons_domain: "" })).toBe("off");
  });

  it("is ready with the CA's certificate, or an own one browsers trust", () => {
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "acme" }) })).toBe("ready");
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "custom", trusted: true }) })).toBe("ready");
  });

  it("is not ready with an own certificate browsers do not trust, or for another name", () => {
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "custom" }) })).toBe("pending");
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "custom", trusted: true, error: "custom_wrong_host" }) })).toBe("failed");
  });

  it("is pending while the certificate is on the way, failed once an order was refused", () => {
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "self-signed" }) })).toBe("pending");
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "self-signed", ordering: true, error: "port80_busy" }) })).toBe("pending");
    expect(addonsDomainState({ addons_domain: "addons.example.com", addons_certificate: cert({ kind: "self-signed", error: "port80_busy" }) })).toBe("failed");
  });

  it("is pending where the panel keeps no certificate (development)", () => {
    expect(addonsDomainState({ addons_domain: "addons.example.com" })).toBe("pending");
  });
});
