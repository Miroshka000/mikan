import { describe, expect, it } from "vitest";
import type { Inbound, Schemas } from "../../../api/client";
import {
  autoLayout,
  buildGraph,
  changesOf,
  checkExit,
  columns,
  draftSize,
  EMPTY_DRAFT,
  exitNodeId,
  GRID,
  inboundKey,
  ipKey,
  judge,
  MAX_CHAIN,
  pickDraft,
  planApply,
  prune,
  relayKey,
  routeTo,
  serverNodeId,
  targetOf,
  touchedNodes,
  warpServers,
  withIPVersion,
  withoutApplied,
  withRoute,
  type Draft,
  type Graph,
  type Route,
  type SourceKey,
  type Step,
} from "./model";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];

const node = (id: number, over: Partial<Node> = {}) => ({ id, name: `N${id}`, local: false, enabled: true, status: "ok", ...over }) as Node;
const inbound = (id: number, on: number, exit?: number) => ({ id, node_id: on, name: `p${id}`, enabled: true, outbound: exit ? "node" : "direct", exit_node_id: exit }) as Inbound;
/** A node's cascade: its transit goes on to `exit` (straight out without one), its links to the next nodes `exits`. */
const cascade = (exit?: number, exits: Cascade["exits"] = []): Cascade => ({
  exits,
  relay: { outbound: exit ? "node" : "direct", exit_node_id: exit, sources: [{ node_id: 99, name: "" }], port: "8443", listener: "ok", auto_sni: true, dest: "", server_name: "", target: "default", auto_port: true },
});
/** A node's link to the relay of node `to`, over IP version `v`. */
const link = (to: number, v: Cascade["exits"][number]["transport_ip_version"]): Cascade["exits"][number] => ({
  node_id: to,
  name: `N${to}`,
  inbounds: [],
  relay: true,
  auto_ipv6: false,
  ipv6_ready: true,
  transport_ip_version: v,
});

/** Servers 1..n, each with a known cascade; `relays` names where a server's transit goes on to. */
function graph(n: number, inbounds: Inbound[] = [], relays: Record<number, number> = {}, over: Record<number, Partial<Node>> = {}): Graph {
  const nodes = Array.from({ length: n }, (_, i) => node(i + 1, over[i + 1]));
  return buildGraph(nodes, inbounds, new Map(nodes.map((x) => [x.id, cascade(relays[x.id])])));
}

const toNode = (id: number): Route => ({ outbound: "node", exit_node_id: id });
const set = (g: Graph, d: Draft, key: SourceKey, r: Route) => withRoute(d, g.source.get(key)!, r);

/** The server's side of an apply: every route to another node is checked when it is set, against the chain of that moment. */
function serverTakes(g: Graph, steps: readonly Step[]): boolean {
  let now = EMPTY_DRAFT;
  for (const step of steps) {
    for (const key of step.keys) {
      const s = g.source.get(key as SourceKey);
      if (!s) continue;
      if (step.route.outbound === "node" && checkExit(g, now, s.node, step.route.exit_node_id)) return false;
      now = withRoute(now, s, step.route);
    }
  }
  return true;
}

describe("columns", () => {
  it("puts a lone server in the first column", () => {
    expect(columns([1], [])).toEqual(new Map([[1, 0]]));
  });
  it("lays a chain out left to right", () => {
    expect(columns([1, 2], [[1, 2]])).toEqual(new Map([[1, 0], [2, 1]]));
    expect(columns([1, 2, 3], [[1, 2], [2, 3]])).toEqual(new Map([[1, 0], [2, 1], [3, 2]]));
  });
  it("lines the exits of branches up on the right", () => {
    const c = columns([1, 2, 3, 4], [[1, 2], [1, 3], [3, 4]]);
    expect([c.get(1), c.get(3), c.get(2), c.get(4)]).toEqual([0, 1, 2, 2]);
    // A server on its own is an exit of its own.
    expect(columns([1, 2, 3], [[1, 2]]).get(3)).toBe(1);
  });
  it("stays finite on the loops of a draft", () => {
    expect(columns([1, 2], [[1, 2], [2, 1]])).toEqual(new Map([[1, 0], [2, 1]]));
    expect(columns([1, 2, 3], [[1, 2], [2, 3], [3, 1]])).toEqual(new Map([[1, 0], [2, 1], [3, 2]]));
  });
});

describe("autoLayout", () => {
  it("puts every node on the grid, the exits right of the last column level with their server", () => {
    const at = autoLayout(
      [
        { id: 1, height: 200 },
        { id: 2, height: 200 },
        { id: 3, height: 150 },
      ],
      [[1, 2]],
      [
        { kind: "warp", server: 2 },
        { kind: "internet", server: 2 },
        { kind: "internet", server: 1 },
      ],
    );
    for (const p of at.values()) expect([p.x % GRID, p.y % GRID]).toEqual([0, 0]);
    expect(at.get(serverNodeId(1))?.x).toBe(0);
    expect(at.get(serverNodeId(2))?.y).toBe(at.get(serverNodeId(1))?.y);
    // The exit with no node feeding it goes under the one that has.
    expect(at.get(serverNodeId(3))?.y).toBeGreaterThan(at.get(serverNodeId(2))?.y ?? 0);
    const internet = at.get(exitNodeId("internet", 2));
    expect(internet?.x).toBeGreaterThan(at.get(serverNodeId(2))?.x ?? 0);
    expect(at.get(exitNodeId("warp", 2))?.y).toBeGreaterThan(internet?.y ?? 0);
  });
});

describe("checkExit", () => {
  it("refuses a node as its own exit, and one that is gone or off", () => {
    const g = graph(2, [], {}, { 2: { enabled: false } });
    expect(checkExit(g, EMPTY_DRAFT, 1, 1)).toBe("exit_self");
    expect(checkExit(g, EMPTY_DRAFT, 1, 7)).toBe("exit_not_found");
    expect(checkExit(g, EMPTY_DRAFT, 1, 2)).toBe("exit_off");
  });
  it("finds a loop of two nodes and of three", () => {
    const two = graph(2, [], { 2: 1 });
    expect(checkExit(two, set(two, EMPTY_DRAFT, relayKey(1), toNode(2)), 1, 2)).toBe("exit_cycle");
    const three = graph(3, [], { 2: 3, 3: 1 });
    expect(checkExit(three, set(three, EMPTY_DRAFT, relayKey(1), toNode(2)), 1, 2)).toBe("exit_cycle");
  });
  it("follows the transits after a protocol's exit, as the server does", () => {
    // A protocol of 1 through 2, whose transit comes back to 1: the server refuses it.
    const g = graph(2, [inbound(10, 1)], { 2: 1 });
    expect(checkExit(g, set(g, EMPTY_DRAFT, inboundKey(10), toNode(2)), 1, 2)).toBe("exit_cycle");
    // Protocols of two nodes through each other loop nowhere: each leaves by the other's transit.
    const both = graph(2, [inbound(10, 1, 2), inbound(20, 2, 1)]);
    expect([...judge(both, EMPTY_DRAFT, () => null).values()].every((v) => v.issue === null)).toBe(true);
  });
  it("takes a chain of MAX_CHAIN nodes and not a longer one", () => {
    const chain = (n: number) => Object.fromEntries(Array.from({ length: n - 1 }, (_, i) => [i + 2, i + 3]));
    // 1 → 2 → … → 9: eight nodes after the first.
    expect(checkExit(graph(MAX_CHAIN + 1, [], chain(MAX_CHAIN)), EMPTY_DRAFT, 1, 2)).toBeNull();
    expect(checkExit(graph(MAX_CHAIN + 2, [], chain(MAX_CHAIN + 1)), EMPTY_DRAFT, 1, 2)).toBe("exit_too_long");
  });
});

describe("judge", () => {
  it("blocks a route the apply sends and only warns of one it does not", () => {
    const g = graph(2, [inbound(10, 1, 2)]);
    const d = set(g, EMPTY_DRAFT, relayKey(2), toNode(1));
    const v = judge(g, d, () => null);
    // The transit 2 → 1 is fine for the server; the saved protocol 1 → 2 now comes back to 1.
    expect(v.get(relayKey(2))).toEqual({ issue: null, blocking: false, problem: null });
    expect(v.get(inboundKey(10))).toEqual({ issue: "exit_cycle", blocking: false, problem: null });
    expect(judge(g, set(g, d, inboundKey(10), toNode(2)), () => null).get(inboundKey(10))?.blocking).toBe(false);
    const self = set(g, EMPTY_DRAFT, inboundKey(10), toNode(1));
    expect(judge(g, self, () => null).get(inboundKey(10))).toMatchObject({ issue: "exit_self", blocking: true });
  });
  it("asks the caller what goes wrong with the traffic, under the draft", () => {
    const g = graph(1, [inbound(10, 1)]);
    const d = set(g, EMPTY_DRAFT, inboundKey(10), { outbound: "warp" });
    const v = judge(g, d, (r) => (r.outbound === "warp" ? "warp_off" : null));
    expect(v.get(inboundKey(10))?.problem).toBe("warp_off");
  });
});

describe("the draft", () => {
  const g = graph(3, [inbound(10, 1), inbound(11, 1, 2)]);
  it("keeps only real changes: a route back to the saved one is none", () => {
    let d = set(g, EMPTY_DRAFT, inboundKey(10), toNode(2));
    expect(draftSize(d)).toBe(1);
    d = set(g, d, inboundKey(10), { outbound: "direct" });
    expect(draftSize(d)).toBe(0);
    expect(draftSize(set(g, EMPTY_DRAFT, inboundKey(11), toNode(2)))).toBe(0);
  });
  it("keeps the last route of a source", () => {
    const d = set(g, set(g, EMPTY_DRAFT, inboundKey(10), toNode(2)), inboundKey(10), toNode(3));
    expect([...d.routes]).toEqual([[inboundKey(10), toNode(3)]]);
  });
  it("lists the changes server by server", () => {
    const d = set(g, set(g, EMPTY_DRAFT, relayKey(1), toNode(3)), inboundKey(10), { outbound: "warp" });
    expect(changesOf(g, d).map((c) => c.key)).toEqual([inboundKey(10), relayKey(1)]);
  });
  it("drops what is gone or saved as drafted by now", () => {
    const d = set(g, set(g, EMPTY_DRAFT, inboundKey(10), toNode(2)), inboundKey(11), toNode(3));
    expect(prune(d, graph(3, [inbound(10, 1, 2)]))).toEqual({ routes: new Map(), ip: new Map() });
    expect(prune(d, g)).toBe(d);
  });
  it("leaves a change made again during an apply", () => {
    const sent = set(g, EMPTY_DRAFT, inboundKey(10), toNode(2));
    const again = set(g, sent, inboundKey(10), toNode(3));
    expect(draftSize(withoutApplied(sent, sent))).toBe(0);
    expect(withoutApplied(again, sent).routes.get(inboundKey(10))).toEqual(toNode(3));
    const both = set(g, sent, relayKey(2), toNode(3));
    expect([...pickDraft(both, [relayKey(2)]).routes.keys()]).toEqual([relayKey(2)]);
  });
  it("names the nodes whose cascade a change moves: the source's, the old exit's and the new one's", () => {
    const d = set(g, set(g, EMPTY_DRAFT, inboundKey(11), toNode(3)), inboundKey(10), { outbound: "warp" });
    expect(touchedNodes(g, d).sort()).toEqual([1, 2, 3]);
    expect(warpServers(g, d)).toEqual([1]);
  });
  it("keeps the IP version only for a node with links alike", () => {
    const nodes = [node(1), node(2), node(3)];
    const v6 = buildGraph(nodes, [], new Map([[1, cascade(undefined, [link(2, "auto")])], [2, cascade()], [3, cascade(undefined, [link(1, "auto"), link(2, "ipv4")])]]));
    expect(draftSize(withIPVersion(EMPTY_DRAFT, v6, 1, "ipv6"))).toBe(1);
    expect(draftSize(withIPVersion(EMPTY_DRAFT, v6, 1, "auto"))).toBe(0);
    expect(draftSize(prune(withIPVersion(EMPTY_DRAFT, v6, 2, "ipv6"), v6))).toBe(0);
    expect(draftSize(prune(withIPVersion(EMPTY_DRAFT, v6, 3, "ipv6"), v6))).toBe(0);
  });
});

describe("where a connection lands", () => {
  it("maps a node of the canvas to a route and back", () => {
    expect(routeTo(serverNodeId(2), 1)).toEqual(toNode(2));
    expect(routeTo(exitNodeId("warp", 1), 1)).toEqual({ outbound: "warp" });
    expect(routeTo(exitNodeId("internet", 1), 1)).toEqual({ outbound: "direct" });
    // Another server's internet is no way out for this one's traffic.
    expect(routeTo(exitNodeId("internet", 2), 1)).toBeNull();
    expect(targetOf({ outbound: "direct" }, 3)).toBe(exitNodeId("internet", 3));
    expect(targetOf(toNode(4), 3)).toBe(serverNodeId(4));
  });
});

describe("planApply", () => {
  const kinds = (steps: readonly Step[]) => steps.map((s) => (s.kind === "relay" ? `relay ${s.node}→${s.route.outbound === "node" ? s.route.exit_node_id : s.route.outbound}` : `in ${s.ids.join(",")}→${s.route.outbound === "node" ? s.route.exit_node_id : s.route.outbound}`));

  it("plans nothing for no change", () => {
    expect(planApply(graph(2), EMPTY_DRAFT)).toEqual([]);
  });
  it("leaves the other nodes first, then sets transits and protocols that go through them", () => {
    const g = graph(3, [inbound(10, 3, 2), inbound(11, 1), inbound(12, 3)], { 2: 1 });
    let d = set(g, EMPTY_DRAFT, relayKey(2), { outbound: "direct" });
    d = set(g, d, relayKey(1), toNode(2));
    d = set(g, d, inboundKey(11), { outbound: "warp" });
    d = set(g, d, inboundKey(12), toNode(1));
    const steps = planApply(g, d);
    expect(kinds(steps)).toEqual(["in 11→warp", "relay 2→direct", "relay 1→2", "in 12→1"]);
    expect(steps[2]?.after).toEqual([relayKey(2)]);
    expect(steps[3]?.after).toEqual([relayKey(1), relayKey(2)]);
    expect(serverTakes(g, steps)).toBe(true);
  });
  it("sets a chain of transits from its far end, so no step closes a loop for a moment", () => {
    // Saved: 2 goes on through 1. Drafted: 2 through 3, and 1 through 2.
    const g = graph(3, [], { 2: 1 });
    const d = set(g, set(g, EMPTY_DRAFT, relayKey(1), toNode(2)), relayKey(2), toNode(3));
    const steps = planApply(g, d);
    expect(kinds(steps)).toEqual(["relay 2→3", "relay 1→2"]);
    expect(serverTakes(g, steps)).toBe(true);
    // In the servers' order the first call would come back to 1 and be refused.
    expect(serverTakes(g, [...steps].reverse())).toBe(false);
  });
  it("sends the protocols that go one way in one call", () => {
    const g = graph(3, [inbound(10, 1), inbound(11, 2), inbound(12, 1)]);
    let d = set(g, EMPTY_DRAFT, inboundKey(10), toNode(3));
    d = set(g, d, inboundKey(11), toNode(3));
    d = set(g, d, inboundKey(12), toNode(2));
    expect(kinds(planApply(g, d))).toEqual(["in 10,11→3", "in 12→2"]);
  });
  it("sets the IP version of a cascade last, with the transit as it is", () => {
    const nodes = [node(1), node(2)];
    const g = buildGraph(nodes, [inbound(10, 1)], new Map([[1, cascade(2, [link(2, "auto")])], [2, cascade()]]));
    const d = set(g, withIPVersion(EMPTY_DRAFT, g, 1, "ipv6"), inboundKey(10), { outbound: "warp" });
    const steps = planApply(g, d);
    expect(kinds(steps)).toEqual(["in 10→warp", "relay 1→2"]);
    expect(steps[1]).toMatchObject({ kind: "relay", ip: "ipv6", keys: [ipKey(1)] });
  });
});
