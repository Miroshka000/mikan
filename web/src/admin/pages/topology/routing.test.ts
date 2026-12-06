import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import type { Group, Outbound, Profile, Rule } from "../server-routing/model";
import { buildGraph, EMPTY_DRAFT, GRID, MAX_CHAIN, relayKey, serverNodeId, withRoute, type Graph } from "./model";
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
  wayNodeId,
  withoutAppliedRules,
  withRuleTarget,
  type Layer,
} from "./routing";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];

const node = (id: number, over: Partial<Node> = {}) => ({ id, name: `N${id}`, local: false, enabled: true, status: "ok", ...over }) as Node;
/** A node's cascade whose transit goes on to `exit` (straight out without one). */
const cascade = (exit?: number): Cascade => ({
  exits: [],
  relay: { outbound: exit ? "node" : "direct", exit_node_id: exit, sources: [], port: "8443", listener: "ok", auto_sni: true, dest: "", server_name: "", target: "default", auto_port: true },
});
/** Servers 1..n; `relays` names where a server's transit goes on to. */
function graph(n: number, relays: Record<number, number> = {}, over: Record<number, Partial<Node>> = {}): Graph {
  const nodes = Array.from({ length: n }, (_, i) => node(i + 1, over[i + 1]));
  return buildGraph(nodes, [], new Map(nodes.map((x) => [x.id, cascade(relays[x.id])])));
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

describe("what the server says to a rule's way out", () => {
  it("takes the node a profile runs on as its own way out: straight out", () => {
    const g = graph(2);
    const p = profile(1, [], [1]);
    expect(ruleIssue(g, EMPTY_DRAFT, layer([p]), p, { kind: "node", id: 1 })).toBeNull();
    expect(ruleIssue(g, EMPTY_DRAFT, layer([p]), p, { kind: "node", id: 2 })).toBeNull();
  });
  it("follows the chain of the transits after the node, as CheckExit does", () => {
    // 2's transit goes back to 1: a rule of 1 through 2 would loop.
    const g = graph(2, { 2: 1 });
    const p = profile(1, [], [1]);
    expect(ruleIssue(g, EMPTY_DRAFT, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_cycle");
    // The cascade's draft sends 2 straight out: the loop is gone.
    const d = withRoute(EMPTY_DRAFT, g.source.get(relayKey(2))!, { outbound: "direct" });
    expect(ruleIssue(g, d, layer([p]), p, { kind: "node", id: 2 })).toBeNull();
  });
  it("refuses a node that is off and a chain longer than MAX_CHAIN", () => {
    const off = graph(2, {}, { 2: { enabled: false } });
    const p = profile(1, [], [1]);
    expect(ruleIssue(off, EMPTY_DRAFT, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_off");
    const chain = Object.fromEntries(Array.from({ length: MAX_CHAIN }, (_, i) => [i + 2, i + 3]));
    const long = graph(MAX_CHAIN + 2, chain);
    expect(ruleIssue(long, EMPTY_DRAFT, layer([p]), p, { kind: "node", id: 2 })).toBe("exit_too_long");
  });
  it("checks the nodes among the members of a group that is on", () => {
    const g = graph(3, { 3: 1 });
    const p = profile(1, [], [1]);
    const l = layer([p], [group(5, ["direct", "node:3"]), group(6, ["node:3"], false)]);
    expect(targetNodes(l, { kind: "group", id: 5 })).toEqual([3]);
    expect(ruleIssue(g, EMPTY_DRAFT, l, p, { kind: "group", id: 5 })).toBe("exit_cycle");
    expect(ruleIssue(g, EMPTY_DRAFT, l, p, { kind: "group", id: 6 })).toBeNull();
  });
  it("refuses a way out that is not there, assigned or not", () => {
    const p = profile(1, []);
    const l = layer([p], [], [ext(4)]);
    expect(ruleIssue(graph(1), EMPTY_DRAFT, l, p, { kind: "ext", id: 9 })).toBe("target_missing");
    expect(ruleIssue(graph(1), EMPTY_DRAFT, l, p, { kind: "node", id: 9 })).toBe("target_missing");
    expect(ruleIssue(graph(1), EMPTY_DRAFT, l, p, { kind: "ext", id: 4 })).toBeNull();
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

describe("the apply of the rules", () => {
  it("waits for the transits of the new way's chain and names the nodes it moves", () => {
    const g = graph(3, { 2: 1 });
    const r = rule(1, 1, { target_kind: "warp" });
    const l = layer([profile(1, [r], [1])]);
    const d = withRoute(EMPTY_DRAFT, g.source.get(relayKey(2))!, { outbound: "node", exit_node_id: 3 });
    const rd = withRuleTarget(NO_RULES, r, { kind: "node", id: 2 });
    expect(planRules(g, d, l, rd)).toEqual([{ key: ruleKey(1), rule: r, target: { kind: "node", id: 2 }, after: [relayKey(2)] }]);
    expect(ruleTouchedNodes(l, rd).sort()).toEqual([1, 2]);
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
