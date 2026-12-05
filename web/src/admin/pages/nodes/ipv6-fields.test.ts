import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { cascadeIPPatch, cascadeIPVersion, countryValid, ipv6Form, ipv6Patch, ipVersionBadge, nodeCountry, nodeIPv6 } from "./ipv6-fields";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];
const node = (wire: Record<string, unknown> = {}) => ({ id: 1, name: "NL", local: false, ...wire }) as unknown as Node;

describe("nodeIPv6", () => {
  it("is not supported by a server that sends none of the fields", () => {
    const v6 = nodeIPv6(node());
    expect(v6.supported).toBe(false);
    expect(v6.ok).toBe(false);
    expect(v6.egress).toBe("dual");
    expect(nodeCountry(node()).supported).toBe(false);
  });
  it("reads what the server sends and ignores what it does not know", () => {
    const v6 = nodeIPv6(node({ ipv6_ok: true, ipv6_detected: "2001:db8::1", ipv6_host: "v6.example.com", egress_ip_version: "ipv6-prefer" }));
    expect(v6).toEqual({ supported: true, ok: true, detected: "2001:db8::1", host: "v6.example.com", egress: "ipv6-prefer" });
    expect(nodeIPv6(node({ egress_ip_version: "ipv7" })).egress).toBe("dual");
  });
});

describe("ipv6Patch", () => {
  it("sends nothing to a server without the fields", () => {
    const n = node();
    expect(ipv6Patch(n, { ...ipv6Form(n), ipv6_host: "2001:db8::2", country: "NL" })).toEqual({});
  });
  it("sends only what changed", () => {
    const n = node({ ipv6_ok: true, ipv6_host: "", egress_ip_version: "dual", country: "NL" });
    expect(ipv6Patch(n, ipv6Form(n))).toEqual({});
    expect(ipv6Patch(n, { ...ipv6Form(n), egress_ip_version: "ipv4", country: " de " })).toEqual({ egress_ip_version: "ipv4", country: "DE" });
    expect(ipv6Patch(n, { ...ipv6Form(n), country: "" })).toEqual({ country: "" });
  });
  it("takes two letters or nothing as a country", () => {
    expect(countryValid("nl")).toBe(true);
    expect(countryValid("")).toBe(true);
    expect(countryValid("NLD")).toBe(false);
  });
});

describe("cascade IP version", () => {
  const view = (wire: Record<string, unknown> = {}) => ({ exits: [], ...wire }) as unknown as Cascade;
  it("is automatic and unsupported until the server reports it", () => {
    expect(cascadeIPVersion(view())).toEqual({ supported: false, value: "auto" });
    expect(cascadeIPVersion(undefined)).toEqual({ supported: false, value: "auto" });
    expect(cascadeIPPatch(view(), "ipv6")).toEqual({});
  });
  it("patches only a change on a server that has it", () => {
    expect(cascadeIPVersion(view({ ip_version: "ipv6" })).value).toBe("ipv6");
    expect(cascadeIPPatch(view({ ip_version: "ipv6" }), "ipv6")).toEqual({});
    expect(cascadeIPPatch(view({ ip_version: "auto" }), "ipv4-prefer")).toEqual({ ip_version: "ipv4-prefer" });
  });
  it("badges a pinned or preferred family only", () => {
    expect(ipVersionBadge("auto")).toBe("");
    expect(ipVersionBadge("dual")).toBe("");
    expect(ipVersionBadge("ipv4-prefer")).toBe("v4");
    expect(ipVersionBadge("ipv6")).toBe("v6");
  });
});
