import { describe, expect, it } from "vitest";
import { moveId } from "../tariffs/reorder";
import {
  asTransit,
  atNode,
  entryCount,
  goneInbounds,
  extConfig,
  firstCondition,
  freeName,
  groupBody,
  groupCopy,
  groupForm,
  groupNumbers,
  hasDomains,
  hasTraffic,
  memberValue,
  nextNode,
  numberField,
  outboundBody,
  outboundForm,
  outboundReady,
  parseEntries,
  parseMember,
  parseTarget,
  ruleBody,
  ruleChips,
  ruleForm,
  ruleIndex,
  ruleInput,
  routeTarget,
  ruleTarget,
  secretNeed,
  switchedAssigned,
  targetFields,
  targetValue,
  testBody,
  withAssigned,
  withoutAssigned,
  withRule,
  withRuleOrder,
  SS_CIPHERS,
  type ExtSettings,
  type Group,
  type Outbound,
  type OutboundForm,
  type Profile,
  type Rule,
  type TestForm,
} from "./model";

const rule = (id: number, over: Partial<Rule> = {}): Rule => ({
  id,
  profile_id: 1,
  sort: id,
  enabled: true,
  name: "",
  note: "",
  match: {},
  target_kind: "direct",
  created_at: 0,
  updated_at: 0,
  ...over,
});
const profile = (id: number, rules: Rule[]): Profile => ({ id, name: `P${id}`, description: "", rules, nodes: [], created_at: 0, updated_at: 0 });
const outbound = (over: Partial<Outbound> = {}): Outbound => ({
  id: 5,
  name: "EU",
  type: "socks5",
  server: "proxy.example.com",
  port: 1080,
  ip_version: "",
  config: {},
  has_secret: false,
  enabled: true,
  note: "",
  created_at: 0,
  updated_at: 0,
  ...over,
});

describe("parseEntries", () => {
  it("takes a list a line, and commas, semicolons and spaces as well", () => {
    expect(parseEntries("youtube.com\ngooglevideo.com, ytimg.com; ggpht.com  yt.be")).toEqual(["youtube.com", "googlevideo.com", "ytimg.com", "ggpht.com", "yt.be"]);
  });
  it("leaves out the empty and the repeated, in the order typed", () => {
    expect(parseEntries("\n  b.com\n\na.com\nb.com\n")).toEqual(["b.com", "a.com"]);
    expect(parseEntries("   ")).toEqual([]);
  });
});

describe("numberField", () => {
  it("is undefined when empty, null when wrong or out of range", () => {
    expect(numberField(" ", 1, 10)).toBeUndefined();
    expect(numberField("7", 1, 10)).toBe(7);
    expect(numberField("11", 1, 10)).toBeNull();
    expect(numberField("1.5", 1, 10)).toBeNull();
    expect(numberField("-1", 0, 10)).toBeNull();
  });
});

describe("targets and members", () => {
  it("encodes a target for a select and back", () => {
    for (const v of ["direct", "warp", "reject", "node:3", "ext:12", "group:7"]) expect(targetValue(parseTarget(v)!)).toBe(v);
    for (const v of ["", "node:0", "node:x", "ext:", "drop", "group:-1"]) expect(parseTarget(v)).toBeNull();
  });
  it("keeps the id only for the targets that have one", () => {
    expect(ruleTarget({ target_kind: "warp", target_id: 4 })).toEqual({ kind: "warp" });
    expect(ruleTarget({ target_kind: "node", target_id: 4 })).toEqual({ kind: "node", id: 4 });
    expect(targetFields({ kind: "reject" })).toEqual({ target_kind: "reject" });
    expect(targetFields({ kind: "group", id: 2 })).toEqual({ target_kind: "group", target_id: 2 });
  });
  it("reads a way out as the node's config names it", () => {
    expect(routeTarget("DIRECT")).toEqual({ kind: "direct" });
    expect(routeTarget("REJECT")).toEqual({ kind: "reject" });
    expect(routeTarget("GRP-3")).toEqual({ kind: "group", id: 3 });
    expect(routeTarget("EXT-12")).toEqual({ kind: "ext", id: 12 });
    expect(routeTarget("NODE-0")).toBeNull();
    expect(routeTarget("direct")).toBeNull();
  });
  it("reads a group's members as the API writes them", () => {
    expect(parseMember("node:4")).toEqual({ kind: "node", id: 4 });
    expect(parseMember("ext:1")).toEqual({ kind: "ext", id: 1 });
    expect(parseMember("warp")).toEqual({ kind: "warp" });
    expect(parseMember("group:1")).toBeNull();
    expect(parseMember("node:")).toBeNull();
    expect(memberValue({ kind: "direct" })).toBe("direct");
    expect(memberValue({ kind: "ext", id: 9 })).toBe("ext:9");
  });
});

describe("a rule's form and body", () => {
  const saved = rule(4, {
    name: "YouTube",
    match: { domain_suffixes: ["youtube.com", "googlevideo.com"], geosites: ["youtube"], dst_ports: ["443"], network: "udp", inbound_ids: [3], user_ids: [10, 11], invert: true },
    target_kind: "group",
    target_id: 2,
  });
  it("gives back the rule it was made from", () => {
    const body = ruleBody(ruleForm(saved));
    expect(body).toEqual({ enabled: true, name: "YouTube", match: saved.match, target_kind: "group", target_id: 2 });
  });
  it("sends no empty list, text or flag", () => {
    const f = { ...ruleForm(), domains: "\n", cidrs: "203.0.113.0/24", name: "  ", note: " ", target: "warp" };
    const body = ruleBody(f)!;
    expect(body.name).toBeUndefined();
    expect(body.note).toBeUndefined();
    expect(body.match).toEqual({ ip_cidrs: ["203.0.113.0/24"] });
    expect(JSON.parse(JSON.stringify(body.match))).toEqual({ ip_cidrs: ["203.0.113.0/24"] });
  });
  it("waits for a target", () => {
    expect(ruleBody(ruleForm())).toBeNull();
  });
  it("sends a saved rule back as it is, for a switch or a new target", () => {
    expect(ruleInput(saved)).toEqual({ enabled: true, name: "YouTube", match: saved.match, target_kind: "group", target_id: 2 });
    expect(ruleInput(rule(1, { target_kind: "warp", target_id: 0 }))).toEqual({ enabled: true, match: {}, target_kind: "warp" });
    // A new way out leaves no id of the old one behind.
    expect(ruleInput(saved, { kind: "reject" })).toEqual({ enabled: true, name: "YouTube", match: saved.match, target_kind: "reject" });
    expect(ruleInput(saved, { kind: "node", id: 3 })).toMatchObject({ target_kind: "node", target_id: 3 });
  });
  it("counts the entries and tells the kinds of conditions", () => {
    expect(entryCount(saved.match)).toBe(7);
    expect(hasTraffic({})).toBe(false);
    expect(hasTraffic({ network: "tcp" })).toBe(true);
    expect(hasTraffic({ dst_ports: ["443"] })).toBe(true);
    // Inbounds and clients narrow a rule, inverted or not: there is nothing of them to turn around.
    expect(hasTraffic({ inbound_ids: [3], user_ids: [10], group_ids: [2], tariff_ids: [1] })).toBe(false);
    expect(hasDomains(saved.match)).toBe(true);
    expect(hasDomains({ ip_cidrs: ["10.0.0.0/8"], dst_ports: ["443"] })).toBe(false);
  });
});

describe("a rule's conditions in short", () => {
  it("shows where to, the port and the network, then whose, a few entries of each", () => {
    const chips = ruleChips({ user_ids: [1], domains: ["a.com", "b.com", "c.com"], network: "tcp", dst_ports: ["443"] });
    expect(chips).toEqual([
      { kind: "domain", shown: ["a.com", "b.com"], more: 1 },
      { kind: "port", shown: ["443"], more: 0 },
      { kind: "network", shown: ["tcp"], more: 0 },
      { kind: "user", shown: [1], more: 0 },
    ]);
    expect(ruleChips({})).toEqual([]);
  });
  it("names the first condition and how much more there is", () => {
    expect(firstCondition({ geoips: ["ru"], dst_ports: ["443", "80"] })).toEqual({ kind: "geoip", value: "ru", rest: 2 });
    expect(firstCondition({})).toBeNull();
  });
});

describe("the order of rules", () => {
  const p = profile(1, [rule(1), rule(2), rule(3)]);
  it("moves a rule a place with the buttons and keeps it inside the list", () => {
    expect(moveId([1, 2, 3], 2, -1)).toEqual([1, 3, 2]);
    expect(moveId([1, 2, 3], 0, -1)).toEqual([1, 2, 3]);
  });
  it("puts the rules in the dragged order, numbered anew, one the order lacks last", () => {
    const next = withRuleOrder(p, [3, 1]);
    expect(next.rules.map((r) => [r.id, r.sort])).toEqual([
      [3, 1],
      [1, 2],
      [2, 3],
    ]);
    expect(p.rules.map((r) => r.id)).toEqual([1, 2, 3]);
  });
  it("replaces a rule by the server's answer and finds every rule's place", () => {
    const list = withRule([p, profile(2, [rule(9, { profile_id: 2 })])], rule(2, { enabled: false }));
    expect(list[0]?.rules[1]?.enabled).toBe(false);
    const at = ruleIndex(list);
    expect(at.get(3)?.place).toBe(3);
    expect(at.get(9)?.profile.id).toBe(2);
  });
});

describe("a group's form and body", () => {
  const g: Group = { id: 2, name: "EU", strategy: "url-test", members: ["node:1", "ext:5", "direct"], test_url: "", interval_sec: 0, tolerance_ms: 80, lb_strategy: "consistent-hashing", enabled: true, created_at: 0, updated_at: 0 };
  it("sends what the strategy takes, and no empty field", () => {
    expect(groupBody(groupForm(g))).toEqual({ name: "EU", strategy: "url-test", members: ["node:1", "ext:5", "direct"], enabled: true, tolerance_ms: 80 });
    const lb = groupBody({ ...groupForm(g), strategy: "load-balance", balance: "round-robin", interval: "600", testURL: " https://cp.cloudflare.com/ " });
    expect(lb).toEqual({ name: "EU", strategy: "load-balance", members: g.members, enabled: true, lb_strategy: "round-robin", interval_sec: 600, test_url: "https://cp.cloudflare.com/" });
    expect(groupBody({ ...groupForm(g), strategy: "fallback" }).tolerance_ms).toBeUndefined();
  });
  it("tells the wrong numbers: an interval under 30 s but 0, a tolerance of url-test", () => {
    expect(groupNumbers({ ...groupForm(g), interval: "10" })).toEqual({ interval: true, tolerance: false });
    expect(groupNumbers({ ...groupForm(g), interval: "0", tolerance: "x" })).toEqual({ interval: false, tolerance: true });
    expect(groupNumbers({ ...groupForm(g), strategy: "fallback", tolerance: "x" })).toEqual({ interval: false, tolerance: false });
  });
  it("copies a group whole, under a name no group has", () => {
    expect(groupCopy(g, [g])).toEqual({ ...groupForm(g), name: "EU-2" });
    expect(groupCopy(g, [g, { name: "EU-2" }, { name: "EU-3" }]).name).toBe("EU-4");
    expect(groupCopy(g, [{ name: "eu-2" }, g]).name).toBe("EU-2");
  });
  it("names a copy the original's way while that is free, and cuts a long name for the number", () => {
    expect(freeName("EU", [])).toBe("EU");
    const long = "Нидерланды".repeat(7).slice(0, 64);
    expect(freeName(long, [long])).toBe(`${long.slice(0, 62)}-2`);
    const toNine = Array.from({ length: 8 }, (_, i) => `${long.slice(0, 62)}-${i + 2}`);
    expect(freeName(long, [long, ...toNine])).toBe(`${long.slice(0, 61)}-10`);
    // A character outside the BMP is one, as the panel counts them.
    const fruit = "🍊".repeat(64);
    expect([...freeName(fruit, [fruit])]).toHaveLength(64);
  });
});

const vless: OutboundForm = {
  ...outboundForm(),
  name: "NL",
  type: "vless",
  server: "203.0.113.5",
  port: "443",
  secret: " 1b0e6a6e-9c1b-4f43-9d38-7c51b7a4d6e2 ",
  security: "reality",
  sni: "www.example.com",
  publicKey: "key",
  shortID: "ab",
  flow: "xtls-rprx-vision",
  fingerprint: "chrome",
};

describe("an external proxy's form and body", () => {
  it("sends the settings of the type alone", () => {
    expect(extConfig(vless)).toEqual({ flow: "xtls-rprx-vision", tls: true, sni: "www.example.com", fingerprint: "chrome", reality_public_key: "key", reality_short_id: "ab" });
    expect(extConfig({ ...vless, security: "tls", alpn: "h2, http/1.1" })).toEqual({ flow: "xtls-rprx-vision", tls: true, sni: "www.example.com", fingerprint: "chrome", alpn: ["h2", "http/1.1"] });
    expect(extConfig({ ...vless, security: "none", flow: "", transport: "ws", path: "/ws", host: "cdn.example.com", mode: "stream-up", serviceName: "x" })).toEqual({ network: "ws", path: "/ws", host: "cdn.example.com" });
    expect(extConfig({ ...vless, type: "http", security: "tls", udp: true })).toEqual({ tls: true, sni: "www.example.com" });
    expect(extConfig({ ...vless, type: "shadowsocks", cipher: "aes-256-gcm", udp: true })).toEqual({ cipher: "aes-256-gcm", udp: true });
  });
  it("sends a typed secret, a UUID trimmed, and none when the field is empty", () => {
    expect(outboundBody(vless).secret).toBe("1b0e6a6e-9c1b-4f43-9d38-7c51b7a4d6e2");
    const socks = { ...outboundForm(outbound({ has_secret: true, config: { username: "u" } })), secret: "" };
    expect(outboundBody(socks).secret).toBeUndefined();
    expect(outboundBody({ ...socks, secret: " pass " }).secret).toBe(" pass ");
  });
  it("drops a saved password only for the types with a login, and only when none is typed", () => {
    const socks = { ...outboundForm(outbound({ has_secret: true })), clearSecret: true };
    expect(outboundBody(socks).clear_secret).toBe(true);
    expect(outboundBody({ ...socks, secret: "new" }).clear_secret).toBeUndefined();
    expect(outboundBody({ ...socks, type: "shadowsocks" }).clear_secret).toBeUndefined();
  });
  it("keeps a saved secret only for the same type", () => {
    const saved = outbound({ type: "shadowsocks", has_secret: true });
    expect(secretNeed({ type: "shadowsocks", username: "" }, saved)).toBe("kept");
    expect(secretNeed({ type: "vless", username: "" }, saved)).toBe("required");
    expect(secretNeed({ type: "socks5", username: "" })).toBe("optional");
    expect(secretNeed({ type: "socks5", username: "u" })).toBe("required");
  });
  it("is ready with a name, a server, a port and a secret where one is needed", () => {
    expect(outboundReady(vless)).toBe(true);
    expect(outboundReady({ ...vless, secret: "  " })).toBe(false);
    expect(outboundReady({ ...vless, port: "70000" })).toBe(false);
    expect(outboundReady({ ...outboundForm(outbound({ type: "vless", has_secret: true })), name: "x" }, outbound({ type: "vless", has_secret: true }))).toBe(true);
  });
  it("reads a saved proxy into the form", () => {
    const f = outboundForm(outbound({ type: "vless", ip_version: "dual", config: { tls: true, network: "grpc", service_name: "svc", alpn: ["h2"] } }));
    expect([f.security, f.transport, f.serviceName, f.alpn, f.ipVersion, f.port]).toEqual(["tls", "grpc", "svc", "h2", "", "1080"]);
  });
  it("starts a new proxy as socks5 and on, with nothing typed", () => {
    expect(outboundForm()).toEqual({
      name: "",
      type: "socks5",
      server: "",
      port: "",
      ipVersion: "",
      username: "",
      secret: "",
      clearSecret: false,
      cipher: SS_CIPHERS[0],
      security: "none",
      sni: "",
      alpn: "",
      fingerprint: "",
      publicKey: "",
      shortID: "",
      flow: "",
      transport: "",
      path: "",
      host: "",
      mode: "",
      serviceName: "",
      udp: false,
      enabled: true,
      note: "",
    });
  });
  it("reads every setting of a saved proxy, of any type, and never its secret", () => {
    const config: ExtSettings = {
      username: "u",
      cipher: "aes-256-gcm",
      tls: true,
      sni: "www.example.com",
      alpn: ["h2", "http/1.1"],
      fingerprint: "chrome",
      reality_public_key: "key",
      reality_short_id: "ab",
      flow: "xtls-rprx-vision",
      network: "ws",
      path: "/ws",
      host: "cdn.example.com",
      mode: "packet-up",
      service_name: "svc",
      udp: true,
    };
    const saved = outbound({ name: "NL", type: "vless", server: "203.0.113.5", port: 443, ip_version: "ipv6-prefer", has_secret: true, enabled: false, note: "spare", config });
    expect(outboundForm(saved)).toEqual({
      name: "NL",
      type: "vless",
      server: "203.0.113.5",
      port: "443",
      ipVersion: "ipv6-prefer",
      username: "u",
      secret: "",
      clearSecret: false,
      cipher: "aes-256-gcm",
      security: "reality",
      sni: "www.example.com",
      alpn: "h2, http/1.1",
      fingerprint: "chrome",
      publicKey: "key",
      shortID: "ab",
      flow: "xtls-rprx-vision",
      transport: "ws",
      path: "/ws",
      host: "cdn.example.com",
      mode: "packet-up",
      serviceName: "svc",
      udp: true,
      enabled: false,
      note: "spare",
    });
  });
  it("takes REALITY by its key, TLS only when on, and ws, grpc or xhttp alone for a transport", () => {
    const form = (config: ExtSettings) => outboundForm(outbound({ type: "vless", config }));
    expect(form({ tls: false, reality_public_key: "key" }).security).toBe("reality");
    expect(form({ tls: true, reality_public_key: "" }).security).toBe("tls");
    expect(form({ tls: false }).security).toBe("none");
    expect(form({}).security).toBe("none");
    expect(form({ network: "grpc" }).transport).toBe("grpc");
    expect(form({ network: "tcp" }).transport).toBe("");
    expect(form({ network: "h2" }).transport).toBe("");
  });
  it("keeps an empty cipher as saved, and a port 0, an unknown IP version or no settings at all as a new proxy's", () => {
    const f = outboundForm(outbound({ port: 0, ip_version: "dual", config: { cipher: "", udp: false } }));
    expect([f.port, f.ipVersion, f.cipher, f.udp]).toEqual(["", "", "", false]);
    const bare = outboundForm(outbound({ config: undefined }));
    expect([bare.cipher, bare.security, bare.transport, bare.alpn, bare.udp]).toEqual([SS_CIPHERS[0], "none", "", "", false]);
  });
});

describe("an external proxy over XHTTP", () => {
  it("sends the path, Host and mode, and the mode only when one is picked", () => {
    expect(extConfig({ ...vless, flow: "", transport: "xhttp", path: "/xh", host: "cdn.example.com", mode: "stream-up", serviceName: "x" })).toEqual({
      tls: true,
      sni: "www.example.com",
      fingerprint: "chrome",
      reality_public_key: "key",
      reality_short_id: "ab",
      network: "xhttp",
      path: "/xh",
      host: "cdn.example.com",
      mode: "stream-up",
    });
    expect(extConfig({ ...vless, flow: "", security: "tls", alpn: "h3", transport: "xhttp", path: "", mode: "" })).toEqual({ tls: true, sni: "www.example.com", fingerprint: "chrome", alpn: ["h3"], network: "xhttp" });
  });
  it("reads a saved mode, and one the form does not know as the core's choice", () => {
    const form = (config: ExtSettings) => outboundForm(outbound({ type: "vless", config }));
    expect(form({ network: "xhttp", mode: "stream-one" })).toMatchObject({ transport: "xhttp", mode: "stream-one" });
    expect(form({ network: "xhttp", mode: "auto" }).mode).toBe("");
  });
});

describe("a node's profiles", () => {
  const list = [
    { profile_id: 1, enabled: true },
    { profile_id: 2, enabled: false },
  ];
  it("adds a profile last and on, once", () => {
    expect(withAssigned(list, 3)).toEqual([...list, { profile_id: 3, enabled: true }]);
    expect(withAssigned(list, 1)).toEqual(list);
  });
  it("switches and removes one profile", () => {
    expect(switchedAssigned(list, 2, true)[1]).toEqual({ profile_id: 2, enabled: true });
    expect(withoutAssigned(list, 1)).toEqual([{ profile_id: 2, enabled: false }]);
  });
});

describe("the route test", () => {
  it("needs a host and a port, and leaves out the inbound and the client not chosen", () => {
    expect(testBody({ host: " youtube.com ", port: "443", network: "tcp", inbound: 0, user: 7, transit: false })).toEqual({ host: "youtube.com", port: 443, network: "tcp", user_id: 7 });
    expect(testBody({ host: "", port: "443", network: "tcp", inbound: 0, user: 0, transit: false })).toBeNull();
    expect(testBody({ host: "a.com", port: "0", network: "udp", inbound: 0, user: 0, transit: false })).toBeNull();
  });

  it("sends transit without the inbound and the client: the relay has neither", () => {
    expect(testBody({ host: "a.com", port: "443", network: "udp", inbound: 3, user: 7, transit: true })).toStrictEqual({ host: "a.com", port: 443, network: "udp", transit: true });
    expect(asTransit({ host: "a.com", port: 443, network: "tcp", inbound_id: 3, user_id: 7 })).toStrictEqual({ host: "a.com", port: 443, network: "tcp", transit: true });
  });

  it("goes on from the node a connection leaves through, and from no other way out", () => {
    expect(nextNode({ outbound: "NODE-3" })).toBe(3);
    // A rule to the node itself leaves straight out, and one to a node that is off fails closed.
    expect(nextNode({ outbound: "DIRECT" })).toBeUndefined();
    expect(nextNode({ outbound: "REJECT" })).toBeUndefined();
    expect(nextNode({ outbound: "GRP-2" })).toBeUndefined();
  });

  it("goes back to any protocol at another node: the one picked is the last node's own", () => {
    const form: TestForm = { host: "a.com", port: "443", network: "tcp", inbound: 3, user: 7, transit: false };
    expect(atNode(form)).toStrictEqual({ ...form, inbound: 0 });
    // The test further on is of transit; back with the node's clients it sends no protocol of the last node.
    const further = atNode(form, { host: "b.com", port: "8443", network: "udp", transit: true });
    expect(further).toStrictEqual({ host: "b.com", port: "8443", network: "udp", inbound: 0, user: 7, transit: true });
    expect(testBody({ ...further, transit: false })).toEqual({ host: "b.com", port: 8443, network: "udp", user_id: 7 });
  });
});

describe("a rule's protocols that are gone", () => {
  it("names the ids no protocol has, and none while the protocols load", () => {
    expect(goneInbounds([3, 12, 7], [{ id: 3 }, { id: 7 }])).toEqual([12]);
    expect(goneInbounds([3], [{ id: 3 }])).toEqual([]);
    expect(goneInbounds([12], undefined)).toEqual([]);
  });
});
