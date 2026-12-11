import { describe, expect, it } from "vitest";
import { dnsOfText, freeListName, partErrors, partOf, tidy, withListPatch, type List, type Routes } from "./model";

const list = (name: string, patch: Partial<List> = {}): List => ({ name, url: "https://example.com/l.yaml", behavior: "classical", format: "yaml", target: "vpn", ...patch });

describe("an own list of rules", () => {
  it("added gets the first name no list has, as the panel takes no name twice", () => {
    expect(freeListName([])).toBe("list-1");
    expect(freeListName([list("list-2")])).toBe("list-1");
    expect(freeListName([list("list-1"), list("list-2")])).toBe("list-3");
    expect(freeListName([list("list-1"), list("list-3")])).toBe("list-2");
  });

  it("of rules of any kind (classical) is never MRS, which holds only domains or addresses", () => {
    expect(withListPatch(list("a", { behavior: "domain", format: "mrs" }), { behavior: "classical" })).toMatchObject({ behavior: "classical", format: "yaml" });
    expect(withListPatch(list("a", { behavior: "domain", format: "text" }), { behavior: "classical" })).toMatchObject({ format: "text" });
    expect(withListPatch(list("a", { behavior: "domain" }), { format: "mrs" })).toMatchObject({ format: "mrs" });
  });
});

describe("tidy", () => {
  it("leaves out every part that is empty, as the server does", () => {
    expect(tidy({})).toEqual({});
    expect(tidy({ services: {}, direct: [], lists: [], servers: {}, tune: {}, dns: {} })).toEqual({});
    const unset: Routes = {
      servers: { auto: "", interval: 0, no_countries: false },
      tune: { block_quic: false, sniffer: false, real_ip: false },
      dns: { nameserver: [], proxy_server_nameserver: [], default_nameserver: [], policy: [] },
    };
    expect(tidy(unset)).toEqual({});
  });
  it("keeps every part with something in it", () => {
    const routes: Routes = { services: { youtube: "vpn" }, direct: ["ru-apps"], lists: [list("a")], tune: { real_ip: true }, dns: { policy: [{ match: "+.ru", servers: ["77.88.8.8"] }] } };
    expect(tidy(routes)).toEqual(routes);
  });
  it("keeps the server groups for any one setting of their own", () => {
    const each: NonNullable<Routes["servers"]>[] = [{ auto: "fallback" }, { interval: 60 }, { no_countries: true }, { mihomo: { type: "fallback" } }, { singbox: { tolerance: 50 } }, { xray: { strategy: "leastPing" } }];
    for (const servers of each) expect(tidy({ servers })).toEqual({ servers });
  });
  it("drops a core's own choice that sets nothing, and the server groups with it when nothing else is set", () => {
    expect(tidy({ servers: { auto: "fallback", mihomo: { type: undefined, interval: 0 } } })).toEqual({ servers: { auto: "fallback" } });
    expect(tidy({ servers: { xray: { probe_url: "" } } })).toEqual({});
  });
  it("keeps the tuning for any one switch and the DNS for any one list", () => {
    for (const tune of [{ block_quic: true }, { sniffer: true }, { real_ip: true }]) expect(tidy({ tune })).toEqual({ tune });
    for (const dns of [{ nameserver: ["1.1.1.1"] }, { proxy_server_nameserver: ["1.1.1.1"] }, { default_nameserver: ["1.1.1.1"] }, { policy: [{ match: "+.ru", servers: ["77.88.8.8"] }] }]) expect(tidy({ dns })).toEqual({ dns });
  });
  it("leaves the routes it is given as they were", () => {
    const routes: Routes = { direct: [], servers: { auto: "fallback", mihomo: { interval: 0 } } };
    tidy(routes);
    expect(routes).toEqual({ direct: [], servers: { auto: "fallback", mihomo: { interval: 0 } } });
  });
});

describe("partErrors", () => {
  // What an ApiError of a 422 holds for one field.
  const refused = (field: string, text: string, code: string, value?: unknown) => ({ fields: { [field]: text }, codes: { [field]: code }, values: { [field]: value } });

  it("shows nothing without a refusal, or with one of another field", () => {
    const none = { lists: undefined, rules: undefined, badLine: 0, servers: undefined };
    expect(partErrors(null, undefined, "")).toEqual(none);
    expect(partErrors(refused("sub_routing", "bad mode", "bad_mode"), "", "")).toEqual(none);
  });
  it("gives a refusal of the routes to the lists, and the server groups' (a core's own too) to the advanced part", () => {
    expect(partErrors(refused("sub_routes", "bad list", "routes_list_format"), undefined, "")).toEqual({ lists: "bad list", rules: undefined, badLine: 0, servers: undefined });
    expect(partErrors(refused("sub_routes", "bad groups", "routes_servers"), undefined, "")).toEqual({ lists: undefined, rules: undefined, badLine: 0, servers: { text: "bad groups", ofCore: false } });
    expect(partErrors(refused("sub_routes", "bad xray", "routes_servers_xray"), undefined, "")).toMatchObject({ lists: undefined, servers: { text: "bad xray", ofCore: true } });
    expect(partErrors(refused("sub_routes", "", "routes_servers"), undefined, "").servers).toBeUndefined();
  });
  it("names the rules' bad line only while the rules are the ones sent", () => {
    const sent = "DOMAIN-SUFFIX,a.com,vpn\nBAD\nDOMAIN,b.com,direct";
    const e = refused("sub_rules", "bad rule", "rules_bad", 2);
    expect(partErrors(e, sent, sent)).toEqual({ lists: undefined, rules: "bad rule", badLine: 2, servers: undefined });
    expect(partErrors(e, sent, "DOMAIN,b.com,direct")).toMatchObject({ rules: "bad rule", badLine: 0 });
    expect(partErrors(e, undefined, sent).badLine).toBe(0);
    expect(partErrors(refused("sub_rules", "bad rule", "rules_bad"), sent, sent).badLine).toBe(0);
    expect(partErrors(refused("sub_rules", "bad rule", "rules_bad", "2"), sent, sent).badLine).toBe(0);
    expect(partErrors(refused("sub_rules", "", "rules_bad", 2), sent, sent).badLine).toBe(0);
  });
});

describe("partOf", () => {
  // What an ApiError of a 422 holds: the texts and the codes of its fields.
  const refused = (fields: Record<string, string>, codes: Record<string, string> = {}) => ({ fields, codes });

  it("opens the rules for a refusal of the rules, whatever else was refused", () => {
    expect(partOf(refused({ sub_rules: "bad rule" }))).toBe("rules");
    expect(partOf(refused({ sub_rules: "bad rule", sub_routes: "bad groups" }, { sub_routes: "routes_servers" }))).toBe("rules");
  });

  it("opens fine tuning for a refusal of the server groups, a core's too, by its code alone", () => {
    expect(partOf(refused({ sub_routes: "bad groups" }, { sub_routes: "routes_servers" }))).toBe("advanced");
    expect(partOf(refused({ sub_routes: "bad xray" }, { sub_routes: "routes_servers_xray" }))).toBe("advanced");
    expect(partOf(refused({}, { sub_routes: "routes_servers" }))).toBe("advanced");
  });

  it("opens the lists for any other refusal of the routes", () => {
    expect(partOf(refused({ sub_routes: "bad list" }, { sub_routes: "routes_list_format" }))).toBe("lists");
    expect(partOf(refused({ sub_routes: "bad list" }))).toBe("lists");
  });

  it("names no part for a refusal of another field, or one with no text", () => {
    expect(partOf(refused({}))).toBeNull();
    expect(partOf(refused({ sub_routing: "bad mode" }, { sub_routing: "bad_mode" }))).toBeNull();
    expect(partOf(refused({ sub_rules: "", sub_routes: "" }, { sub_routes: "routes_list_format" }))).toBeNull();
  });
});

describe("the DNS the fields' text stands for", () => {
  const text = { nameserver: "1.1.1.1\n\n 8.8.8.8 ", proxy: "", policy: "+.ru: 77.88.8.8, 77.88.8.1" };

  it("reads a server a line and a policy a line", () => {
    expect(dnsOfText(text)).toEqual({ nameserver: ["1.1.1.1", "8.8.8.8"], proxy_server_nameserver: [], policy: [{ match: "+.ru", servers: ["77.88.8.8", "77.88.8.1"] }] });
  });

  it("keeps what the fields do not show, the default nameserver set over the API", () => {
    const kept = { nameserver: ["9.9.9.9"], default_nameserver: ["223.5.5.5"] };
    expect(dnsOfText(text, kept)).toEqual({ ...dnsOfText(text), default_nameserver: ["223.5.5.5"] });
    expect(kept).toEqual({ nameserver: ["9.9.9.9"], default_nameserver: ["223.5.5.5"] });
  });
});
