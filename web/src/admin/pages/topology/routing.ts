// The server's routing on the topology as data: the profiles of rules, the groups of ways out,
// the external proxies and the ways out of a node itself as cards; a rule's way out as a link
// from its row; the draft of the rules' new ways out beside the cascade's, what the server
// would say to each, the order of their PATCHes and where the cards go. Pure, so the tests run
// in node: names and words come from the caller (routing-view.ts).
import { parseMember, ruleTarget, sameTarget, takesId, type Group, type Outbound, type Profile, type Rule, type Target } from "../server-routing/model";
import { chainDeps, checkExit, COLUMN_STEP, EXIT_HEIGHT, ROW_GAP, serverNodeId, snap, type ChangeKey, type Draft, type Graph, type RouteIssue, type XY } from "./model";

/** The ways out of the node a rule runs on: straight out, its WARP, nowhere. */
export type Way = "direct" | "warp" | "reject";
export const WAYS: readonly Way[] = ["direct", "warp", "reject"];

export const profileNodeId = (id: number) => `profile:${id}`;
export const groupNodeId = (id: number) => `group:${id}`;
export const extNodeId = (id: number) => `ext:${id}`;
export const wayNodeId = (w: Way) => `way:${w}`;

/** A rule's row: the point its link starts from, the link's id, the draft's key. */
export type RuleKey = `rule:${number}`;
export const ruleKey = (id: number): RuleKey => `rule:${id}`;
export const memberLinkId = (group: number, place: number) => `member:${group}:${place}`;
/** The one point a group's links to its members start from. */
export const MEMBERS_HANDLE = "members";

export type RoutingId = { kind: "profile" | "group" | "ext"; id: number } | { kind: "way"; way: Way };

export function parseRoutingId(id: string): RoutingId | null {
  const w = /^way:(direct|warp|reject)$/.exec(id);
  if (w) return { kind: "way", way: w[1] as Way };
  const m = /^(profile|group|ext):([1-9]\d{0,15})$/.exec(id);
  return m ? { kind: m[1] as "profile" | "group" | "ext", id: Number(m[2]) } : null;
}

/** The rule a key, a handle or a link names; null for anything else. */
export function ruleOf(key: string | null | undefined): number | null {
  const m = /^rule:([1-9]\d{0,15})$/.exec(key ?? "");
  return m ? Number(m[1]) : null;
}

/** The group a member's link starts at; null for any other link. */
export function memberGroupOf(linkId: string): number | null {
  const m = /^member:([1-9]\d{0,15}):\d+$/.exec(linkId);
  return m ? Number(m[1]) : null;
}

/** The card a way out ends at: a server's card for a node, else the routing's own. */
export function targetNodeId(t: Target): string {
  if (t.kind === "node") return serverNodeId(t.id ?? 0);
  if (t.kind === "group") return groupNodeId(t.id ?? 0);
  if (t.kind === "ext") return extNodeId(t.id ?? 0);
  return wayNodeId(t.kind);
}

/** The way out a link dropped on a card gives a rule; null where a rule cannot go (a profile, a server's own internet or WARP: those belong to one server). */
export function targetAt(cardId: string): Target | null {
  const server = /^server:([1-9]\d{0,15})$/.exec(cardId);
  if (server) return { kind: "node", id: Number(server[1]) };
  const r = parseRoutingId(cardId);
  if (!r || r.kind === "profile") return null;
  return r.kind === "way" ? { kind: r.way } : { kind: r.kind, id: r.id };
}

// ---------- the routing as the canvas reads it ----------

export type Layer = {
  profiles: readonly Profile[];
  groups: readonly Group[];
  outbounds: readonly Outbound[];
  rule: ReadonlyMap<number, { rule: Rule; profile: Profile; place: number }>;
  group: ReadonlyMap<number, Group>;
  outbound: ReadonlyMap<number, Outbound>;
};

export function buildLayer(profiles: readonly Profile[], groups: readonly Group[], outbounds: readonly Outbound[]): Layer {
  const rule = new Map<number, { rule: Rule; profile: Profile; place: number }>();
  for (const p of profiles) p.rules.forEach((r, i) => rule.set(r.id, { rule: r, profile: p, place: i + 1 }));
  return { profiles, groups, outbounds, rule, group: new Map(groups.map((g) => [g.id, g])), outbound: new Map(outbounds.map((o) => [o.id, o])) };
}

/** The routing's card `at` is on the canvas. */
export function hasCard(layer: Layer, at: RoutingId): boolean {
  if (at.kind === "way") return layerShown(layer);
  if (at.kind === "profile") return layer.profiles.some((p) => p.id === at.id);
  return at.kind === "group" ? layer.group.has(at.id) : layer.outbound.has(at.id);
}

/** The routing has something to draw. */
export const layerShown = (l: Layer | null): l is Layer => !!l && l.profiles.length + l.groups.length + l.outbounds.length > 0;

/** The nodes a profile's rules run on: those it is assigned to and on. */
export const runsOn = (p: Profile): number[] => p.nodes.filter((n) => n.enabled).map((n) => n.node_id);

/** The nodes traffic sent this way goes through: the node, or the nodes among the members of a group that is on. */
export function targetNodes(layer: Layer, t: Target): number[] {
  if (t.kind === "node") return t.id ? [t.id] : [];
  if (t.kind !== "group") return [];
  const g = layer.group.get(t.id ?? 0);
  if (!g?.enabled) return [];
  return g.members.flatMap((m) => {
    const p = parseMember(m);
    return p?.kind === "node" ? [p.id] : [];
  });
}

// ---------- the draft of the rules ----------

/** The rules' new ways out, by rule: only what differs from the saved one. */
export type RuleDraft = ReadonlyMap<number, Target>;
export const NO_RULES: RuleDraft = new Map();

export const ruleTargetOf = (d: RuleDraft, r: Rule): Target => d.get(r.id) ?? ruleTarget(r);

export function withRuleTarget(d: RuleDraft, r: Rule, t: Target): RuleDraft {
  const next = new Map(d);
  if (sameTarget(t, ruleTarget(r))) next.delete(r.id);
  else next.set(r.id, t);
  return next;
}

/** The draft over fresh data: a rule that is gone, or saved as drafted by now, drops out. */
export function pruneRules(d: RuleDraft, layer: Layer): RuleDraft {
  const kept = [...d].filter(([id, t]) => {
    const at = layer.rule.get(id);
    return !!at && !sameTarget(t, ruleTarget(at.rule));
  });
  return kept.length === d.size ? d : new Map(kept);
}

/** The draft without what an apply took, unless the admin changed it again meanwhile. */
export const withoutAppliedRules = (d: RuleDraft, applied: RuleDraft): RuleDraft =>
  new Map(
    [...d].filter(([id, t]) => {
      const sent = applied.get(id);
      return !sent || !sameTarget(sent, t);
    }),
  );

export const pickRules = (d: RuleDraft, ids: Iterable<number>): RuleDraft => {
  const want = new Set(ids);
  return new Map([...d].filter(([id]) => want.has(id)));
};

// ---------- what the server would say ----------

/** The codes the server refuses a rule's way out with: a node's chain (errors.api.exit_*), or a way out that is not there. */
export type RuleIssue = RouteIssue | "target_missing";

function targetExists(g: Graph, layer: Layer, t: Target): boolean {
  if (!takesId(t.kind)) return true;
  const id = t.id ?? 0;
  return t.kind === "node" ? g.server.has(id) : t.kind === "group" ? layer.group.has(id) : layer.outbound.has(id);
}

/**
 * What the server would say to the rules of profile `p` going out by `t` under the cascade's
 * draft: a way out that is not there, then for each node the profile runs on and each node the
 * way leads to the chain of CheckExit. A node as its own way out is straight out: no issue.
 */
export function ruleIssue(g: Graph, d: Draft, layer: Layer, p: Profile, t: Target): RuleIssue | null {
  if (!targetExists(g, layer, t)) return "target_missing";
  for (const from of runsOn(p)) {
    for (const to of targetNodes(layer, t)) {
      const issue = from === to ? null : checkExit(g, d, from, to);
      if (issue) return issue;
    }
  }
  return null;
}

export type RuleVerdict = {
  issue: RuleIssue | null;
  /** The apply sends the rule and the server would refuse it. */
  blocking: boolean;
  /** The way out is an external proxy or a group that is off: the nodes block the traffic. */
  off: boolean;
};

/** A way out the nodes fail closed on: an external proxy or a group switched off. */
export function targetOff(layer: Layer, t: Target): boolean {
  if (t.kind === "ext") return layer.outbound.get(t.id ?? 0)?.enabled === false;
  if (t.kind === "group") return layer.group.get(t.id ?? 0)?.enabled === false;
  return false;
}

/** Every rule under both drafts; one the draft does not send only warns of what the cascade's draft does to its chain. */
export function judgeRules(g: Graph, d: Draft, layer: Layer, rd: RuleDraft): ReadonlyMap<number, RuleVerdict> {
  const out = new Map<number, RuleVerdict>();
  for (const { rule, profile } of layer.rule.values()) {
    const t = ruleTargetOf(rd, rule);
    const issue = ruleIssue(g, d, layer, profile, t);
    out.set(rule.id, { issue, blocking: !!issue && rd.has(rule.id), off: targetOff(layer, t) });
  }
  return out;
}

// ---------- the apply ----------

/** One PATCH of a rule with its new way out; it waits for the transits its chain goes through. */
export type RuleStep = { key: RuleKey; rule: Rule; target: Target; after: ChangeKey[] };

export function planRules(g: Graph, d: Draft, layer: Layer, rd: RuleDraft): RuleStep[] {
  return [...rd].flatMap(([id, target]) => {
    const at = layer.rule.get(id);
    if (!at) return [];
    const after = [...new Set(targetNodes(layer, target).flatMap((n) => chainDeps(g, d, n)))];
    return [{ key: ruleKey(id), rule: at.rule, target, after }];
  });
}

/** The nodes whose cascade a rule's new way out moves: those its profile runs on, and the nodes of the old way and the new one. */
export function ruleTouchedNodes(layer: Layer, rd: RuleDraft): number[] {
  const out = new Set<number>();
  for (const [id, t] of rd) {
    const at = layer.rule.get(id);
    if (!at) continue;
    for (const n of [...runsOn(at.profile), ...targetNodes(layer, ruleTarget(at.rule)), ...targetNodes(layer, t)]) out.add(n);
  }
  return [...out];
}

/** One rule of the draft, as the bar lists it. */
export type RuleChange = { key: RuleKey; rule: Rule; profile: Profile; place: number; from: Target; to: Target };

/** The draft in the profiles' order, each profile's rules in theirs. */
export function ruleChanges(layer: Layer, rd: RuleDraft): RuleChange[] {
  return [...layer.rule.values()].flatMap(({ rule, profile, place }) => {
    const to = rd.get(rule.id);
    return to ? [{ key: ruleKey(rule.id), rule, profile, place, from: ruleTarget(rule), to }] : [];
  });
}

// ---------- the layout ----------

/** A profile's card before it is measured: its head and a row per rule (one for none). */
const PROFILE_HEAD = 72;
const RULE_ROW = 32;
const GROUP_HEIGHT = 80;
/** Between the servers and the routing's band below them. */
const BAND_GAP = 96;

export const profileHeight = (rules: number) => PROFILE_HEAD + Math.max(1, rules) * RULE_ROW;

export type RoutingSpot = { id: string; kind: "profile" | "group" | "ext" | "way"; height: number };

export const spotHeight = (kind: RoutingSpot["kind"], rules = 0) => (kind === "profile" ? profileHeight(rules) : kind === "group" ? GROUP_HEIGHT : EXIT_HEIGHT);

/** A column of cards from `top` down, one under another. */
function stack(cards: readonly RoutingSpot[], x: number, top: number, out: Map<string, XY>) {
  let y = top;
  for (const c of cards) {
    out.set(c.id, { x, y: snap(y) });
    y = snap(y) + c.height + ROW_GAP;
  }
}

/**
 * Where the routing's cards go when the admin has not placed them: a band under the servers'
 * picture (`placed`, with the heights of its cards), the profiles in the first column, the
 * groups in the second, the external proxies and the node's own ways out in the column of the
 * servers' exits, or the third.
 */
export function routingLayout(spots: readonly RoutingSpot[], placed: ReadonlyMap<string, XY>, heightOf: (id: string) => number): Map<string, XY> {
  let bottom = 0;
  let right = 0;
  for (const [id, p] of placed) {
    bottom = Math.max(bottom, p.y + heightOf(id));
    right = Math.max(right, p.x);
  }
  const top = snap(bottom + BAND_GAP);
  const out = new Map<string, XY>();
  stack(spots.filter((s) => s.kind === "profile"), 0, top, out);
  stack(spots.filter((s) => s.kind === "group"), COLUMN_STEP, top, out);
  stack(spots.filter((s) => s.kind === "ext" || s.kind === "way"), Math.max(right, 2 * COLUMN_STEP), top, out);
  return out;
}
