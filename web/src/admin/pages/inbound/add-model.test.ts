import { describe, expect, it, vi } from "vitest";
import type { ProtocolSchema } from "../../../api/client";
import {
  INNER_PORTS,
  addPlan,
  apiPort,
  followUp,
  freeInnerPort,
  nodeTakenPorts,
  portSpans,
  postPort,
  presetReality,
  rollBack,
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
  it("takes VLESS, Trojan and AnyTLS over TCP only", () => {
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

describe("addPlan", () => {
  it("sends the inner port and a site by name in the POST", () => {
    const p = planOf(addPlan(form({ sni443: true, dest: "www.example.com:443" }), 7, 2053));
    expect(p.post).toEqual({ preset: "vless_reality_xhttp", node_id: 7, port: "2053", display_name: undefined, dest: "www.example.com:443" });
    expect(p.inner).toBe(2053);
    expect(p.wish.site).toBeUndefined();
  });
  it("leaves a site by IP with its name to the PATCH", () => {
    const p = planOf(addPlan(form({ dest: "1.2.3.4:443", sni: "www.example.com" }), 7, 2053));
    expect(p.post.dest).toBeUndefined();
    expect(p.wish.site).toEqual({ dest: "1.2.3.4:443", server_name: "www.example.com" });
  });
  it("names the fields that are missing", () => {
    const r = addPlan(form({ sni443: true, dest: "1.2.3.4:443", route: { outbound: "node", exit_node_id: 0 } }), 7, undefined);
    expect(r && "errors" in r ? Object.keys(r.errors).sort() : []).toEqual(["exit_node_id", "port", "server_name"]);
    const custom = addPlan(form({ kind: "custom", reality: false, config: "type: vless" }), 7, 2053);
    expect(custom && "errors" in custom ? Object.keys(custom.errors) : []).toEqual(["port"]);
  });
  it("sends no site where the form does not show one", () => {
    const p = planOf(addPlan(form({ kind: "custom", reality: false, port: "8443", config: "x", dest: "www.example.com:443" }), 7, 2053));
    expect(p.post).toEqual({ preset: "custom", node_id: 7, port: "8443", config: "x" });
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

const created = { sni443: false, sni443_possible: true, outbound: "direct" as const, exit_node_id: undefined };

describe("followUp", () => {
  it("puts the protocol behind the shared 443 when the server can", () => {
    expect(followUp({ sni443: true, route: { outbound: "direct" } }, created, true)).toEqual({ sni443: true });
    expect(followUp({ sni443: true, route: { outbound: "direct" } }, { ...created, sni443_possible: false }, true)).toBeNull();
    expect(followUp({ sni443: true, route: { outbound: "direct" } }, { ...created, sni443: true }, true)).toBeNull();
  });
  it("says the shared 443 off on a node with the router, and to a server that turned it on", () => {
    expect(followUp({ sni443: false, route: { outbound: "direct" } }, created, true)).toEqual({ sni443: false });
    expect(followUp({ sni443: false, route: { outbound: "direct" } }, created, false)).toBeNull();
    expect(followUp({ sni443: false, route: { outbound: "direct" } }, { ...created, sni443: true }, false)).toEqual({ sni443: false });
  });
  it("leaves the shared 443 of an own config alone", () => {
    expect(followUp({ route: { outbound: "direct" } }, { ...created, sni443: true }, true)).toBeNull();
  });
  it("sets the way out and the site the POST could not", () => {
    expect(followUp({ sni443: true, route: { outbound: "node", exit_node_id: 3 } }, { ...created, sni443: true }, true)).toEqual({ outbound: "node", exit_node_id: 3 });
    expect(followUp({ route: { outbound: "warp" }, site: { dest: "1.2.3.4:443", server_name: "a.com" } }, created, false)).toEqual({ outbound: "warp", dest: "1.2.3.4:443", server_name: "a.com" });
  });
});

describe("rollBack", () => {
  const ok = () => Promise.resolve();
  const fail = (status: number) => () => Promise.reject(Object.assign(new Error("refused"), { status }));
  it("deletes the protocol", async () => {
    const disable = vi.fn(ok);
    expect(await rollBack(ok, disable)).toEqual({ kind: "deleted" });
    expect(disable).not.toHaveBeenCalled();
  });
  it("counts a protocol that is gone already as deleted", async () => {
    const disable = vi.fn(ok);
    expect(await rollBack(fail(404), disable)).toEqual({ kind: "deleted" });
    expect(disable).not.toHaveBeenCalled();
  });
  it("switches it off when it cannot be deleted", async () => {
    expect(await rollBack(fail(503), ok)).toEqual({ kind: "disabled" });
  });
  it("tells when it stays on", async () => {
    const r = await rollBack(fail(503), fail(0));
    expect(r.kind).toBe("open");
    expect(r.kind === "open" && (r.error as { status: number }).status).toBe(0);
  });
});
