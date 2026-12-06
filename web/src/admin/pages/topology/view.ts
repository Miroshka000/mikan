// What the canvas shows of the model: a card per server and per way out to the internet, a
// link per route, each in words (for the eye and the screen reader) and in the tone of its state.
import { MarkerType, type Edge, type Node as FlowNode } from "@xyflow/react";
import type { Inbound, Schemas } from "../../../api/client";
import { t, tMaybe } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import { exitStops } from "../inbound/exit-state";
import { exitLabel, exitProblemText } from "../inbound/exit-text";
import { ipVersionBadge, nodeIPv6 } from "../nodes/ipv6-fields";
import { drawn, exitNodeId, routeOf, savedIPVersion, serverNodeId, targetOf, type Change, type Draft, type ExitKind, type Graph, type Route, type Source, type SourceKey, type Verdict } from "./model";

type Node = Schemas["NodeInfo"];
type Probe = Schemas["ProbeView"];
export type Verdicts = ReadonlyMap<SourceKey, Verdict>;

/** The one input of every card: links end there. */
export const IN_HANDLE = "in";
/** The arrowhead's box, px of the canvas: its own size, not a multiple of the line's width (a picked line is thicker). */
const ARROW = { width: 20, height: 20, markerUnits: "userSpaceOnUse" } as const;

/**
 * A link's state: it gets out (by its probe), it does not, nothing is known, WARP, a drafted
 * route, one the server would refuse; a rule of the server's routing that is in force.
 */
export type Tone = "ok" | "fail" | "unknown" | "warp" | "draft" | "invalid" | "route";

/** The colour of each tone, for the lines, their arrowheads and the legend. */
export const TONE_COLOR: Record<Tone, string> = {
  ok: "var(--leaf-700)",
  fail: "var(--berry-600)",
  unknown: "var(--ink-400)",
  warp: "var(--honey-600)",
  draft: "var(--mikan-600)",
  invalid: "var(--berry-600)",
  route: "var(--lagoon-600)",
};

export type Line = {
  key: SourceKey;
  /** The protocol's name, or the transit's. */
  name: string;
  /** Where clients connect; none for the transit. */
  port: string;
  /** The way out under the draft, in a word or two. */
  exit: string;
  /** Traffic goes this way now. */
  on: boolean;
  changed: boolean;
  tone: Tone;
  /** What is wrong with the route, said; empty when nothing is. */
  note: string;
  /** The note means the traffic stops or the draft cannot go; else it only warns. */
  bad: boolean;
};

export type ServerCard = {
  id: string;
  kind: "server";
  node: Node;
  label: string;
  lines: Line[];
  /** The transit's row; null while the node's cascade is not read. */
  relay: Line | null;
  /** The port other nodes reach this one on, once it has a transit. */
  relayPort: string;
  ipv6: boolean;
  aria: string;
};

export type ExitCard = { id: string; kind: ExitKind; server: Node; label: string; badge: "v4" | "v6" | ""; note: string; aria: string };
export type Card = ServerCard | ExitCard;

export type ServerFlowNode = FlowNode<{ card: ServerCard }, "server">;
export type ExitFlowNode = FlowNode<{ card: ExitCard }, "exit">;
export type TopoNode = ServerFlowNode | ExitFlowNode;
export type LinkData = { tone: Tone; badge: string };
export type LinkEdge = Edge<LinkData, "link">;

const statusText = (n: Node) => (!n.enabled ? t("nodes.disabled") : n.status === "ok" ? t("nodes.online") : n.status === "error" ? t("nodes.offline") : t("nodes.checking"));

/** Where clients connect: behind the node's shared 443 the protocol's own port is an inner one. */
const portOf = (i: Inbound, n: Node | undefined) => (i.sni443 && n?.sni_router ? "443" : i.port);

/** What the source node saw last through a saved route to another node. */
export function probeOf(g: Graph, s: Source, r: Route): Probe | undefined {
  if (r.outbound !== "node") return undefined;
  return g.cascades.get(s.node)?.exits.find((e) => e.node_id === r.exit_node_id)?.probe;
}

/** A probe in a word: the address sites see, or why it failed («таймаут»). */
const probeWord = (p: Probe) => (p.ok ? (p.ip ?? "") : (tMaybe(`topology.probe.${p.error ?? ""}`) ?? t("cascade.down")));

export const probeText = (p: Probe) => (p.ok ? t("cascade.exitIP", { ip: p.ip ?? "" }) : `${t("cascade.down")}: ${probeWord(p)}`);

export function toneOf(changed: boolean, v: Verdict | undefined, r: Route, probe: Probe | undefined): Tone {
  if (v?.blocking) return "invalid";
  if (changed) return "draft";
  if (r.outbound === "warp") return "warp";
  if (r.outbound === "direct") return "unknown";
  if (v?.issue || exitStops(v?.problem ?? null) || probe?.ok === false) return "fail";
  return probe?.ok ? "ok" : "unknown";
}

/** What is wrong with a route, said: the server's refusal first, then what happens to the traffic. */
export function noteOf(g: Graph, d: Draft, s: Source, v: Verdict | undefined): { text: string; bad: boolean } {
  if (v?.issue) return { text: t(`errors.api.${v.issue}`), bad: v.blocking };
  if (v?.problem) return { text: exitProblemText(v.problem, routeOf(d, s), g.servers), bad: exitStops(v.problem) };
  return { text: "", bad: false };
}

function lineOf(g: Graph, d: Draft, verdicts: Verdicts, s: Source): Line {
  const r = routeOf(d, s);
  const changed = d.routes.has(s.key);
  const v = verdicts.get(s.key);
  const note = noteOf(g, d, s, v);
  return {
    key: s.key,
    name: s.inbound?.name ?? t("topology.server.relay"),
    port: s.inbound ? portOf(s.inbound, g.server.get(s.node)) : "",
    exit: exitLabel(r, g.servers),
    on: s.live,
    changed,
    tone: toneOf(changed, v, r, changed ? undefined : probeOf(g, s, r)),
    note: note.text,
    bad: note.bad,
  };
}

function serverCard(g: Graph, d: Draft, verdicts: Verdicts, n: Node): ServerCard {
  const own = g.of.get(n.id) ?? [];
  const lines = own.filter((s) => s.inbound).map((s) => lineOf(g, d, verdicts, s));
  const relay = own.find((s) => !s.inbound);
  const label = nodeLabel(n);
  return {
    id: serverNodeId(n.id),
    kind: "server",
    node: n,
    label,
    lines,
    relay: relay ? lineOf(g, d, verdicts, relay) : null,
    relayPort: g.cascades.get(n.id)?.relay?.port ?? "",
    ipv6: nodeIPv6(n).ok,
    aria: t("topology.server.aria", { name: label, status: statusText(n), protocols: t("topology.server.protocols", { n: lines.length }) }),
  };
}

function exitCard(kind: ExitKind, n: Node, v: Verdict | undefined): ExitCard {
  const label = nodeLabel(n);
  const note = kind !== "warp" ? "" : v?.problem === "warp_unset" ? t("topology.exit.warpUnset") : v?.problem === "warp_off" ? t("topology.exit.warpOff") : "";
  return {
    id: exitNodeId(kind, n.id),
    kind,
    server: n,
    label,
    badge: kind === "internet" ? ipVersionBadge(nodeIPv6(n).egress) : "",
    note,
    aria: [t(kind === "warp" ? "topology.exit.warpAria" : "topology.exit.internetAria", { name: label }), note].filter(Boolean).join(". "),
  };
}

/** A card per server, then one per server's internet and WARP that a drawn route reaches. */
export function cardsOf(g: Graph, d: Draft, verdicts: Verdicts): Card[] {
  const exits = new Map<string, ExitCard>();
  for (const s of g.sources) {
    const r = routeOf(d, s);
    const n = g.server.get(s.node);
    if (r.outbound === "node" || !drawn(d, s) || !n) continue;
    const kind: ExitKind = r.outbound === "warp" ? "warp" : "internet";
    if (!exits.has(exitNodeId(kind, n.id))) exits.set(exitNodeId(kind, n.id), exitCard(kind, n, verdicts.get(s.key)));
  }
  return [...g.servers.map((n) => serverCard(g, d, verdicts, n)), ...exits.values()];
}

/** The badge of a link: the IP version, the port it reaches and what sites see, or what the draft does wrong. */
function badgeOf(g: Graph, d: Draft, s: Source, r: Route, v: Verdict | undefined, probe: Probe | undefined): string {
  if (d.routes.has(s.key)) return v?.blocking && v.issue ? t(`topology.issue.${v.issue}`) : "";
  if (r.outbound !== "node") return "";
  const ip = d.ip.get(s.node) ?? savedIPVersion(g, s.node);
  const port = g.cascades.get(r.exit_node_id ?? 0)?.relay?.port;
  return [ip ? ipVersionBadge(ip) : "", port ? `:${port}` : "", probe ? probeWord(probe) : ""].filter(Boolean).join(" · ");
}

function ariaOf(g: Graph, d: Draft, s: Source, r: Route, v: Verdict | undefined, probe: Probe | undefined): string {
  const n = g.server.get(s.node);
  const label = n ? nodeLabel(n) : "";
  const from = s.inbound ? t("topology.edge.protocol", { name: s.inbound.name, node: label }) : t("topology.edge.relay", { node: label });
  const changed = d.routes.has(s.key);
  const state = changed && !v?.blocking ? t("topology.edge.draft") : noteOf(g, d, s, v).text || (probe ? probeText(probe) : "");
  return [t("topology.edge.aria", { from, to: exitLabel(r, g.servers) }), state].filter(Boolean).join(". ");
}

type LinkOptions = { motion: boolean; busy: boolean };

/** The link of a source: its ends, tone and words. Without `withBadge` another link of its pair shows the badge. */
function linkOf(g: Graph, d: Draft, s: Source, v: Verdict | undefined, withBadge: boolean, o: LinkOptions): LinkEdge {
  const r = routeOf(d, s);
  const changed = d.routes.has(s.key);
  const probe = changed ? undefined : probeOf(g, s, r);
  const tone = toneOf(changed, v, r, probe);
  return {
    id: s.key,
    type: "link",
    source: serverNodeId(s.node),
    sourceHandle: s.key,
    target: targetOf(r, s.node),
    targetHandle: IN_HANDLE,
    data: { tone, badge: withBadge ? badgeOf(g, d, s, r, v, probe) : "" },
    animated: tone === "ok" && o.motion,
    // Straight out is where Delete sends a link: a direct one has nowhere further to go.
    deletable: r.outbound !== "direct" && !o.busy,
    reconnectable: o.busy ? false : "target",
    markerEnd: { type: MarkerType.ArrowClosed, color: TONE_COLOR[tone], ...ARROW },
    ariaLabel: ariaOf(g, d, s, r, v, probe),
    domAttributes: { "aria-roledescription": t("topology.edge.role") },
  };
}

/**
 * A link per drawn route. Routes of one server to the same place show their badge once:
 * the probe and the port are the same for all of them. Drafted links come last, so they are
 * drawn over the others and never hidden under them.
 */
export function linksOf(g: Graph, d: Draft, verdicts: Verdicts, o: LinkOptions): LinkEdge[] {
  const badged = new Set<string>();
  const saved: LinkEdge[] = [];
  const drafted: LinkEdge[] = [];
  for (const s of g.sources) {
    const r = routeOf(d, s);
    // A route to a node that is gone has no end on the canvas: its row says so.
    if (!drawn(d, s) || (r.outbound === "node" && !g.server.has(r.exit_node_id ?? 0))) continue;
    const changed = d.routes.has(s.key);
    const pair = `${s.node}>${targetOf(r, s.node)}`;
    const link = linkOf(g, d, s, verdicts.get(s.key), changed || !badged.has(pair), o);
    if (!changed && link.data?.badge) badged.add(pair);
    (changed ? drafted : saved).push(link);
  }
  return [...saved, ...drafted];
}

/** A change of the draft in a line: «РФ-1 / vless-xhttp: Напрямую → Нидерланды-1». */
export function changeText(g: Graph, c: Change): string {
  const n = g.server.get(c.kind === "route" ? c.source.node : c.node);
  const node = n ? nodeLabel(n) : "";
  if (c.kind === "ip") return t("topology.draft.line", { node, name: t("topology.draft.ip"), from: t(`topology.ipVersion.${c.from}`), to: t(`topology.ipVersion.${c.to}`) });
  return t("topology.draft.line", { node, name: c.source.inbound?.name ?? t("topology.draft.relay"), from: exitLabel(c.from, g.servers), to: exitLabel(c.to, g.servers) });
}
