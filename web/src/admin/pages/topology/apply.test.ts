import { describe, expect, it } from "vitest";
import { ApiError, errorText, type Inbound, type Schemas } from "../../../api/client";
import type { Profile, Rule } from "../server-routing/model";
import { applyDraft, type Senders } from "./apply";
import { buildGraph, checkExit, checkThrough, EMPTY_DRAFT, inboundKey, planApply, relayKey, withRoute, type Draft, type Graph, type Route, type SourceKey, type Step } from "./model";
import { buildLayer, NO_RULES, runsOn, targetNodes, transitEdges, transitRule, withRuleTarget, type Layer, type RuleDraft, type RuleStep } from "./routing";

type Node = Schemas["NodeInfo"];
type Relay = NonNullable<Schemas["CascadeView"]["relay"]>;

const node = (id: number) => ({ id, name: `N${id}`, local: false, enabled: true, status: "ok" }) as Node;
/** A relay that goes on to node `exit` (straight out without one), first by its node's rules when `rules`. */
const relay = (exit?: number, rules = false): Relay => ({ outbound: exit ? "node" : "direct", exit_node_id: exit, rules, sources: [], port: "8443", listener: "ok", auto_sni: true, dest: "", server_name: "", target: "default", auto_port: true });
/** The relays of a chain node `first` → first+1 → … of `hops` hops, the last one's not among them. */
const line = (first: number, hops: number): Record<number, Relay> => Object.fromEntries(Array.from({ length: hops }, (_, i) => [first + i, relay(first + i + 1)]));
/** Servers 1..n, each cascade read: a server `relays` leaves out has no relay yet. */
function graph(n: number, relays: Record<number, Relay>, inbounds: Inbound[] = []): Graph {
  const nodes = Array.from({ length: n }, (_, i) => node(i + 1));
  return buildGraph(nodes, inbounds, new Map(nodes.map((x) => [x.id, { exits: [], relay: relays[x.id] }])));
}

const toNode = (id: number): Route => ({ outbound: "node", exit_node_id: id });
const set = (g: Graph, d: Draft, key: SourceKey, r: Route) => withRoute(d, g.source.get(key)!, r);
/** A transit rule: it decides by the connection alone. */
const rule = (id: number, profile: number, over: Partial<Rule> = {}): Rule => ({ id, profile_id: profile, sort: id, enabled: true, name: "", note: "", match: { domain_suffixes: ["example.ru"] }, target_kind: "direct", created_at: 0, updated_at: 0, ...over });
const profile = (id: number, rules: Rule[], on: number[]): Profile => ({ id, name: `P${id}`, description: "", rules, nodes: on.map((n) => ({ node_id: n, enabled: true })), created_at: 0, updated_at: 0 });

/** A refusal of the API on `field`, by its code. */
const refusal = (field: string, code: string) => new ApiError(422, { errors: [{ location: `body.${field}`, message: code }] });
/** A rule's way out refused for the cascade's reason, as the routing names it (errors.api.routing_*). */
const ROUTING: Record<string, string> = { exit_cycle: "routing_exit_cycle", exit_too_long: "routing_exit_long", exit_self: "routing_exit_self", exit_off: "routing_exit_off", exit_not_found: "routing_target_missing" };

const way = (r: Route) => (r.outbound === "node" ? String(r.exit_node_id) : r.outbound);
const stepName = (s: Step) => `${s.kind === "relay" ? `relay ${s.node}` : `in ${s.ids.join(",")}`}→${way(s.route)}`;
const ruleName = (s: RuleStep) => `rule ${s.rule.id}→${s.target.id ?? s.target.kind}`;

/**
 * The panel as an apply meets it, by the page's own checks: each call is judged against what the
 * calls before it left, and one refused changes nothing. A relay is made by the first call that
 * needs it, and takes its node's rules unless a loop or too long a chain comes of it
 * (takeRules). `log` lists the calls as they came, a refused one marked.
 */
function panel(n: number, saved: Record<number, Relay>, layer: Layer | null = null) {
  let relays = new Map(Object.entries(saved).map(([id, r]) => [Number(id), r]));
  let ruled: RuleDraft = NO_RULES;
  const log: string[] = [];
  const now = () => graph(n, Object.fromEntries(relays));
  const through = (at: number) => {
    const g = now();
    return checkThrough(g, EMPTY_DRAFT, layer ? transitEdges(g, layer, ruled) : new Map(), at);
  };
  const ensure = (id: number) => {
    if (relays.has(id)) return;
    relays.set(id, relay(undefined, true));
    if (through(id)) relays.set(id, relay());
  };
  const call = async (name: string, change: () => void) => {
    const before = { relays: new Map(relays), ruled };
    try {
      change();
      log.push(name);
    } catch (e) {
      ({ relays, ruled } = before);
      log.push(`${name} refused`);
      throw e;
    }
  };
  // PATCH /nodes/{id}/cascade: the node's relay, its route, the exit's relay, then the chains through the node.
  const route = (s: Step) =>
    call(stepName(s), () => {
      if (s.kind !== "relay") throw new Error("no protocols here");
      ensure(s.node);
      relays.set(s.node, { ...relays.get(s.node)!, outbound: s.route.outbound, exit_node_id: s.route.exit_node_id });
      if (s.route.exit_node_id === undefined) return;
      ensure(s.route.exit_node_id);
      const issue = through(s.node);
      if (issue) throw refusal("exit_node_id", issue);
    });
  // PATCH of a rule: the rule, each node's clients through its new way and the relays there, then the chains through the nodes whose relay takes it.
  const rule = (s: RuleStep) =>
    call(ruleName(s), () => {
      ruled = withRuleTarget(ruled, s.rule, s.target);
      const at = layer!.rule.get(s.rule.id)!;
      if (!at.rule.enabled) return;
      for (const from of runsOn(at.profile)) {
        const to = targetNodes(layer!, s.target).filter((x) => x !== from);
        for (const x of to) {
          const issue = checkExit(now(), EMPTY_DRAFT, from, x);
          if (issue) throw refusal("target_id", ROUTING[issue]!);
          ensure(x);
        }
        const issue = to.length && relays.get(from)?.rules && transitRule(at.rule.match) ? through(from) : null;
        if (issue) throw refusal("target_id", ROUTING[issue]!);
      }
    });
  // PATCH /nodes/{id}/cascade {rules}: the node's relay, then the switch, judged on the chains through the node when turned on.
  const relayRules = (id: number, on: boolean) =>
    call(`rules ${id} ${on ? "on" : "off"}`, () => {
      ensure(id);
      relays.set(id, { ...relays.get(id)!, rules: on });
      const issue = on ? through(id) : null;
      if (issue) throw refusal("rules", ROUTING[issue]!);
    });
  const senders: Senders = { route, rule, relayRules };
  return { senders, log, relay: (id: number) => relays.get(id) };
}

describe("the apply against the panel's own order of checks", () => {
  it("tries a call refused for a chain again once a later call has shortened it", async () => {
    // E (1) → L1 (5) … L7 (11) is as long as a relay's way on may be; A (2) → B (3) → E would
    // make A's one too long, until B goes on to G (4) instead.
    const saved = { 1: relay(), 2: relay(3), 3: relay(1), 4: relay(), 11: relay(), ...line(5, 6) };
    const g = graph(11, saved);
    const d = set(g, set(g, EMPTY_DRAFT, relayKey(1), toNode(5)), relayKey(3), toNode(4));
    const p = panel(11, saved);
    const r = await applyDraft({ graph: g, draft: d, layer: null, rules: NO_RULES }, p.senders);
    expect(p.log).toEqual(["relay 1→5 refused", "relay 3→4", "relay 1→5"]);
    expect([r.applied.routes.size, r.failures.size, r.waiting.size]).toEqual([2, 0, 0]);
  });

  it("sends a rule whose new way names no node before the routes: a way back it drops is gone for them", async () => {
    // B (2) takes its rules, and its rule sends other nodes' traffic back to A (1); the draft
    // sends the rule straight out and A's transit on to B.
    const back = rule(1, 1, { target_kind: "node", target_id: 1 });
    const layer = buildLayer([profile(1, [back], [2])], [], []);
    const saved = { 1: relay(), 2: relay(undefined, true) };
    const g = graph(2, saved);
    const p = panel(2, saved, layer);
    const r = await applyDraft({ graph: g, draft: set(g, EMPTY_DRAFT, relayKey(1), toNode(2)), layer, rules: withRuleTarget(NO_RULES, back, { kind: "direct" }) }, p.senders);
    expect(p.log).toEqual(["rule 1→direct", "relay 1→2"]);
    expect([r.applied.routes.size, r.rules.size, r.failures.size]).toEqual([1, 1, 0]);
  });

  it("sends a rule whose new way names a node after the routes", async () => {
    const r1 = rule(1, 1);
    const layer = buildLayer([profile(1, [r1], [1])], [], []);
    const saved = { 1: relay(), 2: relay() };
    const g = graph(2, saved);
    const p = panel(2, saved, layer);
    await applyDraft({ graph: g, draft: set(g, EMPTY_DRAFT, relayKey(1), toNode(2)), layer, rules: withRuleTarget(NO_RULES, r1, { kind: "node", id: 2 }) }, p.senders);
    expect(p.log).toEqual(["relay 1→2", "rule 1→2"]);
  });

  it("makes the relay of a node that has none with its rules off first, and leaves them off where they would loop", async () => {
    // N (2) has no relay yet, and its rule sends other nodes' traffic on to D (1); the draft
    // sends D's transit on to N and N's on to X (3).
    const layer = buildLayer([profile(1, [rule(1, 1, { target_kind: "node", target_id: 1 })], [2])], [], []);
    const saved = { 1: relay(), 3: relay() };
    const g = graph(3, saved);
    const d = set(g, set(g, EMPTY_DRAFT, relayKey(2), toNode(3)), relayKey(1), toNode(2));
    const p = panel(3, saved, layer);
    const r = await applyDraft({ graph: g, draft: d, layer, rules: NO_RULES }, p.senders);
    // Far end first, D's transit waiting for N's; N's rules would send D's traffic back to D.
    expect(p.log).toEqual(["rules 2 off", "relay 2→3", "relay 1→2"]);
    expect([r.applied.routes.size, r.failures.size]).toEqual([2, 0]);
    expect(p.relay(2)?.rules).toBe(false);
    // Unpinned, N's own call makes its relay with its rules on, and D → N loops for good.
    const unpinned = panel(3, saved, layer);
    for (const s of planApply(g, d)) await unpinned.senders.route(s).catch(() => undefined);
    expect(unpinned.log).toEqual(["relay 2→3", "relay 1→2 refused"]);
  });

  it("turns the rules of a relay it made on last, where they bring no loop on the drafted graph", async () => {
    // N (2) has no relay yet, and its rule sends other nodes' traffic on to X (3); the draft
    // sends D's (1) transit on to N.
    const layer = buildLayer([profile(1, [rule(1, 1, { target_kind: "node", target_id: 3 })], [2])], [], []);
    const saved = { 1: relay(), 3: relay() };
    const g = graph(3, saved);
    const p = panel(3, saved, layer);
    const r = await applyDraft({ graph: g, draft: set(g, EMPTY_DRAFT, relayKey(1), toNode(2)), layer, rules: NO_RULES }, p.senders);
    expect(p.log).toEqual(["rules 2 off", "relay 1→2", "rules 2 on"]);
    expect([r.applied.routes.size, r.failures.size]).toEqual([1, 0]);
    expect(p.relay(2)?.rules).toBe(true);
  });
});

describe("the retry of a call refused for a chain", () => {
  // Transits 1 → 2 and 3 → 2, and a protocol of node 3 through 1, which waits for 1's transit.
  const p10 = { id: 10, node_id: 3, name: "p10", enabled: true, outbound: "direct" } as Inbound;
  const g = graph(3, { 1: relay(), 2: relay(), 3: relay() }, [p10]);
  const d = set(g, set(g, set(g, EMPTY_DRAFT, relayKey(1), toNode(2)), relayKey(3), toNode(2)), inboundKey(10), toNode(1));
  const sent = { graph: g, draft: d, layer: null, rules: NO_RULES };
  /** A panel that refuses 1's transit with `code` until 3's has gone, or every time. */
  function scripted(code: string, always = false) {
    const log: string[] = [];
    let third = false;
    const senders: Senders = {
      route: async (s) => {
        const refused = s.kind === "relay" && s.node === 1 && (always || !third);
        log.push(`${stepName(s)}${refused ? " refused" : ""}`);
        if (refused) throw refusal("exit_node_id", code);
        third ||= s.kind === "relay" && s.node === 3;
      },
      rule: async () => undefined,
      relayRules: async () => undefined,
    };
    return { senders, log };
  }

  it("holds back what waits for it and sends that once it is through", async () => {
    const p = scripted("exit_cycle");
    const r = await applyDraft(sent, p.senders);
    expect(p.log).toEqual(["relay 1→2 refused", "relay 3→2", "relay 1→2", "in 10→1"]);
    expect([r.applied.routes.size, r.failures.size, r.waiting.size]).toEqual([3, 0, 0]);
  });
  it("leaves a call refused for another reason to its words, and what waits for it waiting", async () => {
    const p = scripted("exit_off");
    const r = await applyDraft(sent, p.senders);
    expect(p.log).toEqual(["relay 1→2 refused", "relay 3→2"]);
    expect([...r.failures.keys()]).toEqual([relayKey(1)]);
    expect([...r.waiting]).toEqual([inboundKey(10)]);
  });
  it("stops once a pass gets nothing more through, the server's last words kept", async () => {
    const p = scripted("exit_too_long", true);
    const r = await applyDraft(sent, p.senders);
    expect(p.log).toEqual(["relay 1→2 refused", "relay 3→2", "relay 1→2 refused"]);
    expect(r.failures.get(relayKey(1))).toBe(errorText(refusal("exit_node_id", "exit_too_long")));
    expect([...r.waiting]).toEqual([inboundKey(10)]);
    expect(r.applied.routes.size).toBe(1);
  });
});
