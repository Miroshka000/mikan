// The topology as data: the servers, where each protocol and each node's transit send their
// traffic, the admin's draft of new routes, the server's rules for a chain of nodes, the
// layered layout and the order a draft is applied in. Pure, so the tests run in node: names
// and what goes wrong with a route (inbound/exit-state) come from the caller.
import type { Inbound, Schemas } from "../../../api/client";
import { sameRoute, type ExitProblem, type ExitRoute } from "../inbound/exit-state";
import { cascadeIPVersion, type CascadeIPVersion } from "../nodes/ipv6-fields";

type Node = Schemas["NodeInfo"];
type Cascade = Schemas["CascadeView"];

export type Route = ExitRoute;

/** The longest chain of nodes the server takes (maxChain in internal/panel/domain/cascade.go). */
export const MAX_CHAIN = 8;

/** What has a route of its own: a protocol (`in:<id>`) or a node's transit (`relay:<node id>`). */
export type SourceKey = `in:${number}` | `relay:${number}`;
/** An entry of the draft: a route, or the IP version of a node's cascade links (`ip:<node id>`). */
export type ChangeKey = SourceKey | `ip:${number}`;

export const inboundKey = (id: number): SourceKey => `in:${id}`;
export const relayKey = (node: number): SourceKey => `relay:${node}`;
export const ipKey = (node: number): ChangeKey => `ip:${node}`;

/** A protocol of a server, or the server's transit: the traffic other nodes pass through it. */
export type Source = {
  key: SourceKey;
  /** The server the traffic comes to. */
  node: number;
  /** The protocol; none for the transit. */
  inbound?: Inbound;
  saved: Route;
  /** Traffic goes this way now: a protocol that is on, a transit some node leaves through. */
  live: boolean;
};

export type Graph = {
  /** The servers in the panel's order. */
  servers: readonly Node[];
  server: ReadonlyMap<number, Node>;
  /** A server's protocols, then its transit when its cascade is known; server by server. */
  sources: readonly Source[];
  source: ReadonlyMap<SourceKey, Source>;
  /** The sources of each server, in that order. */
  of: ReadonlyMap<number, readonly Source[]>;
  /** The cascades read so far: a node's transit and the probes of its exits. */
  cascades: ReadonlyMap<number, Cascade>;
};

/** A route as the API reads: the exit node only with "node". */
const route = (outbound: Route["outbound"], exit?: number): Route => (outbound === "node" ? { outbound, exit_node_id: exit } : { outbound });

function serverSources(n: Node, inbounds: readonly Inbound[], c: Cascade | undefined): Source[] {
  const out: Source[] = inbounds.map((i) => ({ key: inboundKey(i.id), node: n.id, inbound: i, saved: route(i.outbound, i.exit_node_id), live: i.enabled }));
  // A node nobody has used as an exit yet has no transit: what would come through it leaves straight out.
  if (c) out.push({ key: relayKey(n.id), node: n.id, saved: c.relay ? route(c.relay.outbound, c.relay.exit_node_id) : { outbound: "direct" }, live: (c.relay?.sources.length ?? 0) > 0 });
  return out;
}

export function buildGraph(nodes: readonly Node[], inbounds: readonly Inbound[], cascades: ReadonlyMap<number, Cascade>): Graph {
  const own = new Map<number, Inbound[]>(nodes.map((n) => [n.id, []]));
  for (const i of inbounds) own.get(i.node_id)?.push(i);
  const of = new Map(nodes.map((n) => [n.id, serverSources(n, own.get(n.id) ?? [], cascades.get(n.id))]));
  const sources = [...of.values()].flat();
  return { servers: nodes, server: new Map(nodes.map((n) => [n.id, n])), sources, source: new Map(sources.map((s) => [s.key, s])), of, cascades };
}

// ---------- the draft ----------

/** Only what differs from the saved state: a route set back to the saved one is no change. */
export type Draft = { routes: ReadonlyMap<SourceKey, Route>; ip: ReadonlyMap<number, CascadeIPVersion> };

export const EMPTY_DRAFT: Draft = { routes: new Map(), ip: new Map() };


export const routeOf = (d: Draft, s: Source): Route => d.routes.get(s.key) ?? s.saved;

export const draftSize = (d: Draft) => d.routes.size + d.ip.size;

export function withRoute(d: Draft, s: Source, next: Route): Draft {
  const routes = new Map(d.routes);
  if (sameRoute(next, s.saved)) routes.delete(s.key);
  else routes.set(s.key, route(next.outbound, next.exit_node_id));
  return { ...d, routes };
}

/**
 * The IP version of a node's cascade links, one for all of them; undefined for a node with no
 * links, or with links that differ (set apart through the API), which the node's own page sets.
 */
export function savedIPVersion(g: Graph, node: number): CascadeIPVersion | undefined {
  const v = cascadeIPVersion(g.cascades.get(node));
  return v.supported && !v.mixed ? v.value : undefined;
}

export function withIPVersion(d: Draft, g: Graph, node: number, v: CascadeIPVersion): Draft {
  const ip = new Map(d.ip);
  if (v === savedIPVersion(g, node)) ip.delete(node);
  else ip.set(node, v);
  return { ...d, ip };
}

/** A draft over fresh data: what is gone, or is saved as drafted by now, drops out. */
export function prune(d: Draft, g: Graph): Draft {
  const routes = [...d.routes].filter(([k, r]) => {
    const s = g.source.get(k);
    return !!s && !sameRoute(r, s.saved);
  });
  const ip = [...d.ip].filter(([node, v]) => {
    const saved = savedIPVersion(g, node);
    return saved !== undefined && saved !== v;
  });
  if (routes.length === d.routes.size && ip.length === d.ip.size) return d;
  return { routes: new Map(routes), ip: new Map(ip) };
}

/** The part of a draft the given entries make up. */
export function pickDraft(d: Draft, keys: Iterable<ChangeKey>): Draft {
  const want = new Set(keys);
  return {
    routes: new Map([...d.routes].filter(([k]) => want.has(k))),
    ip: new Map([...d.ip].filter(([node]) => want.has(ipKey(node)))),
  };
}

/** The servers whose WARP the routes reach, as saved or drafted: their WARP state is worth reading. */
export function warpServers(g: Graph, d: Draft): number[] {
  return [...new Set(g.sources.filter((s) => s.saved.outbound === "warp" || routeOf(d, s).outbound === "warp").map((s) => s.node))];
}

/** The nodes whose cascade a draft changes: the sources' own, and their old and new exit nodes. */
export function touchedNodes(g: Graph, d: Draft): number[] {
  const out = new Set<number>(d.ip.keys());
  for (const [key, r] of d.routes) {
    const s = g.source.get(key);
    if (!s) continue;
    out.add(s.node);
    for (const x of [s.saved, r]) if (x.outbound === "node" && x.exit_node_id !== undefined) out.add(x.exit_node_id);
  }
  return [...out];
}

/** The draft without the entries an apply took, unless the admin changed them again meanwhile. */
export function withoutApplied(d: Draft, applied: Draft): Draft {
  const routes = [...d.routes].filter(([k, r]) => {
    const sent = applied.routes.get(k);
    return !sent || !sameRoute(sent, r);
  });
  const ip = [...d.ip].filter(([node, v]) => applied.ip.get(node) !== v);
  return { routes: new Map(routes), ip: new Map(ip) };
}

/** One entry of the draft, as the bar lists it. */
export type Change =
  | { key: SourceKey; kind: "route"; source: Source; from: Route; to: Route }
  | { key: ChangeKey; kind: "ip"; node: number; from: CascadeIPVersion; to: CascadeIPVersion };

/** The draft server by server: the protocols, the transit, then the IP version. */
export function changesOf(g: Graph, d: Draft): Change[] {
  const out: Change[] = [];
  for (const n of g.servers) {
    for (const s of g.of.get(n.id) ?? []) {
      const to = d.routes.get(s.key);
      if (to) out.push({ key: s.key, kind: "route", source: s, from: s.saved, to });
    }
    const v = d.ip.get(n.id);
    const saved = savedIPVersion(g, n.id);
    if (v !== undefined && saved !== undefined) out.push({ key: ipKey(n.id), kind: "ip", node: n.id, from: saved, to: v });
  }
  return out;
}

// ---------- the server's rules ----------

/** The codes the server refuses an exit with (errors.api.*). */
export type RouteIssue = "exit_self" | "exit_not_found" | "exit_off" | "exit_cycle" | "exit_too_long";

/** The node the transit of `node` passes traffic on to under the draft; none when it leaves to the internet or is not known. */
function relayNext(g: Graph, d: Draft, node: number): number | undefined {
  const s = g.source.get(relayKey(node));
  const r = s ? routeOf(d, s) : undefined;
  return r?.outbound === "node" ? r.exit_node_id : undefined;
}

/**
 * What the server says to traffic of node `from` leaving through node `to` (CheckExit in
 * internal/panel/domain/cascade.go): another node, one that is there and on, and a chain of
 * transits after it that never comes back and stays within MAX_CHAIN.
 */
export function checkExit(g: Graph, d: Draft, from: number, to: number | undefined): RouteIssue | null {
  if (to === undefined) return "exit_not_found";
  if (from === to) return "exit_self";
  const exit = g.server.get(to);
  if (!exit) return "exit_not_found";
  if (!exit.enabled) return "exit_off";
  const seen = new Set([from]);
  let cur = to;
  for (let hop = 0; hop < MAX_CHAIN; hop++) {
    if (seen.has(cur)) return "exit_cycle";
    seen.add(cur);
    const next = relayNext(g, d, cur);
    if (next === undefined) return null;
    cur = next;
  }
  return "exit_too_long";
}

function issueOf(g: Graph, d: Draft, s: Source): RouteIssue | null {
  const r = routeOf(d, s);
  return r.outbound === "node" ? checkExit(g, d, s.node, r.exit_node_id) : null;
}

/** Whether an apply sends this route: it changed, or it is the transit of a node whose IP version changed. */
const sent = (d: Draft, s: Source) => d.routes.has(s.key) || (!s.inbound && d.ip.has(s.node));

export type Verdict = {
  /** The server's rule the route breaks under the draft. */
  issue: RouteIssue | null;
  /** The apply sends the route and the server would refuse it: nothing goes until it is fixed. */
  blocking: boolean;
  /** What happens to the traffic this way: the exit node is off or silent, WARP is off or not set up. */
  problem: ExitProblem | null;
};

/**
 * Every route under the draft. The server checks a route only when it is set, so a route the
 * draft does not send only warns of what the draft does to its chain.
 */
export function judge(g: Graph, d: Draft, problemOf: (r: Route, node: number) => ExitProblem | null): ReadonlyMap<SourceKey, Verdict> {
  const out = new Map<SourceKey, Verdict>();
  for (const s of g.sources) {
    const issue = issueOf(g, d, s);
    out.set(s.key, { issue, blocking: !!issue && sent(d, s), problem: problemOf(routeOf(d, s), s.node) });
  }
  return out;
}

export const blocked = (v: ReadonlyMap<SourceKey, Verdict>) => [...v.values()].some((x) => x.blocking);

// ---------- the canvas: its nodes and where a connection lands ----------

export type ExitKind = "internet" | "warp";
export const serverNodeId = (id: number) => `server:${id}`;
export const exitNodeId = (kind: ExitKind, server: number) => `${kind}:${server}`;

export function parseNodeId(id: string): { kind: "server" | ExitKind; server: number } | null {
  const m = /^(server|internet|warp):(\d+)$/.exec(id);
  return m ? { kind: m[1] as "server" | ExitKind, server: Number(m[2]) } : null;
}

/** The node of the canvas a route of server `from` ends at: an exit node, or the server's own internet or WARP. */
export function targetOf(r: Route, from: number): string {
  if (r.outbound === "node") return serverNodeId(r.exit_node_id ?? 0);
  return exitNodeId(r.outbound === "warp" ? "warp" : "internet", from);
}

/** The route a connection dropped on a node of the canvas gives traffic of server `from`; null where it cannot go. */
export function routeTo(target: string, from: number): Route | null {
  const t = parseNodeId(target);
  if (!t) return null;
  if (t.kind === "server") return { outbound: "node", exit_node_id: t.server };
  // Straight out and WARP are the traffic's own server's: another server's is no way out for it.
  if (t.server !== from) return null;
  return { outbound: t.kind === "warp" ? "warp" : "direct" };
}

/** What the server would say to `s` going to `r`, all else of the draft kept. */
export const connectIssue = (g: Graph, d: Draft, s: Source, r: Route) => issueOf(g, withRoute(d, s, r), s);

/** The canvas draws every protocol, and a transit once traffic passes it or it goes elsewhere than straight out. */
export const drawn = (d: Draft, s: Source) => !!s.inbound || s.live || routeOf(d, s).outbound !== "direct";

/** A route as a value of a select: "direct", "warp" or "node:<id>". */
export const routeValue = (r: Route) => (r.outbound === "node" ? `node:${r.exit_node_id ?? 0}` : r.outbound);

export function parseRouteValue(v: string): Route | null {
  if (v === "direct" || v === "warp") return { outbound: v };
  const m = /^node:(\d+)$/.exec(v);
  return m ? { outbound: "node", exit_node_id: Number(m[1]) } : null;
}

// ---------- the order of an apply ----------

/** One call of an apply: the protocols that go one way (POST /inbounds/exit), or a node's transit (PATCH /nodes/{id}/cascade). */
export type Step = { keys: ChangeKey[]; route: Route; after: ChangeKey[] } & (
  | { kind: "inbounds"; ids: number[] }
  | { kind: "relay"; node: number; ip?: CascadeIPVersion }
);

/** The transits whose drafted route lies on the chain from node `start` on: a step through them waits for theirs. */
export function chainDeps(g: Graph, d: Draft, start: number | undefined): ChangeKey[] {
  const out: ChangeKey[] = [];
  const seen = new Set<number>();
  for (let cur = start; cur !== undefined && !seen.has(cur); cur = relayNext(g, d, cur)) {
    seen.add(cur);
    if (d.routes.has(relayKey(cur))) out.push(relayKey(cur));
  }
  return out;
}

/** The transits of `nodes` far end first: each is set once the chain after it is as drafted. */
function farEndFirst(g: Graph, d: Draft, nodes: readonly number[]): number[] {
  const want = new Set(nodes);
  const seen = new Set<number>();
  const out: number[] = [];
  const visit = (n: number) => {
    if (seen.has(n)) return;
    seen.add(n);
    const next = relayNext(g, d, n);
    if (next !== undefined) visit(next);
    if (want.has(n)) out.push(n);
  };
  nodes.forEach(visit);
  return out;
}

/** Where the transit of `node` sends its traffic under the draft. */
const relayRoute = (g: Graph, d: Draft, node: number): Route => {
  const s = g.source.get(relayKey(node));
  return s ? routeOf(d, s) : { outbound: "direct" };
};

function relayStep(g: Graph, d: Draft, node: number, r: Route): Step {
  const after = r.outbound === "node" ? chainDeps(g, d, r.exit_node_id) : [];
  const keys: ChangeKey[] = [...(d.routes.has(relayKey(node)) ? [relayKey(node)] : []), ...(d.ip.has(node) ? [ipKey(node)] : [])];
  return { kind: "relay", node, route: r, ip: d.ip.get(node), keys, after };
}

function inboundsStep(group: readonly Source[], r: Route, after: ChangeKey[]): Step {
  return { kind: "inbounds", ids: group.map((s) => s.inbound?.id ?? 0), keys: group.map((s) => s.key), route: r, after };
}

/**
 * The calls that apply a draft, in an order the server takes at every step: it checks a route
 * to another node against the chain as it is at that moment. First everything that leaves
 * to the internet or WARP (nothing is checked, and a link that goes leaves no loop behind),
 * then the transits to other nodes, far end first, then the protocols to other nodes, one
 * call per exit node, and last the IP version of a node whose transit stays. A step lists
 * the transits it goes through: when one of them fails, it waits.
 */
export function planApply(g: Graph, d: Draft): Step[] {
  const changed = g.sources.filter((s) => d.routes.has(s.key));
  const to = (s: Source) => routeOf(d, s);
  const protocols = changed.filter((s) => s.inbound);
  const transits = changed.filter((s) => !s.inbound);
  const steps: Step[] = [];
  for (const outbound of ["direct", "warp"] as const) {
    const group = protocols.filter((s) => to(s).outbound === outbound);
    if (group.length) steps.push(inboundsStep(group, { outbound }, []));
  }
  for (const s of transits) if (to(s).outbound !== "node") steps.push(relayStep(g, d, s.node, to(s)));
  const onward = transits.filter((s) => to(s).outbound === "node").map((s) => s.node);
  for (const node of farEndFirst(g, d, onward)) steps.push(relayStep(g, d, node, relayRoute(g, d, node)));
  const exits = [...new Set(protocols.filter((s) => to(s).outbound === "node").map((s) => to(s).exit_node_id))];
  for (const exit of exits) {
    const group = protocols.filter((s) => to(s).outbound === "node" && to(s).exit_node_id === exit);
    steps.push(inboundsStep(group, { outbound: "node", exit_node_id: exit }, chainDeps(g, d, exit)));
  }
  for (const node of d.ip.keys()) {
    if (!d.routes.has(relayKey(node)) && g.source.has(relayKey(node))) steps.push(relayStep(g, d, node, relayRoute(g, d, node)));
  }
  return steps;
}

// ---------- the layout ----------

/** The canvas's grid, px: the nodes snap to it and the layout puts them on it. */
export const GRID = 16;
/** As wide as .topo-server and as tall as .topo-exit in topology.css. */
const SERVER_WIDTH = 288;
export const EXIT_HEIGHT = 64;
const COLUMN_GAP = 112;
export const ROW_GAP = 32;
/** From one column of the layout to the next. */
export const COLUMN_STEP = SERVER_WIDTH + COLUMN_GAP;
/** A server card before it is measured: its head, a row per protocol and the transit row. */
const SERVER_HEAD = 112;
const SERVER_ROW = 32;
const SERVER_RELAY = 48;

export const serverHeight = (protocols: number) => SERVER_HEAD + protocols * SERVER_ROW + SERVER_RELAY;

export type XY = { x: number; y: number };
export type Link = readonly [from: number, to: number];

/** Which server sends traffic to which, as saved: the protocols' exits and the transits'. */
export function savedLinks(g: Graph): Link[] {
  const out: Link[] = [];
  for (const s of g.sources) if (s.saved.outbound === "node" && s.saved.exit_node_id !== undefined) out.push([s.node, s.saved.exit_node_id]);
  return out;
}

/** The links of `ids` without the ones a walk in the given order finds closing a loop. */
function withoutLoops(ids: readonly number[], links: readonly Link[]): Map<number, number[]> {
  const next = new Map<number, number[]>(ids.map((id) => [id, []]));
  for (const [a, b] of links) if (a !== b && next.has(a) && next.has(b) && !next.get(a)?.includes(b)) next.get(a)?.push(b);
  const dag = new Map<number, number[]>(ids.map((id) => [id, []]));
  const state = new Map<number, "open" | "done">();
  const walk = (n: number) => {
    state.set(n, "open");
    for (const m of next.get(n) ?? []) {
      if (state.get(m) === "open") continue;
      dag.get(n)?.push(m);
      if (!state.has(m)) walk(m);
    }
    state.set(n, "done");
  };
  for (const id of ids) if (!state.has(id)) walk(id);
  return dag;
}

/**
 * The column of each server, left to right: entry nodes, transit, exits. The longest way from
 * a server to where its traffic leaves counts from the right, so the exits line up next to
 * the internet; a loop of a draft is cut where a walk in the servers' order closes it.
 */
export function columns(ids: readonly number[], links: readonly Link[]): Map<number, number> {
  const dag = withoutLoops(ids, links);
  const depth = new Map<number, number>();
  const depthOf = (n: number): number => {
    const known = depth.get(n);
    if (known !== undefined) return known;
    const d = Math.max(0, ...(dag.get(n) ?? []).map((m) => depthOf(m) + 1));
    depth.set(n, d);
    return d;
  };
  const deepest = Math.max(0, ...ids.map(depthOf));
  return new Map(ids.map((id) => [id, deepest - depthOf(id)]));
}

export const snap = (v: number) => Math.ceil(v / GRID) * GRID;
const mean = (xs: readonly number[]) => (xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : undefined);

/** Those with a wish first, by it; those without keep their order after them. */
function byWish(want: ReadonlyMap<number, number | undefined>) {
  return (a: { id: number }, b: { id: number }) => {
    const x = want.get(a.id);
    const y = want.get(b.id);
    if (x === undefined) return y === undefined ? 0 : 1;
    return y === undefined ? -1 : x - y;
  };
}

/** One column's servers from the top: those fed from the left level with what feeds them, then the rest in the panel's order. */
function placeColumn(column: readonly { id: number; height: number }[], x: number, feeders: (id: number) => number[], at: Map<number, number>, out: Map<string, XY>) {
  const fedAt = (id: number) => feeders(id).map((f) => at.get(f)).filter((y): y is number => y !== undefined);
  const want = new Map(column.map((s) => [s.id, mean(fedAt(s.id))]));
  const order = [...column].sort(byWish(want));
  let bottom = 0;
  for (const s of order) {
    const y = snap(Math.max(want.get(s.id) ?? 0, bottom));
    at.set(s.id, y);
    out.set(serverNodeId(s.id), { x, y });
    bottom = y + s.height + ROW_GAP;
  }
}

/**
 * Where each node of the canvas goes when the admin has not placed it: the servers in their
 * columns, the internet and WARP of each server in the last one, level with their server.
 */
export function autoLayout(servers: readonly { id: number; height: number }[], links: readonly Link[], exits: readonly { kind: ExitKind; server: number }[]): Map<string, XY> {
  const col = columns(
    servers.map((s) => s.id),
    links,
  );
  const feeders = (id: number) => links.filter(([a, b]) => b === id && a !== id).map(([a]) => a);
  const step = COLUMN_STEP;
  const last = Math.max(0, ...col.values());
  const at = new Map<number, number>();
  const out = new Map<string, XY>();
  for (let c = 0; c <= last; c++) placeColumn(servers.filter((s) => col.get(s.id) === c), c * step, feeders, at, out);
  const rank = (e: { kind: ExitKind; server: number }) => (at.get(e.server) ?? 0) * 2 + (e.kind === "warp" ? 1 : 0);
  let bottom = 0;
  for (const e of [...exits].sort((a, b) => rank(a) - rank(b))) {
    const y = snap(Math.max(at.get(e.server) ?? 0, bottom));
    out.set(exitNodeId(e.kind, e.server), { x: (last + 1) * step, y });
    bottom = y + EXIT_HEIGHT + ROW_GAP;
  }
  return out;
}
