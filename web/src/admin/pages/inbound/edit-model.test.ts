import { describe, expect, it } from "vitest";
import type { Inbound } from "../../../api/client";
import { inboundFormOf, inboundPatch, listenOf, rawFormatsOf, type InboundExtras, type InboundForm } from "./edit-model";

/** A VLESS REALITY protocol on TCP as the panel sends it. */
const reality = (over: Partial<Inbound> = {}): Inbound => ({
  id: 12,
  node_id: 1,
  name: "vless-reality",
  sub_name: "NL",
  display_name: "NL",
  title: "VLESS REALITY",
  type: "vless",
  preset: "vless_reality",
  network: "tcp",
  port: "443",
  listen: "",
  config: "type: vless\n",
  enabled: true,
  status: "ok",
  updated_at: "2026-12-01T00:00:00Z",
  apps: [],
  auto: { blocked: 0, cut_off: false, reached: 0 },
  auto_port: true,
  auto_sni: true,
  cdn_possible: false,
  client: { server: "", port: 0, sni: "", host: "" },
  client_host: false,
  client_sni: false,
  dest: "www.microsoft.com:443",
  server_names: ["www.microsoft.com"],
  fingerprint: "",
  host_alpn: [],
  host_fragment: false,
  in_auto: true,
  outbound: "direct",
  sni443: false,
  sni443_possible: true,
  tags: [],
  ...over,
});

const extrasOf = (i: Inbound, over: Partial<InboundExtras> = {}): InboundExtras => ({
  schemaFields: {},
  initialSchemaFields: {},
  certPem: i.cert_pem ?? "",
  keyPem: "",
  clearCert: false,
  formats: rawFormatsOf(i),
  ...over,
});

/** The PATCH of the form of i with `edit` made, or its errors. */
const patch = (i: Inbound, edit: Partial<InboundForm> = {}, extras: Partial<InboundExtras> = {}) => inboundPatch(i, { ...inboundFormOf(i), ...edit }, extrasOf(i, extras));

describe("the PATCH of a protocol's form", () => {
  it("sends nothing when nothing changed", () => {
    expect(patch(reality())).toEqual({ body: {} });
  });

  it("sends only the fields that changed", () => {
    expect(patch(reality(), { name: " Amsterdam ", tags: "eu, fast" })).toEqual({ body: { display_name: "Amsterdam", tags: ["eu", "fast"] } });
    expect(patch(reality(), { poolId: 3, inAuto: false })).toEqual({ body: { pool_id: 3, in_auto: false } });
  });

  it("sends the REALITY site, with the name clients send for an IP", () => {
    expect(patch(reality(), { dest: "www.apple.com:443" })).toEqual({ body: { dest: "www.apple.com:443" } });
    expect(patch(reality(), { dest: "203.0.113.5:443", sni: "example.com" })).toEqual({ body: { dest: "203.0.113.5:443", server_name: "example.com" } });
    expect(patch(reality(), { dest: "203.0.113.5:443", sni: "" })).toMatchObject({ errors: { server_name: expect.any(String) }, tab: "main" });
  });

  it("takes the template as typed and refuses structured edits with it", () => {
    expect(patch(reality(), { config: "type: vless\nflow: x\n" })).toEqual({ body: { config: "type: vless\nflow: x\n" } });
    const conflict = patch(reality(), { config: "type: vless\nflow: x\n" }, { formats: { clash: "", singbox: "", xray: "", uri: "vless://{uuid}@{server}:{port}" } });
    expect(conflict).toMatchObject({ tab: "config" });
    expect(Object.keys((conflict as { errors: object }).errors)).toEqual(["config"]);
  });

  it("refuses what the form can tell is wrong, on the first tab", () => {
    expect(patch(reality(), { fp: "not a fingerprint" })).toMatchObject({ errors: { fingerprint: expect.any(String) }, tab: "main" });
    expect(patch(reality(), { listenMode: "custom", listenIP: " " })).toMatchObject({ errors: { listen: expect.any(String) }, tab: "main" });
    expect(patch(reality(), { clientPort: "70000" })).toMatchObject({ errors: { "client.port": expect.any(String) }, tab: "main" });
    expect(patch(reality(), { outbound: "node", exitNode: 0 })).toMatchObject({ errors: { exit_node_id: expect.any(String) }, tab: "main" });
    expect(patch(reality(), { tags: Array.from({ length: 40 }, (_, n) => `t${n}`).join(",") })).toMatchObject({ errors: { tags: expect.any(String) } });
  });

  it("takes a local address and turns the automatic fixes off behind a proxy", () => {
    expect(listenOf({ listenMode: "local", listenIP: "" }, reality({ listen: "::1" }))).toBe("::1");
    expect(listenOf({ listenMode: "local", listenIP: "" }, reality())).toBe("127.0.0.1");
    expect(patch(reality(), { listenMode: "local" })).toEqual({ body: { listen: "127.0.0.1", auto_port: false, auto_sni: false } });
  });

  it("sends the way out and the exit node with it", () => {
    expect(patch(reality(), { outbound: "node", exitNode: 4 })).toEqual({ body: { outbound: "node", exit_node_id: 4 } });
    expect(patch(reality({ outbound: "node", exit_node_id: 4 }), { outbound: "warp" })).toEqual({ body: { outbound: "warp" } });
  });

  it("sends the expert's formats as JSON objects, and clears them when none is left", () => {
    const clash = { tfo: true };
    expect(patch(reality(), {}, { formats: { clash: JSON.stringify(clash), singbox: "", xray: "", uri: "" } })).toEqual({ body: { client_formats: { clash } } });
    expect(patch(reality({ client_formats: { clash } }), {}, { formats: { clash: "", singbox: "", xray: "", uri: "" } })).toEqual({ body: { clear_client_formats: true } });
    expect(patch(reality(), {}, { formats: { clash: "[1]", singbox: "", xray: "", uri: "" } })).toMatchObject({ errors: { "formats.clash": expect.any(String) } });
    expect(patch(reality(), {}, { formats: { clash: "{", singbox: "", xray: "", uri: "" } })).toMatchObject({ errors: { "formats.clash": expect.any(String) } });
  });

  it("sends the protocol's own certificate, or drops it", () => {
    expect(patch(reality({ has_custom_cert: true, cert_pem: "A" }), {}, { clearCert: true })).toEqual({ body: { clear_cert: true } });
    expect(patch(reality(), {}, { certPem: " B ", keyPem: "K" })).toEqual({ body: { cert_pem: "B", key_pem: "K" } });
  });
});
