import { describe, expect, it } from "vitest";
import type { Preset, ProtocolSchema } from "../../../api/client";
import {
  addChoice,
  addErrorPaths,
  addPlan,
  addTraits,
  onlyApps,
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

describe("onlyApps", () => {
  it("names the apps that alone get a preset's protocol: Clash apps, with SMProxy for Mieru", () => {
    expect(onlyApps({ apps: "mihomo" })).toBe("clashOnly");
    expect(onlyApps({ apps: "mihomo", smproxy: true })).toBe("clashAndSMProxy");
    expect(onlyApps({})).toBeNull();
  });
});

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
  it("leaves the inner port behind the shared 443 to the panel for none or 443: it knows what listens on the server", () => {
    expect(postPort("", true)).toBeUndefined();
    expect(postPort(" 443 ", true)).toBeUndefined();
  });
  it("keeps the admin's own port, and leaves none to the panel without the shared 443", () => {
    expect(postPort(" 8443 ", true)).toBe("8443");
    expect(postPort("", false)).toBeUndefined();
    expect(postPort("443", false)).toBe("443");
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
  it("sends the shared 443, the site and the way out in one POST, and no inner port for the panel to pick", () => {
    const p = planOf(addPlan(form({ sni443: true, dest: "www.example.com:443", route: { outbound: "node", exit_node_id: 3 } }), 7));
    expect(p.post).toEqual({ preset: "vless_reality_xhttp", node_id: 7, sni443: true, dest: "www.example.com:443", outbound: "node", exit_node_id: 3 });
    expect(p.post.port).toBeUndefined();
    expect(p.route).toEqual({ outbound: "node", exit_node_id: 3 });
  });
  it("sends a site by IP with its name, and the shared 443 off", () => {
    const p = planOf(addPlan(form({ dest: "1.2.3.4:443", sni: "www.example.com" }), 7));
    expect(p.post).toMatchObject({ sni443: false, dest: "1.2.3.4:443", server_name: "www.example.com", outbound: "direct" });
    expect(p.post.exit_node_id).toBeUndefined();
  });
  it("names the fields that are missing", () => {
    const r = addPlan(form({ sni443: true, dest: "1.2.3.4:443", route: { outbound: "node", exit_node_id: 0 } }), 7);
    expect(r && "errors" in r ? Object.keys(r.errors).sort() : []).toEqual(["exit_node_id", "server_name"]);
    const custom = addPlan(form({ kind: "custom", reality: false, config: "type: vless" }), 7);
    expect(custom && "errors" in custom ? Object.keys(custom.errors) : []).toEqual(["port"]);
  });
  it("sends no site and no shared 443 of an own config, only its way out", () => {
    const p = planOf(addPlan(form({ kind: "custom", reality: false, port: "8443", config: "x", dest: "www.example.com:443", sni443: undefined, route: { outbound: "warp" } }), 7));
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
    const p = planOf(addPlan(form({ kind: "schema", schema, fields }), 7));
    expect(p.post.fields).toEqual({ security: "reality", "reality-config": { "short-id": ["ab"] } });
    expect(addPlan(form({ kind: "schema" }), 7)).toBeNull();
  });
});

describe("addErrorPaths", () => {
  it("leaves the refusals of what the form has no field of to the banner over it", () => {
    expect(addErrorPaths(form())).toEqual(["port", "exit_node_id", "dest"]);
    expect(addErrorPaths(form({ dest: "1.2.3.4:443" }))).toContain("server_name");
    // The shared 443, the node and a template of a preset are none of the form's fields.
    for (const loose of ["sni443", "node_id", "config", "display_name"]) expect(addErrorPaths(form())).not.toContain(loose);
    expect(addErrorPaths(form({ kind: "custom", reality: false }))).toEqual(["port", "exit_node_id", "config"]);
  });
  it("names the schema's fields the form draws", () => {
    const schema: ProtocolSchema = { type: "trojan", title: "Trojan", network: "tcp", default_port: "443", fields: [{ key: "password", kind: "secret" }] };
    expect(addErrorPaths(form({ kind: "schema", schema, reality: false }))).toEqual(["port", "exit_node_id", "display_name", "password", "fields.password"]);
  });
});

/** A preset as the panel lists it: VLESS REALITY over XHTTP unless `over` says otherwise. */
const listedPreset = (over: Partial<Preset> = {}): Preset => ({
  id: "vless_reality_xhttp",
  type: "vless",
  title: "VLESS REALITY XHTTP",
  summary: "",
  sub_name: "NL",
  default: true,
  default_name: "vless-reality-xhttp",
  default_port: "443",
  network: "tcp",
  sni443_possible: true,
  ...over,
});

/** A protocol of the schemas as the panel lists it. */
const listedSchema = (over: Partial<ProtocolSchema> = {}): ProtocolSchema => ({ type: "vless", title: "VLESS", network: "tcp", default_port: "443", fields: [], ...over });

const xhttpPreset = listedPreset();
const hy2Preset = listedPreset({ id: "hysteria2", type: "hysteria2", network: "udp", sni443_possible: false });
const vless = listedSchema();
const hy2 = listedSchema({ type: "hysteria2", title: "Hysteria2", network: "udp" });
const presets = [xhttpPreset, hy2Preset];
const schemas = [vless, hy2];

/** The picks of a drawer just opened: none but the preset the form starts on. */
const opened = { kind: null, preset: "vless_reality_xhttp", type: null };

describe("what the add form's picks choose", () => {
  it("opens on a preset on a node in the automatic mode and on a schema's form on any other", () => {
    expect(addChoice(opened, "auto", presets, schemas).kind).toBe("preset");
    expect(addChoice(opened, "manual", presets, schemas).kind).toBe("schema");
    expect(addChoice(opened, "expert", presets, schemas).kind).toBe("schema");
  });

  it("keeps the kind the admin picked, whatever the node's mode", () => {
    expect(addChoice({ ...opened, kind: "custom" }, "auto", presets, schemas).kind).toBe("custom");
    expect(addChoice({ ...opened, kind: "preset" }, "expert", presets, schemas).kind).toBe("preset");
  });

  it("takes the first of the schemas until a type is picked, and VLESS while they load", () => {
    const first = addChoice(opened, "manual", presets, [hy2, vless]);
    expect(first.type).toBe("hysteria2");
    expect(first.schema).toBe(hy2);
    expect(addChoice(opened, "manual", presets, undefined)).toMatchObject({ type: "vless", schema: undefined });
    expect(addChoice(opened, "manual", presets, [])).toMatchObject({ type: "vless", schema: undefined });
  });

  it("keeps the type the admin picked, an empty one too, with no schema where the list has none of it", () => {
    expect(addChoice({ ...opened, type: "hysteria2" }, "manual", presets, schemas).schema).toBe(hy2);
    expect(addChoice({ ...opened, type: "trojan" }, "manual", presets, schemas)).toMatchObject({ type: "trojan", schema: undefined });
    expect(addChoice({ ...opened, type: "" }, "manual", presets, schemas)).toMatchObject({ type: "", schema: undefined });
  });

  it("finds the preset picked in the list, none before it loads or for an id it lacks", () => {
    expect(addChoice(opened, "auto", presets, schemas).preset).toBe(xhttpPreset);
    expect(addChoice({ ...opened, preset: "hysteria2" }, "auto", presets, schemas).preset).toBe(hy2Preset);
    expect(addChoice(opened, "auto", undefined, schemas).preset).toBeUndefined();
    expect(addChoice({ ...opened, preset: "gone" }, "auto", presets, schemas).preset).toBeUndefined();
  });
});

type Choice = ReturnType<typeof addChoice>;

/** A choice of the VLESS REALITY XHTTP preset, the VLESS schema chosen beside it. */
const chosen = (over: Partial<Choice> = {}): Choice => ({ kind: "preset", type: "vless", preset: xhttpPreset, schema: vless, ...over });

describe("what the chosen protocol makes of the add form", () => {
  it("adds the preset or the schema of the kind, none for an own config or before its list loads", () => {
    expect(addTraits(chosen(), {}, false, null).proto).toBe(xhttpPreset);
    expect(addTraits(chosen({ kind: "schema" }), {}, false, null).proto).toBe(vless);
    expect(addTraits(chosen({ kind: "custom" }), {}, false, null).proto).toBeUndefined();
    expect(addTraits(chosen({ preset: undefined }), {}, false, null).proto).toBeUndefined();
  });

  it("puts behind the shared 443 what the node's router can take: where the router is on, until the admin picks", () => {
    expect(addTraits(chosen(), {}, true, null)).toMatchObject({ possible: true, sni443: true });
    expect(addTraits(chosen(), {}, false, null)).toMatchObject({ possible: true, sni443: false });
    expect(addTraits(chosen(), {}, true, false)).toMatchObject({ possible: true, sni443: false });
    expect(addTraits(chosen(), {}, false, true)).toMatchObject({ possible: true, sni443: true });
    expect(addTraits(chosen({ kind: "schema" }), {}, true, null)).toMatchObject({ possible: true, sni443: true });
  });

  it("keeps off the shared 443 what the router cannot take, and anything before its list loads", () => {
    expect(addTraits(chosen({ preset: hy2Preset }), {}, true, true)).toMatchObject({ possible: false, sni443: false });
    expect(addTraits(chosen({ kind: "schema", schema: hy2 }), {}, true, true)).toMatchObject({ possible: false, sni443: false });
    expect(addTraits(chosen({ preset: undefined }), {}, true, true)).toMatchObject({ possible: false, sni443: false });
  });

  it("leaves the shared 443 to an own config itself", () => {
    const own = addTraits(chosen({ kind: "custom" }), {}, true, true);
    expect(own.possible).toBe(false);
    expect(own.sni443).toBeUndefined();
  });

  it("shows the REALITY site of a preset on it, whatever a schema's form left behind", () => {
    expect(addTraits(chosen(), {}, false, null).reality).toBe(true);
    expect(addTraits(chosen(), { security: "tls" }, false, null).reality).toBe(true);
    expect(addTraits(chosen({ preset: listedPreset({ domain_cert: true }) }), {}, false, null).reality).toBe(false);
    expect(addTraits(chosen({ preset: hy2Preset }), {}, false, null).reality).toBe(false);
    expect(addTraits(chosen({ preset: undefined }), {}, false, null).reality).toBe(false);
  });

  it("shows the REALITY site of a schema's form as its fields set it", () => {
    expect(addTraits(chosen({ kind: "schema" }), {}, false, null).reality).toBe(true);
    expect(addTraits(chosen({ kind: "schema" }), { security: "reality", transport: "tcp" }, false, null).reality).toBe(true);
    expect(addTraits(chosen({ kind: "schema" }), { security: "tls" }, false, null).reality).toBe(false);
    expect(addTraits(chosen({ kind: "schema" }), { transport: "ws" }, false, null).reality).toBe(false);
    expect(addTraits(chosen({ kind: "schema", schema: hy2 }), {}, false, null).reality).toBe(false);
    expect(addTraits(chosen({ kind: "schema", schema: undefined }), {}, false, null).reality).toBe(false);
  });

  it("shows no REALITY site for an own config", () => {
    expect(addTraits(chosen({ kind: "custom" }), {}, false, null).reality).toBe(false);
  });
});
