import { describe, expect, it } from "vitest";
import type { Schemas, User } from "../../../api/client";
import { clientRules, hasAnyRule, siteState, type ClientRules } from "./sites-model";

type Egress = Schemas["EgressFilter"];
type AudienceRule = Schemas["AudienceRule"];
type Override = Schemas["SiteFilterOverride"];
type Audience = Pick<User, "id" | "folder_id" | "tariff_id" | "effective_group_id">;

/** An egress filter that is on and closes nothing, with `over` made. */
const egress = (over: Partial<Egress> = {}): Egress => ({ enabled: true, mail: false, ports: [], networks: [], domains: [], ...over });
/** A scoped rule that closes example.com to the clients it selects, with `over` made. */
const rule = (over: Partial<AudienceRule> = {}): AudienceRule => ({ kind: "domain", scope: "only", value: "example.com", ...over });
/** The client's own rule of a site. */
const own = (domain: string, allow: boolean): Override => ({ user_id: 7, domain, allow });
/** The rules of a client that has none, with `over` made. */
const rules = (over: Partial<ClientRules> = {}): ClientRules => ({ egress: egress(), personal: [], scoped: [], ...over });

/** Client 7, in folder 3, on tariff 2 and in group 5. */
const client: Audience = { id: 7, folder_id: 3, tariff_id: 2, effective_group_id: 5 };
const scopedOf = (list: AudienceRule[], u = client) => clientRules({ egress: egress({ rules: list }), sites: [] }, u).scoped;

describe("clientRules", () => {
  it("has none while the filters load", () => {
    expect(clientRules(undefined, client)).toEqual({ egress: undefined, personal: [], scoped: [] });
  });

  it("keeps the client's own rules of sites, not another client's", () => {
    const mine = own("a.com", false);
    expect(clientRules({ egress: egress(), sites: [mine, { user_id: 8, domain: "b.com", allow: true }] }, client).personal).toEqual([mine]);
  });

  it("applies an only-rule that selects the client by itself, its folder, its tariff or its group", () => {
    const selecting = [rule({ users: [7] }), rule({ folders: [3] }), rule({ tariffs: [2] }), rule({ groups: [5] })];
    expect(scopedOf(selecting)).toEqual(selecting);
  });

  it("leaves out an only-rule that selects other clients or none", () => {
    expect(scopedOf([rule({ users: [8] }), rule({ folders: [4] }), rule({ tariffs: [1] }), rule({ groups: [6] }), rule()])).toEqual([]);
  });

  it("applies an except-rule to every client it does not select", () => {
    const others = rule({ scope: "except", users: [8] });
    expect(scopedOf([others, rule({ scope: "except", folders: [3] }), rule({ scope: "except", groups: [5] })])).toEqual([others]);
  });

  it("never selects a client outside folders, tariffs and groups by them", () => {
    const loose = { id: 7, folder_id: null, tariff_id: null, effective_group_id: null };
    const except = rule({ scope: "except", folders: [3], tariffs: [2], groups: [5] });
    expect(scopedOf([rule({ folders: [3], tariffs: [2], groups: [5] }), except], loose)).toEqual([except]);
  });

  it("has no scoped rules where the filter keeps none", () => {
    expect(clientRules({ egress: egress(), sites: [] }, client).scoped).toEqual([]);
  });
});

describe("hasAnyRule", () => {
  it("is false while nothing is closed, or the filters load", () => {
    expect(hasAnyRule(rules())).toBe(false);
    expect(hasAnyRule(rules({ egress: undefined }))).toBe(false);
  });

  it("is true with a rule of the client's own or a scoped one", () => {
    expect(hasAnyRule(rules({ personal: [own("a.com", true)] }))).toBe(true);
    expect(hasAnyRule(rules({ scoped: [rule()] }))).toBe(true);
  });

  it("lists the global ports, networks and domains even while the filter is off", () => {
    expect(hasAnyRule(rules({ egress: egress({ enabled: false, ports: ["6881"] }) }))).toBe(true);
    expect(hasAnyRule(rules({ egress: egress({ enabled: false, networks: ["203.0.113.0/24"] }) }))).toBe(true);
    expect(hasAnyRule(rules({ egress: egress({ enabled: false, domains: ["example.com"] }) }))).toBe(true);
  });

  it("counts the mail preset only while the filter is on", () => {
    expect(hasAnyRule(rules({ egress: egress({ mail: true }) }))).toBe(true);
    expect(hasAnyRule(rules({ egress: egress({ enabled: false, mail: true }) }))).toBe(false);
  });
});

describe("siteState", () => {
  it("offers rules for a domain, not for the rest of the sites or an address", () => {
    expect(siteState("example.com", rules()).isDomain).toBe(true);
    expect(siteState("*", rules()).isDomain).toBe(false);
    expect(siteState("203.0.113.7", rules()).isDomain).toBe(false);
    expect(siteState("2001:db8::1", rules()).isDomain).toBe(false);
  });

  it("finds the client's own rule of the very site, not of a parent", () => {
    const mine = own("a.example.com", false);
    expect(siteState("a.example.com", rules({ personal: [own("example.com", true), mine] })).override).toBe(mine);
    expect(siteState("b.a.example.com", rules({ personal: [mine] })).override).toBeUndefined();
  });

  it("names the global entry of the site itself before a parent's", () => {
    const list = rules({ egress: egress({ domains: ["example.com", "a.example.com"] }) });
    expect(siteState("a.example.com", list).listedAs).toBe("a.example.com");
    expect(siteState("b.example.com", list).listedAs).toBe("example.com");
    expect(siteState("example.com", list).listedAs).toBe("example.com");
  });

  it("does not take a name that merely ends the same for a parent", () => {
    const list = rules({ egress: egress({ domains: ["example.com"] }) });
    expect(siteState("badexample.com", list)).toEqual({ isDomain: true, override: undefined, listedAs: undefined, isBlocked: false });
  });

  it("names no entry while the filters load", () => {
    expect(siteState("example.com", rules({ egress: undefined })).listedAs).toBeUndefined();
  });

  it("is closed by the client's own block of the site or a parent, even while the filter is off", () => {
    const blocked = rules({ egress: egress({ enabled: false }), personal: [own("example.com", false)] });
    expect(siteState("a.example.com", blocked).isBlocked).toBe(true);
    expect(siteState("example.com", blocked).isBlocked).toBe(true);
    expect(siteState("example.org", blocked).isBlocked).toBe(false);
    expect(siteState("example.com", rules({ egress: undefined, personal: [own("example.com", false)] })).isBlocked).toBe(true);
  });

  it("is closed by a scoped rule of a domain while the filter is on", () => {
    expect(siteState("a.example.com", rules({ scoped: [rule()] })).isBlocked).toBe(true);
    expect(siteState("a.example.com", rules({ egress: egress({ enabled: false }), scoped: [rule()] })).isBlocked).toBe(false);
    expect(siteState("example.com", rules({ scoped: [rule({ kind: "network" })] })).isBlocked).toBe(false);
  });

  it("is closed by a global entry while the filter is on", () => {
    expect(siteState("a.example.com", rules({ egress: egress({ domains: ["example.com"] }) })).isBlocked).toBe(true);
    expect(siteState("a.example.com", rules({ egress: egress({ enabled: false, domains: ["example.com"] }) })).isBlocked).toBe(false);
  });

  it("is open to the client by its own allow inside the global entry", () => {
    const allowed = rules({ egress: egress({ domains: ["example.com"] }), personal: [own("a.example.com", true)] });
    expect(siteState("a.example.com", allowed).isBlocked).toBe(false);
    expect(siteState("b.a.example.com", allowed).isBlocked).toBe(false);
    // The allow of a part does not open the whole.
    expect(siteState("example.com", allowed).isBlocked).toBe(true);
    expect(siteState("b.example.com", allowed).isBlocked).toBe(true);
  });

  it("stays closed by a global entry inside the client's allow", () => {
    const wider = rules({ egress: egress({ domains: ["a.example.com"] }), personal: [own("example.com", true)] });
    expect(siteState("a.example.com", wider).isBlocked).toBe(true);
  });

  it("stays closed by the client's own block of a parent, whatever it allows inside", () => {
    const both = rules({ egress: egress({ domains: ["example.com"] }), personal: [own("example.com", false), own("a.example.com", true)] });
    expect(siteState("a.example.com", both).isBlocked).toBe(true);
  });
});
