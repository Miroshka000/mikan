import { describe, expect, it, vi } from "vitest";
import type { ProtocolSchema } from "../../../api/client";
import {
  INNER_PORTS,
  addPlan,
  apiPort,
  freeInnerPort,
  nodeTakenPorts,
  portSpans,
  postPort,
  presetReality,
  realitySite,
  routerPortNote,
  schemaReality,
  sni443On,
  sni443Possible,
  type AddForm,
  type AddPlan,
} from "./add-model";

// exit-state names exit nodes through node-label, which reaches the API client: it reads the
// page's address when it loads.
vi.mock("../../../lib/node-label", () => ({ nodeLabel: (n: { name: string }) => n.name }));

const ports = (...list: string[]) => list.map((port) => ({ port }));

describe("portSpans", () => {
  it("reads a port, a range and a list of them", () => {
    expect(portSpans("443")).toEqual([{ lo: 443, hi: 443 }]);
    expect(portSpans("20000-20100")).toEqual([{ lo: 20000, hi: 20100 }]);
    expect(portSpans("443, 2053-2083,8443")).toEqual([
      { lo: 443, hi: 443 },
      { lo: 2053, hi: 2083 },
      { lo: 8443, hi: 8443 },
    ]);
  });
  it("holds nothing for what is not a port", () => {
    expect(portSpans("")).toEqual([]);
    expect(portSpans("abc")).toEqual([]);
    expect(portSpans("0")).toEqual([]);
    expect(portSpans("70000")).toEqual([]);
    expect(portSpans("3000-2000")).toEqual([]);
  });
});

describe("freeInnerPort", () => {
  it("takes the first spare port nothing holds, never 443", () => {
    expect(freeInnerPort([], [])).toBe(2053);
    expect(freeInnerPort(ports("443", "2053"), [])).toBe(2083);
    expect(INNER_PORTS).not.toContain(443);
  });
  it("skips ports inside ranges and lists", () => {
    expect(freeInnerPort(ports("2000-2090"), [])).toBe(2096);
    expect(freeInnerPort(ports("2053,2083 2087"), [])).toBe(2096);
  });
  it("skips the ports the admin opened and the node's API", () => {
    expect(freeInnerPort([], nodeTakenPorts({ own_ports: [2053, 2083], address: "", local: false }))).toBe(2087);
    expect(freeInnerPort(ports("2053"), nodeTakenPorts({ own_ports: [], address: "203.0.113.5:2083", local: false }))).toBe(2087);
  });
  it("skips the panel's and the subscriptions' ports on the panel's own node only", () => {
    const panel = { panel_port: 2053, sub_port: 2083 };
    expect(freeInnerPort([], nodeTakenPorts({ own_ports: [], address: "", local: true }, panel))).toBe(2087);
    expect(freeInnerPort([], nodeTakenPorts({ own_ports: [], address: "", local: true }, { panel_port: 2053, sub_port: 0 }))).toBe(2083);
    expect(freeInnerPort([], nodeTakenPorts({ own_ports: [], address: "203.0.113.5:9000", local: false }, panel))).toBe(2053);
  });
  it("finds none when every spare port is taken", () => {
    expect(freeInnerPort(ports("2000-13000"), [])).toBeUndefined();
    expect(freeInnerPort([], [...INNER_PORTS])).toBeUndefined();
  });
});

describe("apiPort", () => {
  it("reads the port of a node's address", () => {
    expect(apiPort("203.0.113.5:8080")).toBe(8080);
    expect(apiPort("[2001:db8::1]:9090")).toBe(9090);
    expect(apiPort("node.example.com:443")).toBe(443);
    expect(apiPort("")).toBeUndefined();
    expect(apiPort("2001:db8::1")).toBeUndefined();
  });
});

describe("the shared 443", () => {
  it("is what the server says of a preset", () => {
    expect(sni443Possible({ sni443_possible: true })).toBe(true);
    expect(sni443Possible({ sni443_possible: false })).toBe(false);
  });
  it("takes VLESS, Trojan and AnyTLS over TCP only of the schema types", () => {
    expect(sni443Possible({ type: "vless", network: "tcp" })).toBe(true);
    expect(sni443Possible({ type: "trojan", network: "tcp" })).toBe(true);
    expect(sni443Possible({ type: "anytls", network: "tcp" })).toBe(true);
    expect(sni443Possible({ type: "hysteria2", network: "udp" })).toBe(false);
    expect(sni443Possible({ type: "trusttunnel", network: "tcp" })).toBe(false);
    expect(sni443Possible({ type: "shadowsocks", network: "tcp" })).toBe(false);
  });
  it("is on by default where the node's router is, until the admin picks", () => {
    expect(sni443On(true, true, null)).toBe(true);
    expect(sni443On(true, false, null)).toBe(false);
    expect(sni443On(true, true, false)).toBe(false);
    expect(sni443On(true, false, true)).toBe(true);
    expect(sni443On(false, true, true)).toBe(false);
  });
  it("keeps a protocol of its own off the TCP 443 the node's router holds, not UDP 443", () => {
    const xhttp = { default_port: "443", network: "tcp" };
    expect(routerPortNote(xhttp, true, false, "")).toBe("spare");
    expect(routerPortNote(xhttp, true, false, " 443 ")).toBe("taken");
    expect(routerPortNote({ default_port: "8443", network: "tcp" }, true, false, "400-500")).toBe("taken");
    expect(routerPortNote(xhttp, true, false, "8443")).toBeNull();
    expect(routerPortNote({ default_port: "8443", network: "tcp" }, true, false, "")).toBeNull();
    expect(routerPortNote(xhttp, true, true, "")).toBeNull();
    expect(routerPortNote(xhttp, false, false, "443")).toBeNull();
    expect(routerPortNote({ default_port: "443", network: "udp" }, true, false, "443")).toBeNull();
    expect(routerPortNote(undefined, true, false, "443")).toBeNull();
  });
});

describe("REALITY", () => {
  it("has a site to pick on VLESS and Trojan presets without the node's certificate", () => {
    expect(presetReality({ type: "vless" })).toBe(true);
    expect(presetReality({ type: "trojan" })).toBe(true);
    expect(presetReality({ type: "vless", domain_cert: true })).toBe(false);
    expect(presetReality({ type: "anytls" })).toBe(false);
  });
  it("follows the schema form's security and transport", () => {
    expect(schemaReality("vless", { security: "reality", transport: "tcp" })).toBe(true);
    expect(schemaReality("vless", { security: "tls" })).toBe(false);
    expect(schemaReality("trojan", { security: "reality", transport: "ws" })).toBe(false);
    expect(schemaReality("anytls", {})).toBe(false);
  });
});

describe("postPort", () => {
  it("sends a free inner port behind the shared 443 for none or 443", () => {
    expect(postPort("", true, 2053)).toEqual({ port: "2053", inner: 2053 });
    expect(postPort(" 443 ", true, 2083)).toEqual({ port: "2083", inner: 2083 });
    expect(postPort("", true, undefined)).toEqual({ missing: true });
  });
  it("keeps the admin's own port and the default without the shared 443", () => {
    expect(postPort("8443", true, 2053)).toEqual({ port: "8443" });
    expect(postPort("", false, 2053)).toEqual({ port: undefined });
    expect(postPort("443", false, 2053)).toEqual({ port: "443" });
  });
});

const form = (over: Partial<AddForm> = {}): AddForm => ({
  kind: "preset",
  preset: "vless_reality_xhttp",
  fields: {},
  config: "",
  displayName: "",
  port: "",
  reality: true,
  dest: "",
  sni: "",
  sni443: false,
  route: { outbound: "direct" },
  ...over,
});
const planOf = (r: ReturnType<typeof addPlan>): AddPlan => {
  if (!r || "errors" in r) throw new Error("no plan");
  return r;
};

describe("realitySite", () => {
  it("sends a site by name alone and one by IP with the name clients send", () => {
    expect(realitySite(" www.example.com:443 ", "x.com")).toEqual({ dest: "www.example.com:443" });
    expect(realitySite("1.2.3.4:443", " www.example.com ")).toEqual({ dest: "1.2.3.4:443", server_name: "www.example.com" });
    expect(realitySite(" ", "x.com")).toEqual({});
  });
});

describe("addPlan", () => {
  it("sends the inner port, the shared 443, the site and the way out in one POST", () => {
    const p = planOf(addPlan(form({ sni443: true, dest: "www.example.com:443", route: { outbound: "node", exit_node_id: 3 } }), 7, 2053));
    expect(p.post).toEqual({ preset: "vless_reality_xhttp", node_id: 7, port: "2053", sni443: true, dest: "www.example.com:443", outbound: "node", exit_node_id: 3 });
    expect(p.inner).toBe(2053);
    expect(p.route).toEqual({ outbound: "node", exit_node_id: 3 });
  });
  it("sends a site by IP with its name, and the shared 443 off", () => {
    const p = planOf(addPlan(form({ dest: "1.2.3.4:443", sni: "www.example.com" }), 7, 2053));
    expect(p.post).toMatchObject({ sni443: false, dest: "1.2.3.4:443", server_name: "www.example.com", outbound: "direct" });
    expect(p.post.exit_node_id).toBeUndefined();
  });
  it("names the fields that are missing", () => {
    const r = addPlan(form({ sni443: true, dest: "1.2.3.4:443", route: { outbound: "node", exit_node_id: 0 } }), 7, undefined);
    expect(r && "errors" in r ? Object.keys(r.errors).sort() : []).toEqual(["exit_node_id", "port", "server_name"]);
    const custom = addPlan(form({ kind: "custom", reality: false, config: "type: vless" }), 7, 2053);
    expect(custom && "errors" in custom ? Object.keys(custom.errors) : []).toEqual(["port"]);
  });
  it("sends no site and no shared 443 of an own config, only its way out", () => {
    const p = planOf(addPlan(form({ kind: "custom", reality: false, port: "8443", config: "x", dest: "www.example.com:443", sni443: undefined, route: { outbound: "warp" } }), 7, 2053));
    expect(p.post).toEqual({ preset: "custom", node_id: 7, port: "8443", config: "x", outbound: "warp" });
  });
  it("sends the schema form without its site fields and nothing before the schemas load", () => {
    const schema: ProtocolSchema = {
      type: "vless",
      title: "VLESS",
      network: "tcp",
      default_port: "443",
      fields: [
        { key: "security", kind: "select", options: ["reality", "tls"] },
        { key: "reality-config", kind: "object", fields: [{ key: "dest", kind: "string" }, { key: "short-id", kind: "string_list" }] },
      ],
    };
    const fields = { security: "reality", "reality-config": { dest: "www.old.com:443", "short-id": ["ab"] } };
    const p = planOf(addPlan(form({ kind: "schema", schema, fields }), 7, 2053));
    expect(p.post.fields).toEqual({ security: "reality", "reality-config": { "short-id": ["ab"] } });
    expect(addPlan(form({ kind: "schema" }), 7, 2053)).toBeNull();
  });
});
