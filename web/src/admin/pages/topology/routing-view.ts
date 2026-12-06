// What the canvas shows of the server's routing, in words: a card per profile with a row per
// rule (the point its link starts from), per group of ways out, per external proxy and per way
// out of the rule's own node; a link per rule that is on or drafted, with its conditions in
// short, and per member of a group, with its place or the group's strategy.
import { MarkerType, type Edge, type Node as FlowNode } from "@xyflow/react";
import { t } from "../../../i18n";
import { parseMember, type Group, type Outbound, type Profile, type Rule, type Target } from "../server-routing/model";
import { conditionShort, extAddress, memberLabel, nodeName, ruleLabel, ruleName, targetLabel, type Names } from "../server-routing/text";
import type { Graph } from "./model";
import { extNodeId, groupNodeId, layerShown, MEMBERS_HANDLE, memberLinkId, profileNodeId, ruleKey, ruleTargetOf, runsOn, targetNodeId, wayNodeId, WAYS, type Layer, type RuleDraft, type RuleIssue, type RuleKey, type RuleVerdict, type Way } from "./routing";
import { IN_HANDLE, TONE_COLOR, type Tone } from "./view";

export type RuleVerdicts = ReadonlyMap<number, RuleVerdict>;

export type RuleLine = {
  key: RuleKey;
  id: number;
  name: string;
  /** The rule's conditions in a few characters. */
  summary: string;
  /** What its row shows: the rule's own name, else its conditions. */
  label: string;
  /** What its link's badge says: the conditions, or why the server would refuse the draft. */
  badge: string;
  /** The way out under the draft, by name. */
  exit: string;
  on: boolean;
  changed: boolean;
  tone: Tone;
  note: string;
  bad: boolean;
};

export type ProfileCard = { id: string; kind: "profile"; profile: Profile; label: string; nodes: string; lines: RuleLine[]; aria: string };
export type GroupCard = { id: string; kind: "group"; group: Group; label: string; strategy: string; members: string; aria: string };
export type ExtCard = { id: string; kind: "ext"; outbound: Outbound; label: string; type: string; address: string; aria: string };
export type WayCard = { id: string; kind: "way"; way: Way; label: string; aria: string };
export type RoutingCard = ProfileCard | GroupCard | ExtCard | WayCard;

export type ProfileFlowNode = FlowNode<{ card: ProfileCard }, "profile">;
export type GroupFlowNode = FlowNode<{ card: GroupCard }, "group">;
export type ExtFlowNode = FlowNode<{ card: ExtCard }, "ext">;
export type WayFlowNode = FlowNode<{ card: WayCard }, "way">;
export type RoutingFlowNode = ProfileFlowNode | GroupFlowNode | ExtFlowNode | WayFlowNode;

export type RouteData = { tone: Tone; badge: string; member: boolean };
export type RouteEdge = Edge<RouteData, "route">;

const ARROW = { width: 16, height: 16, markerUnits: "userSpaceOnUse" } as const;

/** A way out of the rule's node by its name: «Напрямую», «WARP», «Блокировать». */
export const wayLabel = (w: Way) => targetLabel({ kind: w }, { nodes: [], groups: [], outbounds: [] });

/** A refusal in a word or two, for a badge or a disabled option: «петля», «выключена», «выхода нет». */
export const issueWord = (issue: RuleIssue) => (issue === "target_missing" ? t("topology.routing.issue") : t(`topology.issue.${issue}`));

/** What the server would say to the rule, or what the nodes do with traffic sent this way. */
export function ruleNote(v: RuleVerdict | undefined, exit: string): { text: string; bad: boolean } {
  if (v?.issue === "target_missing") return { text: t("errors.api.routing_target_missing", { value: exit }), bad: true };
  if (v?.issue) return { text: t(`errors.api.${v.issue}`), bad: v.blocking };
  if (v?.off) return { text: t("topology.routing.off"), bad: true };
  return { text: "", bad: false };
}

export function ruleTone(r: Rule, changed: boolean, v: RuleVerdict | undefined): Tone {
  if (v?.blocking) return "invalid";
  if (changed) return "draft";
  if (!r.enabled) return "unknown";
  return v?.issue || v?.off ? "fail" : "route";
}

function ruleLine(rd: RuleDraft, verdicts: RuleVerdicts, names: Names, r: Rule, place: number): RuleLine {
  const target = ruleTargetOf(rd, r);
  const v = verdicts.get(r.id);
  const changed = rd.has(r.id);
  const exit = targetLabel(target, names);
  const note = ruleNote(v, exit);
  const summary = conditionShort(r.match, names);
  const badge = v?.blocking && v.issue ? issueWord(v.issue) : summary;
  return { key: ruleKey(r.id), id: r.id, name: ruleName(r, place), summary, label: ruleLabel(r, names), badge, exit, on: r.enabled, changed, tone: ruleTone(r, changed, v), note: note.text, bad: note.bad };
}

function profileCard(rd: RuleDraft, verdicts: RuleVerdicts, names: Names, p: Profile): ProfileCard {
  const on = runsOn(p);
  const nodes = on.length ? t("topology.routing.nodes", { list: on.map((id) => nodeName(names.nodes, id)).join(", ") }) : t("serverRouting.profiles.noNodes");
  return {
    id: profileNodeId(p.id),
    kind: "profile",
    profile: p,
    label: p.name,
    nodes,
    lines: p.rules.map((r, i) => ruleLine(rd, verdicts, names, r, i + 1)),
    aria: t("topology.routing.profileAria", { name: p.name, rules: t("serverRouting.profiles.rules", { n: p.rules.length }), nodes }),
  };
}

function groupCard(g: Group): GroupCard {
  const strategy = t(`serverRouting.groups.strategy.${g.strategy}`);
  const members = t("topology.routing.members", { n: g.members.length });
  const state = g.enabled ? "" : `, ${t("topology.routing.offShort")}`;
  return { id: groupNodeId(g.id), kind: "group", group: g, label: g.name, strategy, members, aria: t("topology.routing.groupAria", { name: g.name, strategy, members }) + state };
}

function extCard(o: Outbound): ExtCard {
  const type = t(`serverRouting.outbounds.type.${o.type}`);
  const address = extAddress(o);
  const state = o.enabled ? "" : `, ${t("topology.routing.offShort")}`;
  return { id: extNodeId(o.id), kind: "ext", outbound: o, label: o.name, type, address, aria: t("topology.routing.extAria", { name: o.name, type, address }) + state };
}

const wayCard = (w: Way): WayCard => ({ id: wayNodeId(w), kind: "way", way: w, label: wayLabel(w), aria: t("topology.routing.wayAria", { name: wayLabel(w) }) });

/** A card per profile, group and external proxy, and the ways out of a rule's node; none while the routing has nothing. */
export function routingCardsOf(layer: Layer | null, rd: RuleDraft, verdicts: RuleVerdicts, names: Names): RoutingCard[] {
  if (!layerShown(layer)) return [];
  return [...layer.profiles.map((p) => profileCard(rd, verdicts, names, p)), ...layer.groups.map(groupCard), ...layer.outbounds.map(extCard), ...WAYS.map(wayCard)];
}

/** The card a way out ends at is on the canvas: a node that is gone has none. */
function drawnTarget(g: Graph, layer: Layer, t: Target): boolean {
  if (t.kind === "node") return g.server.has(t.id ?? 0);
  if (t.kind === "group") return layer.group.has(t.id ?? 0);
  if (t.kind === "ext") return layer.outbound.has(t.id ?? 0);
  return true;
}

type LinkOptions = { busy: boolean };

function ruleLink(p: Profile, line: RuleLine, target: Target, o: LinkOptions): RouteEdge {
  return {
    id: line.key,
    type: "route",
    source: profileNodeId(p.id),
    sourceHandle: line.key,
    target: targetNodeId(target),
    targetHandle: IN_HANDLE,
    data: { tone: line.tone, badge: line.badge, member: false },
    deletable: false,
    reconnectable: o.busy ? false : "target",
    markerEnd: { type: MarkerType.ArrowClosed, color: TONE_COLOR[line.tone], ...ARROW },
    ariaLabel: [t("topology.routing.ruleAria", { rule: line.name, profile: p.name, to: line.exit }), line.changed && !line.bad ? t("topology.edge.draft") : line.note].filter(Boolean).join(". "),
    domAttributes: { "aria-roledescription": t("topology.routing.ruleRole") },
  };
}

/** A member's badge: its place in a fallback group, the strategy on the first link of the others. */
const memberBadge = (g: Group, place: number) => (g.strategy === "fallback" ? `#${place + 1}` : place === 0 ? t(`serverRouting.groups.strategy.${g.strategy}`) : "");

function memberLinks(g: Graph, layer: Layer, group: Group, names: Names): RouteEdge[] {
  return group.members.flatMap((m, i) => {
    const p = parseMember(m);
    if (!p) return [];
    const target: Target = p.kind === "node" || p.kind === "ext" ? { kind: p.kind, id: p.id } : { kind: p.kind };
    if (!drawnTarget(g, layer, target)) return [];
    const link: RouteEdge = {
      id: memberLinkId(group.id, i),
      type: "route",
      source: groupNodeId(group.id),
      sourceHandle: MEMBERS_HANDLE,
      target: targetNodeId(target),
      targetHandle: IN_HANDLE,
      data: { tone: "unknown", badge: memberBadge(group, i), member: true },
      deletable: false,
      reconnectable: false,
      markerEnd: { type: MarkerType.ArrowClosed, color: TONE_COLOR.unknown, ...ARROW },
      ariaLabel: t("topology.routing.memberAria", { group: group.name, n: i + 1, to: memberLabel(p, names) }),
      domAttributes: { "aria-roledescription": t("topology.routing.memberRole") },
    };
    return [link];
  });
}

/** A link per rule that is on, or drafted, whose way out has a card; then the groups' members. Drafted links come last, drawn over the rest. */
export function routingLinksOf(g: Graph, layer: Layer | null, cards: readonly RoutingCard[], o: LinkOptions, rd: RuleDraft, names: Names): RouteEdge[] {
  if (!layerShown(layer)) return [];
  const saved: RouteEdge[] = [];
  const drafted: RouteEdge[] = [];
  for (const c of cards) {
    if (c.kind !== "profile") continue;
    for (const line of c.lines) {
      const at = layer.rule.get(line.id);
      const target = at ? ruleTargetOf(rd, at.rule) : undefined;
      if (!target || (!line.on && !line.changed) || !drawnTarget(g, layer, target)) continue;
      (line.changed ? drafted : saved).push(ruleLink(c.profile, line, target, o));
    }
  }
  const members = layer.groups.flatMap((group) => memberLinks(g, layer, group, names));
  return [...members, ...saved, ...drafted];
}
