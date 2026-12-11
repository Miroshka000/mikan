import { describe, expect, it } from "vitest";
import type { Inbound } from "../../../api/client";
import { looseErrors } from "../../../lib/fields";
import { cdnFormOf } from "./cdn";
import { editErrorPaths, inboundFormOf, inboundPatch, listenOf, partsOf, type InboundExtras, type InboundForm } from "./edit-model";
import { XHTTP_DEFAULT } from "./xhttp";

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

/** The PATCH of the form of i with `edit` made, or its errors. */
const patch = (i: Inbound, edit: Partial<InboundForm> = {}, extras: Partial<InboundExtras> = {}) => inboundPatch(i, { ...inboundFormOf(i), ...edit }, { ...partsOf(i), ...extras });

/** The XHTTP tuning as the panel sends it: in the order of proto.XHTTPTuning's fields, not of the form's defaults. */
const SERVER_XHTTP: NonNullable<Inbound["xhttp"]> = {
  mode: "",
  x_padding_bytes: "100-1000",
  x_padding_obfs_mode: false,
  x_padding_placement: "",
  x_padding_key: "",
  x_padding_header: "",
  x_padding_method: "",
  uplink_http_method: "",
  uplink_chunk_size: "",
  sc_max_each_post_bytes: "",
  session_placement: "",
  session_key: "",
  seq_placement: "",
  seq_key: "",
  uplink_data_placement: "",
  uplink_data_key: "",
  sc_stream_up_server_secs: "",
  sc_max_buffered_posts: "",
  no_sse_header: false,
  xmux_max_concurrency: "",
  xmux_max_connections: "",
  xmux_c_max_reuse_times: "",
  xmux_h_max_request_times: "",
  xmux_h_max_reusable_secs: "",
  sc_min_posts_interval_ms: "",
  session_table: "",
  session_length: "",
  client_uplink_http_method: "",
  client_uplink_data_placement: "",
  client_uplink_data_key: "",
  client_uplink_chunk_size: "",
};

describe("the PATCH of an XHTTP protocol", () => {
  const xhttp = (over: Partial<Inbound> = {}) => reality({ name: "vless-reality-xhttp", preset: "vless_reality_xhttp", xhttp: SERVER_XHTTP, ...over });

  it("sends no tuning when it did not change, whatever the order of its keys", () => {
    expect(patch(xhttp())).toEqual({ body: {} });
    expect(patch(xhttp(), { name: "Amsterdam" })).toEqual({ body: { display_name: "Amsterdam" } });
    expect(patch(xhttp(), { poolId: 2 })).toEqual({ body: { pool_id: 2 } });
  });

  it("sends the whole tuning when a field of it changed, an emptied one too", () => {
    const form = inboundFormOf(xhttp());
    const edited = { ...form.xhttp, x_padding_bytes: "" };
    expect(patch(xhttp(), { xhttp: edited })).toEqual({ body: { xhttp: edited } });
  });

  it("takes a tuning the panel sent without a key as that key's default", () => {
    const { session_table: _, ...partial } = SERVER_XHTTP;
    expect(patch(xhttp({ xhttp: partial }))).toEqual({ body: {} });
  });
});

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

describe("the form of a protocol", () => {
  it("starts empty with no protocol, on the defaults", () => {
    const form = inboundFormOf(null);
    expect(form).toEqual({
      port: "",
      dest: "",
      sni: "",
      fp: "",
      obfs: "",
      xhttp: XHTTP_DEFAULT,
      outbound: "direct",
      exitNode: 0,
      poolId: 0,
      inAuto: true,
      name: "",
      config: "",
      autoPort: true,
      autoSni: true,
      listenMode: "all",
      listenIP: "",
      clientServer: "",
      clientPort: "",
      clientSni: "",
      cdn: null,
      sni443: false,
      tags: "",
    });
    // A copy of the defaults of its own: an edit of the tuning leaves them be.
    expect(form.xhttp).not.toBe(XHTTP_DEFAULT);
  });

  it("takes every field of a protocol as the panel sends it", () => {
    const i = reality({
      port: "8443",
      server_names: ["www.microsoft.com", "microsoft.com"],
      fingerprint: "firefox",
      obfs: "gecko",
      xhttp: { mode: "packet-up", x_padding_bytes: "100-1000" },
      outbound: "node",
      exit_node_id: 4,
      pool_id: 2,
      in_auto: false,
      display_name: "Amsterdam",
      config: "type: vless\nflow: x\n",
      auto_port: false,
      auto_sni: false,
      listen: "10.0.0.5",
      client: { server: "nl.example.com", port: 2053, sni: "nl.example.com", host: "" },
      sni443: true,
      tags: ["eu", "fast"],
    });
    expect(inboundFormOf(i)).toEqual({
      port: "8443",
      dest: "www.microsoft.com:443",
      sni: "www.microsoft.com",
      fp: "firefox",
      obfs: "gecko",
      xhttp: { ...XHTTP_DEFAULT, mode: "packet-up", x_padding_bytes: "100-1000" },
      outbound: "node",
      exitNode: 4,
      poolId: 2,
      inAuto: false,
      name: "Amsterdam",
      config: "type: vless\nflow: x\n",
      autoPort: false,
      autoSni: false,
      listenMode: "custom",
      listenIP: "10.0.0.5",
      clientServer: "nl.example.com",
      clientPort: "2053",
      clientSni: "nl.example.com",
      cdn: cdnFormOf(i),
      sni443: true,
      tags: "eu, fast",
    });
  });

  it("fills what the protocol has none of with the defaults", () => {
    const bare = reality({ dest: undefined, server_names: undefined, fingerprint: undefined, obfs: undefined, xhttp: undefined, exit_node_id: undefined, pool_id: undefined });
    expect(inboundFormOf(bare)).toMatchObject({ dest: "", sni: "", fp: "", obfs: "", xhttp: XHTTP_DEFAULT, exitNode: 0, poolId: 0 });
    expect(inboundFormOf(reality({ server_names: [] })).sni).toBe("");
    // Port 0 is no port of the clients' own: the field stays empty.
    expect(inboundFormOf(reality()).clientPort).toBe("");
    expect(inboundFormOf(reality({ tags: [] })).tags).toBe("");
  });

  it("takes a loopback address for Localhost and any other for an address of its own", () => {
    expect(inboundFormOf(reality({ listen: "" }))).toMatchObject({ listenMode: "all", listenIP: "" });
    expect(inboundFormOf(reality({ listen: "127.0.0.1" }))).toMatchObject({ listenMode: "local", listenIP: "" });
    expect(inboundFormOf(reality({ listen: "::1" }))).toMatchObject({ listenMode: "local", listenIP: "" });
    expect(inboundFormOf(reality({ listen: "10.0.0.5" }))).toMatchObject({ listenMode: "custom", listenIP: "10.0.0.5" });
  });

  it("has the CDN's block for any protocol, on for one behind a CDN", () => {
    expect(inboundFormOf(reality()).cdn).toMatchObject({ on: false, domain: "" });
    const behind = reality({ client: { server: "cdn.example.com", port: 0, sni: "", host: "", cdn: { header: "CF-Connecting-IP", trusted: ["cloudflare"] } } });
    expect(inboundFormOf(behind).cdn).toMatchObject({ on: true, domain: "cdn.example.com" });
  });
});

describe("the parts of a protocol's form beside its fields", () => {
  it("start from the protocol: its schema's fields twice, its certificate without the key, its formats", () => {
    const i = reality({ fields: { flow: "xtls-rprx-vision" }, cert_pem: "CERT", client_formats: { clash: { tfo: true }, uri: "vless://{uuid}@{server}" } });
    const x = partsOf(i);
    expect(x.schemaFields).toEqual({ flow: "xtls-rprx-vision" });
    expect(x.initialSchemaFields).toEqual(x.schemaFields);
    expect([x.certPem, x.keyPem, x.clearCert]).toEqual(["CERT", "", false]);
    expect(x.formats).toEqual({ clash: JSON.stringify({ tfo: true }, null, 2), singbox: "", xray: "", uri: "vless://{uuid}@{server}" });
  });

  it("are empty with no protocol, and make no PATCH of a protocol as it was", () => {
    expect(partsOf(null)).toEqual({ schemaFields: {}, initialSchemaFields: {}, certPem: "", keyPem: "", clearCert: false, formats: { clash: "", singbox: "", xray: "", uri: "" } });
    const i = reality({ cert_pem: "CERT", client_formats: { xray: { mux: { enabled: false } } } });
    expect(inboundPatch(i, inboundFormOf(i), partsOf(i))).toEqual({ body: {} });
  });
});

describe("the refusals of a protocol's form", () => {
  const paths = (i: Inbound, edit: Partial<InboundForm> = {}, expert = false) => editErrorPaths(i, { ...inboundFormOf(i), ...edit }, { schemaFields: {} }, expert);

  it("leaves to the banner over the form what no field of it shows", () => {
    const shown = paths(reality());
    for (const field of ["display_name", "port", "config", "dest", "fingerprint", "listen", "client.port"]) expect(shown).toContain(field);
    for (const loose of ["sni443", "pool_id", "in_auto", "auto_port", "server_name", "obfs", "xhttp", "client.sni", "cert_pem", "formats.clash"]) expect(shown).not.toContain(loose);
  });

  const cdn = { on: true, domain: "cdn.example.com", port: "", host: "", realIP: true, header: "CF-Connecting-IP", cloudflare: true, nets: "" };

  it("follows what the form draws: the name for an IP, the CDN, the expert's section", () => {
    expect(paths(reality(), { dest: "203.0.113.5:443" })).toContain("server_name");
    expect(paths(reality({ cdn_possible: true, client_host: true }), { cdn })).toEqual(expect.arrayContaining(["client.server", "client.host", "client.cdn.header", "client.cdn.trusted"]));
    expect(paths(reality(), {}, true)).toEqual(expect.arrayContaining(["cert_pem", "key_pem", "client_formats", "formats"]));
  });

  const shown =(i: Inbound, errors: Record<string, string>, edit: Partial<InboundForm>) => looseErrors(errors, paths(i, edit));

  it("says a refusal of the whole CDN section over the form, the real IP on or off", () => {
    const behindCdn = reality({ cdn_possible: true, client_host: true });
    // cdn_type, cdn_transport: the panel names the section, not one of its fields.
    expect(shown(behindCdn, { "client.cdn": "cdn_transport" }, { cdn })).toEqual(["cdn_transport"]);
    expect(shown(behindCdn, { "client.cdn": "cdn_type" }, { cdn: { ...cdn, realIP: false } })).toEqual(["cdn_type"]);
    expect(shown(behindCdn, { "client.cdn.trusted": "cdn_trusted_needed", "client.host": "bad_host" }, { cdn })).toEqual([]);
    // The header and the networks are not drawn with the real IP off.
    expect(shown(behindCdn, { "client.cdn.header": "cdn_header" }, { cdn: { ...cdn, realIP: false } })).toEqual(["cdn_header"]);
  });

  it("says the client's refusals over the form while the CDN is on and its block is not drawn", () => {
    expect(shown(reality(), { "client.server": "bad_server", "client.port": "bad_port" }, { cdn })).toEqual(["bad_server", "bad_port"]);
  });
});
