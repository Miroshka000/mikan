import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { cascadeIPPatch, cascadeIPVersion, countryValid, ipv6Form, ipv6Patch, ipVersionBadge, nodeIPv6 } from "./ipv6-fields";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];
type Exit = Schemas["CascadeExit"];
const node = (over: Partial<Node> = {}) =>
  ({ id: 1, name: "NL", local: false, ipv6_ok: false, ipv6_detected: "", ipv6_host: "", egress_ip_version: "", country: "", ...over }) as Node;

describe("nodeIPv6", () => {
  it("reads the node's IPv6 and takes no version for both families", () => {
    expect(nodeIPv6(node())).toEqual({ ok: false, detected: "", host: "", egress: "dual" });
    const v6 = nodeIPv6(node({ ipv6_ok: true, ipv6_detected: "2001:db8::1", ipv6_host: "v6.example.com", egress_ip_version: "ipv6-prefer" }));
    expect(v6).toEqual({ ok: true, detected: "2001:db8::1", host: "v6.example.com", egress: "ipv6-prefer" });
  });
});

describe("ipv6Patch", () => {
  it("sends only what changed", () => {
    const n = node({ ipv6_ok: true, country: "NL" });
    expect(ipv6Patch(n, ipv6Form(n))).toEqual({});
    expect(ipv6Patch(n, { ...ipv6Form(n), egress_ip_version: "ipv4", country: " de " })).toEqual({ egress_ip_version: "ipv4", country: "DE" });
    expect(ipv6Patch(n, { ...ipv6Form(n), country: "" })).toEqual({ country: "" });
    expect(ipv6Patch(n, { ...ipv6Form(n), ipv6_host: " 2001:db8::2 " })).toEqual({ ipv6_host: "2001:db8::2" });
  });
  it("takes two letters or nothing as a country", () => {
    expect(countryValid("nl")).toBe(true);
    expect(countryValid("")).toBe(true);
    expect(countryValid("NLD")).toBe(false);
  });
});

describe("cascade IP version", () => {
  const exit = (node_id: number, transport_ip_version: Exit["transport_ip_version"]) => ({ node_id, transport_ip_version }) as Exit;
  const view = (...exits: Exit[]) => ({ exits }) as Cascade;
  it("has nothing to set on a node with no links", () => {
    expect(cascadeIPVersion(view())).toEqual({ supported: false, value: "auto", mixed: false });
    expect(cascadeIPVersion(undefined)).toEqual({ supported: false, value: "auto", mixed: false });
    expect(cascadeIPPatch(view(), "ipv6")).toEqual({});
  });
  it("is the links' own, and says when they differ", () => {
    expect(cascadeIPVersion(view(exit(2, "ipv6"), exit(3, "ipv6")))).toEqual({ supported: true, value: "ipv6", mixed: false });
    expect(cascadeIPVersion(view(exit(2, "auto"), exit(3, "ipv4")))).toEqual({ supported: true, value: "auto", mixed: true });
  });
  it("gives every link that differs the version", () => {
    expect(cascadeIPPatch(view(exit(2, "ipv6")), "ipv6")).toEqual({});
    expect(cascadeIPPatch(view(exit(2, "auto"), exit(3, "ipv4-prefer")), "ipv4-prefer")).toEqual({ exits: [{ node_id: 2, transport_ip_version: "ipv4-prefer" }] });
  });
  it("badges a pinned or preferred family only", () => {
    expect(ipVersionBadge("auto")).toBe("");
    expect(ipVersionBadge("dual")).toBe("");
    expect(ipVersionBadge("ipv4-prefer")).toBe("v4");
    expect(ipVersionBadge("ipv6")).toBe("v6");
  });
});
