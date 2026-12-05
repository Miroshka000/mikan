import { describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../api/client";
import { exitOf, ipVersionBody, relayActive, relayDraftOf, relayPatch, relayRoute, sharedRoute } from "./cascade-model";

// exit-state names exit nodes through node-label, which reaches the API client: it reads the
// page's address when it loads.
vi.mock("../../lib/node-label", () => ({ nodeLabel: (n: { name: string }) => n.name }));

type Cascade = Schemas["CascadeView"];
type Relay = NonNullable<Cascade["relay"]>;

const relay = (over: Partial<Relay> = {}): Relay => ({
  port: "2053",
  sources: [],
  outbound: "direct",
  listener: "ok",
  dest: "www.example.com:443",
  server_name: "www.example.com",
  auto_sni: true,
  target: "picked",
  auto_port: true,
  ...over,
});

describe("sharedRoute", () => {
  it("is the way out all protocols take", () => {
    const via2 = { outbound: "node" as const, exit_node_id: 2 };
    expect(sharedRoute([via2, via2])).toEqual(via2);
    expect(sharedRoute([{ outbound: "warp" }])).toEqual({ outbound: "warp", exit_node_id: undefined });
  });
  it("is none when they leave differently or there are none", () => {
    expect(sharedRoute([{ outbound: "node", exit_node_id: 2 }, { outbound: "node", exit_node_id: 3 }])).toBeNull();
    expect(sharedRoute([{ outbound: "direct" }, { outbound: "warp" }])).toBeNull();
    expect(sharedRoute([])).toBeNull();
  });
});

describe("exitOf", () => {
  const c: Cascade = { exits: [{ node_id: 2, name: "NL", inbounds: ["vless"], relay: false, auto_ipv6: false, ipv6_ready: false, transport_ip_version: "auto" }] };
  it("finds the check of the exit node a route leaves through", () => {
    expect(exitOf(c, { outbound: "node", exit_node_id: 2 })?.name).toBe("NL");
    expect(exitOf(c, { outbound: "node", exit_node_id: 3 })).toBeUndefined();
    expect(exitOf(c, { outbound: "warp", exit_node_id: 2 })).toBeUndefined();
    expect(exitOf(undefined, { outbound: "node", exit_node_id: 2 })).toBeUndefined();
  });
});

describe("relay", () => {
  it("is in use with sources or a way out past the server", () => {
    expect(relayActive(undefined)).toBe(false);
    expect(relayActive(relay())).toBe(false);
    expect(relayActive(relay({ sources: [{ node_id: 4, name: "RU" }] }))).toBe(true);
    expect(relayActive(relay({ outbound: "warp" }))).toBe(true);
    expect(relayActive(relay({ outbound: "node", exit_node_id: 3 }))).toBe(true);
  });
  it("sends traffic out directly while there is none", () => {
    expect(relayRoute(undefined)).toEqual({ outbound: "direct", exit_node_id: undefined });
    expect(relayDraftOf(undefined)).toMatchObject({ auto: true, autoPort: true, dest: "", port: "" });
  });
});

describe("relayPatch", () => {
  it("changes nothing while the draft is what the node holds", () => {
    const r = relay({ outbound: "node", exit_node_id: 3 });
    const p = relayPatch(r, relayDraftOf(r));
    expect(p.changed).toBe(false);
    expect(p.body).toEqual({ outbound: "node", exit_node_id: 3 });
  });
  it("sends the site and the port only when they changed", () => {
    const r = relay();
    const own = { ...relayDraftOf(r), auto: false, dest: "1.2.3.4:443", sni: "www.example.org" };
    expect(relayPatch(r, own).body).toEqual({ outbound: "direct", auto_sni: false, dest: "1.2.3.4:443", server_name: "www.example.org" });
    const port = { ...relayDraftOf(r), autoPort: false, port: " 8443 " };
    expect(relayPatch(r, port).body).toEqual({ outbound: "direct", auto_port: false, port: "8443" });
    expect(relayPatch(r, port).changed).toBe(true);
  });
  it("waits for a site name, a port and an exit node", () => {
    const r = relay();
    expect(relayPatch(r, { ...relayDraftOf(r), auto: false, dest: "1.2.3.4:443", sni: "" }).siteMissing).toBe(true);
    expect(relayPatch(r, { ...relayDraftOf(r), autoPort: false, port: " " }).portMissing).toBe(true);
    expect(relayPatch(r, { ...relayDraftOf(r), route: { outbound: "node", exit_node_id: 0 } }).exitMissing).toBe(true);
  });
  it("takes only a route on a node without a relay", () => {
    const p = relayPatch(undefined, { ...relayDraftOf(undefined), route: { outbound: "warp" } });
    expect(p.body).toEqual({ outbound: "warp" });
    expect(p.changed).toBe(true);
    expect(p.siteMissing).toBe(false);
  });
});

describe("ipVersionBody", () => {
  type Exit = Cascade["exits"][number];
  const link = (node_id: number, transport_ip_version: Exit["transport_ip_version"]): Exit => ({
    node_id,
    name: `N${node_id}`,
    inbounds: [],
    relay: true,
    auto_ipv6: false,
    ipv6_ready: true,
    transport_ip_version,
  });
  it("gives every link that differs the new version, and nothing of the relay", () => {
    const c: Cascade = { exits: [link(2, "auto"), link(3, "ipv6")], relay: relay({ outbound: "node", exit_node_id: 3 }) };
    expect(ipVersionBody(c, "ipv6")).toEqual({ exits: [{ node_id: 2, transport_ip_version: "ipv6" }] });
  });
  it("sends nothing without a change or without links", () => {
    expect(ipVersionBody({ exits: [link(2, "ipv6")] }, "ipv6")).toBeNull();
    expect(ipVersionBody({ exits: [] }, "ipv6")).toBeNull();
  });
});
