import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import type { Group, Outbound, Profile, Rule, RuleMatch, Target } from "../server-routing/model";
import { buildGraph, EMPTY_DRAFT, GRID, judge, MAX_CHAIN, relayKey, serverNodeId, withRoute, type Graph } from "./model";
import {
  buildLayer,
  extNodeId,
  groupNodeId,
  judgeRules,
  memberGroupOf,
  NO_RULES,
  parseRoutingId,
  planRules,
  profileNodeId,
  pruneRules,
  ruleChanges,
  ruleIssue,
  ruleKey,
  ruleOf,
  routingLayout,
  ruleTouchedNodes,
  targetAt,
  targetNodeId,
  targetNodes,
  transitEdges,
  transitRule,
  wayNodeId,
  withoutAppliedRules,
  withRuleTarget,
  type Layer,
  type RuleDraft,
} from "./routing";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];

const node = (id: number, over: Partial<Node> = {}) => ({ id, name: `N${id}`, local: false, enabled: true, status: "ok", ...over }) as Node;
/** A node's cascade whose transit goes on to `exit` (straight out without one), first by the node's rules when `rules`. */
const cascade = (exit?: number, rules = false): Cascade => ({
  exits: [],
  relay: { outbound: exit ? "node" : "direct", exit_node_id: exit, rules, sources: [], port: "8443", listener: "ok", auto_sni: true, dest: "", server_name: "", target: "default", auto_port: true },
});
/** Servers 1..n; `relays` names where a server's transit goes on to, `ruled` the servers whose relay takes their rules. */
function graph(n: number, relays: Record<number, number> = {}, over: Record<number, Partial<Node>> = {}, ruled: readonly number[] = []): Graph {
  const nodes = Array.from({ length: n }, (_, i) => node(i + 1, over[i + 1]));
  return buildGraph(nodes, [], new Map(nodes.map((x) => [x.id, cascade(relays[x.id], ruled.includes(x.id))])));
}

const rule = (id: number, profile: number, over: Partial<Rule> = {}): Rule => ({ id, profile_id: profile, sort: id, enabled: true, name: "", note: "", match: {}, target_kind: "direct", created_at: 0, updated_at: 0, ...over });
/** A profile with its rules, running on the nodes `on`. */
const profile = (id: number, rules: Rule[], on: number[] = []): Profile => ({ id, name: `P${id}`, description: "", rules, nodes: on.map((n) => ({ node_id: n, enabled: true })), created_at: 0, updated_at: 0 });
const group = (id: number, members: string[], enabled = true): Group => ({ id, name: `G${id}`, strategy: "fallback", members, test_url: "", interval_sec: 0, tolerance_ms: 0, lb_strategy: "consistent-hashing", enabled, created_at: 0, updated_at: 0 });
const ext = (id: number, enabled = true): Outbound => ({ id, name: `E${id}`, type: "socks5", server: "proxy.example.com", port: 1080, ip_version: "", config: {}, has_secret: false, enabled, note: "", created_at: 0, updated_at: 0 });

const layer = (profiles: Profile[], groups: Group[] = [], outbounds: Outbound[] = []): Layer => buildLayer(profiles, groups, outbounds);

describe("the cards and where a rule's link lands", () => {
  it("names the routing's cards and reads them back", () => {
    expect(parseRoutingId(profileNodeId(4))).toEqual({ kind: "profile", id: 4 });
    expect(parseRoutingId(wayNodeId("reject"))).toEqual({ kind: "way", way: "reject" });
    expect(parseRoutingId("server:1")).toBeNull();
    expect(ruleOf(ruleKey(12))).toBe(12);
    expect(ruleOf("in:12")).toBeNull();
    expect(memberGroupOf("member:3:0")).toBe(3);
  });
  it("maps a way out to its card and a card to a way out", () => {
    expect(targetNodeId({ kind: "node", id: 2 })).toBe(serverNodeId(2));
    expect(targetNodeId({ kind: "group", id: 5 })).toBe(groupNodeId(5));
    expect(targetNodeId({ kind: "warp" })).toBe(wayNodeId("warp"));
    expect(targetAt(serverNodeId(2))).toEqual({ kind: "node", id: 2 });
    expect(targetAt(extNodeId(7))).toEqual({ kind: "ext", id: 7 });
    expect(targetAt(wayNodeId("direct"))).toEqual({ kind: "direct" });
    // A server's own internet and WARP, and a profile, take no rule.
    expect(targetAt("internet:1")).toBeNull();
    expect(targetAt("warp:1")).toBeNull();
    expect(targetAt(profileNodeId(1))).toBeNull();
  });
});

describe("the draft of the rules", () => {
  const r = rule(1, 1, { target_kind: "node", target_id: 2 });
  const l = layer([profile(1, [r], [1])]);
  it("keeps only a way out other than the saved one", () => {
    const d = withRuleTarget(NO_RULES, r, { kind: "warp" });
    expect([...d]).toEqual([[1, { kind: "warp" }]]);
    expect(withRuleTarget(d, r, { kind: "node", id: 2 }).size).toBe(0);
  });
  it("drops a rule that is gone or saved as drafted by now", () => {
    const d = withRuleTarget(NO_RULES, r, { kind: "warp" });
    expect(pruneRules(d, l)).toBe(d);
    expect(pruneRules(d, layer([profile(1, [], [1])])).size).toBe(0);
    expect(pruneRules(d, layer([profile(1, [{ ...r, target_kind: "warp" }], [1])])).size).toBe(0);
  });
  it("leaves a rule changed again during an apply", () => {
    const sent = withRuleTarget(NO_RULES, r, { kind: "warp" });
    expect(withoutAppliedRules(sent, sent).size).toBe(0);
    expect(withoutAppliedRules(withRuleTarget(sent, r, { kind: "reject" }), sent).get(1)).toEqual({ kind: "reject" });
  });
  it("lists the changes in the profiles' order", () => {
    const two = layer([profile(1, [rule(1, 1), rule(2, 1)]), profile(2, [rule(3, 2)])]);
    let d = withRuleTarget(NO_RULES, rule(3, 2), { kind: "warp" });
    d = withRuleTarget(d, rule(2, 1), { kind: "reject" });
    expect(ruleChanges(two, d).map((c) => [c.key, c.place])).toEqual([
      [ruleKey(2), 2],
      [ruleKey(3), 1],
    ]);
  });
});

/** What the server would say to the only rule of profile p going out by t, under the drafts d and rd. */
const issueOf = (g: Graph, l: Layer, p: Profile, t: Target, rd: RuleDraft = NO_RULES, d = EMPTY_DRAFT) => ruleIssue(g, d, l, rd, { rule: p.rules[0]!, profile: p }, t);

describe("what the server says to a rule's way out", () => {
  it("takes the node a profile runs on as its own way out: straight out", () => {
    const g = graph(2);
    const p = profile(1, [rule(1, 1)], [1]);
    expect(issueOf(g, layer([p]), p, { kind: "node", id: 1 })).toBeNull();
    expect(issueOf(g, layer([p]), p, { kind: "node", id: 2 })).toBeNull();
  });
  it("follows the chain of the transits after the node, as CheckExit does", () => {
    // 2's transit goes back to 1: a rule of 1 through 2 would loop.
    const g = graph(2, { 2: 1 });
    const p = profile(1, [rule(1, 1)], [1]);
    expect(issueOf(g, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_cycle");
    // The cascade's draft sends 2 straight out: the loop is gone.
    const d = withRoute(EMPTY_DRAFT, g.source.get(relayKey(2))!, { outbound: "direct" });
    expect(issueOf(g, layer([p]), p, { kind: "node", id: 2 }, NO_RULES, d)).toBeNull();
  });
  it("refuses a node that is off and a chain longer than MAX_CHAIN", () => {
    const off = graph(2, {}, { 2: { enabled: false } });
    const p = profile(1, [rule(1, 1)], [1]);
    expect(issueOf(off, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_off");
    const chain = Object.fromEntries(Array.from({ length: MAX_CHAIN }, (_, i) => [i + 2, i + 3]));
    const long = graph(MAX_CHAIN + 2, chain);
    expect(issueOf(long, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_too_long");
  });
  it("checks the nodes among the members of a group that is on", () => {
    const g = graph(3, { 3: 1 });
    const p = profile(1, [rule(1, 1)], [1]);
    const l = layer([p], [group(5, ["direct", "node:3"]), group(6, ["node:3"], false)]);
    expect(targetNodes(l, { kind: "group", id: 5 })).toEqual([3]);
    expect(issueOf(g, l, p, { kind: "group", id: 5 })).toBe("exit_cycle");
    expect(issueOf(g, l, p, { kind: "group", id: 6 })).toBeNull();
  });
  it("checks only that the way out is there for a rule that is off, as the server does", () => {
    // 2's transit goes back to 1, and 3 is off.
    const g = graph(3, { 2: 1 }, { 3: { enabled: false } });
    for (const [enabled, loop, off] of [
      [false, null, null],
      [true, "exit_cycle", "exit_off"],
    ] as const) {
      const p = profile(1, [rule(1, 1, { enabled })], [1]);
      expect(issueOf(g, layer([p]), p, { kind: "node", id: 2 })).toBe(loop);
      expect(issueOf(g, layer([p]), p, { kind: "node", id: 3 })).toBe(off);
      expect(issueOf(g, layer([p]), p, { kind: "node", id: 9 })).toBe("target_missing");
    }
  });
  it("refuses a way out that is not there, assigned or not", () => {
    const p = profile(1, [rule(1, 1)]);
    const l = layer([p], [], [ext(4)]);
    expect(issueOf(graph(1), l, p, { kind: "ext", id: 9 })).toBe("target_missing");
    expect(issueOf(graph(1), l, p, { kind: "node", id: 9 })).toBe("target_missing");
    expect(issueOf(graph(1), l, p, { kind: "ext", id: 4 })).toBeNull();
  });
  it("blocks a drafted rule the server would refuse and only warns of a saved one; a proxy that is off fails closed", () => {
    const g = graph(2, { 2: 1 });
    const saved = rule(1, 1, { target_kind: "node", target_id: 2 });
    const other = rule(2, 1, { target_kind: "ext", target_id: 4 });
    const l = layer([profile(1, [saved, other], [1])], [], [ext(4, false)]);
    const v = judgeRules(g, EMPTY_DRAFT, l, withRuleTarget(NO_RULES, other, { kind: "node", id: 2 }));
    expect(v.get(1)).toEqual({ issue: "exit_cycle", blocking: false, off: false });
    expect(v.get(2)).toEqual({ issue: "exit_cycle", blocking: true, off: false });
    expect(judgeRules(g, EMPTY_DRAFT, l, NO_RULES).get(2)?.off).toBe(true);
  });
});

/** A rule's condition by the connection alone: a transit rule. */
const dest: RuleMatch = { domain_suffixes: ["example.ru"] };

describe("transit rules", () => {
  it("take the traffic of other nodes when they name no protocol and no client and decide by the connection", () => {
    const cases: [RuleMatch, boolean][] = [
      [{}, false],
      [{ domains: ["example.ru"] }, true],
      [dest, true],
      [{ domain_keywords: ["ru"] }, true],
      [{ geosites: ["category-ru"] }, true],
      [{ ip_cidrs: ["203.0.113.0/24"] }, true],
      [{ geoips: ["ru"] }, true],
      [{ dst_ports: ["443"] }, true],
      [{ network: "udp" }, true],
      [{ dst_ports: ["53"], invert: true }, true],
      [{ ...dest, inbound_ids: [1] }, false],
      [{ ...dest, user_ids: [1] }, false],
      [{ ...dest, group_ids: [1] }, false],
      [{ ...dest, tariff_ids: [1] }, false],
      [{ inbound_ids: [1] }, false],
      [{ invert: true }, false],
    ];
    for (const [m, want] of cases) expect([m, transitRule(m)]).toEqual([m, want]);
  });
  it("lead the traffic of a relay that takes its node's rules on: to a node, or the node members of a group that is on, never back to the node itself", () => {
    // 1 and 5 run the profile, 2 has it switched off; 5's relay does not take its rules.
    const rules = [
      rule(1, 1, { match: dest, target_kind: "node", target_id: 2 }),
      rule(2, 1, { match: dest, target_kind: "group", target_id: 7 }),
      rule(3, 1, { match: dest, target_kind: "group", target_id: 8 }),
      rule(4, 1, { target_kind: "node", target_id: 4 }),
      rule(5, 1, { match: { dst_ports: ["443"], inbound_ids: [1] }, target_kind: "node", target_id: 4 }),
      rule(6, 1, { match: { dst_ports: ["443"], tariff_ids: [1] }, target_kind: "node", target_id: 4 }),
      rule(7, 1, { match: dest, enabled: false, target_kind: "node", target_id: 4 }),
    ];
    const p = { ...profile(1, rules), nodes: [1, 2, 5].map((n) => ({ node_id: n, enabled: n !== 2 })) };
    const l = layer([p], [group(7, ["node:1", "node:3", "direct"]), group(8, ["node:4"], false)]);
    const g = graph(5, {}, {}, [1, 2, 3, 4]);
    expect(transitEdges(g, l, NO_RULES)).toEqual(new Map([[1, [2, 3]]]));
    // The rules' draft moves the ways.
    expect(transitEdges(g, l, withRuleTarget(NO_RULES, rules[0]!, { kind: "node", id: 4 }))).toEqual(new Map([[1, [4, 3]]]));
  });
});

describe("what the transit graph says to a rule's way out", () => {
  // A (1) has a transit rule going straight out, B (2) one that leads to A.
  const toB = rule(1, 1, { match: dest });
  const toA = rule(2, 2, { match: dest, target_kind: "node", target_id: 1 });
  const pa = profile(1, [toB], [1]);
  const l = layer([pa, profile(2, [toA], [2])]);
  const b: Target = { kind: "node", id: 2 };
  it("refuses a transit rule that sends the relays' traffic back, and takes it while a relay of the loop does not take its rules", () => {
    expect(issueOf(graph(2, {}, {}, [1, 2]), l, pa, b)).toBe("exit_cycle");
    // A's own users through B, whose rule sends them back to A's relay: they end there.
    expect(issueOf(graph(2, {}, {}, [2]), l, pa, b)).toBeNull();
    expect(issueOf(graph(2, {}, {}, [1]), l, pa, b)).toBeNull();
  });
  it("leaves a rule for some clients, and one switched off, to the node's own users", () => {
    for (const r of [rule(1, 1, { match: { ...dest, user_ids: [7] } }), rule(1, 1, { match: dest, enabled: false })]) {
      const p = profile(1, [r], [1]);
      expect(issueOf(graph(2, {}, {}, [1, 2]), layer([p, profile(2, [toA], [2])]), p, b)).toBeNull();
    }
  });
  it("finds two opposite ways of one rule of two nodes through a group of both", () => {
    // C (3) and D (4) run the profile, its rule going out by the group of both.
    const cd = profile(3, [rule(3, 3, { match: dest })], [3, 4]);
    const lg = layer([cd], [group(5, ["node:3", "node:4"])]);
    expect(issueOf(graph(4, {}, {}, [3, 4]), lg, cd, { kind: "group", id: 5 })).toBe("exit_cycle");
    // DE1 (3) takes its rules, NL1 (4) does not: one way, no loop.
    expect(issueOf(graph(4, {}, {}, [3]), lg, cd, { kind: "group", id: 5 })).toBeNull();
  });
  it("counts the chain into the rule's node, and takes a diamond", () => {
    // 1's relay goes on to 2; 2's rule leads into a chain of MAX_CHAIN-2 hops: counted from 2 it
    // is fine, from 1 one hop too long.
    const chain = Object.fromEntries(Array.from({ length: MAX_CHAIN - 2 }, (_, i) => [i + 3, i + 4]));
    const p2 = profile(2, [rule(2, 2, { match: dest })], [2]);
    const to3: Target = { kind: "node", id: 3 };
    expect(issueOf(graph(MAX_CHAIN + 3, { 1: 2, ...chain }, {}, [2]), layer([p2]), p2, to3)).toBe("exit_too_long");
    expect(issueOf(graph(MAX_CHAIN + 3, chain, {}, [2]), layer([p2]), p2, to3)).toBeNull();
    // 1's rule goes out by the group of 2 and 3, whose relays both go on to 4: two ways, one node.
    const p1 = profile(1, [rule(1, 1, { match: dest })], [1]);
    const diamond = layer([p1], [group(5, ["node:2", "node:3"])]);
    expect(issueOf(graph(5, { 2: 4, 3: 4, 4: 5 }, {}, [1]), diamond, p1, { kind: "group", id: 5 })).toBeNull();
  });
  it("blocks the drafted rule, and warns the saved rule and the relay its draft brings into the loop", () => {
    // A's relay goes on to B; B's rule, drafted to lead back to A, would close the loop.
    const g = graph(2, { 1: 2 }, {}, [2]);
    const back = rule(2, 2, { match: dest });
    const lb = layer([profile(2, [back], [2])]);
    const rd = withRuleTarget(NO_RULES, back, { kind: "node", id: 1 });
    expect(judgeRules(g, EMPTY_DRAFT, lb, rd).get(2)).toEqual({ issue: "exit_cycle", blocking: true, off: false });
    expect(judge(g, EMPTY_DRAFT, transitEdges(g, lb, rd), () => null).get(relayKey(1))).toMatchObject({ issue: "exit_cycle", blocking: false });
    expect(judge(g, EMPTY_DRAFT, transitEdges(g, lb, NO_RULES), () => null).get(relayKey(1))?.issue).toBeNull();
    // Both rules of A and B on: the saved one hears of the loop the drafted one makes.
    const both = judgeRules(graph(2, {}, {}, [1, 2]), EMPTY_DRAFT, l, withRuleTarget(NO_RULES, toB, b));
    expect(both.get(1)).toEqual({ issue: "exit_cycle", blocking: true, off: false });
    expect(both.get(2)).toEqual({ issue: "exit_cycle", blocking: false, off: false });
  });
});

describe("the ways out a rule's select offers", () => {
  it("are judged on a map of 300 nodes, 80 of them taking their rules, in under 1.5 s", () => {
    // Each relay goes on to one of 20 nodes, those on to one of 10 more; the profile of 1…80 has a
    // transit rule. The transit graph built anew for every node of the profile took seconds here,
    // once built per way out a tenth of a second.
    const relays = Object.fromEntries(Array.from({ length: 220 }, (_, i) => [i + 1, i < 200 ? 201 + (i % 20) : 290 + (i % 10)]));
    const ruled = Array.from({ length: 80 }, (_, i) => i + 1);
    const g = graph(300, relays, {}, ruled);
    const p = profile(1, [rule(1, 1, { match: dest, target_kind: "node", target_id: 250 }), rule(2, 1, { match: dest })], ruled);
    const l = layer([p]);
    const at = { rule: p.rules[1]!, profile: p };
    const started = performance.now();
    const refused = g.servers.filter((n) => ruleIssue(g, EMPTY_DRAFT, l, NO_RULES, at, { kind: "node", id: n.id }));
    expect(performance.now() - started).toBeLessThan(1500);
    expect(refused).toEqual([]);
  });
});

describe("the apply of the rules", () => {
  it("waits for the transits of the new way's chain and names the nodes it moves", () => {
    const g = graph(3, { 2: 1 });
    const r = rule(1, 1, { target_kind: "warp" });
    const l = layer([profile(1, [r], [1])]);
    const d = withRoute(EMPTY_DRAFT, g.source.get(relayKey(2))!, { outbound: "node", exit_node_id: 3 });
    const rd = withRuleTarget(NO_RULES, r, { kind: "node", id: 2 });
    expect(planRules(g, d, l, rd)).toEqual({ first: [], last: [{ key: ruleKey(1), rule: r, target: { kind: "node", id: 2 }, after: [relayKey(2)] }] });
    expect(ruleTouchedNodes(l, rd).sort()).toEqual([1, 2]);
  });
  it("sends first the rules whose new way names no node: they only take ways away", () => {
    const g = graph(3, { 2: 1 });
    const [toNode, toProxy, toGroup, toNobody] = [1, 2, 3, 4].map((id) => rule(id, 1, { target_kind: "node", target_id: 2 }));
    const l = layer([profile(1, [toNode!, toProxy!, toGroup!, toNobody!], [1])], [group(5, ["node:3"]), group(6, ["direct"])], [ext(7)]);
    let rd = withRuleTarget(NO_RULES, toNode!, { kind: "group", id: 5 });
    rd = withRuleTarget(rd, toProxy!, { kind: "ext", id: 7 });
    rd = withRuleTarget(rd, toGroup!, { kind: "group", id: 6 });
    rd = withRuleTarget(rd, toNobody!, { kind: "reject" });
    const plan = planRules(g, EMPTY_DRAFT, l, rd);
    expect([plan.first.map((s) => s.rule.id), plan.last.map((s) => s.rule.id)]).toEqual([[2, 3, 4], [1]]);
  });
});

describe("routingLayout", () => {
  it("puts the routing's cards in a band under the servers, on the grid", () => {
    const placed = new Map([
      [serverNodeId(1), { x: 0, y: 0 }],
      ["internet:1", { x: 800, y: 0 }],
    ]);
    const at = routingLayout(
      [
        { id: profileNodeId(1), kind: "profile", height: 136 },
        { id: profileNodeId(2), kind: "profile", height: 104 },
        { id: groupNodeId(1), kind: "group", height: 80 },
        { id: extNodeId(1), kind: "ext", height: 64 },
        { id: wayNodeId("direct"), kind: "way", height: 64 },
      ],
      placed,
      (id) => (id.startsWith("server") ? 200 : 64),
    );
    for (const p of at.values()) expect([p.x % GRID, p.y % GRID]).toEqual([0, 0]);
    const first = at.get(profileNodeId(1))!;
    expect(first.y).toBeGreaterThan(200);
    expect(at.get(profileNodeId(2))!.y).toBeGreaterThan(first.y + 136);
    expect(at.get(groupNodeId(1))!.x).toBeGreaterThan(first.x);
    expect(at.get(extNodeId(1))!.x).toBe(800);
    expect(at.get(wayNodeId("direct"))!.y).toBeGreaterThan(at.get(extNodeId(1))!.y);
  });
});
