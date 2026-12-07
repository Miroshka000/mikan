import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { looseErrors } from "../../../lib/fields";
import { errorTabs, errorsUnder, fieldTab, formErrors, NODE_FIELDS, nodeForm, nodeSave, sniPlan, tabForErrors, withoutErrors, type NodeForm } from "./edit-model";

type Node = Schemas["NodeInfo"];
type Inbound = Schemas["InboundView"];

const BILLING = { provider: "", pay_date: "", pay_months: 0, remind_days: 3, traffic_limit: 0, reset_day: 1, traffic_alert: 80 };

const node = (over: Record<string, unknown> = {}) =>
  ({
    id: 7,
    name: "🇳🇱 NL",
    public_name: "",
    local: false,
    server_host: "203.0.113.10",
    host: "nl.example.com",
    domain: "nl.example.com",
    enabled: true,
    mode: "auto",
    in_auto: true,
    tags: ["eu"],
    custom_fields: {},
    fair_share: false,
    channel_mbps: null,
    http_redirect: false,
    sni_router: true,
    sni_by_key: false,
    front_page: "",
    api_lockdown: false,
    api_allow: [],
    own_ports: [53],
    balance_group: "",
    capacity: null,
    billing: BILLING,
    country: "",
    ipv6_ok: false,
    ipv6_detected: "",
    ipv6_host: "",
    egress_ip_version: "",
    ...over,
  }) as unknown as Node;

const save = (start: Node, edit: Partial<NodeForm> = {}) => nodeSave(start, { ...nodeForm(start), ...edit }, undefined);

/** What Save sends, failing the test when the form refused. */
const sent = (start: Node, edit: Partial<NodeForm> = {}) => {
  const out = save(start, edit);
  if ("errors" in out) throw new Error(`refused: ${JSON.stringify(out.errors)}`);
  return out;
};

const refused = (start: Node, edit: Partial<NodeForm>) => {
  const out = save(start, edit);
  return "errors" in out ? out.errors : {};
};

describe("which tab a field is on", () => {
  it("maps every field of the form and the API to its tab", () => {
    for (const k of ["name", "public_name", "tags", "custom_fields.ram", "host", "mode", "country"]) expect(fieldTab(k)).toBe("main");
    for (const k of ["channel_mbps", "api_allow", "own_ports[2]", "front_page", "sni_router", "sni_by_key", "http_redirect", "ipv6_host", "egress_ip_version"]) expect(fieldTab(k)).toBe("network");
    for (const k of ["domain", "cert", "key"]) expect(fieldTab(k)).toBe("cert");
    for (const k of ["group", "capacity", "billing.pay_date", "billing.traffic_alert"]) expect(fieldTab(k)).toBe("balance");
    expect(fieldTab("body")).toBeNull();
    expect(fieldTab("constructor")).toBeNull();
  });
  it("marks the tabs with errors in their order and shows the first unless the shown one has one", () => {
    const errors = { "billing.reset_day": "x", own_ports: "y" };
    expect(errorTabs(errors)).toEqual(["network", "balance"]);
    expect(tabForErrors(errors, "main")).toBe("network");
    expect(tabForErrors(errors, "balance")).toBe("balance");
    expect(tabForErrors({}, "cert")).toBe("cert");
    expect(tabForErrors({ body: "z" }, "cert")).toBe("cert");
  });
});

describe("errors", () => {
  it("drops an item's index and keeps a field's first error", () => {
    expect(formErrors({ "own_ports[1]": "bad", "own_ports[3]": "worse", name: "taken" })).toEqual({ own_ports: "bad", name: "taken" });
  });
  it("says the errors no field shows", () => {
    expect(looseErrors({ name: "a", "custom_fields.ram": "b", "billing.pay_date": "c", sni_router: "d", body: "e" }, NODE_FIELDS)).toEqual(["d", "e"]);
  });
  it("takes the errors under a prefix and drops a field with those under it", () => {
    const errors = { "custom_fields.ram": "a", "billing.pay_date": "b", "billing.reset_day": "c", billing_x: "d" };
    expect(errorsUnder(errors, "custom_fields.")).toEqual({ ram: "a" });
    expect(withoutErrors(errors, ["billing"])).toEqual({ "custom_fields.ram": "a", billing_x: "d" });
  });
});

describe("the form", () => {
  it("starts from the server as it was given and the lists as typed", () => {
    const f = nodeForm(node({ api_allow: ["198.51.100.0/24", "203.0.113.5"], channel_mbps: 900, capacity: 50 }));
    expect(f.host).toBe("203.0.113.10");
    expect(f.api_allow).toBe("198.51.100.0/24, 203.0.113.5");
    expect(f.own_ports).toBe("53");
    expect(f.channel).toBe("900");
    expect(f.capacity).toBe("50");
    expect(f.custom).toEqual({});
  });
});

describe("Save", () => {
  it("sends the form, the front page only when it changed", () => {
    const start = node({ front_page: "custom" });
    const out = sent(start);
    expect(out.body).toMatchObject({ name: "🇳🇱 NL", host: "203.0.113.10", domain: "nl.example.com", own_ports: [53], tags: ["eu"], sni_router: true });
    expect("front_page" in out.body).toBe(false);
    expect(out.balance).toBeUndefined();
    expect(sent(start, { front_page: "cats" }).body.front_page).toBe("cats");
  });
  it("keeps the panel's own node to what it may change", () => {
    const { body } = sent(node({ local: true, name: "" }), { api_allow: Array.from({ length: 20 }, (_, i) => `10.0.0.${i}`).join(", ") });
    for (const k of ["name", "host", "domain", "http_redirect", "api_lockdown", "api_allow"]) expect(k in body).toBe(false);
  });
  it("asks for the defaults only in the automatic mode", () => {
    expect(sent(node(), { create_defaults: true }).body.create_defaults).toBe(true);
    expect("create_defaults" in sent(node(), { mode: "manual", create_defaults: true }).body).toBe(false);
  });
  it("finds every wrong field at once", () => {
    const errors = refused(node(), { channel: "0", own_ports: "53, 70000", tags: Array.from({ length: 21 }, (_, i) => `t${i}`).join(", "), capacity: "x", group: "eu", billing: { ...nodeForm(node()).billing, reset_day: "40" } });
    expect(Object.keys(errors).sort()).toEqual(["billing.reset_day", "channel_mbps", "group", "own_ports", "tags"]);
    expect(refused(node({ local: false }), { api_allow: Array.from({ length: 17 }, (_, i) => `10.0.0.${i}`).join(" ") })).toHaveProperty("api_allow");
  });
  it("needs a channel for the fair share and takes none without it", () => {
    expect(refused(node(), { fair_share: true, channel: "" })).toHaveProperty("channel_mbps");
    expect("channel_mbps" in sent(node(), { channel: " " }).body).toBe(false);
    expect(sent(node(), { fair_share: true, channel: "500" }).body.channel_mbps).toBe(500);
  });
  it("puts the balance only when it changed", () => {
    expect(sent(node(), { group: " eu ", capacity: "40" }).balance).toEqual({ group: "eu", capacity: 40 });
    expect(sent(node({ balance_group: "eu", capacity: 40 })).balance).toBeUndefined();
  });
  it("sends the IPv6 fields and the country when they change", () => {
    const same = sent(node()).body;
    expect("ipv6_host" in same || "egress_ip_version" in same || "country" in same).toBe(false);
    const start = node({ ipv6_ok: true });
    expect(sent(start, { ipv6_host: "2001:db8::1", egress_ip_version: "ipv6-prefer", country: "nl" }).body).toMatchObject({ ipv6_host: "2001:db8::1", egress_ip_version: "ipv6-prefer", country: "NL" });
    expect(refused(start, { country: "NLD" })).toHaveProperty("country");
  });
});

const inbound = (over: Record<string, unknown>) =>
  ({ id: 1, node_id: 7, enabled: true, sni443: true, sni443_possible: true, status: "ok", sub_name: "VLESS", port: "20001", client: { server: "", port: 0, sni: "" }, ...over }) as unknown as Inbound;

describe("the SNI router's routes", () => {
  const reality = inbound({ id: 3, dest: "www.example.org:443", server_names: ["www.example.org"] });
  const tls = inbound({ id: 2, sub_name: "Trojan" });

  it("routes the node's enabled protocols behind 443 in the order of their ids", () => {
    const plan = sniPlan(node(), [reality, tls, inbound({ id: 4, enabled: false }), inbound({ id: 5, sni443: false }), inbound({ id: 6, node_id: 8 }), inbound({ id: 9, sni443_possible: false })], "");
    expect(plan.routes.map((r) => [r.inbound.id, r.names])).toEqual([
      [2, ["nl.example.com"]],
      [3, ["www.example.org"]],
    ]);
  });
  it("sends any other name to the first REALITY one and on to its site, the domain and no name to the page", () => {
    const own = inbound({ id: 2, client: { server: "", port: 0, sni: "t.example.com" } });
    const plan = sniPlan(node({ domain: "edge.example.com" }), [own, inbound({ id: 8, dest: "b.example.net:443", server_names: ["b.example.net"] }), reality], "cats");
    expect(plan.fallback).toEqual([
      { names: [{ kind: "domain", name: "edge.example.com" }, { kind: "none" }], to: { kind: "page", page: "cats" } },
      { names: [{ kind: "other" }], to: { kind: "reality", inbound: reality, site: "www.example.org" } },
    ]);
  });
  it("gives the domain no row of its own when a protocol holds it", () => {
    const plan = sniPlan(node({ domain: "NL.example.com." }), [tls, reality], "");
    expect(plan.fallback).toEqual([{ names: [{ kind: "none" }, { kind: "other" }], to: { kind: "reality", inbound: reality, site: "www.example.org" } }]);
  });
  it("lets the protocol behind a CDN take any other name and the nameless ones", () => {
    const cdn = inbound({ id: 5, client: { server: "cdn.example.com", port: 443, sni: "cdn.example.com" } });
    const plan = sniPlan(node({ domain: "" }), [reality, cdn], "maintenance");
    expect(plan.fallback).toEqual([{ names: [{ kind: "none" }, { kind: "other" }], to: { kind: "proxied", inbound: cdn } }]);
  });
  it("gives everything to the page without REALITY, and closes it without a page", () => {
    expect(sniPlan(node({ domain: "" }), [inbound({ client: { server: "", port: 0, sni: "a.example.com" } })], "custom").fallback).toEqual([{ names: [{ kind: "none" }, { kind: "other" }], to: { kind: "page", page: "custom" } }]);
    expect(sniPlan(node({ domain: "" }), [inbound({ client: { server: "", port: 0, sni: "a.example.com" } })], "").fallback).toEqual([{ names: [{ kind: "none" }, { kind: "other" }], to: { kind: "closed" } }]);
  });
  it("says what is wrong with a route, the worst first", () => {
    const clash = { with: ["VLESS 2"], fix: "name" };
    const statuses = sniPlan(node({ domain: "" }), [
      inbound({ id: 1, status: "error", error: "listen tcp: address already in use", sni_clash: clash }),
      inbound({ id: 2, sni_clash: clash, client: { server: "", port: 0, sni: "a.example.com" } }),
      inbound({ id: 3 }),
      inbound({ id: 4, status: "unknown", client: { server: "", port: 0, sni: "b.example.com" } }),
      inbound({ id: 5, dest: "c.example.com:443", server_names: [] }),
    ], "").routes.map((r) => r.status);
    expect(statuses).toEqual(["error", "clash", "nameless", "unknown", "ok"]);
  });
});
